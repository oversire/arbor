package htmlfront_test

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/htmlfront"
	"github.com/oversire/arbor/codemap/internal/corpus"
	"github.com/oversire/arbor/codemap/internal/golden"
	"github.com/oversire/arbor/codemap/script"
)

var update = flag.Bool("update", false, "write the expected output of the golden cases") //nolint:gochecknoglobals // test flag

const fixedCommit = "9f2c41e0c3d8a7b6f5e4d3c2b1a0998877665544"

func TestHTMLGolden(t *testing.T) {
	t.Parallel()
	golden.Run(t, filepath.Join("..", "testdata", "golden", "html"), *update, func(t *testing.T, src string) []byte {
		t.Helper()
		return encode(t, full(t, newBuilder(t, 0), dirTree(t, src)))
	})
}

func TestHTMLInlineLines(t *testing.T) {
	t.Parallel()
	// The script text starts on line 10, directly after the tag. Script line n is page line 9+n.
	page := strings.Repeat("<p>x</p>\n", 9) + "<script>\n" +
		"var a = 1\n" +
		"function f() {\n" + // script line 3
		"  fetch('/x') }\n" +
		"var b = (;\n" + // script line 5: the syntax error
		"</script>\n"
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"index.html": page}))
	f, ok := ix.Symbol("index.html#f")
	if !ok || f.Lines[0] != 12 || len(f.Facts) != 1 || f.Facts[0].Line != 13 || f.File != "index.html" {
		t.Errorf("f = %+v, %v", f, ok)
	}
	if len(ix.Errors) != 1 || ix.Errors[0].Line != 14 || ix.Errors[0].File != "index.html" {
		t.Errorf("errors = %+v", ix.Errors)
	}
}

func TestHTMLBrokenMarkup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, page string
		sym        string // a symbol that must exist, or ""
		errors     int
		facts      int
	}{
		{name: "unclosed", page: "<div><p>text\n<div>more"},
		{name: "bad tags", page: "<div <p>x</p></span>\n"},
		{name: "no script end", page: "<p>x</p>\n<script>\nfunction f() { fetch('/x') }\n", sym: "f"},
		{name: "templates in markup", page: "<p>{{ x }}</p>\n{% if a %}<b>x</b>{% endif %}\n<% if a %>y<% end %>\n"},
		{name: "templates in script", page: "<script>\nfunction f() {}\n{% if a %}\nvar u = \"{{ url }}\";\n{% endif %}\n</script>\n", sym: "f"},
		{name: "template expression", page: "<script>\nfunction f() {}\nvar data = {{ rows|tojson }};\n</script>\n", sym: "f", errors: 1},
		{name: "template in src", page: "<img src=\"{{ url_for('static', filename='a.png') }}\">\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"p.html": tc.page}))
			mod, ok := ix.Symbol("p.html#__module__")
			if !ok || len(ix.Entries) != 1 || ix.Entries[0].Kind != "page" {
				t.Fatalf("page symbol %v, entries %+v", ok, ix.Entries)
			}
			if len(mod.Facts) != tc.facts {
				t.Errorf("facts = %+v", mod.Facts)
			}
			if _, ok := ix.Symbol("p.html#" + tc.sym); tc.sym != "" && !ok {
				t.Errorf("no symbol %s: %+v", tc.sym, ix.Symbols)
			}
			if len(ix.Errors) != tc.errors {
				t.Errorf("errors = %+v, want %d", ix.Errors, tc.errors)
			}
			if tc.errors == 1 && ix.Errors[0].Message != "syntax error" {
				t.Errorf("error = %+v", ix.Errors[0])
			}
		})
	}
}

func TestHTMLScriptTypes(t *testing.T) {
	t.Parallel()
	tests := map[string]bool{
		"<script>":                                 true,
		`<script type="text/javascript">`:          true,
		`<script type="module">`:                   true,
		`<script type="TEXT/BABEL">`:               true,
		`<script type="application/json">`:         false,
		`<script type="application/ld+json">`:      false,
		`<script type="importmap">`:                false,
		`<script type="text/template">`:            false,
		`<script src="./lib.js">`:                  false,
		`<script src="https://cdn.x/lib.js">`:      false,
		`<script type="module" src="/m.js">`:       false,
		`<script type=" Application/JavaScript ">`: true,
	}
	for open, indexed := range tests {
		page := open + "\nfunction f() {}\n</script>\n"
		ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"p.html": page}))
		if _, ok := ix.Symbol("p.html#f"); ok != indexed {
			t.Errorf("%s: symbol f = %v, want %v", open, ok, indexed)
		}
	}
}

func TestHTMLNoLazyFlag(t *testing.T) {
	t.Parallel()
	tests := map[string]bool{
		`<img src="https://x.test/a.png">`:                      true,
		`<img src="https://x.test/a.png" loading="eager">`:      true,
		`<iframe src="https://x.test/e"></iframe>`:              true,
		`<img src="https://x.test/a.png" loading="LAZY">`:       false,
		`<iframe src="https://x.test/e" loading=lazy></iframe>`: false,
	}
	for tag, flag := range tests {
		ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"p.html": tag + "\n"}))
		mod, _ := ix.Symbol("p.html#__module__")
		if len(mod.Facts) != 1 || slices.Contains(mod.Facts[0].Flags, "no-lazy") != flag || mod.Facts[0].Detail != "x.test" {
			t.Errorf("%s: facts = %+v, want no-lazy %v", tag, mod.Facts, flag)
		}
	}
}

func TestHTMLDuplicateInlineSymbols(t *testing.T) {
	t.Parallel()
	page := "<script>\nfunction g() {}\nfunction f() { g() }\nf()\n</script>\n" + // f at line 3, the call at line 4
		"<script>\nfunction h() {}\nfunction f() {\n  h()\n}\nf()\n</script>\n" // f at line 8, the call at line 11
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"p.html": page}))
	f, ok := ix.Symbol("p.html#f")
	if !ok || f.Lines != [2]int{3, 3} {
		t.Errorf("f = %+v", f)
	}
	if got := calleeIDs(ix, "p.html#f"); !slices.Equal(got, []string{"p.html#g"}) {
		t.Errorf("f calls %v, want only g", got)
	}
	calls := ix.Callees("p.html#__module__")
	if len(calls) != 1 || calls[0].To != "p.html#f" || calls[0].Count != 2 || calls[0].Line != 4 {
		t.Errorf("module calls = %+v", calls)
	}
}

func TestHTMLUnits(t *testing.T) {
	t.Parallel()
	f := htmlfront.New(nil)
	tests := map[string]bool{
		"a.html": true, "b/C.HTM": true, "web/public/index.html": true,
		"node_modules/a.html": false, ".cache/a.html": false, "vendor/a.html": false, "my page.html": false,
		"a#b.html": false, "a.js": false, "a.html.bak": false,
	}
	for p, want := range tests {
		files := []codemap.TreeFile{{Path: p, Hash: "1"}}
		units, err := f.Units(context.Background(), nil, files)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(units) == 1; got != want || f.Owns(files) != want {
			t.Errorf("%s: units = %+v, owns = %v, want %v", p, units, f.Owns(files), want)
		}
		if want && (units[0].ID != p || !slices.Equal(units[0].Files, []string{p}) || units[0].Key != codemap.UnitKey(files[0])) {
			t.Errorf("%s: unit = %+v", p, units[0])
		}
	}
	key := func(hash string) string {
		units, _ := f.Units(context.Background(), nil, []codemap.TreeFile{{Path: "a.html", Hash: hash}})
		return units[0].Key
	}
	if key("1") == key("2") {
		t.Error("a changed hash keeps the key")
	}
	for _, p := range []string{"index.html", "package.json"} {
		if f.Global(p) {
			t.Errorf("Global(%s) = true", p)
		}
	}
	if f.Lang() != "html" {
		t.Errorf("lang = %s", f.Lang())
	}
}

func TestHTMLVersion(t *testing.T) {
	t.Parallel()
	f := htmlfront.New(fakeInline{})
	if f.Version() != htmlfront.HTMLVersion+3 || f.CatalogVersion() != 2 {
		t.Errorf("version %d, catalog %d", f.Version(), f.CatalogVersion())
	}
	bare := htmlfront.New(nil)
	if bare.Version() != htmlfront.HTMLVersion || bare.CatalogVersion() != 0 {
		t.Errorf("nil js: version %d, catalog %d", bare.Version(), bare.CatalogVersion())
	}
	tree := treeOf(t, map[string]string{"p.html": "<script>\nfunction f() {}\nf()\n</script>\n"})
	part, err := bare.Index(context.Background(), tree, nil, []string{"p.html"})
	if err != nil {
		t.Fatal(err)
	}
	if len(part.Symbols) != 1 || part.Symbols[0].ID != "p.html#__module__" || len(part.Calls) != 0 {
		t.Errorf("nil js: part = %+v", part)
	}
}

func TestHTMLReadErrors(t *testing.T) {
	t.Parallel()
	f := htmlfront.New(newJS(t))
	part, err := f.Index(context.Background(), errTree{err: codemap.ErrNotFound}, nil, []string{"a.html"})
	if err != nil || len(part.Symbols) != 0 {
		t.Errorf("not found: part %+v, err %v", part, err)
	}
	boom := errors.New("boom")
	if _, err := f.Index(context.Background(), errTree{err: boom}, nil, []string{"a.html"}); !errors.Is(err, boom) || !strings.Contains(err.Error(), "read a.html") {
		t.Errorf("read error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tree := treeOf(t, map[string]string{"a.html": "<p>x</p>\n"})
	if _, err := f.Index(ctx, tree, nil, []string{"a.html"}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ctx = %v", err)
	}
}

func TestHTMLTooLarge(t *testing.T) {
	t.Parallel()
	page := "<script>\nfunction f() {}\n</script>\n" + strings.Repeat("<p>filler text</p>\n", 60000)
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"big.html": page}))
	if len(ix.Symbols) != 0 || len(ix.Errors) != 1 || !strings.Contains(ix.Errors[0].Message, "1 MiB") {
		t.Errorf("symbols %+v, errors %+v", ix.Symbols, ix.Errors)
	}
}

func TestHTMLTestPageNotEntry(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"ui/a.test.html": "<p>x</p>\n"}))
	s, ok := ix.Symbol("ui/a.test.html#__module__")
	if !ok || !s.Test || len(ix.Entries) != 0 {
		t.Errorf("symbol %+v (%v), entries %+v", s, ok, ix.Entries)
	}
}

func TestHTMLOverlayEqualsFull(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	paths, err := corpus.Write(dir, corpus.Spec{Lang: "html", Files: 50, FuncsPerFile: 3, CallsPerFunc: 2, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"src/main.js":  "console.log('main')\n",
		"web/app.html": "<script src=\"later.js\"></script>\n<script type=\"module\" src=\"/src/main.js\"></script>\n",
	})
	ctx := context.Background()
	bl := newBuilder(t, 0)
	base := full(t, bl, dirTree(t, dir))
	changed := paths[:3]
	if err := corpus.Mutate(dir, changed, 5); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(paths[3]))); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"new/page.html": "<title>New</title>\n<script>function n() { fetch('/n') }</script>\n",
		"web/later.js":  "console.log('later')\n",
	})
	changes := []codemap.Change{{Path: paths[3], Status: "D"}, {Path: "new/page.html", Status: "A"}, {Path: "web/later.js", Status: "A"}}
	for _, p := range changed {
		changes = append(changes, codemap.Change{Path: p, Status: "M"})
	}
	head := dirTree(t, dir)
	over, err := bl.Overlay(ctx, base, head, changes)
	if err != nil {
		t.Fatal(err)
	}
	want := full(t, newBuilder(t, 0), head)
	if a, b := encode(t, over), encode(t, want); !bytes.Equal(a, b) {
		t.Errorf("overlay differs from full:\n%s\n%s", a, b)
	}
	if got := calleeIDs(over, "web/app.html#__module__"); !slices.Equal(got, []string{"src/main.js#__module__", "web/later.js#__module__"}) {
		t.Errorf("app.html calls %v, want main.js and the added later.js", got)
	}
}

func TestHTMLDeterministic(t *testing.T) {
	t.Parallel()
	tree := genTree(t, 200)
	one := encode(t, full(t, newBuilder(t, 1), tree))
	eight := encode(t, full(t, newBuilder(t, 8), tree))
	if !bytes.Equal(one, eight) {
		t.Error("1 and 8 workers give different bytes")
	}
}

// fakeInline is an InlineIndexer of fixed versions that indexes nothing.
type fakeInline struct{}

func (fakeInline) Version() int        { return 3 }
func (fakeInline) CatalogVersion() int { return 2 }
func (fakeInline) IndexInline(context.Context, string, int, []byte) (*codemap.Part, error) {
	return &codemap.Part{}, nil
}

// errTree gives err for each read.
type errTree struct{ err error }

func (e errTree) Files(context.Context) ([]codemap.TreeFile, error) { return nil, nil }
func (e errTree) Read(context.Context, string) ([]byte, error)      { return nil, e.err }

func newJS(tb testing.TB) *script.Script {
	tb.Helper()
	cat, err := script.EmbeddedCatalog("js")
	if err != nil {
		tb.Fatal(err)
	}
	js, err := script.NewJavaScript(cat)
	if err != nil {
		tb.Fatal(err)
	}
	return js
}

// newBuilder gives a builder with the js and html front ends, in the order of cmd/arbor.
func newBuilder(tb testing.TB, workers int) *codemap.Builder {
	tb.Helper()
	now := func() time.Time { return time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC) }
	js := newJS(tb)
	return codemap.NewBuilder(codemap.BuilderOptions{Now: now, Frontends: []codemap.Frontend{js, htmlfront.New(js)}, Workers: workers})
}

func full(tb testing.TB, b *codemap.Builder, t codemap.Tree) *codemap.Index {
	tb.Helper()
	ix, err := b.Full(context.Background(), t, fixedCommit, "golden")
	if err != nil {
		tb.Fatal(err)
	}
	return ix
}

func encode(tb testing.TB, ix *codemap.Index) []byte {
	tb.Helper()
	var out bytes.Buffer
	if err := ix.Encode(&out); err != nil {
		tb.Fatal(err)
	}
	return out.Bytes()
}

func calleeIDs(ix *codemap.Index, id string) []string {
	var out []string
	for _, c := range ix.Callees(id) {
		out = append(out, c.To)
	}
	slices.Sort(out)
	return out
}

// genTree writes a generated html corpus with src/main.js and gives its DirTree.
func genTree(tb testing.TB, files int) *codemap.DirTree {
	tb.Helper()
	dir := tb.TempDir()
	if _, err := corpus.Write(dir, corpus.Spec{Lang: "html", Files: files, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}); err != nil {
		tb.Fatal(err)
	}
	writeFiles(tb, dir, map[string]string{"src/main.js": "console.log('main')\n"})
	return dirTree(tb, dir)
}

// dirTree gives a DirTree of all files under dir.
func dirTree(tb testing.TB, dir string) *codemap.DirTree {
	tb.Helper()
	var list []codemap.TreeFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		list = append(list, codemap.TreeFile{Path: filepath.ToSlash(rel), Hash: codemap.BlobHash(content), Size: int64(len(content))})
		return err
	})
	if err != nil {
		tb.Fatal(err)
	}
	slices.SortFunc(list, func(x, y codemap.TreeFile) int { return strings.Compare(x.Path, y.Path) })
	dt, err := codemap.NewDirTree(dir, list)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { dt.Close() })
	return dt
}

func writeFiles(tb testing.TB, dir string, files map[string]string) {
	tb.Helper()
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			tb.Fatal(fmt.Errorf("write %s: %w", p, err))
		}
	}
}

// treeOf writes the files into a new folder and gives its DirTree.
func treeOf(tb testing.TB, files map[string]string) *codemap.DirTree {
	tb.Helper()
	dir := tb.TempDir()
	writeFiles(tb, dir, files)
	return dirTree(tb, dir)
}
