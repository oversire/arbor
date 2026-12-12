// Package codemap indexes a git repo: symbols, calls, tests, sections, outline, impact and the treemap layout.
package codemap

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// Index is the code map of one commit or one worktree.
// Decode and the builder call link, which fills the lookup maps.
type Index struct {
	Schema    int           `json:"schema"`
	Kind      string        `json:"kind"`
	Commit    string        `json:"commit"`
	Base      string        `json:"base,omitempty"`
	Lens      string        `json:"lens"`
	CreatedAt time.Time     `json:"created_at"`
	Indexers  []IndexerInfo `json:"indexers"`
	Files     []File        `json:"files"`
	Sections  []Section     `json:"sections"`
	Symbols   []Symbol      `json:"symbols"`
	Calls     []Call        `json:"calls"`
	Entries   []Entry       `json:"entries,omitempty"`
	Tables    []Table       `json:"tables,omitempty"`
	Errors    []IndexError  `json:"errors,omitempty"`

	byID      map[string]int
	bySection map[string]int
	byFile    map[string][]int
	callers   map[string][]int
	callees   map[string][]int
}

// IndexerInfo names a front end that made the index. Dialect is the SQL dialect and DialectFrom tells where it
// comes from: manifest, profiles or default. Catalog is the version of the cost catalog of the front end.
// Analyzer names the query analyzer and its version, or "none", for a front end that makes queries.
type IndexerInfo struct {
	Lang        string `json:"lang"`
	Version     int    `json:"version"`
	Catalog     int    `json:"catalog,omitempty"`
	Dialect     string `json:"dialect,omitempty"`
	DialectFrom string `json:"dialect_from,omitempty"`
	Analyzer    string `json:"analyzer,omitempty"`
}

type File struct {
	Path      string `json:"path"`
	Lang      string `json:"lang"`
	Lines     int    `json:"lines"`
	Bytes     int    `json:"bytes"`
	Hash      string `json:"hash"`
	Section   string `json:"section"`
	Generated bool   `json:"generated,omitempty"`
}

type Section struct {
	ID      string `json:"id"`
	Parent  string `json:"parent"`
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Files   int    `json:"files"`
	Lines   int    `json:"lines"`
	Symbols int    `json:"symbols"`
}

type Symbol struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Recv      string   `json:"recv,omitempty"`
	File      string   `json:"file"`
	Lines     [2]int   `json:"lines"`
	Signature string   `json:"signature"`
	Purpose   string   `json:"purpose,omitempty"`
	Section   string   `json:"section"`
	Exported  bool     `json:"exported"`
	Test      bool     `json:"test,omitempty"`
	Abstract  bool     `json:"abstract,omitempty"`
	Interface bool     `json:"interface,omitempty"`
	Methods   []string `json:"methods,omitempty"`
	Hash      string   `json:"hash"`
	TestCount int      `json:"test_count,omitempty"`
	Tests     []string `json:"tests,omitempty"`
	Facts     []Fact   `json:"facts,omitempty"`
}

// Call is an edge from one symbol to another. Conf is "" for an exact edge and "name" for a match by name only.
type Call struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Line  int    `json:"line"`
	Count int    `json:"count"`
	Via   string `json:"via"`
	Conf  string `json:"conf,omitempty"`
}

// Fact is a cost fact of a function: I/O, a loop call, a wait, concurrency or CPU work.
// InLoop is true when the call is in a for or range body. Conf is "" for an exact fact, "name" for a match by
// name only and "guess" for a guess. Op is the operation letter when the front end knows it.
// Cols holds the columns of a join or a scan fact: "<TableKey>.<column>" in lower case, sorted, with no repeats.
type Fact struct {
	Kind   string   `json:"kind"`
	Value  string   `json:"value"`
	Detail string   `json:"detail,omitempty"`
	Line   int      `json:"line"`
	Src    string   `json:"src"`
	InLoop bool     `json:"in_loop,omitempty"`
	Conf   string   `json:"conf,omitempty"`
	Op     string   `json:"op,omitempty"`
	Flags  []string `json:"flags,omitempty"`
	Cols   []string `json:"cols,omitempty"`
}

// Entry is a way into the code: a main function, an HTTP route, a page or an exposure.
type Entry struct {
	Symbol string `json:"symbol"`
	Kind   string `json:"kind"`
	Method string `json:"method,omitempty"`
	Route  string `json:"route,omitempty"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

// Table is a table, a view or a model that the code declares.
type Table struct {
	Name    string       `json:"name"`
	Kind    string       `json:"kind"`
	File    string       `json:"file"`
	Line    int          `json:"line"`
	Symbol  string       `json:"symbol,omitempty"`
	Mat     string       `json:"mat,omitempty"`
	Columns []string     `json:"columns,omitempty"`
	Indexes []TableIndex `json:"indexes,omitempty"`
}

type TableIndex struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique,omitempty"`
	File    string   `json:"file"`
	Line    int      `json:"line"`
}

type IndexError struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

const SchemaVersion = 2

var (
	ErrOldSchema = errors.New("codemap: older schema")
	ErrSchema    = errors.New("codemap: newer schema")
	ErrInvalid   = errors.New("codemap: invalid data")
	ErrNotFound  = errors.New("codemap: not found")
)

// Decode reads an index. An older schema gives ErrOldSchema and a newer schema gives ErrSchema.
// Bad JSON, schema 0 or a failed Validate gives ErrInvalid.
func Decode(r io.Reader) (*Index, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("codemap: read index: %w", err)
	}
	var head struct {
		Schema int `json:"schema"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if head.Schema >= 1 && head.Schema < SchemaVersion {
		return nil, fmt.Errorf("%w: schema %d, this build writes %d", ErrOldSchema, head.Schema, SchemaVersion)
	}
	if head.Schema > SchemaVersion {
		return nil, fmt.Errorf("%w: schema %d, this build reads %d", ErrSchema, head.Schema, SchemaVersion)
	}
	var ix Index
	if err := json.Unmarshal(b, &ix); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := ix.Validate(); err != nil {
		return nil, err
	}
	ix.link()
	return &ix, nil
}

// Encode sorts the arrays and writes compact JSON. The same index gives the same bytes.
func (ix *Index) Encode(w io.Writer) error {
	ix.sort()
	out := *ix
	out.CreatedAt = out.CreatedAt.UTC()
	out.Indexers = orEmpty(out.Indexers)
	out.Files = orEmpty(out.Files)
	out.Sections = orEmpty(out.Sections)
	out.Symbols = orEmpty(out.Symbols)
	out.Calls = orEmpty(out.Calls)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(&out)
}

// Validate checks the links between the arrays and their sort order. It returns ErrInvalid with the first fault.
func (ix *Index) Validate() error {
	if ix.Schema != SchemaVersion {
		return invalidf("schema is %d, want %d", ix.Schema, SchemaVersion)
	}
	sections, err := ix.checkSections()
	if err != nil {
		return err
	}
	if err := ix.checkFiles(sections); err != nil {
		return err
	}
	symbols, err := ix.checkSymbols(sections)
	if err != nil {
		return err
	}
	if err := ix.checkCalls(symbols); err != nil {
		return err
	}
	return ix.checkEntriesTables(symbols)
}

func (ix *Index) Symbol(id string) (Symbol, bool) {
	i, ok := ix.byID[id]
	if !ok {
		return Symbol{}, false
	}
	return ix.Symbols[i], true
}

// SymbolsIn returns the symbols of a file, ordered by start line.
func (ix *Index) SymbolsIn(path string) []Symbol {
	idx := ix.byFile[path]
	out := make([]Symbol, len(idx))
	for k, i := range idx {
		out[k] = ix.Symbols[i]
	}
	return out
}

// SymbolAt returns the symbol of a file whose range holds the line. For a tie, the smallest range wins.
func (ix *Index) SymbolAt(path string, line int) (Symbol, bool) {
	best, found := -1, false
	for _, i := range ix.byFile[path] {
		l := ix.Symbols[i].Lines
		if line < l[0] || line > l[1] {
			continue
		}
		if !found || l[1]-l[0] < ix.Symbols[best].Lines[1]-ix.Symbols[best].Lines[0] {
			best, found = i, true
		}
	}
	if !found {
		return Symbol{}, false
	}
	return ix.Symbols[best], true
}

// Callers returns the edges that end at the symbol, ordered by caller ID.
func (ix *Index) Callers(id string) []Call {
	return ix.pick(ix.callers[id])
}

// Callees returns the edges that start at the symbol, ordered by callee ID.
func (ix *Index) Callees(id string) []Call {
	return ix.pick(ix.callees[id])
}

func (ix *Index) Section(id string) (Section, bool) {
	i, ok := ix.bySection[id]
	if !ok {
		return Section{}, false
	}
	return ix.Sections[i], true
}

// Clone returns a deep copy. An overlay changes the copy and leaves the base index as it is.
func (ix *Index) Clone() *Index {
	c := *ix
	c.Indexers = slices.Clone(ix.Indexers)
	c.Files = slices.Clone(ix.Files)
	c.Sections = slices.Clone(ix.Sections)
	c.Calls = slices.Clone(ix.Calls)
	c.Errors = slices.Clone(ix.Errors)
	c.Entries = slices.Clone(ix.Entries)
	c.Tables = cloneTables(ix.Tables)
	c.Symbols = cloneSymbols(ix.Symbols)
	c.link()
	return &c
}

// Badge gives the short text of the row badge: "<method> <route>" for http, else the kind.
func (e Entry) Badge() string {
	if e.Kind == "http" {
		return strings.TrimSpace(e.Method + " " + e.Route)
	}
	return e.Kind
}

// EntryLabel gives the label of an entry: "<method> <route>" for http, "main" for main, else "<kind> <name>".
// An entry whose symbol is not in the index gives the kind only.
func (ix *Index) EntryLabel(e Entry) string {
	switch e.Kind {
	case "http":
		return strings.TrimSpace(e.Method + " " + e.Route)
	case "main":
		return "main"
	}
	if s, ok := ix.Symbol(e.Symbol); ok {
		return e.Kind + " " + symbolName(s)
	}
	return e.Kind
}

// Table merges the rows whose TableKey equals that of name. The first row with a Kind gives Name, Kind, File,
// Line, Symbol and Mat. Columns and Indexes are the unions. No row gives false.
func (ix *Index) Table(name string) (Table, bool) {
	key := TableKey(name)
	var out Table
	found, named := false, false
	for _, t := range ix.Tables {
		if TableKey(t.Name) != key {
			continue
		}
		if !found || (!named && t.Kind != "") {
			cols, idx := out.Columns, out.Indexes
			out = t
			out.Columns, out.Indexes = cols, idx
			named = t.Kind != ""
		}
		found = true
		for _, c := range t.Columns {
			if !slices.Contains(out.Columns, c) {
				out.Columns = append(out.Columns, c)
			}
		}
		for _, in := range t.Indexes {
			if !slices.ContainsFunc(out.Indexes, func(o TableIndex) bool { return equalIndex(o, in) }) {
				in.Columns = slices.Clone(in.Columns)
				out.Indexes = append(out.Indexes, in)
			}
		}
	}
	slices.SortStableFunc(out.Indexes, func(a, b TableIndex) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	return out, found
}

// TableKey gives the last dot part of a table name, with the quotes removed, in lower case.
// "Sales"."Orders" gives orders. A dot inside quotes does not split.
func TableKey(name string) string {
	start := 0
	var quote byte
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '`':
			quote = c
		case c == '[':
			quote = ']'
		case c == '.':
			start = i + 1
		}
	}
	return strings.ToLower(strings.Trim(name[start:], "\"`[] "))
}

// SortFacts orders the facts by line, then by kind and value, and drops a fact that equals the one before it.
func SortFacts(facts []Fact) []Fact {
	slices.SortStableFunc(facts, func(a, b Fact) int {
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return strings.Compare(a.Kind+a.Value, b.Kind+b.Value)
	})
	return slices.CompactFunc(facts, func(a, b Fact) bool {
		return a.Kind == b.Kind && a.Value == b.Value && a.Detail == b.Detail && a.InLoop == b.InLoop &&
			a.Conf == b.Conf && a.Op == b.Op && slices.Equal(a.Flags, b.Flags) && slices.Equal(a.Cols, b.Cols)
	})
}

// cloneSymbols makes a deep copy of the symbols. A nil slice stays nil.
func cloneSymbols(in []Symbol) []Symbol {
	if in == nil {
		return nil
	}
	out := make([]Symbol, len(in))
	for i, s := range in {
		s.Methods = slices.Clone(s.Methods)
		s.Tests = slices.Clone(s.Tests)
		s.Facts = slices.Clone(s.Facts)
		for j := range s.Facts {
			s.Facts[j].Flags = slices.Clone(s.Facts[j].Flags)
			s.Facts[j].Cols = slices.Clone(s.Facts[j].Cols)
		}
		out[i] = s
	}
	return out
}

func equalIndex(a, b TableIndex) bool {
	return a.Name == b.Name && a.Unique == b.Unique && a.File == b.File && a.Line == b.Line && slices.Equal(a.Columns, b.Columns)
}

// cloneTables makes a deep copy of the tables. A nil slice stays nil.
func cloneTables(in []Table) []Table {
	if in == nil {
		return nil
	}
	out := make([]Table, len(in))
	for i, t := range in {
		t.Columns = slices.Clone(t.Columns)
		t.Indexes = slices.Clone(t.Indexes)
		for j := range t.Indexes {
			t.Indexes[j].Columns = slices.Clone(t.Indexes[j].Columns)
		}
		out[i] = t
	}
	return out
}

func (ix *Index) pick(idx []int) []Call {
	out := make([]Call, len(idx))
	for k, i := range idx {
		out[k] = ix.Calls[i]
	}
	return out
}

// link builds the lookup maps. Call it after each change of the arrays.
func (ix *Index) link() {
	ix.byID = make(map[string]int, len(ix.Symbols))
	ix.byFile = make(map[string][]int)
	for i, s := range ix.Symbols {
		ix.byID[s.ID] = i
		ix.byFile[s.File] = append(ix.byFile[s.File], i)
	}
	for _, idx := range ix.byFile {
		slices.SortFunc(idx, func(a, b int) int {
			return cmp.Or(
				cmp.Compare(ix.Symbols[a].Lines[0], ix.Symbols[b].Lines[0]),
				strings.Compare(ix.Symbols[a].ID, ix.Symbols[b].ID),
			)
		})
	}
	ix.bySection = make(map[string]int, len(ix.Sections))
	for i, s := range ix.Sections {
		ix.bySection[s.ID] = i
	}
	ix.callers = make(map[string][]int)
	ix.callees = make(map[string][]int)
	for i, c := range ix.Calls {
		ix.callers[c.To] = append(ix.callers[c.To], i)
		ix.callees[c.From] = append(ix.callees[c.From], i)
	}
	for _, idx := range ix.callees {
		slices.SortFunc(idx, func(a, b int) int { return strings.Compare(ix.Calls[a].To, ix.Calls[b].To) })
	}
}

// sort orders the arrays and links again. It does nothing when the order is right.
func (ix *Index) sort() {
	changed := sortBy(ix.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	changed = sortBy(ix.Sections, func(a, b Section) int { return strings.Compare(a.ID, b.ID) }) || changed
	changed = sortBy(ix.Symbols, func(a, b Symbol) int { return strings.Compare(a.ID, b.ID) }) || changed
	changed = sortBy(ix.Calls, cmpCall) || changed
	sortBy(ix.Errors, cmpError)
	sortBy(ix.Entries, cmpEntry)
	sortBy(ix.Tables, cmpTable)
	if changed {
		ix.link()
	}
}

func (ix *Index) checkSections() (map[string]bool, error) {
	ids := make(map[string]bool, len(ix.Sections))
	for i, s := range ix.Sections {
		if i > 0 && s.ID <= ix.Sections[i-1].ID {
			return nil, invalidf("sections are not sorted by id at %q", s.ID)
		}
		ids[s.ID] = true
	}
	for _, s := range ix.Sections {
		if s.Parent != "" && !ids[s.Parent] {
			return nil, invalidf("section %q has unknown parent %q", s.ID, s.Parent)
		}
	}
	return ids, nil
}

func (ix *Index) checkFiles(sections map[string]bool) error {
	for i, f := range ix.Files {
		if i > 0 && f.Path <= ix.Files[i-1].Path {
			return invalidf("files are not sorted by path at %q", f.Path)
		}
		if !sections[f.Section] {
			return invalidf("file %q has unknown section %q", f.Path, f.Section)
		}
	}
	return nil
}

func (ix *Index) checkSymbols(sections map[string]bool) (map[string]bool, error) {
	ids := make(map[string]bool, len(ix.Symbols))
	for i, s := range ix.Symbols {
		if i > 0 {
			switch c := strings.Compare(ix.Symbols[i-1].ID, s.ID); {
			case c == 0:
				return nil, invalidf("duplicate symbol id %q", s.ID)
			case c > 0:
				return nil, invalidf("symbols are not sorted by id at %q", s.ID)
			}
		}
		if !sections[s.Section] {
			return nil, invalidf("symbol %q has unknown section %q", s.ID, s.Section)
		}
		ids[s.ID] = true
	}
	return ids, nil
}

func (ix *Index) checkCalls(symbols map[string]bool) error {
	for i, c := range ix.Calls {
		if !symbols[c.From] || !symbols[c.To] {
			return invalidf("call %q to %q names an unknown symbol", c.From, c.To)
		}
		if i > 0 && cmpCall(ix.Calls[i-1], c) >= 0 {
			return invalidf("calls are not sorted or not unique at %q to %q", c.From, c.To)
		}
	}
	return nil
}

// checkEntriesTables checks the sort order of the entries and the tables, and that each entry names a symbol.
func (ix *Index) checkEntriesTables(symbols map[string]bool) error {
	for i, e := range ix.Entries {
		if !symbols[e.Symbol] {
			return invalidf("entry %q names an unknown symbol", e.Symbol)
		}
		if i > 0 && cmpEntry(ix.Entries[i-1], e) > 0 {
			return invalidf("entries are not sorted at %q", e.Symbol)
		}
	}
	for i, t := range ix.Tables {
		if i > 0 && cmpTable(ix.Tables[i-1], t) > 0 {
			return invalidf("tables are not sorted at %q", t.Name)
		}
	}
	return nil
}

func cmpCall(a, b Call) int {
	return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To))
}

func cmpError(a, b IndexError) int {
	return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), strings.Compare(a.Message, b.Message))
}

func cmpEntry(a, b Entry) int {
	return cmp.Or(
		strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), strings.Compare(a.Symbol, b.Symbol),
		strings.Compare(a.Kind, b.Kind), strings.Compare(a.Method, b.Method), strings.Compare(a.Route, b.Route),
	)
}

func cmpTable(a, b Table) int {
	return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
}

// sortBy sorts s in place when needed and reports whether it moved an element.
func sortBy[T any](s []T, cmpFn func(a, b T) int) bool {
	if slices.IsSortedFunc(s, cmpFn) {
		return false
	}
	slices.SortStableFunc(s, cmpFn)
	return true
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// inTest tells whether the symbol is a test or is in a test file.
func (s Symbol) inTest() bool {
	return s.Test || IsTestPath(s.File)
}
