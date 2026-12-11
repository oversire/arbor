package sqlfront

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/polyglot"
)

// analysisFormat is the format of the reduced result in the cache. It increases when reduced or the rules change.
const analysisFormat = 1

const (
	maxDetail   = 160
	flagCross   = "cross"
	flagFnOnFlt = "fn-on-filter"
)

// reduced is the cache value of one analysis: facts and tables with no position.
type reduced struct {
	Facts  []codemap.Fact  `json:"facts,omitempty"`
	Tables []codemap.Table `json:"tables,omitempty"`
}

// astName is a name of the AST of polyglot_parse.
type astName struct {
	Name   string `json:"name"`
	Quoted bool   `json:"quoted"`
}

// astTable is a table reference of the AST: catalog.schema.name.
type astTable struct {
	Name    astName  `json:"name"`
	Schema  *astName `json:"schema"`
	Catalog *astName `json:"catalog"`
}

// astStmt holds the parts of a statement that the AST step reads. Other statement kinds are walked as JSON.
type astStmt struct {
	CreateTable *struct {
		Name    astTable `json:"name"`
		Columns []struct {
			Name       astName `json:"name"`
			PrimaryKey bool    `json:"primary_key"`
			Unique     bool    `json:"unique"`
		} `json:"columns"`
		Constraints []map[string]struct {
			Columns []astName `json:"columns"`
		} `json:"constraints"`
	} `json:"create_table"`
	CreateIndex *struct {
		Name    astName  `json:"name"`
		Table   astTable `json:"table"`
		Columns []struct {
			Column astName `json:"column"`
		} `json:"columns"`
		Unique bool `json:"unique"`
	} `json:"create_index"`
}

// analysis holds the parts of the analyze_query result that the rules read.
type analysis struct {
	BaseTables []relation  `json:"baseTables"`
	Relations  []relation  `json:"relations"`
	Stars      []star      `json:"starProjections"`
	SetOps     []setOp     `json:"setOperations"`
	Uses       []columnUse `json:"columnUses"`
}

type relation struct {
	Name  string  `json:"name"`
	Alias *string `json:"alias"`
	Table *string `json:"table"`
}

type star struct {
	Table *string `json:"table"`
}

type setOp struct {
	Kind string `json:"kind"`
	All  bool   `json:"all"`
}

type columnUse struct {
	Context string   `json:"context"`
	Expr    string   `json:"expressionSql"`
	Refs    []colRef `json:"references"`
}

type colRef struct {
	Table  *string `json:"table"`
	Column string  `json:"column"`
}

// joinRef is a join of the AST. group holds the table keys of the FROM list of a comma join.
type joinRef struct {
	fact  int
	table string
	comma bool
	group []string
}

var (
	createTableRe = regexp.MustCompile(`(?is)^create\s+(?:or\s+replace\s+)?(?:(?:global|local)\s+)?(?:temp(?:orary)?\s+)?table\s+(?:if\s+not\s+exists\s+)?([^\s(]+)\s*\((.*)\)`)
	createIndexRe = regexp.MustCompile(`(?is)^create\s+(unique\s+)?index\s+(?:concurrently\s+)?(?:if\s+not\s+exists\s+)?([^\s(]+)\s+on\s+(?:only\s+)?([^\s(]+)\s*(?:using\s+\w+\s*)?\((.*)\)`)
)

// Analyzer names the analyzer: polyglot/<version>, or none for the fallback. It does no I/O.
// Before the first load, it tells what the load gives when the library is in the binary.
func (s *SQL) Analyzer() string {
	if s.o.Lib == nil {
		return "none"
	}
	version, tried := s.o.Lib.State()
	switch {
	case version != "":
		return "polyglot/" + version
	case tried:
		return "none"
	case polyglot.Embedded():
		return "polyglot/" + polyglot.LibVersion
	}
	return "none"
}

// Analyze gives the facts and tables of q. Only ctx gives an error. A text that is not SQL gives nothing.
func (s *SQL) Analyze(ctx context.Context, q codemap.Query) ([]codemap.Fact, []codemap.Table, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(q.Text) > s.o.MaxBytes {
		return nil, nil, nil
	}
	lib, err := s.lib(ctx)
	if err != nil {
		return nil, nil, err
	}
	dialect := cmp.Or(q.Dialect, "generic")
	key := cacheKey(lib, dialect, q.Text)
	r, ok := s.cached(ctx, key)
	if !ok {
		if r, err = analyzeText(ctx, lib, q.Text, dialect); err != nil {
			return nil, nil, err
		}
		s.store(ctx, key, r)
	}
	facts, tables := r.place(q)
	return facts, tables, nil
}

// lib gives the loaded library, or nil when it is not there. The first failure logs one warning.
func (s *SQL) lib(ctx context.Context) (*polyglot.Lib, error) {
	if s.o.Lib == nil {
		return nil, nil
	}
	l, err := s.o.Lib.Lib(ctx)
	if err == nil {
		return l, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s.warn.Do(func() { s.log.Warn("no SQL library, the query marks are off", "err", err) })
	return nil, nil
}

// cached gives the reduced result of key from the memo, then from the disk cache. A bad disk entry is a miss.
func (s *SQL) cached(ctx context.Context, key string) (reduced, bool) {
	if r, ok := s.mem.get(key); ok {
		return r, true
	}
	b, ok := s.o.Cache.Get(ctx, cacheName(key))
	if !ok {
		return reduced{}, false
	}
	var r reduced
	if err := json.Unmarshal(b, &r); err != nil {
		return reduced{}, false
	}
	s.mem.put(key, r)
	return r, true
}

// store keeps r in the memo and in the disk cache. A write error only logs.
func (s *SQL) store(ctx context.Context, key string, r reduced) {
	s.mem.put(key, r)
	if s.o.Cache == nil {
		return
	}
	b, err := json.Marshal(r)
	if err == nil {
		err = s.o.Cache.Put(ctx, cacheName(key), b)
	}
	if err != nil {
		s.log.Debug("cache the SQL analysis", "err", err)
	}
}

// cacheKey gives the hex sha256 of the library version (none without a library), the dialect, the text and the
// format of the reduced result.
func cacheKey(lib *polyglot.Lib, dialect, text string) string {
	version := "none"
	if lib != nil {
		version = polyglot.LibVersion
	}
	sum := sha256.Sum256([]byte(version + "\x00" + dialect + "\x00" + text + "\x00" + strconv.Itoa(analysisFormat)))
	return hex.EncodeToString(sum[:])
}

func cacheName(key string) string { return "sql/" + key + ".json" }

// analyzeText runs the parse and the analysis of one text. With no library, or when the parse fails, it gives the
// tables of the fallback tokenizer and no facts.
func analyzeText(ctx context.Context, lib *polyglot.Lib, text, dialect string) (reduced, error) {
	if lib == nil {
		return reduced{Tables: fallbackTables(text)}, nil
	}
	raw, err := lib.Parse(ctx, text, dialect)
	if err != nil {
		if ctx.Err() != nil {
			return reduced{}, ctx.Err()
		}
		return reduced{Tables: fallbackTables(text)}, nil
	}
	var stmts []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &stmts); err != nil {
		return reduced{Tables: fallbackTables(text)}, nil //nolint:nilerr // a result that does not decode is not SQL for the scanner
	}
	var r reduced
	var joins []joinRef
	for _, st := range stmts {
		joins = r.addStatement(st, joins)
	}
	if len(stmts) != 1 || !isQuery(stmts[0]) {
		return r, nil
	}
	raw, err = lib.Analyze(ctx, text, dialect)
	switch {
	case ctx.Err() != nil:
		return reduced{}, ctx.Err()
	case err != nil:
		return r, nil // status 1: not a query
	}
	var a analysis
	if err := json.Unmarshal(raw, &a); err != nil {
		return r, nil //nolint:nilerr // an analysis that does not decode adds nothing
	}
	r.applyAnalysis(a, joins)
	return r, nil
}

// isQuery tells whether a statement is not DDL or DML: analyze_query accepts only queries.
func isQuery(st map[string]json.RawMessage) bool {
	for k := range st {
		switch {
		case strings.HasPrefix(k, "create_"), k == "insert", k == "update", k == "delete", k == "drop",
			strings.HasPrefix(k, "drop_"), k == "alter", strings.HasPrefix(k, "alter_"):
			return false
		}
	}
	return true
}

// addStatement adds the tables and the join facts of one statement of the AST.
func (r *reduced) addStatement(st map[string]json.RawMessage, joins []joinRef) []joinRef {
	_, table := st["create_table"]
	_, index := st["create_index"]
	if table || index {
		r.addCreate(st)
		return joins
	}
	for _, body := range st {
		var v any
		if err := json.Unmarshal(body, &v); err == nil {
			joins = r.walkJoins(v, joins)
		}
	}
	return joins
}

// addCreate adds the table of CREATE TABLE or the index row of CREATE INDEX. A body that does not decode adds nothing.
func (r *reduced) addCreate(st map[string]json.RawMessage) {
	var s astStmt
	if b, ok := st["create_table"]; ok && json.Unmarshal(b, &s.CreateTable) != nil {
		return
	}
	if b, ok := st["create_index"]; ok && json.Unmarshal(b, &s.CreateIndex) != nil {
		return
	}
	if ct := s.CreateTable; ct != nil {
		t := codemap.Table{Name: ct.Name.text(), Kind: "table"}
		for _, c := range ct.Columns {
			t.Columns = append(t.Columns, c.Name.Name)
			if c.PrimaryKey {
				t.Indexes = append(t.Indexes, codemap.TableIndex{Name: "primary", Columns: []string{c.Name.Name}, Unique: true})
			}
			if c.Unique {
				t.Indexes = append(t.Indexes, codemap.TableIndex{Name: "unique:" + c.Name.Name, Columns: []string{c.Name.Name}, Unique: true})
			}
		}
		for _, con := range ct.Constraints {
			for kind, body := range con {
				var cols []string
				for _, n := range body.Columns {
					cols = append(cols, n.Name)
				}
				t.Indexes = addConstraint(t.Indexes, kind, cols)
			}
		}
		r.Tables = append(r.Tables, t)
	}
	if ci := s.CreateIndex; ci != nil {
		in := codemap.TableIndex{Name: ci.Name.Name, Unique: ci.Unique}
		for _, c := range ci.Columns {
			in.Columns = append(in.Columns, c.Column.Name)
		}
		r.Tables = append(r.Tables, codemap.Table{Name: ci.Table.text(), Indexes: []codemap.TableIndex{in}})
	}
}

// addConstraint adds the index of a table constraint: PrimaryKey or Unique. A second primary key is ignored.
func addConstraint(idx []codemap.TableIndex, kind string, cols []string) []codemap.TableIndex {
	if len(cols) == 0 {
		return idx
	}
	switch kind {
	case "PrimaryKey":
		if slices.ContainsFunc(idx, func(i codemap.TableIndex) bool { return i.Name == "primary" }) {
			return idx
		}
		return append(idx, codemap.TableIndex{Name: "primary", Columns: cols, Unique: true})
	case "Unique":
		return append(idx, codemap.TableIndex{Name: "unique:" + strings.Join(cols, ","), Columns: cols, Unique: true})
	}
	return idx
}

// walkJoins finds each join at any depth, in a fixed key order.
func (r *reduced) walkJoins(v any, joins []joinRef) []joinRef {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			joins = r.walkJoins(e, joins)
		}
	case map[string]any:
		if list, ok := x["joins"].([]any); ok {
			joins = r.addJoins(list, joins)
		}
		if items, ok := dig(x, "from", "expressions").([]any); ok && len(items) >= 2 {
			joins = r.addCommaJoins(items, joins)
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			joins = r.walkJoins(x[k], joins)
		}
	}
	return joins
}

// addJoins adds a join fact for each item of a joins list that joins a table. Kind Cross adds the flag cross.
func (r *reduced) addJoins(list []any, joins []joinRef) []joinRef {
	for _, j := range list {
		jm, _ := j.(map[string]any)
		name := tableOf(dig(jm, "this", "table"))
		if name == "" {
			continue
		}
		kind, _ := jm["kind"].(string)
		f := codemap.Fact{Kind: "join", Value: codemap.TableKey(name), Detail: strings.ToLower(kind)}
		if kind == "Cross" {
			f.Flags = []string{flagCross}
		}
		joins = append(joins, joinRef{fact: len(r.Facts), table: f.Value})
		r.Facts = append(r.Facts, f)
	}
	return joins
}

// addCommaJoins adds a comma join fact for each table of a FROM list after the first.
func (r *reduced) addCommaJoins(items []any, joins []joinRef) []joinRef {
	group := make([]string, 0, len(items))
	for _, it := range items {
		if name := tableOf(dig(it, "table")); name != "" {
			group = append(group, codemap.TableKey(name))
		}
	}
	for i, it := range items {
		if name := tableOf(dig(it, "table")); i > 0 && name != "" {
			key := codemap.TableKey(name)
			joins = append(joins, joinRef{fact: len(r.Facts), table: key, comma: true, group: group})
			r.Facts = append(r.Facts, codemap.Fact{Kind: "join", Value: key, Detail: "comma"})
		}
	}
	return joins
}

// applyAnalysis adds the scan, star and sort facts, and the columns and the cross flag of the joins.
func (r *reduced) applyAnalysis(a analysis, joins []joinRef) {
	for _, j := range joins {
		f := &r.Facts[j.fact]
		if !j.comma {
			f.Cols = a.cols(func(u columnUse) bool { return u.Context == "join" && u.names(j.table) })
			continue
		}
		both := func(u columnUse) bool {
			return u.Context == "filter" && u.names(j.table) &&
				slices.ContainsFunc(j.group, func(o string) bool { return o != j.table && u.names(o) })
		}
		f.Cols = a.cols(both)
		if len(f.Cols) == 0 {
			f.Flags = []string{flagCross}
		}
	}
	r.Facts = append(r.Facts, a.scans()...)
	r.Facts = append(r.Facts, a.stars()...)
	r.Facts = append(r.Facts, a.sorts()...)
}

// scans gives a scan fact for each base table with no filter, join or qualify use, and for each base table whose
// filter columns are all inside a function call.
func (a analysis) scans() []codemap.Fact {
	var out []codemap.Fact
	seen := map[string]bool{}
	for _, rel := range a.BaseTables {
		key := rel.key()
		if seen[key] {
			continue
		}
		seen[key] = true
		narrow := slices.ContainsFunc(a.Uses, func(u columnUse) bool {
			return (u.Context == "filter" || u.Context == "join" || u.Context == "qualify") && u.names(key)
		})
		if !narrow {
			out = append(out, codemap.Fact{Kind: "scan", Value: key, Detail: "no filter"})
		} else if f, ok := a.fnOnFilter(key); ok {
			out = append(out, f)
		}
	}
	return out
}

// fnOnFilter gives the scan fact of a table whose filter columns are all inside a function call or a CAST.
func (a analysis) fnOnFilter(key string) (codemap.Fact, bool) {
	var first string
	all, some := true, false
	for _, u := range a.Uses {
		if u.Context != "filter" || !u.names(key) {
			continue
		}
		first = cmp.Or(first, u.Expr)
		for _, ref := range u.Refs {
			if ref.key() == key {
				some = true
				all = all && inCall(u.Expr, ref.Column)
			}
		}
	}
	if !some || !all {
		return codemap.Fact{}, false
	}
	f := codemap.Fact{Kind: "scan", Value: key, Detail: limit(first, maxDetail), Flags: []string{flagFnOnFlt}}
	f.Cols = a.cols(func(u columnUse) bool { return u.Context == "filter" && u.names(key) }, key)
	return f, true
}

// stars gives a star fact for each SELECT *. The value is the table of the alias, or * for no table.
func (a analysis) stars() []codemap.Fact {
	var out []codemap.Fact
	for _, st := range a.Stars {
		value := "*"
		if st.Table != nil {
			value = codemap.TableKey(*st.Table)
			for _, rel := range a.Relations {
				if (rel.Alias != nil && strings.EqualFold(*rel.Alias, *st.Table)) || strings.EqualFold(rel.Name, *st.Table) {
					value = rel.key()
					break
				}
			}
		}
		out = append(out, codemap.Fact{Kind: "star", Value: value})
	}
	return out
}

// sorts gives one sort fact for each of order, distinct and window, and one for each set operation that is not ALL.
func (a analysis) sorts() []codemap.Fact {
	var out []codemap.Fact
	for _, kind := range []struct{ context, value string }{{"order", "order"}, {"distinct", "distinct"}, {"window_order", "window"}} {
		var exprs []string
		for _, u := range a.Uses {
			if u.Context == kind.context && !slices.Contains(exprs, u.Expr) {
				exprs = append(exprs, u.Expr)
			}
		}
		if len(exprs) > 0 {
			out = append(out, codemap.Fact{Kind: "sort", Value: kind.value, Detail: limit(strings.Join(exprs, ", "), maxDetail)})
		}
	}
	seen := map[string]bool{}
	for _, op := range a.SetOps {
		if v := strings.ToLower(op.Kind); !op.All && !seen[v] {
			seen[v] = true
			out = append(out, codemap.Fact{Kind: "sort", Value: v})
		}
	}
	return out
}

// cols gives the sorted columns "<table>.<column>" (lower case) of the uses that keep says yes to. With only, it
// keeps the columns of those tables.
func (a analysis) cols(keep func(columnUse) bool, only ...string) []string {
	var out []string
	for _, u := range a.Uses {
		if !keep(u) {
			continue
		}
		for _, ref := range u.Refs {
			key := ref.key()
			if key == "" || (len(only) > 0 && !slices.Contains(only, key)) {
				continue
			}
			out = append(out, key+"."+strings.ToLower(ref.Column))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// names tells whether a reference of the use names the table key.
func (u columnUse) names(key string) bool {
	return slices.ContainsFunc(u.Refs, func(ref colRef) bool { return ref.key() == key })
}

func (c colRef) key() string {
	if c.Table == nil {
		return ""
	}
	return codemap.TableKey(*c.Table)
}

func (rel relation) key() string {
	if rel.Table != nil && *rel.Table != "" {
		return codemap.TableKey(*rel.Table)
	}
	return codemap.TableKey(rel.Name)
}

// text gives the table name as written: catalog.schema.name, with double quotes on a quoted part.
func (t astTable) text() string {
	var parts []string
	for _, n := range []*astName{t.Catalog, t.Schema, &t.Name} {
		if n != nil && n.Name != "" {
			parts = append(parts, n.text())
		}
	}
	return strings.Join(parts, ".")
}

func (n astName) text() string {
	if n.Quoted {
		return `"` + n.Name + `"`
	}
	return n.Name
}

// place gives copies of the facts and tables of r with the position of q.
func (r reduced) place(q codemap.Query) ([]codemap.Fact, []codemap.Table) {
	var facts []codemap.Fact
	for _, f := range r.Facts {
		f.Line, f.Src, f.InLoop, f.Conf = q.Line, "static", q.InLoop, ""
		f.Flags, f.Cols = slices.Clone(f.Flags), slices.Clone(f.Cols)
		facts = append(facts, f)
	}
	var tables []codemap.Table
	for _, t := range r.Tables {
		t.File, t.Line, t.Symbol = q.File, q.Line, q.Symbol
		t.Columns = slices.Clone(t.Columns)
		t.Indexes = slices.Clone(t.Indexes)
		for i := range t.Indexes {
			t.Indexes[i].Columns = slices.Clone(t.Indexes[i].Columns)
			t.Indexes[i].File, t.Indexes[i].Line = q.File, q.Line
		}
		tables = append(tables, t)
	}
	return facts, tables
}

// fallbackTables reads CREATE TABLE and CREATE INDEX statements with a tokenizer, for a run with no library.
func fallbackTables(text string) []codemap.Table {
	var out []codemap.Table
	for _, st := range splitStatements(text) {
		if m := createTableRe.FindStringSubmatch(st.text); m != nil {
			out = append(out, fallbackTable(m[1], m[2]))
			continue
		}
		if m := createIndexRe.FindStringSubmatch(st.text); m != nil {
			in := codemap.TableIndex{Name: unquote(m[2]), Unique: m[1] != ""}
			for _, item := range splitTop(m[4]) {
				in.Columns = append(in.Columns, indexColumn(item))
			}
			out = append(out, codemap.Table{Name: m[3], Indexes: []codemap.TableIndex{in}})
		}
	}
	return out
}

// fallbackTable reads the body of CREATE TABLE: the columns, the primary key and the unique constraints.
func fallbackTable(name, body string) codemap.Table {
	t := codemap.Table{Name: name, Kind: "table"}
	for _, item := range splitTop(body) {
		fields := strings.Fields(item)
		if len(fields) == 0 {
			continue
		}
		upper := strings.ToUpper(item)
		head := strings.ToUpper(fields[0])
		if head == "CONSTRAINT" && len(fields) > 2 {
			head = strings.ToUpper(fields[2])
		}
		switch head {
		case "PRIMARY", "UNIQUE":
			kind := map[string]string{"PRIMARY": "PrimaryKey", "UNIQUE": "Unique"}[head]
			t.Indexes = addConstraint(t.Indexes, kind, parenColumns(item))
		case "FOREIGN", "CHECK", "KEY", "INDEX", "EXCLUDE", "LIKE":
		default:
			col := unquote(fields[0])
			t.Columns = append(t.Columns, col)
			if strings.Contains(upper, "PRIMARY KEY") {
				t.Indexes = append(t.Indexes, codemap.TableIndex{Name: "primary", Columns: []string{col}, Unique: true})
			}
			if slices.Contains(strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(upper)), "UNIQUE") {
				t.Indexes = append(t.Indexes, codemap.TableIndex{Name: "unique:" + col, Columns: []string{col}, Unique: true})
			}
		}
	}
	return t
}

// parenColumns gives the columns of the first parentheses of a constraint.
func parenColumns(item string) []string {
	open, end := strings.IndexByte(item, '('), strings.LastIndexByte(item, ')')
	if open < 0 || end < open {
		return nil
	}
	var cols []string
	for _, c := range splitTop(item[open+1 : end]) {
		if f := strings.Fields(c); len(f) > 0 {
			cols = append(cols, unquote(f[0]))
		}
	}
	return cols
}

// indexColumn gives the column of an index item, or "?" for an expression, as polyglot does.
func indexColumn(item string) string {
	f := strings.Fields(item)
	if len(f) == 0 || strings.ContainsRune(item, '(') {
		return "?"
	}
	return unquote(f[0])
}

// splitTop splits s at each comma outside parentheses and quotes.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

func unquote(s string) string {
	return strings.Trim(s, "\"`[]")
}

// inCall tells whether each match of column (a whole word, no case) in expr is inside the parentheses of a call,
// such as lower( or CAST(. A match inside a quote does not count. No match gives false.
func inCall(expr, column string) bool {
	if column == "" {
		return false
	}
	lower, col := strings.ToLower(expr), strings.ToLower(column)
	var stack []bool // one entry for each open parenthesis: true for a call
	var quote byte
	found := false
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '(':
			stack = append(stack, isCall(lower[:i]))
		case c == ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case strings.HasPrefix(lower[i:], col) && !wordByte(before(lower, i)) && !wordByte(after(lower, i+len(col))):
			if !slices.Contains(stack, true) {
				return false
			}
			found = true
			i += len(col) - 1
		}
	}
	return found
}

// isCall tells whether the text before an open parenthesis ends with a function name, not with a keyword.
func isCall(prefix string) bool {
	prefix = strings.TrimRight(prefix, " \t\r\n")
	end := len(prefix)
	start := end
	for start > 0 && wordByte(prefix[start-1]) {
		start--
	}
	if start == end {
		return false
	}
	switch prefix[start:end] {
	case "and", "or", "not", "in", "exists", "on", "as", "when", "then", "else", "is", "like", "ilike", "between",
		"select", "where", "any", "all", "some", "over", "values", "using", "case", "from", "join", "with":
		return false
	}
	return true
}

func before(s string, i int) byte {
	if i == 0 {
		return ' '
	}
	return s[i-1]
}

func after(s string, i int) byte {
	if i >= len(s) {
		return ' '
	}
	return s[i]
}

func wordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// tableOf gives the name as written of a table node of the AST, or "".
func tableOf(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, k := range []string{"catalog", "schema", "name"} {
		n, _ := m[k].(map[string]any)
		name, _ := n["name"].(string)
		if name == "" {
			continue
		}
		if q, _ := n["quoted"].(bool); q {
			name = `"` + name + `"`
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, ".")
}

// dig follows the keys through nested objects. A missing key gives nil.
func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}
