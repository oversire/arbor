package codemap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/constant"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"go/types"
	"io"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
)

// GoIndexerVersion is the version of the Go indexer. A stored index with an older version is built again.
const GoIndexerVersion = 4

// GoIndexer finds the symbols and calls of Go packages. It uses go/parser and go/types only.
// Imports from inside the repo are checked from the same Tree. Other imports are empty stubs.
type GoIndexer struct{ log *slog.Logger }

func NewGoIndexer() *GoIndexer {
	return &GoIndexer{log: slog.Default().With("source", "codemap")}
}

func (g *GoIndexer) Lang() string { return "go" }

func (g *GoIndexer) Version() int { return GoIndexerVersion }

// Owns tells whether a file list holds a Go file that the indexer reads.
func (g *GoIndexer) Owns(files []TreeFile) bool {
	return slices.ContainsFunc(files, func(f TreeFile) bool { return goSource(f.Path) })
}

// Units gives one unit for each package folder that holds Go files. It skips vendor, testdata and hidden folders.
// It does not read the tree. Go Parts depend on the imported packages, so the units have no Key.
func (g *GoIndexer) Units(_ context.Context, _ Tree, files []TreeFile) ([]Unit, error) {
	byDir := map[string][]string{}
	for _, f := range files {
		if goSource(f.Path) {
			byDir[path.Dir(f.Path)] = append(byDir[path.Dir(f.Path)], f.Path)
		}
	}
	units := make([]Unit, 0, len(byDir))
	for dir, paths := range byDir {
		slices.Sort(paths)
		units = append(units, Unit{ID: dir, Files: paths})
	}
	slices.SortFunc(units, func(a, b Unit) int { return strings.Compare(a.ID, b.ID) })
	return units, nil
}

// MakesQueries is true: a Go Part holds the SQL text of the calls of database/sql.
func (g *GoIndexer) MakesQueries() bool { return true }

// Global tells whether a change of the file makes all Go packages stale: a go.mod file.
func (g *GoIndexer) Global(p string) bool {
	return path.Base(p) == "go.mod"
}

// Index indexes the Go packages in dirs. A parse error goes in Part.Errors. Only a tree error or ctx gives an error.
func (g *GoIndexer) Index(ctx context.Context, t Tree, all []TreeFile, dirs []string) (*Part, error) {
	r := g.newRun(ctx, t, all)
	part := &Part{}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r.indexDir(dir, part)
	}
	if r.err != nil {
		return nil, r.err
	}
	slices.SortFunc(part.Errors, func(a, b IndexError) int {
		return cmpFileLine(a.File, a.Line, b.File, b.Line)
	})
	return part, nil
}

// SQLFact reads a statement that starts with an SQL keyword. The value is "<VERB> <table>".
func SQLFact(stmt string) (value, detail string, ok bool) {
	fields := strings.Fields(stmt)
	if len(fields) == 0 {
		return "", "", false
	}
	verb := strings.ToUpper(fields[0])
	switch verb {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "CREATE", "DROP", "ALTER", "WITH", "REPLACE", "PRAGMA", "VACUUM":
	default:
		return "", "", false
	}
	value = verb
	if table := sqlTable(verb, fields); table != "" {
		value += " " + table
	}
	return value, limit(strings.Join(fields, " "), 160), true
}

// goSource tells whether the indexer reads the file: a .go file outside vendor, testdata and hidden folders.
func goSource(p string) bool {
	return strings.HasSuffix(p, ".go") && !skipDir(path.Dir(p))
}

func skipDir(dir string) bool {
	if dir == "." {
		return false
	}
	for seg := range strings.SplitSeq(dir, "/") {
		if seg == "vendor" || seg == "testdata" || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "_") {
			return true
		}
	}
	return false
}

func cmpFileLine(af string, al int, bf string, bl int) int {
	if c := strings.Compare(af, bf); c != 0 {
		return c
	}
	return al - bl
}

// goModule is a module in the tree. paths holds its module path and the paths that a replace line gives it.
// dialect is the SQL dialect of the driver that the module requires, when exactly one comes out.
type goModule struct {
	dir     string
	paths   []string
	dialect string
}

// goModFile is the part of a go.mod file that the indexer reads: the module path, the replace lines that point
// to a local folder and the required module paths.
type goModFile struct {
	name     string
	reps     map[string]string
	requires []string
}

type goFile struct {
	path string
	src  []byte
	ast  *ast.File
	err  *IndexError
}

// goRun is the state of one Index call.
type goRun struct {
	log       *slog.Logger
	ctx       context.Context //nolint:containedctx // lives for one Index call
	t         Tree
	fset      *token.FileSet
	goFiles   map[string][]string
	mods      map[string]*goModule
	pathToDir map[string]string
	dirToPath map[string]string
	xtest     map[string]bool
	builds    []*build.Context
	srcs      map[string][]byte
	parsed    map[string]*goFile
	plain     map[string]*types.Package
	busy      map[string]bool
	seen      map[string]bool
	err       error
}

func (g *GoIndexer) newRun(ctx context.Context, t Tree, all []TreeFile) *goRun {
	r := &goRun{
		log: g.log, ctx: ctx, t: t, fset: token.NewFileSet(),
		goFiles: map[string][]string{}, mods: map[string]*goModule{},
		pathToDir: map[string]string{}, dirToPath: map[string]string{}, xtest: map[string]bool{},
		srcs: map[string][]byte{}, parsed: map[string]*goFile{}, plain: map[string]*types.Package{},
		busy: map[string]bool{}, seen: map[string]bool{},
	}
	for _, osArch := range [][2]string{{"darwin", "arm64"}, {"linux", "amd64"}} {
		r.builds = append(r.builds, &build.Context{
			GOOS: osArch[0], GOARCH: osArch[1], Compiler: "gc", CgoEnabled: true,
			ReleaseTags: build.Default.ReleaseTags, JoinPath: path.Join, OpenFile: r.openFile,
		})
	}
	var gomods []string
	for _, f := range all {
		switch {
		case path.Base(f.Path) == "go.mod" && !skipDir(path.Dir(f.Path)):
			gomods = append(gomods, f.Path)
		case goSource(f.Path):
			r.goFiles[path.Dir(f.Path)] = append(r.goFiles[path.Dir(f.Path)], f.Path)
		}
	}
	r.loadModules(gomods)
	r.mapPaths()
	return r
}

func (r *goRun) loadModules(gomods []string) {
	replaces := map[string]string{}
	for _, p := range gomods {
		b, ok := r.read(p)
		if !ok {
			continue
		}
		mod := parseGoMod(b)
		dir := path.Dir(p)
		if mod.name != "" {
			r.mods[dir] = &goModule{dir: dir, paths: []string{mod.name}, dialect: oneDialect(mod.requires)}
		}
		for old, target := range mod.reps {
			replaces[old] = path.Join(dir, target)
		}
	}
	for old, dir := range replaces {
		if m := r.mods[dir]; m != nil && !slices.Contains(m.paths, old) {
			m.paths = append(m.paths, old)
		}
	}
}

// mapPaths gives each Go folder its import paths.
func (r *goRun) mapPaths() {
	for dir := range r.goFiles {
		m := r.moduleOf(dir)
		if m == nil {
			p := dir
			if dir == "." {
				p = "_root"
			}
			r.pathToDir[p], r.dirToPath[dir] = dir, p
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(dir, m.dir), "/")
		for i, mp := range m.paths {
			p := mp
			if rel != "" {
				p = mp + "/" + rel
			}
			r.pathToDir[p] = dir
			if i == 0 {
				r.dirToPath[dir] = p
			}
		}
	}
}

func (r *goRun) moduleOf(dir string) *goModule {
	for d := dir; ; d = path.Dir(d) {
		if m := r.mods[d]; m != nil {
			return m
		}
		if d == "." || d == "/" {
			return nil
		}
	}
}

// parseGoMod reads the module path, the replace lines that point to a local folder and the require lines.
func parseGoMod(b []byte) goModFile {
	mod := goModFile{reps: map[string]string{}}
	block := ""
	for line := range strings.SplitSeq(string(b), "\n") {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "module "):
			mod.name = strings.Trim(strings.TrimSpace(line[len("module "):]), `"`)
		case line == "replace (" || line == "require (":
			block = strings.TrimSuffix(line, " (")
		case block != "" && line == ")":
			block = ""
		case strings.HasPrefix(line, "replace "):
			addReplace(mod.reps, line[len("replace "):])
		case strings.HasPrefix(line, "require "):
			mod.addRequire(line[len("require "):])
		case block == "replace":
			addReplace(mod.reps, line)
		case block == "require":
			mod.addRequire(line)
		}
	}
	return mod
}

func (m *goModFile) addRequire(s string) {
	if f := strings.Fields(s); len(f) > 0 {
		m.requires = append(m.requires, strings.Trim(f[0], `"`))
	}
}

// driverDialect gives the polyglot dialect of an SQL driver import path, or "" for other paths.
func driverDialect(importPath string) string {
	under := func(prefix string) bool {
		return importPath == prefix || strings.HasPrefix(importPath, prefix+"/")
	}
	switch {
	case under("github.com/jackc/pgx"), under("github.com/lib/pq"):
		return "postgresql"
	case under("github.com/mattn/go-sqlite3"), under("modernc.org/sqlite"), under("github.com/ncruces/go-sqlite3"):
		return "sqlite"
	case under("github.com/go-sql-driver/mysql"):
		return "mysql"
	}
	return ""
}

// oneDialect gives the dialect of the drivers in paths when exactly one comes out, else "".
func oneDialect(paths []string) string {
	found := ""
	for _, p := range paths {
		switch d := driverDialect(p); {
		case d == "" || d == found:
		case found == "":
			found = d
		default:
			return ""
		}
	}
	return found
}

func addReplace(reps map[string]string, s string) {
	left, right, ok := strings.Cut(s, "=>")
	lf, rf := strings.Fields(left), strings.Fields(right)
	if !ok || len(lf) == 0 || len(rf) == 0 {
		return
	}
	if strings.HasPrefix(rf[0], "./") || strings.HasPrefix(rf[0], "../") {
		reps[strings.Trim(lf[0], `"`)] = rf[0]
	}
}

// read gives the content of a file of the tree. A file that is not there gives false.
func (r *goRun) read(p string) ([]byte, bool) {
	if b, ok := r.srcs[p]; ok {
		return b, true
	}
	b, err := r.t.Read(r.ctx, p)
	if err != nil {
		if !errors.Is(err, ErrNotFound) && r.err == nil {
			r.err = err
		}
		r.log.Debug("skip unreadable file", "path", p, "err", err)
		return nil, false
	}
	r.srcs[p] = b
	return b, true
}

func (r *goRun) openFile(p string) (io.ReadCloser, error) {
	b, ok := r.read(p)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, p)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// matches tells whether the build rules of darwin or linux keep the file.
func (r *goRun) matches(dir, base string) bool {
	for _, c := range r.builds {
		if ok, err := c.MatchFile(dir, base); ok || err != nil {
			return true
		}
	}
	return false
}

func (r *goRun) parse(p string) *goFile {
	if f, ok := r.parsed[p]; ok {
		return f
	}
	f := &goFile{path: p}
	r.parsed[p] = f
	src, ok := r.read(p)
	if !ok {
		f.err = &IndexError{File: p, Message: "file is not readable"}
		return f
	}
	f.src = src
	af, err := parser.ParseFile(r.fset, p, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		f.err = &IndexError{File: p, Line: 1, Message: err.Error()}
		var list scanner.ErrorList
		if errors.As(err, &list) && len(list) > 0 {
			f.err.Line, f.err.Message = list[0].Pos.Line, list[0].Msg
		}
		return f
	}
	f.ast = af
	return f
}

// dirFiles parses the Go files of a folder that the build rules keep. tests adds the _test.go files.
func (r *goRun) dirFiles(dir string, tests bool) []*goFile {
	var out []*goFile
	for _, p := range r.goFiles[dir] {
		if !tests && strings.HasSuffix(p, "_test.go") {
			continue
		}
		if r.matches(dir, path.Base(p)) {
			out = append(out, r.parse(p))
		}
	}
	return out
}

// split sorts the parsed files into the package and its external test package.
func splitUnits(files []*goFile) (pkg, xtest []*goFile) {
	counts := map[string]int{}
	for _, f := range files {
		if f.ast != nil && !strings.HasSuffix(f.ast.Name.Name, "_test") {
			counts[f.ast.Name.Name]++
		}
	}
	primary := ""
	for name, n := range counts {
		if n > counts[primary] || (n == counts[primary] && (primary == "" || name < primary)) {
			primary = name
		}
	}
	for _, f := range files {
		switch {
		case f.ast == nil:
		case f.ast.Name.Name == primary:
			pkg = append(pkg, f)
		case strings.HasSuffix(f.ast.Name.Name, "_test"):
			xtest = append(xtest, f)
		}
	}
	return pkg, xtest
}

func (r *goRun) indexDir(dir string, part *Part) {
	files := r.dirFiles(dir, true)
	for _, f := range files {
		if f.err != nil {
			part.Errors = append(part.Errors, *f.err)
		}
	}
	pkgFiles, xtestFiles := splitUnits(files)
	importPath := r.dirToPath[dir]
	own := map[string]*types.Package{}
	if len(pkgFiles) > 0 {
		u := r.newUnit(dir, importPath, false, pkgFiles, nil)
		u.emit(part)
		own[importPath] = u.pkg
	}
	if len(xtestFiles) > 0 {
		r.xtest[importPath+"_test"] = true
		r.pathToDir[importPath+"_test"] = dir
		r.newUnit(dir, importPath+"_test", true, xtestFiles, own).emit(part)
	}
}

// Import gives a package for the type checker. goRun is the importer of each unit through goImporter.
type goImporter struct {
	r   *goRun
	own map[string]*types.Package
}

func (im goImporter) Import(p string) (*types.Package, error) {
	if pkg, ok := im.own[p]; ok && pkg != nil {
		return pkg, nil
	}
	return im.r.importPkg(p), nil
}

// importPkg checks a folder of the tree as a package without tests. Other paths give an empty stub.
func (r *goRun) importPkg(p string) *types.Package {
	if p == "unsafe" {
		return types.Unsafe
	}
	if pkg, ok := r.plain[p]; ok {
		return pkg
	}
	dir, ok := r.pathToDir[p]
	if !ok || r.busy[p] {
		return r.stub(p, !ok)
	}
	r.busy[p] = true
	defer delete(r.busy, p)
	pkgFiles, _ := splitUnits(r.dirFiles(dir, false))
	if len(pkgFiles) == 0 {
		return r.stub(p, true)
	}
	asts := make([]*ast.File, len(pkgFiles))
	for i, f := range pkgFiles {
		asts[i] = f.ast
	}
	cfg := &types.Config{Importer: goImporter{r: r}, IgnoreFuncBodies: true, FakeImportC: true, Error: func(error) {}}
	pkg, _ := cfg.Check(p, r.fset, asts, nil) // errors go to cfg.Error and are not fatal
	r.plain[p] = pkg
	return pkg
}

func (r *goRun) stub(p string, keep bool) *types.Package {
	pkg := types.NewPackage(p, stubName(p))
	pkg.MarkComplete()
	if keep {
		r.plain[p] = pkg
	}
	return pkg
}

// stubName guesses the package name from the last path element.
func stubName(p string) string {
	parts := strings.Split(p, "/")
	last := parts[len(parts)-1]
	if len(parts) > 1 && len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == "" {
		last = parts[len(parts)-2]
	}
	if i := strings.Index(last, ".v"); i > 0 {
		last = last[:i]
	}
	return strings.NewReplacer("-", "_", ".", "_").Replace(last)
}

// goUnit is one package that the indexer checks and reads: a package with its tests, or an external test package.
// std maps the name position of a variable, field or parameter to its declared standard type ("net/http.Client").
// embeds maps a struct type name of the unit to the standard types that it embeds.
// dialect is the SQL dialect of its queries: the driver imports of its files, then the requires of its module.
type goUnit struct {
	r       *goRun
	dir     string
	xtest   bool
	files   []*goFile
	pkg     *types.Package
	info    *types.Info
	inits   map[string]int
	prefix  string
	std     map[token.Pos]string
	embeds  map[string][]string
	dialect string

	noTimeout map[token.Pos]bool // the variables of an http.Client with no Timeout
}

func (r *goRun) newUnit(dir, importPath string, xtest bool, files []*goFile, own map[string]*types.Package) *goUnit {
	u := &goUnit{r: r, dir: dir, xtest: xtest, files: files, inits: map[string]int{}}
	if xtest {
		u.prefix = "_test:"
	}
	asts := make([]*ast.File, len(files))
	var imports []string
	for i, f := range files {
		asts[i] = f.ast
		for _, spec := range f.ast.Imports {
			if p, err := strconv.Unquote(spec.Path.Value); err == nil {
				imports = append(imports, p)
			}
		}
	}
	u.dialect = oneDialect(imports)
	if m := r.moduleOf(dir); u.dialect == "" && m != nil {
		u.dialect = m.dialect
	}
	u.info = &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
	cfg := &types.Config{Importer: goImporter{r: r, own: own}, FakeImportC: true, Error: func(error) {}}
	u.pkg, _ = cfg.Check(importPath, r.fset, asts, u.info) // errors go to cfg.Error and are not fatal
	u.scanStd()
	return u
}

func (u *goUnit) emit(part *Part) {
	for _, f := range u.files {
		for _, d := range f.ast.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				u.funcDecl(f, d, part)
			case *ast.GenDecl:
				if d.Tok == token.TYPE {
					for _, s := range d.Specs {
						u.typeSpec(f, d, s.(*ast.TypeSpec), part)
					}
				}
			}
		}
	}
}

func (u *goUnit) id(qual string) string { return u.dir + "#" + u.prefix + qual }

// claim reserves an ID. A second symbol with the same ID (two build variants of one file) is dropped.
func (u *goUnit) claim(id string) bool {
	if u.r.seen[id] {
		return false
	}
	u.r.seen[id] = true
	return true
}

func (u *goUnit) funcDecl(f *goFile, d *ast.FuncDecl, part *Part) {
	name := d.Name.Name
	if name == "_" {
		return
	}
	sym := Symbol{Kind: "func", Name: name, File: f.path, Exported: ast.IsExported(name)}
	qual := name
	switch {
	case d.Recv != nil && len(d.Recv.List) > 0:
		recv := recvName(d.Recv.List[0].Type)
		if recv == "" {
			return
		}
		sym.Kind, sym.Recv, qual = "method", recv, recv+"."+name
	case name == "init":
		u.inits[f.path]++
		qual = "init@" + path.Base(f.path)
		if n := u.inits[f.path]; n > 1 {
			qual += fmt.Sprintf(".%d", n)
		}
	default:
		sym.Test = strings.HasSuffix(f.path, "_test.go") && isTestName(name)
	}
	sym.ID = u.id(qual)
	if !u.claim(sym.ID) {
		return
	}
	sym.Lines, sym.Hash = u.span(f, d.Doc, d)
	sig := *d
	sig.Doc, sig.Body = nil, nil
	sym.Signature = u.r.text(&sig)
	sym.Purpose = firstSentence(d.Doc)
	if d.Body != nil {
		body := u.walkBody(sym.ID, f.path, d.Body)
		part.Calls = append(part.Calls, body.calls...)
		part.Queries = append(part.Queries, body.queries...)
		part.Entries = append(part.Entries, body.entries...)
		sym.Facts = body.facts
	}
	if name == "main" && d.Recv == nil && f.ast.Name.Name == "main" && !u.xtest && !IsTestPath(f.path) {
		part.Entries = append(part.Entries, Entry{Symbol: sym.ID, Kind: "main", File: f.path, Line: u.r.fset.PositionFor(d.Pos(), false).Line})
	}
	part.Symbols = append(part.Symbols, sym)
}

func (u *goUnit) typeSpec(f *goFile, d *ast.GenDecl, s *ast.TypeSpec, part *Part) {
	name := s.Name.Name
	if name == "_" {
		return
	}
	var node ast.Node = s
	doc := s.Doc
	if !d.Lparen.IsValid() && len(d.Specs) == 1 {
		node = d
		if d.Doc != nil {
			doc = d.Doc
		}
	}
	sym := Symbol{ID: u.id(name), Kind: "type", Name: name, File: f.path, Exported: ast.IsExported(name)}
	if !u.claim(sym.ID) {
		return
	}
	sym.Lines, sym.Hash = u.span(f, doc, node)
	sym.Signature = u.typeSignature(s)
	sym.Purpose = firstSentence(doc)
	iface, _ := s.Type.(*ast.InterfaceType)
	sym.Interface = iface != nil && !s.Assign.IsValid()
	if !s.Assign.IsValid() {
		sym.Methods = u.methodNames(name, iface)
	}
	part.Symbols = append(part.Symbols, sym)
	if sym.Interface {
		u.abstractMethods(f, name, iface, part)
	}
}

// abstractMethods makes one symbol for each method that an interface declares itself.
func (u *goUnit) abstractMethods(f *goFile, recv string, iface *ast.InterfaceType, part *Part) {
	for _, field := range iface.Methods.List {
		ft, ok := field.Type.(*ast.FuncType)
		if !ok {
			continue
		}
		for _, n := range field.Names {
			sym := Symbol{
				ID: u.id(recv + "." + n.Name), Kind: "method", Name: n.Name, Recv: recv, File: f.path,
				Abstract: true, Exported: ast.IsExported(n.Name), Purpose: firstSentence(field.Doc),
			}
			if !u.claim(sym.ID) {
				continue
			}
			sym.Lines, sym.Hash = u.span(f, field.Doc, field)
			sym.Signature = limit(n.Name+strings.TrimPrefix(u.r.text(ft), "func"), 300)
			part.Symbols = append(part.Symbols, sym)
		}
	}
}

// span gives the line range of the node and the hash of its source with the doc comment.
func (u *goUnit) span(f *goFile, doc *ast.CommentGroup, n ast.Node) ([2]int, string) {
	start := n.Pos()
	if doc != nil {
		start = doc.Pos()
	}
	from := u.r.fset.PositionFor(start, false).Offset
	to := u.r.fset.PositionFor(n.End(), false).Offset
	sum := sha256.Sum256(f.src[from:to])
	lines := [2]int{u.r.fset.PositionFor(n.Pos(), false).Line, u.r.fset.PositionFor(n.End(), false).Line}
	return lines, hex.EncodeToString(sum[:])[:16]
}

func (u *goUnit) typeSignature(s *ast.TypeSpec) string {
	cp := *s
	cp.Doc, cp.Comment = nil, nil
	switch s.Type.(type) {
	case *ast.StructType:
		cp.Type = &ast.Ident{Name: "struct"}
	case *ast.InterfaceType:
		cp.Type = &ast.Ident{Name: "interface"}
	}
	return limit("type "+u.r.text(&cp), 300)
}

// methodNames lists the method set of *T, or the methods of an interface.
func (u *goUnit) methodNames(name string, iface *ast.InterfaceType) []string {
	set := map[string]bool{}
	if iface != nil {
		for _, field := range iface.Methods.List {
			for _, n := range field.Names {
				set[n.Name] = true
			}
		}
	}
	if u.pkg != nil {
		if obj, ok := u.pkg.Scope().Lookup(name).(*types.TypeName); ok {
			collectMethods(obj.Type(), set)
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	slices.Sort(out)
	return out
}

func collectMethods(t types.Type, set map[string]bool) {
	if it, ok := t.Underlying().(*types.Interface); ok {
		for m := range it.Methods() {
			set[m.Name()] = true
		}
		return
	}
	ms := types.NewMethodSet(types.NewPointer(t))
	for sel := range ms.Methods() {
		set[sel.Obj().Name()] = true
	}
}

// text prints a node on one line. The result has at most 300 characters.
func (r *goRun) text(n any) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, r.fset, n); err != nil {
		return ""
	}
	return limit(strings.Join(strings.Fields(buf.String()), " "), 300)
}

func limit(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func recvName(e ast.Expr) string {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.Ident:
			return x.Name
		default:
			return ""
		}
	}
}

func isTestName(name string) bool {
	for _, p := range []string{"Test", "Fuzz"} {
		if rest, ok := strings.CutPrefix(name, p); ok {
			return rest == "" || rest[0] < 'a' || rest[0] > 'z'
		}
	}
	return false
}

// firstSentence gives the first sentence of the first paragraph of a doc comment, at most 200 characters.
func firstSentence(doc *ast.CommentGroup) string {
	if doc == nil {
		return ""
	}
	para, _, _ := strings.Cut(strings.TrimSpace(doc.Text()), "\n\n")
	s := strings.Join(strings.Fields(para), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return limit(s, 200)
}

// callState collects the edges, facts, queries and entries of one function. gos holds the indexes of the go facts
// in a loop. limited is true when the body has a channel send or a call of SetLimit, Acquire or TryAcquire.
type callState struct {
	u       *goUnit
	from    string
	file    string
	calls   map[string]*Call
	facts   []Fact
	queries []Query
	entries []Entry
	limited bool
	gos     []int
}

// bodyFacts is what the walker finds in one function body.
type bodyFacts struct {
	calls   []Call
	facts   []Fact
	queries []Query
	entries []Entry
}

// callWalker walks a function body. loop is the depth of for and range bodies.
type callWalker struct {
	st   *callState
	loop int
}

func (u *goUnit) walkBody(from, file string, body *ast.BlockStmt) bodyFacts {
	st := &callState{u: u, from: from, file: file, calls: map[string]*Call{}}
	ast.Walk(callWalker{st: st}, body)
	if !st.limited {
		for _, i := range st.gos {
			st.facts[i].Flags = append(st.facts[i].Flags, "no-limit")
		}
	}
	calls := make([]Call, 0, len(st.calls))
	for _, c := range st.calls {
		calls = append(calls, *c)
	}
	slices.SortFunc(calls, cmpCall)
	return bodyFacts{calls: calls, facts: SortFacts(st.facts), queries: st.queries, entries: st.entries}
}

func (w callWalker) Visit(n ast.Node) ast.Visitor {
	switch n := n.(type) {
	case *ast.CallExpr:
		w.call(n)
	case *ast.ForStmt:
		w.walkAll(n.Init, n.Cond, n.Post)
		ast.Walk(callWalker{st: w.st, loop: w.loop + 1}, n.Body)
		return nil
	case *ast.RangeStmt:
		if tv := w.st.u.info.Types[n.X]; tv.Type != nil && isChan(tv.Type) {
			w.add(Fact{Kind: "conc", Value: "range chan", Line: w.line(n)})
		}
		w.walkAll(n.Key, n.Value, n.X)
		ast.Walk(callWalker{st: w.st, loop: w.loop + 1}, n.Body)
		return nil
	case *ast.GoStmt:
		if w.loop > 0 {
			w.st.gos = append(w.st.gos, len(w.st.facts))
		}
		w.add(Fact{Kind: "conc", Value: "go", Line: w.line(n)})
	case *ast.SendStmt:
		w.st.limited = true
		w.add(Fact{Kind: "conc", Value: "send", Line: w.line(n)})
	case *ast.UnaryExpr:
		if n.Op == token.ARROW {
			w.add(Fact{Kind: "conc", Value: "recv", Line: w.line(n)})
		}
	case *ast.SelectStmt:
		w.add(Fact{Kind: "conc", Value: "select", Line: w.line(n)})
	case *ast.CompositeLit:
		if w.st.u.stdType(n.Type) == "net/http.Server" {
			w.add(Fact{Kind: "in", Value: "http.Server", Line: w.line(n)})
		}
	}
	return w
}

func (w callWalker) walkAll(nodes ...ast.Node) {
	for _, n := range nodes {
		if n != nil {
			ast.Walk(w, n)
		}
	}
}

func (w callWalker) line(n ast.Node) int {
	return w.st.u.r.fset.PositionFor(n.Pos(), false).Line
}

// add appends a static fact. A fact in a for or range body has InLoop, except a loop fact: its kind says it.
func (w callWalker) add(f Fact) {
	f.Src = "static"
	f.InLoop = w.loop > 0 && f.Kind != "loop"
	w.st.facts = append(w.st.facts, f)
}

func (w callWalker) call(n *ast.CallExpr) {
	fun := n.Fun
	for {
		switch x := fun.(type) {
		case *ast.ParenExpr:
			fun = x.X
			continue
		case *ast.IndexExpr:
			fun = x.X
			continue
		case *ast.IndexListExpr:
			fun = x.X
			continue
		}
		break
	}
	var ident *ast.Ident
	sel, _ := fun.(*ast.SelectorExpr)
	switch x := fun.(type) {
	case *ast.Ident:
		ident = x
	case *ast.SelectorExpr:
		ident = x.Sel
	default:
		return
	}
	line := w.line(ident)
	switch obj := w.st.u.info.Uses[ident].(type) {
	case *types.Func:
		w.edge(obj, line)
	case *types.Builtin:
		if obj.Name() == "make" && len(n.Args) > 0 {
			if _, isChan := n.Args[0].(*ast.ChanType); isChan {
				w.add(Fact{Kind: "conc", Value: "chan", Line: line})
			}
		}
	}
	if sel != nil {
		w.selectorFacts(n, sel, line)
	}
}

func (w callWalker) edge(fn *types.Func, line int) {
	id, via, ok := w.st.u.calleeID(fn)
	if !ok {
		return
	}
	if c := w.st.calls[id]; c != nil {
		c.Count++
		c.Line = min(c.Line, line)
	} else {
		w.st.calls[id] = &Call{From: w.st.from, To: id, Line: line, Count: 1, Via: via}
	}
	if w.loop > 0 {
		w.add(Fact{Kind: "loop", Value: id, Line: line})
	}
}

// calleeID gives the symbol ID of a function or method of the repo. The via value is static or interface.
func (u *goUnit) calleeID(fn *types.Func) (id, via string, ok bool) {
	fn = fn.Origin()
	if fn.Pkg() == nil {
		return "", "", false
	}
	pkgPath := fn.Pkg().Path()
	dir, ok := u.r.pathToDir[pkgPath]
	if !ok {
		return "", "", false
	}
	prefix := ""
	if u.r.xtest[pkgPath] {
		prefix = "_test:"
	}
	qual, via := fn.Name(), "static"
	if sig, _ := fn.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
		named := namedOf(sig.Recv().Type())
		if named == nil || named.Obj().Pkg() == nil || named.Obj().Parent() != named.Obj().Pkg().Scope() {
			return "", "", false
		}
		qual = named.Obj().Name() + "." + qual
		if _, isIface := named.Underlying().(*types.Interface); isIface {
			via = "interface"
		}
	}
	return dir + "#" + prefix + qual, via, true
}

func namedOf(t types.Type) *types.Named {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	if n, ok := t.(*types.Named); ok {
		return n.Origin()
	}
	return nil
}

func (w callWalker) selectorFacts(n *ast.CallExpr, sel *ast.SelectorExpr, line int) {
	u := w.st.u
	name := sel.Sel.Name
	if x, ok := sel.X.(*ast.Ident); ok {
		if pn, ok := u.info.Uses[x].(*types.PkgName); ok {
			w.pkgFact(n, pn.Imported().Path(), x.Name+"."+name, name, line)
		}
	}
	if typ := u.recvStd(sel); typ != "" {
		if kind := stdMethodKind(typ, name); kind != "" {
			short := typ[strings.LastIndex(typ, ".")+1:]
			f := Fact{Kind: kind, Value: short + "." + name, Line: line}
			switch {
			case short == "ServeMux":
				f.Detail = u.constArg(n, 0)
				w.handlerEntry(n, f.Detail, line)
			case typ == "net/http.Client" && u.noTimeoutRecv(sel):
				f.Flags = []string{"no-timeout"}
			}
			w.add(f)
		}
	}
	switch name {
	case "SetLimit", "Acquire", "TryAcquire":
		w.st.limited = true
	case "Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext", "Prepare", "PrepareContext":
		w.dbFact(n, line)
	}
}

// pkgFact adds the fact of a call of a standard package function. The detail is a constant program, pattern or URL.
func (w callWalker) pkgFact(n *ast.CallExpr, pkgPath, text, name string, line int) {
	kind := stdCallKind(pkgPath, name)
	_, qual, _ := strings.Cut(w.st.from, "#")
	if kind == "" || (kind == "cpu" && pkgPath == "regexp" && strings.HasPrefix(strings.TrimPrefix(qual, "_test:"), "init@")) {
		return
	}
	arg := -1
	switch {
	case kind == "proc" && name == "Command", kind == "in" && (name == "Handle" || name == "HandleFunc"):
		arg = 0
	case kind == "proc" && name == "CommandContext":
		arg = 1
	case kind == "out" && pkgPath == "net/http":
		arg = map[string]int{"NewRequest": 1, "NewRequestWithContext": 2}[name]
	}
	f := Fact{Kind: kind, Value: text, Line: line}
	if arg >= 0 {
		f.Detail = w.st.u.constArg(n, arg)
	}
	if pkgPath == "net/http" {
		w.httpFact(n, name, &f)
	}
	w.add(f)
}

// httpFact adds the entry of a handler registration of package net/http, and the flag no-timeout to a call that
// uses http.DefaultClient.
func (w callWalker) httpFact(n *ast.CallExpr, name string, f *Fact) {
	switch name {
	case "Handle", "HandleFunc":
		w.handlerEntry(n, f.Detail, f.Line)
	case "Get", "Head", "Post", "PostForm":
		f.Flags = []string{"no-timeout"}
	}
}

// handlerEntry adds the http entry of a handler registration. A Go 1.22 pattern "POST /orders" gives the method.
// A test file, a pattern that is not a constant or a handler that is not known gives no entry.
func (w callWalker) handlerEntry(n *ast.CallExpr, pattern string, line int) {
	if pattern == "" || len(n.Args) < 2 || IsTestPath(w.st.file) {
		return
	}
	id, ok := w.st.u.handlerID(n.Args[1], w.st.from)
	if !ok {
		return
	}
	method, route := "", pattern
	if m, r, found := strings.Cut(pattern, " "); found {
		method, route = m, strings.TrimSpace(r)
	}
	w.st.entries = append(w.st.entries, Entry{Symbol: id, Kind: "http", Method: method, Route: route, File: w.st.file, Line: line})
}

func (w callWalker) dbFact(n *ast.CallExpr, line int) {
	for _, arg := range n.Args {
		text, ok := w.st.u.sqlText(arg)
		if !ok {
			continue
		}
		if value, detail, ok := SQLFact(text); ok {
			w.add(Fact{Kind: "db", Value: value, Detail: detail, Line: line})
			w.st.queries = append(w.st.queries, Query{
				Symbol: w.st.from, File: w.st.file, Line: line, Text: text, Dialect: w.st.u.dialect, InLoop: w.loop > 0,
			})
			return
		}
	}
}

func sqlTable(verb string, fields []string) string {
	after := func(keyword string) string {
		for i, f := range fields {
			if strings.EqualFold(f, keyword) && i+1 < len(fields) {
				return cleanTable(fields[i+1])
			}
		}
		return ""
	}
	switch verb {
	case "SELECT", "DELETE":
		return after("FROM")
	case "INSERT", "REPLACE":
		return after("INTO")
	case "UPDATE":
		if len(fields) > 1 {
			return cleanTable(fields[1])
		}
	case "CREATE", "DROP", "ALTER":
		for i, f := range fields {
			if strings.EqualFold(f, "TABLE") {
				rest := fields[i+1:]
				for len(rest) > 0 && slices.Contains([]string{"IF", "NOT", "EXISTS"}, strings.ToUpper(rest[0])) {
					rest = rest[1:]
				}
				if len(rest) > 0 {
					return cleanTable(rest[0])
				}
			}
		}
	}
	return ""
}

func cleanTable(tok string) string {
	if i := strings.IndexAny(tok, "(,;"); i >= 0 {
		tok = tok[:i]
	}
	return strings.Trim(tok, "`\"'[]")
}

func isChan(t types.Type) bool {
	_, ok := t.Underlying().(*types.Chan)
	return ok
}

// sqlText gives the SQL text of an argument: a constant string, a + chain with "?" for the parts that are not
// constant, or the constant format of fmt.Sprintf. Other expressions give false.
func (u *goUnit) sqlText(e ast.Expr) (string, bool) {
	if tv := u.info.Types[e]; tv.Value != nil {
		if tv.Value.Kind() != constant.String {
			return "", false
		}
		return constant.StringVal(tv.Value), true
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return u.sqlText(x.X)
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := u.sqlText(x.X)
		r, rok := u.sqlText(x.Y)
		if !lok && !rok {
			return "", false
		}
		if !lok {
			l = "?"
		}
		if !rok {
			r = "?"
		}
		return l + r, true
	case *ast.CallExpr:
		if u.pkgFunc(x.Fun) == "fmt.Sprintf" {
			if f := u.constArg(x, 0); f != "" {
				return f, true
			}
		}
	}
	return "", false
}

// constArg gives the constant string argument i of a call, or "".
func (u *goUnit) constArg(n *ast.CallExpr, i int) string {
	if i >= len(n.Args) {
		return ""
	}
	tv := u.info.Types[n.Args[i]]
	if tv.Value == nil || tv.Value.Kind() != constant.String {
		return ""
	}
	return constant.StringVal(tv.Value)
}

// handlerID gives the symbol of a handler argument: a function or method of the repo, http.HandlerFunc(x), a
// function literal (the enclosing function from), or a value of a named type of the repo (its ServeHTTP method).
func (u *goUnit) handlerID(e ast.Expr, from string) (string, bool) {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	var ident *ast.Ident
	switch x := e.(type) {
	case *ast.FuncLit:
		return from, true
	case *ast.CallExpr:
		if u.pkgFunc(x.Fun) == "net/http.HandlerFunc" && len(x.Args) == 1 {
			return u.handlerID(x.Args[0], from)
		}
	case *ast.Ident:
		ident = x
	case *ast.SelectorExpr:
		ident = x.Sel
	}
	if ident != nil {
		if fn, ok := u.info.Uses[ident].(*types.Func); ok {
			id, _, ok := u.calleeID(fn)
			return id, ok
		}
	}
	named := namedOf(u.info.Types[e].Type)
	if named == nil || named.Obj().Pkg() == nil {
		return "", false
	}
	pkgPath := named.Obj().Pkg().Path()
	dir, ok := u.r.pathToDir[pkgPath]
	if !ok {
		return "", false
	}
	prefix := ""
	if u.r.xtest[pkgPath] {
		prefix = "_test:"
	}
	return dir + "#" + prefix + named.Obj().Name() + ".ServeHTTP", true
}

// noTimeoutRecv tells whether the receiver of a client call has no timeout: http.DefaultClient, a literal client
// with no Timeout, or a variable of such a literal. A struct field client is not known and gives false.
func (u *goUnit) noTimeoutRecv(sel *ast.SelectorExpr) bool {
	if u.pkgFunc(sel.X) == "net/http.DefaultClient" || u.noTimeoutClient(sel.X) {
		return true
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	v, ok := u.info.Uses[id].(*types.Var)
	return ok && u.noTimeout[v.Pos()]
}

// noTimeoutClient tells whether e is http.Client{...} or &http.Client{...} with no Timeout key.
func (u *goUnit) noTimeoutClient(e ast.Expr) bool {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
			continue
		case *ast.UnaryExpr:
			if x.Op == token.AND {
				e = x.X
				continue
			}
		}
		break
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok || u.stdType(lit.Type) != "net/http.Client" {
		return false
	}
	return !slices.ContainsFunc(lit.Elts, func(el ast.Expr) bool {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return false
		}
		k, ok := kv.Key.(*ast.Ident)
		return ok && k.Name == "Timeout"
	})
}

// pkgFunc gives "path.Name" for a selector pkg.Name whose pkg is an import, else "".
func (u *goUnit) pkgFunc(e ast.Expr) string {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	pn, ok := u.info.Uses[x].(*types.PkgName)
	if !ok {
		return ""
	}
	return pn.Imported().Path() + "." + sel.Sel.Name
}

// scanStd records the declarations of the standard types that the facts use. Imports are stubs, so go/types
// cannot give these types. The objects that go/types gives for each name find the records.
func (u *goUnit) scanStd() {
	u.std, u.embeds, u.noTimeout = map[token.Pos]string{}, map[string][]string{}, map[token.Pos]bool{}
	for _, f := range u.files {
		ast.Inspect(f.ast, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.TypeSpec:
				u.scanEmbeds(n)
			case *ast.Field:
				u.record(n.Names, u.stdType(n.Type))
			case *ast.ValueSpec:
				if n.Type != nil {
					u.record(n.Names, u.stdType(n.Type))
				}
				if len(n.Names) == len(n.Values) {
					for i, v := range n.Values {
						if n.Type == nil {
							u.record(n.Names[i:i+1], u.valueStd(v))
						}
						u.recordClient(n.Names[i], v)
					}
				}
			case *ast.AssignStmt:
				if n.Tok == token.DEFINE && len(n.Lhs) == len(n.Rhs) {
					for i, l := range n.Lhs {
						if id, ok := l.(*ast.Ident); ok {
							u.record([]*ast.Ident{id}, u.valueStd(n.Rhs[i]))
							u.recordClient(id, n.Rhs[i])
						}
					}
				}
			}
			return true
		})
	}
}

func (u *goUnit) scanEmbeds(s *ast.TypeSpec) {
	st, ok := s.Type.(*ast.StructType)
	if !ok {
		return
	}
	for _, f := range st.Fields.List {
		if t := u.stdType(f.Type); len(f.Names) == 0 && t != "" {
			u.embeds[s.Name.Name] = append(u.embeds[s.Name.Name], t)
		}
	}
}

// recordClient records a variable whose value is an http.Client with no Timeout.
func (u *goUnit) recordClient(id *ast.Ident, v ast.Expr) {
	if u.noTimeoutClient(v) {
		u.noTimeout[id.Pos()] = true
	}
}

func (u *goUnit) record(names []*ast.Ident, typ string) {
	if typ == "" {
		return
	}
	for _, n := range names {
		u.std[n.Pos()] = typ
	}
}

// stdType gives "path.T" for a type expression pkg.T or *pkg.T of a standard type that the facts use, else "".
func (u *goUnit) stdType(e ast.Expr) string {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
			continue
		case *ast.ParenExpr:
			e = x.X
			continue
		}
		break
	}
	t := u.pkgFunc(e)
	switch t {
	case "net/http.Client", "net/http.ServeMux", "net/http.Server", "net.Dialer",
		"sync.Mutex", "sync.RWMutex", "sync.WaitGroup", "time.Ticker", "time.Timer":
		return t
	}
	return ""
}

// valueStd gives the standard type of a value: pkg.T{}, &pkg.T{}, new(pkg.T) or a known constructor.
func (u *goUnit) valueStd(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return u.valueStd(x.X)
	case *ast.CompositeLit:
		return u.stdType(x.Type)
	case *ast.UnaryExpr:
		if lit, ok := x.X.(*ast.CompositeLit); ok && x.Op == token.AND {
			return u.stdType(lit.Type)
		}
	case *ast.CallExpr:
		if id, ok := x.Fun.(*ast.Ident); ok && len(x.Args) == 1 {
			if b, ok := u.info.Uses[id].(*types.Builtin); ok && b.Name() == "new" {
				return u.stdType(x.Args[0])
			}
		}
		switch u.pkgFunc(x.Fun) {
		case "net/http.NewServeMux":
			return "net/http.ServeMux"
		case "time.NewTicker":
			return "time.Ticker"
		case "time.NewTimer":
			return "time.Timer"
		}
	}
	return ""
}

// recvStd gives the standard type of the receiver of a method call, or "". A value of a struct type of the unit
// gives the embedded standard type that has the method.
func (u *goUnit) recvStd(sel *ast.SelectorExpr) string {
	if t := u.valueStd(sel.X); t != "" {
		return t
	}
	if u.pkgFunc(sel.X) == "net/http.DefaultClient" {
		return "net/http.Client"
	}
	var obj types.Object
	switch x := sel.X.(type) {
	case *ast.Ident:
		obj = u.info.Uses[x]
	case *ast.SelectorExpr:
		obj = u.info.Uses[x.Sel]
	}
	v, ok := obj.(*types.Var)
	if !ok {
		return ""
	}
	if t := u.std[v.Pos()]; t != "" {
		return t
	}
	if named := namedOf(v.Type()); named != nil && named.Obj().Pkg() == u.pkg {
		for _, t := range u.embeds[named.Obj().Name()] {
			if stdMethodKind(t, sel.Sel.Name) != "" {
				return t
			}
		}
	}
	return ""
}

// stdCallKind gives the fact kind of a call of a standard package function, or "".
func stdCallKind(pkgPath, name string) string {
	switch pkgPath {
	case "os", "io/ioutil", "path/filepath":
		return diskCallKind(pkgPath, name)
	case "net", "net/http":
		return netCallKind(pkgPath, name)
	case "os/exec":
		return "proc"
	case "time":
		if slices.Contains([]string{"Sleep", "NewTicker", "Tick", "NewTimer", "After", "AfterFunc"}, name) {
			return "wait"
		}
		return ""
	}
	return cpuCallKind(pkgPath, name)
}

func diskCallKind(pkgPath, name string) string {
	var names []string
	switch pkgPath {
	case "os":
		names = []string{
			"ReadFile", "ReadDir", "Open", "Stat", "Lstat", "Create", "OpenFile", "WriteFile",
			"Remove", "RemoveAll", "Rename", "Mkdir", "MkdirAll", "MkdirTemp", "CreateTemp",
		}
	case "io/ioutil":
		names = []string{"ReadFile", "WriteFile", "ReadDir"}
	case "path/filepath":
		names = []string{"Walk", "WalkDir", "Glob"}
	}
	if slices.Contains(names, name) {
		return "disk"
	}
	return ""
}

func netCallKind(pkgPath, name string) string {
	in := []string{"Listen", "ListenPacket", "ListenTCP", "ListenUDP", "ListenUnix"}
	out := []string{"Dial", "DialTimeout", "DialTCP", "DialUDP", "DialUnix"}
	if pkgPath == "net/http" {
		in = []string{"HandlerFunc", "NewServeMux", "Handle", "HandleFunc", "ListenAndServe", "ListenAndServeTLS", "Serve", "ServeTLS"}
		out = []string{"Get", "Head", "Post", "PostForm", "NewRequest", "NewRequestWithContext"}
	}
	switch {
	case slices.Contains(in, name):
		return "in"
	case slices.Contains(out, name):
		return "out"
	}
	return ""
}

func cpuCallKind(pkgPath, name string) string {
	var hit bool
	switch pkgPath {
	case "reflect":
		hit = true
	case "regexp":
		hit = slices.Contains([]string{"Compile", "MustCompile", "CompilePOSIX", "MustCompilePOSIX"}, name)
	case "sort":
		hit = slices.Contains([]string{"Sort", "Stable", "Slice", "SliceStable", "Strings", "Ints", "Float64s"}, name)
	case "slices":
		hit = slices.Contains([]string{"Sort", "SortFunc", "SortStableFunc"}, name)
	case "crypto/sha1", "crypto/sha256", "crypto/sha512", "crypto/md5":
		hit = strings.HasPrefix(name, "Sum") || strings.HasPrefix(name, "New")
	case "crypto/hmac":
		hit = name == "New"
	case "golang.org/x/crypto/bcrypt":
		hit = name == "GenerateFromPassword" || name == "CompareHashAndPassword"
	}
	if hit {
		return "cpu"
	}
	return ""
}

// stdMethodKind gives the fact kind of a method of a standard type ("net/http.Client"), or "".
func stdMethodKind(typ, method string) string {
	var names []string
	kind := ""
	switch typ {
	case "net/http.ServeMux":
		kind, names = "in", []string{"Handle", "HandleFunc"}
	case "net/http.Server":
		kind, names = "in", []string{"ListenAndServe", "ListenAndServeTLS", "Serve", "ServeTLS"}
	case "net/http.Client":
		kind, names = "out", []string{"Do", "Get", "Head", "Post", "PostForm"}
	case "net.Dialer":
		kind, names = "out", []string{"Dial", "DialContext"}
	case "sync.Mutex":
		kind, names = "conc", []string{"Lock"}
	case "sync.RWMutex":
		kind, names = "conc", []string{"Lock", "RLock"}
	case "sync.WaitGroup":
		kind, names = "conc", []string{"Wait"}
	case "time.Ticker", "time.Timer":
		kind, names = "wait", []string{"Reset"}
	}
	if slices.Contains(names, method) {
		return kind
	}
	return ""
}
