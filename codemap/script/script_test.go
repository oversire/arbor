package script

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/htmlfront"
	"github.com/oversire/arbor/codemap/internal/corpus"
	"github.com/oversire/arbor/codemap/internal/golden"
)

var update = flag.Bool("update", false, "write the expected output of the golden cases and the fixture") //nolint:gochecknoglobals // test flag

const fixedCommit = "9f2c41e0c3d8a7b6f5e4d3c2b1a0998877665544"

func TestScriptGolden(t *testing.T) {
	t.Parallel()
	for _, lang := range []string{"js", "ts", "py"} {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			golden.Run(t, filepath.Join("..", "testdata", "golden", lang), *update, func(t *testing.T, src string) []byte {
				t.Helper()
				return encode(t, full(t, newBuilder(t, 0), dirTree(t, src)))
			})
		})
	}
}

// TestScriptFixture writes the index fixture of a small express app and a Next.js route. The fixture tests of the
// core decode it.
func TestScriptFixture(t *testing.T) {
	t.Parallel()
	out := encode(t, full(t, newBuilder(t, 0), dirTree(t, filepath.Join("testdata", "fixture"))))
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, bytes.TrimSpace(out), "", "  "); err != nil {
		t.Fatal(err)
	}
	pretty.WriteByte('\n')
	path := filepath.Join("..", "testdata", "fixtures", "index", "script.json")
	if *update {
		if err := os.WriteFile(path, pretty.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, pretty.Bytes()) {
		t.Errorf("output differs from %s; run with -update and check the diff", path)
	}
}

func TestEmbeddedCatalogs(t *testing.T) {
	t.Parallel()
	makers := map[string]func(*Catalog) (*Script, error){"js": NewJavaScript, "py": NewPython}
	for lang, other := range map[string]string{"js": "py", "py": "js"} {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			cat, err := EmbeddedCatalog(lang)
			if err != nil || cat.Lang != lang || cat.Version < 1 || len(cat.Rules) == 0 {
				t.Fatalf("EmbeddedCatalog(%s) = %+v, %v", lang, cat, err)
			}
			s, err := makers[lang](cat)
			if err != nil || s.Lang() != lang {
				t.Fatalf("new %s = %+v, %v", lang, s, err)
			}
			if _, err := makers[lang](nil); !errors.Is(err, ErrCatalog) {
				t.Errorf("new %s(nil) = %v", lang, err)
			}
			wrong, err := EmbeddedCatalog(other)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := makers[lang](wrong); !errors.Is(err, ErrCatalog) {
				t.Errorf("new %s(%s catalog) = %v", lang, other, err)
			}
		})
	}
	if _, err := EmbeddedCatalog("rb"); !errors.Is(err, ErrCatalog) {
		t.Errorf("EmbeddedCatalog(rb) = %v, want ErrCatalog", err)
	}
}

func TestLoadCatalogErrors(t *testing.T) {
	t.Parallel()
	rule := func(r string) string { return `{"version":1,"lang":"js","rules":[` + r + `]}` }
	tests := map[string]string{
		"bad json":        `{"version":1,`,
		"unknown field":   `{"version":1,"lang":"js","rules":[],"extra":1}`,
		"version":         `{"version":0,"lang":"js","rules":[]}`,
		"lang":            `{"version":1,"lang":"rb","rules":[]}`,
		"kind":            rule(`{"module":"fs","callee":"x","kind":"net"}`),
		"op":              rule(`{"module":"fs","callee":"x","kind":"disk","op":"Q"}`),
		"entry no route":  rule(`{"module":"express","callee":"","method":"get","kind":"in","entry":"http"}`),
		"any no method":   rule(`{"module":"","callee":"","any":true,"kind":"db"}`),
		"verb not db":     rule(`{"module":"fs","callee":"x","kind":"disk","verb":"SELECT"}`),
		"duplicate":       rule(`{"module":"fs","callee":"x","kind":"disk"},{"module":"fs","callee":"x","kind":"disk","op":"R"}`),
		"bad glob":        `{"version":1,"lang":"js","paths":[{"glob":"app/{a,b","kind":"http","exports":[]}],"rules":[]}`,
		"data after json": `{"version":1,"lang":"js","rules":[]} {}`,
	}
	for name, in := range tests {
		if _, err := LoadCatalog([]byte(in)); !errors.Is(err, ErrCatalog) {
			t.Errorf("%s: err = %v, want ErrCatalog", name, err)
		}
	}
	if _, err := LoadCatalog([]byte(rule(`{"module":"fs","callee":"x","kind":"disk","op":"R"}`))); err != nil {
		t.Errorf("a good catalog: %v", err)
	}
}

func TestCatalogSchema(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "schema", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	if schema["x-codemap-schema"] != float64(codemap.SchemaVersion) {
		t.Errorf("x-codemap-schema = %v", schema["x-codemap-schema"])
	}
	defs := schema["$defs"].(map[string]any)
	for name, typ := range map[string]reflect.Type{
		"Catalog": reflect.TypeFor[Catalog](), "CatalogRule": reflect.TypeFor[CatalogRule](),
		"NeedsArg": reflect.TypeFor[NeedsArg](), "PathEntry": reflect.TypeFor[PathEntry](),
	} {
		def, ok := defs[name].(map[string]any)
		if !ok {
			t.Errorf("no $defs/%s", name)
			continue
		}
		props := def["properties"].(map[string]any)
		var required, wantRequired []string
		for _, r := range def["required"].([]any) {
			required = append(required, r.(string))
		}
		fields := 0
		for f := range typ.Fields() {
			if !f.IsExported() {
				continue
			}
			fields++
			tag, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if _, ok := props[tag]; !ok {
				t.Errorf("%s.%s (%s) is not in the schema", name, f.Name, tag)
			}
			if !strings.Contains(opts, "omitempty") {
				wantRequired = append(wantRequired, tag)
			}
		}
		if len(props) != fields {
			t.Errorf("%s: schema has %d properties, type has %d fields", name, len(props), fields)
		}
		slices.Sort(required)
		slices.Sort(wantRequired)
		if !slices.Equal(required, wantRequired) {
			t.Errorf("%s: required = %v, want %v", name, required, wantRequired)
		}
	}
	kinds := defs["CatalogRule"].(map[string]any)["properties"].(map[string]any)["kind"].(map[string]any)["enum"].([]any)
	for _, lang := range []string{"js", "py"} {
		cat, err := EmbeddedCatalog(lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range cat.Rules {
			if !slices.Contains(kinds, any(r.Kind)) {
				t.Errorf("%s: rule kind %q is not in the schema enum", lang, r.Kind)
			}
		}
	}
}

func TestJSCatalogBindings(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"a.js": "import * as f from 'node:fs'\nexport function a() { f.readFile('x') }\n",
		"b.js": "const {readFile} = require('fs')\nfunction b() { readFile('x') }\n",
		"c.js": "import fsp from 'fs/promises'\nfunction c() { fsp.readFile('x') }\n",
		"d.js": "import axios from 'axios'\nconst api = axios.create({timeout: 1})\nfunction d() { api.get('/x') }\n",
		"e.js": "function e(fetch) { fetch('/x') }\nfunction g() { const fetch = 1; fetch('/y') }\n",
		"f.js": "const ax = require('axios')\nfunction f() { const c = ax.create(); c.post('/x') }\n",
	}
	ix := full(t, newBuilder(t, 0), treeOf(t, files))
	want := map[string]string{
		"a.js#a": "disk fs.readFile R x []", "b.js#b": "disk fs.readFile R x []", "c.js#c": "disk fs/promises.readFile R x []",
		"d.js#d": "out axios.create.get C /x []", "f.js#f": "out axios.create.post C /x [no-timeout]",
	}
	for id, w := range want {
		s, ok := ix.Symbol(id)
		if !ok || len(s.Facts) != 1 {
			t.Errorf("%s: %+v", id, s.Facts)
			continue
		}
		f := s.Facts[0]
		if got := f.Kind + " " + f.Value + " " + f.Op + " " + f.Detail + " " + flagText(f.Flags); got != w {
			t.Errorf("%s = %q, want %q", id, got, w)
		}
	}
	for _, id := range []string{"e.js#e", "e.js#g"} {
		if s, _ := ix.Symbol(id); len(s.Facts) != 0 {
			t.Errorf("%s: a shadowed fetch gives %+v", id, s.Facts)
		}
	}
}

func TestJSAnyRuleNeedsSQL(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{
		"a.js": "function a(db) { db.query('SELECT 1 FROM t') }\nfunction b(cache, key) { cache.query(key) }\n",
	}))
	a, _ := ix.Symbol("a.js#a")
	if len(a.Facts) != 1 || a.Facts[0].Kind != "db" || a.Facts[0].Value != "SELECT t" || a.Facts[0].Conf != "name" {
		t.Errorf("a facts = %+v", a.Facts)
	}
	if b, _ := ix.Symbol("a.js#b"); len(b.Facts) != 0 {
		t.Errorf("b facts = %+v", b.Facts)
	}
}

func TestJSLoops(t *testing.T) {
	t.Parallel()
	loops := map[string]string{
		"forLoop":   "for (let i = 0; i < 3; i++) { h(); fetch('/x') }",
		"forIn":     "for (const k in o) { h(); fetch('/x') }",
		"forOf":     "for (const k of o) { h(); fetch('/x') }",
		"whileLoop": "while (o) { h(); fetch('/x') }",
		"doLoop":    "do { h(); fetch('/x') } while (o)",
		"forEach":   "o.forEach(() => { h(); fetch('/x') })",
		"map":       "o.map(function () { h(); fetch('/x') })",
		"reduce":    "o.reduce((a) => { h(); fetch('/x'); return a }, 0)",
	}
	var src strings.Builder
	src.WriteString("function h() {}\n")
	for name, body := range loops {
		src.WriteString("function " + name + "(o) {\n" + body + "\n}\n")
	}
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"l.js": src.String()}))
	for name := range loops {
		s, _ := ix.Symbol("l.js#" + name)
		var got []string
		for _, f := range s.Facts {
			got = append(got, f.Kind+" "+f.Value+" "+boolText(f.InLoop))
		}
		slices.Sort(got)
		if want := []string{"loop l.js#h false", "out fetch true"}; !slices.Equal(got, want) {
			t.Errorf("%s facts = %q, want %q", name, got, want)
		}
	}
}

func TestJSModuleSymbol(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{
		"run.js":          "function f() {}\nf()\n",
		"decl.js":         "const x = 1\nexport function g() {}\n",
		"x.test.js":       "const n = 1\n",
		"req.js":          "const fs = require('fs')\nexport function r() { fs.readFileSync('x') }\n",
		"__tests__/a.mjs": "import { f } from '../run.js'\ntest('f', () => { f() })\n",
	}))
	m, ok := ix.Symbol("run.js#__module__")
	if !ok || m.Kind != "module" || m.Lines != [2]int{1, 2} || m.Test {
		t.Errorf("run.js module = %+v, %v", m, ok)
	}
	if calls := ix.Callees("run.js#__module__"); len(calls) != 1 || calls[0].To != "run.js#f" {
		t.Errorf("run.js module calls = %+v", calls)
	}
	for _, id := range []string{"decl.js#__module__", "req.js#__module__"} {
		if _, ok := ix.Symbol(id); ok {
			t.Errorf("%s exists", id)
		}
	}
	for _, id := range []string{"x.test.js#__module__", "__tests__/a.mjs#__module__"} {
		if s, ok := ix.Symbol(id); !ok || !s.Test {
			t.Errorf("%s = %+v, %v", id, s, ok)
		}
	}
	if f, _ := ix.Symbol("run.js#f"); f.TestCount != 1 {
		t.Errorf("run.js#f test count = %d, want 1", f.TestCount)
	}
}

func TestJSReexportAlias(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{
		"a.ts":     "export function a() {}\n",
		"index.ts": "export { a } from './a'\nexport { a as b } from './a'\nexport * from './a'\nexport { x } from 'pkg'\n",
	}))
	for _, id := range []string{"index.ts#a", "index.ts#b"} {
		s, ok := ix.Symbol(id)
		if !ok || s.Kind != "alias" || !s.Exported {
			t.Errorf("%s = %+v, %v", id, s, ok)
		}
		if calls := ix.Callees(id); len(calls) != 1 || calls[0].To != "a.ts#a" {
			t.Errorf("%s calls = %+v", id, calls)
		}
	}
	if _, ok := ix.Symbol("index.ts#x"); ok {
		t.Error("a re-export of a package gives a symbol")
	}
}

func TestScriptIndexInline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	src := "export function a() {\n  b()\n  c()\n  for (const u of [1]) fetch(u)\n}\nimport { b } from './lib/b.js'\nimport { c } from '@app/c'\n"
	part, err := newJS(t).IndexInline(ctx, "web/index.html", 20, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(part.Symbols) != 1 || part.Symbols[0].ID != "web/index.html#a" || part.Symbols[0].File != "web/index.html" ||
		part.Symbols[0].Lines != [2]int{20, 24} || len(part.Symbols[0].Facts) != 1 || part.Symbols[0].Facts[0].Line != 23 {
		t.Errorf("symbols = %+v", part.Symbols)
	}
	var to []string
	for _, c := range part.Calls {
		to = append(to, c.To)
	}
	if want := []string{"web/lib/b.js#b", "web/lib/b.ts#b", "web/lib/b.tsx#b"}; !slices.Equal(to, want) {
		t.Errorf("calls = %q, want %q", to, want)
	}
	tree := treeOf(t, map[string]string{
		"web/index.html": "<script type=\"module\">\n" + src + "</script>\n",
		"web/lib/b.js":   "export function b() {}\n",
		"src/c.ts":       "export function c() {}\n",
		"tsconfig.json":  `{"compilerOptions": {"baseUrl": ".", "paths": {"@app/*": ["src/*"]}}}`,
	})
	js := newJS(t)
	b := codemap.NewBuilder(codemap.BuilderOptions{Frontends: []codemap.Frontend{js, htmlfront.New(js)}})
	ix := full(t, b, tree)
	if got := calleeIDs(ix, "web/index.html#a"); !slices.Equal(got, []string{"web/lib/b.js#b"}) {
		t.Errorf("a calls %q, want only b: a bare import does not read tsconfig.json", got)
	}
	if _, err := newPy(t).IndexInline(ctx, "p.html", 1, []byte("x = 1\n")); !errors.Is(err, ErrInline) {
		t.Errorf("py IndexInline = %v, want ErrInline", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := newJS(t).IndexInline(cancelled, "p.html", 1, []byte("x = 1\n")); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled IndexInline = %v", err)
	}
}

func TestScriptUnits(t *testing.T) {
	t.Parallel()
	s := newJS(t)
	files := []codemap.TreeFile{
		{Path: "a.ts", Hash: "1"}, {Path: "a.d.ts", Hash: "2"}, {Path: "b.min.js", Hash: "3"}, {Path: "node_modules/x.js", Hash: "4"},
		{Path: ".next/x.js", Hash: "5"}, {Path: "a.go", Hash: "6"}, {Path: "__tests__/a.test.ts", Hash: "7"},
		{Path: "app/_components/a.tsx", Hash: "8"}, {Path: "vendor/v.js", Hash: "9"}, {Path: "tsconfig.json", Hash: "10"},
	}
	units, err := s.Units(context.Background(), nil, files)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, u := range units {
		ids = append(ids, u.ID)
		if len(u.Files) != 1 || u.Files[0] != u.ID || len(u.Key) != 64 {
			t.Errorf("unit %+v", u)
		}
	}
	if want := []string{"__tests__/a.test.ts", "a.ts", "app/_components/a.tsx"}; !slices.Equal(ids, want) {
		t.Errorf("units = %q, want %q", ids, want)
	}
	if !s.Owns(files) || s.Owns(files[1:2]) {
		t.Error("Owns does not agree with Units")
	}
	key := func(files []codemap.TreeFile) string {
		units, _ := s.Units(context.Background(), nil, files)
		return units[0].Key
	}
	base := key([]codemap.TreeFile{{Path: "a.ts", Hash: "1"}, {Path: "tsconfig.json", Hash: "2"}})
	if key([]codemap.TreeFile{{Path: "a.ts", Hash: "9"}, {Path: "tsconfig.json", Hash: "2"}}) == base ||
		key([]codemap.TreeFile{{Path: "a.ts", Hash: "1"}, {Path: "tsconfig.json", Hash: "9"}}) == base {
		t.Error("a changed hash keeps the key")
	}
}

func TestScriptGlobal(t *testing.T) {
	t.Parallel()
	s := newJS(t)
	for p, want := range map[string]bool{
		"tsconfig.json": true, "tsconfig.base.json": true, "web/jsconfig.json": true, "package.json": false, "a.ts": false,
	} {
		if got := s.Global(p); got != want {
			t.Errorf("Global(%s) = %v, want %v", p, got, want)
		}
	}
}

func TestScriptHashIgnoresMove(t *testing.T) {
	t.Parallel()
	fn := "// sum adds.\nexport function sum(a, b) {\n  return a + b\n}\n"
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{
		"a.ts":   "\n\n" + fn,
		"b/c.ts": strings.Repeat("\n", 39) + fn,
	}))
	a, _ := ix.Symbol("a.ts#sum")
	c, _ := ix.Symbol("b/c.ts#sum")
	if a.Hash == "" || a.Hash != c.Hash || a.Lines[0] != 4 || c.Lines[0] != 41 || a.Purpose != "sum adds." {
		t.Errorf("a = %+v, c = %+v", a, c)
	}
}

func TestScriptParseErrorRecovers(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{
		"a.js": "export function good() {\n  return 1\n}\n\nfunction broken( {\n  return )\n}\n",
	}))
	if _, ok := ix.Symbol("a.js#good"); !ok {
		t.Errorf("no good symbol: %+v", ix.Symbols)
	}
	if len(ix.Errors) != 1 || ix.Errors[0].Message != "syntax error" || ix.Errors[0].Line < 5 {
		t.Errorf("errors = %+v", ix.Errors)
	}
}

func TestScriptTestsNotEntries(t *testing.T) {
	t.Parallel()
	files := map[string]map[string]string{
		"js": {"app.test.js": "const express = require('express')\nconst app = express()\nfunction h() {}\napp.get('/x', h)\napp.post('/y', (req, res) => {})\n"},
		"py": {"tests/test_api.py": "from fastapi import FastAPI\n\napp = FastAPI()\n\n\n@app.get(\"/x\")\ndef h():\n    return 1\n\n\nif __name__ == \"__main__\":\n    h()\n"},
	}
	for lang, tree := range files {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			ix := full(t, newBuilder(t, 0), treeOf(t, tree))
			if len(ix.Entries) != 0 {
				t.Errorf("entries = %+v", ix.Entries)
			}
			for _, s := range ix.Symbols {
				if !s.Test && !codemap.IsTestPath(s.File) {
					t.Errorf("%s is not a test", s.ID)
				}
			}
		})
	}
}

func TestScriptNoTimeoutFlag(t *testing.T) {
	t.Parallel()
	t.Run("js", testJSNoTimeoutFlag)
	t.Run("py", testPyNoTimeoutFlag)
}

func TestScriptDeterministic(t *testing.T) {
	t.Parallel()
	cases := map[string][2]string{"js": {"js/express-routes", "ts"}, "py": {"py/fastapi", "py"}}
	for lang, c := range cases {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			trees := map[string]codemap.Tree{
				"golden": dirTree(t, filepath.Join("..", "testdata", "golden", filepath.FromSlash(c[0]), "src")),
				"gen":    genTree(t, c[1], 200),
			}
			for name, tree := range trees {
				one := encode(t, full(t, newBuilder(t, 1), tree))
				eight := encode(t, full(t, newBuilder(t, 8), tree))
				if !bytes.Equal(one, eight) {
					t.Errorf("%s: 1 and 8 workers give different bytes", name)
				}
			}
		})
	}
}

func TestScriptOverlayEqualsFull(t *testing.T) {
	t.Parallel()
	t.Run("js", testJSOverlayEqualsFull)
	t.Run("py", testPyOverlayEqualsFull)
}

func testJSNoTimeoutFlag(t *testing.T) {
	t.Parallel()
	tests := []struct {
		call string
		flag bool
	}{
		{"fetch(u)", true},
		{"fetch(u, {signal})", false},
		{"fetch(u, opts)", false},
		{"axios.get(u)", true},
		{"axios.get(u, {timeout: 5})", false},
		{"axios.post(u, body)", true},
		{"axios.post(u, body, {timeout: 5})", false},
	}
	for _, tc := range tests {
		src := "import axios from 'axios'\nexport function f(u, body, signal, opts) { " + tc.call + " }\n"
		ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"a.js": src}))
		s, _ := ix.Symbol("a.js#f")
		if len(s.Facts) != 1 || slices.Contains(s.Facts[0].Flags, "no-timeout") != tc.flag {
			t.Errorf("%s: facts = %+v, want flag %v", tc.call, s.Facts, tc.flag)
		}
	}
}

func testJSOverlayEqualsFull(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"src/a.ts":    "import { b } from './b'\nimport { c } from './c'\nimport { gone } from './gone'\nexport function a() { b(); c(); gone() }\n",
		"src/b.ts":    "export function b() { fetch('/b') }\n",
		"src/d.ts":    "import { a } from './a'\nexport function d() { a() }\n",
		"src/e.ts":    "import { b } from './b'\nexport function e() { b() }\n",
		"src/f.ts":    "export function f() {}\n",
		"src/gone.ts": "export function gone() {}\n",
	})
	ctx := context.Background()
	bl := newBuilder(t, 0)
	base := full(t, bl, dirTree(t, dir))
	changed := map[string]string{
		"src/b.ts": "export function b() { for (const x of [1]) fetch('/b' + x) }\n",
		"src/d.ts": "import { a } from './a'\nexport function d() { a(); a() }\n",
		"src/e.ts": "export function e() {}\n",
		"src/c.ts": "export function c() { fetch('/c') }\n",
	}
	writeFiles(t, dir, changed)
	if err := os.Remove(filepath.Join(dir, "src", "gone.ts")); err != nil {
		t.Fatal(err)
	}
	changes := []codemap.Change{
		{Path: "src/b.ts", Status: "M"}, {Path: "src/c.ts", Status: "A"}, {Path: "src/d.ts", Status: "M"},
		{Path: "src/e.ts", Status: "M"}, {Path: "src/gone.ts", Status: "D"},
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
	if calls := want.Callees("src/a.ts#a"); len(calls) != 2 {
		t.Errorf("a calls = %+v, want b and the added c", calls)
	}
}

// newJS gives the js front end with the embedded catalog.
func newJS(tb testing.TB) *Script {
	tb.Helper()
	cat, err := EmbeddedCatalog("js")
	if err != nil {
		tb.Fatal(err)
	}
	s, err := NewJavaScript(cat)
	if err != nil {
		tb.Fatal(err)
	}
	return s
}

func newBuilder(tb testing.TB, workers int) *codemap.Builder {
	tb.Helper()
	now := func() time.Time { return time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC) }
	return codemap.NewBuilder(codemap.BuilderOptions{Now: now, Frontends: []codemap.Frontend{newJS(tb), newPy(tb)}, Workers: workers})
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

// genTree writes a generated corpus and gives its DirTree.
func genTree(tb testing.TB, lang string, files int) *codemap.DirTree {
	tb.Helper()
	dir := tb.TempDir()
	if _, err := corpus.Write(dir, corpus.Spec{Lang: lang, Files: files, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}); err != nil {
		tb.Fatal(err)
	}
	return dirTree(tb, dir)
}

func flagText(flags []string) string { return "[" + strings.Join(flags, " ") + "]" }

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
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
			tb.Fatal(err)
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
