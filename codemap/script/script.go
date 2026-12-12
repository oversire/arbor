// Package script is the front end of the script languages: JavaScript and TypeScript (JSX and TSX too), and Python.
//
// It parses with gotreesitter and imports only single grammar packages, never the grammar registry. The cost rules
// are data: an embedded JSON catalog for each language (catalog/*.json). Call edges come only through imports,
// this.m and self.m. The core package of codemap does not import this package, so the OverSire daemon links no
// parser.
package script

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"

	"github.com/oversire/arbor/codemap"
)

// JSVersion is the version of the JS and TS output. A change of the output increases it.
const JSVersion = 1

// PyVersion is the version of the Python output. A change of the output increases it.
const PyVersion = 1

// maxBytes is the size limit of a file. A larger file gives one IndexError and no symbols.
const maxBytes = 1 << 20

// ErrInline means that IndexInline was called on a front end that is not js.
var ErrInline = errors.New("script: inline code needs the js front end")

// Script is the front end of one script language. It is safe for concurrent use. One Script lives across builds.
type Script struct {
	lang    string
	version int
	cat     *Catalog
	syntax  syntax
	exts    map[string]string // file extension to grammar
	skip    map[string]bool   // folder names that the front end does not index
	pools   map[string]func() *gotreesitter.ParserPool
	configs *tsconfigCache
	log     *slog.Logger
}

// syntax walks the tree of one file of a language and fills the result of the run.
type syntax interface {
	walk(r *fileRun, root *gotreesitter.Node)
}

// NewJavaScript makes the js front end for .js .jsx .mjs .cjs .ts .tsx .mts .cts files.
// cat must be a loaded catalog of lang js.
func NewJavaScript(cat *Catalog) (*Script, error) {
	if cat == nil || cat.Lang != "js" || cat.byCallee == nil {
		return nil, fmt.Errorf("%w: NewJavaScript needs a loaded js catalog", ErrCatalog)
	}
	return &Script{
		lang: "js", version: JSVersion, cat: cat, syntax: jsSyntax{},
		exts: map[string]string{
			".js": "javascript", ".jsx": "javascript", ".mjs": "javascript", ".cjs": "javascript",
			".ts": "typescript", ".mts": "typescript", ".cts": "typescript", ".tsx": "tsx",
		},
		skip: map[string]bool{"node_modules": true, "vendor": true},
		pools: map[string]func() *gotreesitter.ParserPool{
			"javascript": poolOf(javascript.Language),
			"typescript": poolOf(typescript.Language),
			"tsx":        poolOf(tsx.Language),
		},
		configs: &tsconfigCache{items: map[string]*tsconfig{}},
		log:     slog.Default().With("source", "script"),
	}, nil
}

// NewPython makes the py front end for .py files. cat must be a loaded catalog of lang py.
func NewPython(cat *Catalog) (*Script, error) {
	if cat == nil || cat.Lang != "py" || cat.byCallee == nil {
		return nil, fmt.Errorf("%w: NewPython needs a loaded py catalog", ErrCatalog)
	}
	return &Script{
		lang: "py", version: PyVersion, cat: cat, syntax: pySyntax{},
		exts:    map[string]string{".py": "python"},
		skip:    map[string]bool{"node_modules": true, "vendor": true, "site-packages": true, "__pycache__": true},
		pools:   map[string]func() *gotreesitter.ParserPool{"python": poolOf(python.Language)},
		configs: &tsconfigCache{items: map[string]*tsconfig{}},
		log:     slog.Default().With("source", "script"),
	}, nil
}

// poolOf loads the grammar and its parser pool at the first use, so a command that does not index does not pay it.
func poolOf(lang func() *gotreesitter.Language) func() *gotreesitter.ParserPool {
	return sync.OnceValue(func() *gotreesitter.ParserPool { return gotreesitter.NewParserPool(lang()) })
}

func (s *Script) Lang() string { return s.lang }

func (s *Script) Version() int { return s.version }

// CatalogVersion gives the version of the cost catalog.
func (s *Script) CatalogVersion() int { return s.cat.Version }

// MakesQueries is true: a Part holds the SQL text of the database calls.
func (s *Script) MakesQueries() bool { return true }

// Global is true for tsconfig*.json and jsconfig*.json of the js front end. The path aliases come from these files.
// Python has no Global file.
func (s *Script) Global(p string) bool {
	if s.lang != "js" {
		return false
	}
	base := path.Base(p)
	return path.Ext(base) == ".json" && (strings.HasPrefix(base, "tsconfig") || strings.HasPrefix(base, "jsconfig"))
}

// Owns tells whether a file list holds a file that the front end claims. It reads only the paths.
func (s *Script) Owns(files []codemap.TreeFile) bool {
	return slices.ContainsFunc(files, func(f codemap.TreeFile) bool { return s.claims(f.Path) })
}

// Units gives one unit for each claimed file, sorted by ID. The Key covers the file and all Global files.
// It does not read the tree.
func (s *Script) Units(_ context.Context, _ codemap.Tree, files []codemap.TreeFile) ([]codemap.Unit, error) {
	var globals []codemap.TreeFile
	for _, f := range files {
		if s.Global(f.Path) {
			globals = append(globals, f)
		}
	}
	slices.SortFunc(globals, func(a, b codemap.TreeFile) int { return strings.Compare(a.Path, b.Path) })
	var units []codemap.Unit
	for _, f := range files {
		if s.claims(f.Path) {
			key := codemap.UnitKey(append([]codemap.TreeFile{f}, globals...)...)
			units = append(units, codemap.Unit{ID: f.Path, Files: []string{f.Path}, Key: key})
		}
	}
	slices.SortFunc(units, func(a, b codemap.Unit) int { return strings.Compare(a.ID, b.ID) })
	return units, nil
}

// Index indexes the files of the units. A parse error goes in Part.Errors.
// Only ctx or a read error of t that is not ErrNotFound gives an error.
func (s *Script) Index(ctx context.Context, t codemap.Tree, files []codemap.TreeFile, units []string) (*codemap.Part, error) {
	part := &codemap.Part{}
	configs := map[string]codemap.TreeFile{}
	for _, f := range files {
		if s.Global(f.Path) {
			configs[f.Path] = f
		}
	}
	for _, p := range units {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(files, func(f codemap.TreeFile) bool { return f.Path == p }); i >= 0 && files[i].Size > maxBytes {
			part.Errors = append(part.Errors, codemap.IndexError{File: p, Line: 1, Message: "skip: file is larger than 1 MiB"})
			continue
		}
		src, err := t.Read(ctx, p)
		if errors.Is(err, codemap.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		aliases, err := s.configs.resolver(ctx, t, configs, p)
		if err != nil {
			return nil, err
		}
		r := &fileRun{s: s, file: p, dir: path.Dir(p), src: src, aliases: aliases, paths: true, part: part}
		r.run(s.grammarOf(p))
	}
	return part, nil
}

// IndexInline indexes a JS script that sits in another file, for example an inline script of an HTML page.
// page is the file: the symbols, facts, calls and errors use it as File and as the ID prefix. line is the line of
// the page where src starts. A relative import resolves against the folder of the page. A bare specifier gives no
// repo edge, because the Part depends only on src. The catalog path entries do not apply.
// Only ctx gives an error, or ErrInline when the front end is not js. A parse error goes in Part.Errors.
func (s *Script) IndexInline(ctx context.Context, page string, line int, src []byte) (*codemap.Part, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.lang != "js" {
		return nil, ErrInline
	}
	part := &codemap.Part{}
	r := &fileRun{s: s, file: page, dir: path.Dir(page), lineBase: line - 1, src: src, part: part}
	r.run("javascript")
	return part, nil
}

// claims tells whether the front end indexes a path. It skips declaration files, minified files, hidden folders
// and the folders of s.skip.
func (s *Script) claims(p string) bool {
	if s.grammarOf(p) == "" {
		return false
	}
	base := path.Base(p)
	for _, suffix := range []string{".d.ts", ".d.mts", ".d.cts", ".min.js"} {
		if strings.HasSuffix(base, suffix) {
			return false
		}
	}
	for seg := range strings.SplitSeq(path.Dir(p), "/") {
		if s.skip[seg] || (strings.HasPrefix(seg, ".") && seg != ".") {
			return false
		}
	}
	return true
}

// grammarOf gives the grammar of a path, or "".
func (s *Script) grammarOf(p string) string {
	return s.exts[path.Ext(p)]
}

// fileRun holds the state of the index of one file: the source, the bindings, the tracked values,
// the symbols and the result. lineBase is added to each line (0 for a file).
type fileRun struct {
	s        *Script
	file     string
	dir      string
	lineBase int
	src      []byte
	lang     *gotreesitter.Language
	aliases  *aliasResolver
	paths    bool // apply Catalog.Paths
	part     *codemap.Part
	test     bool

	bindings map[string]binding
	modules  []string           // the imported modules in source order
	tracked  map[string]tracked // name or this.name to the value that a catalog callee makes
	consts   map[string]string  // top-level const strings
	top      map[string]string  // top-level local name to the qual of its symbol
	names    map[string]bool    // all top-level names: symbols, variables and imports
	classes  map[string]map[string]bool
	syms     map[string]*symState
	order    []*symState
	routes   map[string]int
	scopes   []map[string]bool
}

// binding is a local name of an import. names are the names after the module: none for a namespace or a
// require, "default" for a default import. repo holds the candidate files of a module in the repo.
type binding struct {
	module string
	names  []string
	repo   []string
}

// tracked is a value that a catalog callee makes, for example new Pool(). call is the call that made it.
type tracked struct {
	module, callee string
	call           *gotreesitter.Node
}

// symState is a symbol and the edges and facts of its body.
type symState struct {
	sym     codemap.Symbol
	calls   map[string]*codemap.Call
	facts   []codemap.Fact
	hasCall bool
}

// run parses the source, walks it and adds the result to the part.
func (r *fileRun) run(grammar string) {
	pool := r.s.pools[grammar]()
	r.lang = pool.Language()
	tree, err := pool.Parse(r.src)
	if err != nil || tree == nil {
		r.part.Errors = append(r.part.Errors, codemap.IndexError{File: r.file, Line: r.lineBase + 1, Message: fmt.Sprintf("parse: %v", err)})
		return
	}
	defer tree.Release()
	root := tree.RootNode()
	if tree.ParseStoppedEarly() {
		msg := fmt.Sprintf("parse stopped early: %s", tree.ParseStopReason())
		r.part.Errors = append(r.part.Errors, codemap.IndexError{File: r.file, Line: r.lineBase + 1, Message: msg})
	}
	if root.HasErrorOrMissing() {
		r.part.Errors = append(r.part.Errors, codemap.IndexError{File: r.file, Line: r.line(firstError(root)), Message: "syntax error"})
	}
	r.test = codemap.IsTestPath(r.file)
	r.bindings, r.tracked, r.consts = map[string]binding{}, map[string]tracked{}, map[string]string{}
	r.top, r.names, r.classes = map[string]string{}, map[string]bool{}, map[string]map[string]bool{}
	r.syms, r.routes = map[string]*symState{}, map[string]int{}
	r.s.syntax.walk(r, root)
	r.emit()
}

// firstError gives the first ERROR or MISSING node in source order.
func firstError(n *gotreesitter.Node) *gotreesitter.Node {
	if n.IsError() || n.IsMissing() {
		return n
	}
	for i := range n.ChildCount() {
		if c := n.Child(i); c.HasErrorOrMissing() {
			if e := firstError(c); e != nil {
				return e
			}
		}
	}
	return nil
}

// emit adds the symbols, the calls and the facts to the part.
func (r *fileRun) emit() {
	for _, st := range r.order {
		st.sym.Facts = codemap.SortFacts(st.facts)
		calls := make([]codemap.Call, 0, len(st.calls))
		for _, c := range st.calls {
			calls = append(calls, *c)
		}
		slices.SortFunc(calls, func(a, b codemap.Call) int { return strings.Compare(a.To, b.To) })
		r.part.Symbols = append(r.part.Symbols, st.sym)
		r.part.Calls = append(r.part.Calls, calls...)
	}
}

// line gives the line of a node in the file.
func (r *fileRun) line(n *gotreesitter.Node) int {
	if n == nil {
		return r.lineBase + 1
	}
	return int(n.StartPoint().Row) + 1 + r.lineBase
}

func (r *fileRun) endLine(n *gotreesitter.Node) int {
	return int(n.EndPoint().Row) + 1 + r.lineBase
}

func (r *fileRun) text(n *gotreesitter.Node) string {
	return string(r.src[n.StartByte():n.EndByte()])
}

func (r *fileRun) typ(n *gotreesitter.Node) string {
	return n.Type(r.lang)
}

func (r *fileRun) field(n *gotreesitter.Node, name string) *gotreesitter.Node {
	return n.ChildByFieldName(name, r.lang)
}

// children gives the named children of a node that are not comments.
func (r *fileRun) children(n *gotreesitter.Node) []*gotreesitter.Node {
	out := make([]*gotreesitter.Node, 0, n.NamedChildCount())
	for i := range n.NamedChildCount() {
		if c := n.NamedChild(i); r.typ(c) != "comment" {
			out = append(out, c)
		}
	}
	return out
}

// newSym makes the symbol qual of the file. node is the declaration, doc the node before which the comment block
// sits, and body the node where the signature ends (nil for the whole node). A second symbol with the same
// ID gives nil.
func (r *fileRun) newSym(qual, kind, name string, node, doc, body *gotreesitter.Node) *symState {
	id := r.file + "#" + qual
	if r.syms[id] != nil {
		return nil
	}
	start := r.docStart(doc)
	sum := sha256.Sum256(r.src[start:node.EndByte()])
	st := &symState{sym: codemap.Symbol{
		ID: id, Kind: kind, Name: name, File: r.file, Lines: [2]int{r.line(node), r.endLine(node)},
		Signature: r.signature(node, body), Purpose: r.purpose(doc), Hash: hex.EncodeToString(sum[:])[:16],
	}, calls: map[string]*codemap.Call{}}
	r.syms[id] = st
	r.order = append(r.order, st)
	return st
}

// comments gives the comment block directly above a node: comments on their own lines with no blank line between.
func (r *fileRun) comments(n *gotreesitter.Node) []*gotreesitter.Node {
	var out []*gotreesitter.Node
	cur := n
	for p := cur.PrevSibling(); p != nil && r.typ(p) == "comment" && p.EndPoint().Row+1 >= cur.StartPoint().Row; p = p.PrevSibling() {
		if before := p.PrevSibling(); before != nil && before.EndPoint().Row == p.StartPoint().Row {
			break
		}
		out = append(out, p)
		cur = p
	}
	slices.Reverse(out)
	return out
}

// docStart gives the byte where the hash of a symbol starts: the start of its comment block, else of the node.
func (r *fileRun) docStart(n *gotreesitter.Node) uint32 {
	if c := r.comments(n); len(c) > 0 {
		return c[0].StartByte()
	}
	return n.StartByte()
}

// purpose gives the first sentence of the comment block above a node, at most 200 runes.
func (r *fileRun) purpose(n *gotreesitter.Node) string {
	var lines []string
	for _, c := range r.comments(n) {
		t := r.text(c)
		if strings.HasPrefix(t, "//") {
			lines = append(lines, strings.TrimPrefix(t, "//"))
			continue
		}
		t = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(t, "/*"), "*"), "*/")
		for l := range strings.SplitSeq(t, "\n") {
			lines = append(lines, strings.TrimPrefix(strings.TrimSpace(l), "*"))
		}
	}
	var para []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "@") || (l == "" && len(para) > 0) {
			break
		}
		if l != "" {
			para = append(para, l)
		}
	}
	s := strings.Join(strings.Fields(strings.Join(para, " ")), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return limit(s, 200)
}

// signature gives the text of a declaration up to its body, with the spaces collapsed, at most 300 runes.
func (r *fileRun) signature(n, body *gotreesitter.Node) string {
	end := n.EndByte()
	if body != nil && body.StartByte() > n.StartByte() {
		end = body.StartByte()
	}
	return limit(strings.Join(strings.Fields(string(r.src[n.StartByte():end])), " "), 300)
}

func limit(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// edge adds a call edge of st, and a loop fact when the call is in a loop.
func (r *fileRun) edge(st *symState, to, via string, line, loop int) {
	if c := st.calls[to]; c != nil {
		c.Count++
		c.Line = min(c.Line, line)
	} else {
		st.calls[to] = &codemap.Call{From: st.sym.ID, To: to, Line: line, Count: 1, Via: via}
	}
	if loop > 0 {
		st.facts = append(st.facts, codemap.Fact{Kind: "loop", Value: to, Line: line, Src: "static"})
	}
}

// shadowed tells whether a function scope declares the name.
func (r *fileRun) shadowed(name string) bool {
	for _, s := range r.scopes {
		if s[name] {
			return true
		}
	}
	return false
}

// resolveSpec gives the module of an import specifier for the catalog and its candidate files in the repo.
// A relative specifier is only in the repo. A bare specifier is a module, and also a repo path through the aliases.
func (r *fileRun) resolveSpec(spec string) (module string, repo []string) {
	switch {
	case spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../"):
		base := path.Join(r.dir, spec)
		if base == ".." || strings.HasPrefix(base, "../") {
			return "", nil
		}
		return "", candidates(base)
	case strings.HasPrefix(spec, "/") || spec == "":
		return "", nil
	}
	module = strings.TrimPrefix(spec, "node:")
	for _, base := range r.aliases.resolve(spec) {
		repo = append(repo, candidates(base)...)
	}
	return module, slices.Compact(repo)
}

// candidates gives the files that an import of base can mean. dropDangling removes the files that do not exist.
func candidates(base string) []string {
	exts := []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts"}
	switch path.Ext(base) {
	case ".js":
		stem := strings.TrimSuffix(base, ".js")
		return []string{base, stem + ".ts", stem + ".tsx"}
	case ".jsx":
		return []string{base, strings.TrimSuffix(base, ".jsx") + ".tsx"}
	case ".mjs":
		return []string{base, strings.TrimSuffix(base, ".mjs") + ".mts"}
	case ".cjs":
		return []string{base, strings.TrimSuffix(base, ".cjs") + ".cts"}
	case ".ts", ".tsx", ".mts", ".cts":
		return []string{base}
	}
	out := []string{base}
	for _, e := range exts {
		out = append(out, base+e)
	}
	for _, e := range exts[:4] {
		out = append(out, path.Join(base, "index"+e))
	}
	return out
}
