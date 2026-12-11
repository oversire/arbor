package sqlfront

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/internal/corpus"
	"github.com/oversire/arbor/codemap/internal/golden"
	"github.com/oversire/arbor/codemap/polyglot"
)

var update = flag.Bool("update", false, "write the expected output of the golden cases") //nolint:gochecknoglobals // test flag

const fixedCommit = "9f2c41e0c3d8a7b6f5e4d3c2b1a0998877665544"

func TestSQLFrontGolden(t *testing.T) {
	t.Parallel()
	lib := testLazy(t)
	golden.Run(t, filepath.Join("..", "testdata", "golden", "sql"), *update, func(t *testing.T, src string) []byte {
		t.Helper()
		s := New(Options{Lib: lib})
		dt := dirTree(t, src)
		ix, err := newBuilder(s).Full(context.Background(), dt, fixedCommit, "golden")
		if err != nil {
			t.Fatal(err)
		}
		switch filepath.Base(filepath.Dir(src)) {
		case "migration-index":
			got, ok := ix.Table("ORDERS")
			if !ok || got.Kind != "table" || !slices.Equal(got.Columns, []string{"id", "user_id", "total"}) ||
				len(got.Indexes) != 2 || got.Indexes[0].Name != "orders_user" || got.Indexes[1].Name != "primary" {
				t.Errorf("Table(orders) = %+v, %v", got, ok)
			}
		case "dbt-folder":
			files, err := dt.Files(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if s.Owns(files) {
				t.Error("sqlfront owns the files of a dbt folder")
			}
		}
		var out bytes.Buffer
		if err := ix.Encode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	})
}

func TestSQLOwnsUnits(t *testing.T) {
	t.Parallel()
	files := []codemap.TreeFile{
		{Path: "db/001.sql", Hash: "1"}, {Path: "db/002.SQL", Hash: "2"}, {Path: "README.md", Hash: "3"},
		{Path: "warehouse/dbt_project.yml", Hash: "4"}, {Path: "warehouse/models/a.sql", Hash: "5"},
		{Path: "warehouse/b.sql", Hash: "6"}, {Path: "warehouse2/c.sql", Hash: "7"},
	}
	s := New(Options{})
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
	if !slices.Equal(ids, []string{"db/001.sql", "db/002.SQL", "warehouse2/c.sql"}) {
		t.Errorf("units = %q", ids)
	}
	if !s.Owns(files) {
		t.Error("Owns is false, but Units gives units")
	}
	dbtOnly := []codemap.TreeFile{{Path: "dbt_project.yml"}, {Path: "models/a.sql"}}
	if units, _ := s.Units(context.Background(), nil, dbtOnly); s.Owns(dbtOnly) || len(units) != 0 {
		t.Errorf("a dbt project at the root: Owns %v, units %+v", s.Owns(dbtOnly), units)
	}
}

func TestSQLIndex(t *testing.T) {
	t.Parallel()
	src := "-- the schema\n\nCREATE TABLE t (id int);\n\nSELECT * FROM t;\nBEGIN;\n"
	dt := treeOf(t, map[string]string{"db/schema.sql": src})
	part, err := New(Options{}).Index(context.Background(), dt, nil, []string{"db/schema.sql"})
	if err != nil {
		t.Fatal(err)
	}
	if len(part.Symbols) != 1 {
		t.Fatalf("symbols = %+v", part.Symbols)
	}
	sym := part.Symbols[0]
	if sym.ID != "db/schema.sql#schema" || sym.Kind != "script" || sym.Name != "schema" || sym.Lines != [2]int{1, 6} ||
		sym.Signature != "CREATE TABLE t (id int)" || len(sym.Hash) != 16 {
		t.Errorf("symbol = %+v", sym)
	}
	var facts []string
	for _, f := range sym.Facts {
		facts = append(facts, fmt.Sprintf("%s@%d", f.Value, f.Line))
	}
	if !slices.Equal(facts, []string{"CREATE t@3", "SELECT t@5"}) {
		t.Errorf("facts = %q", facts)
	}
	var lines []int
	for _, q := range part.Queries {
		lines = append(lines, q.Line)
	}
	if !slices.Equal(lines, []int{3, 5, 6}) || part.Queries[2].Text != "BEGIN" || part.Queries[0].Symbol != sym.ID {
		t.Errorf("queries = %+v", part.Queries)
	}
}

func TestSplitStatements(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, src string
		want      []statement
	}{
		{"two", "SELECT 1;\nSELECT 2", []statement{{"SELECT 1", 1}, {"SELECT 2", 2}}},
		{"quotes", "SELECT ';', \"a;b\", `c;d` FROM t; SELECT 'it''s;'", []statement{{"SELECT ';', \"a;b\", `c;d` FROM t", 1}, {"SELECT 'it''s;'", 1}}},
		{"line comment", "-- a; b\n\nSELECT 1 -- x;\n;", []statement{{"SELECT 1 -- x;", 3}}},
		{"block comment", "/* a;\nb; */ SELECT /* ; */ 1;", []statement{{"SELECT /* ; */ 1", 2}}},
		{"dollar", "CREATE FUNCTION f() AS $$ SELECT 1; $$;\nDO $body$ x; $body$; SELECT $1", []statement{
			{"CREATE FUNCTION f() AS $$ SELECT 1; $$", 1}, {"DO $body$ x; $body$", 2}, {"SELECT $1", 2},
		}},
		{"empty", " ;\n; -- only\n", nil},
		{"open quote", "SELECT 'a;\nb", []statement{{"SELECT 'a;\nb", 1}}},
	}
	for _, tc := range tests {
		if got := splitStatements(tc.src); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: splitStatements = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func BenchmarkSQLBuild(b *testing.B) {
	lib := benchLazy(b)
	dir := b.TempDir()
	if _, err := corpus.Write(dir, corpus.Spec{Lang: "sql", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}); err != nil {
		b.Fatal(err)
	}
	dt := dirTree(b, dir)
	full := func(b *testing.B, cacheDir string) {
		b.Helper()
		s := New(Options{Lib: lib, Cache: codemap.NewDiskCache(cacheDir, 1<<30)})
		if _, err := newBuilder(s).Full(context.Background(), dt, fixedCommit, "root"); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("gen-1000/cold", func(b *testing.B) {
		root := b.TempDir()
		b.ResetTimer()
		for i := range b.N {
			full(b, filepath.Join(root, strconv.Itoa(i)))
		}
	})
	b.Run("gen-1000/warm", func(b *testing.B) {
		cache := b.TempDir()
		full(b, cache)
		b.ResetTimer()
		for range b.N {
			full(b, cache)
		}
	})
}

func BenchmarkSQLOverlay(b *testing.B) {
	lib := benchLazy(b)
	b.Run("gen-1000-changed-20", func(b *testing.B) {
		dir := b.TempDir()
		paths, err := corpus.Write(dir, corpus.Spec{Lang: "sql", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
		if err != nil {
			b.Fatal(err)
		}
		cache := codemap.NewDiskCache(b.TempDir(), 1<<30)
		ctx := context.Background()
		bl := newBuilder(New(Options{Lib: lib, Cache: cache}))
		base, err := bl.Full(ctx, dirTree(b, dir), fixedCommit, "root")
		if err != nil {
			b.Fatal(err)
		}
		changed := paths[:20]
		if err := corpus.Mutate(dir, changed, 9); err != nil {
			b.Fatal(err)
		}
		next := dirTree(b, dir)
		changes := make([]codemap.Change, len(changed))
		for i, p := range changed {
			changes[i] = codemap.Change{Path: p, Status: "M"}
		}
		if _, err := bl.Overlay(ctx, base, next, changes); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := bl.Overlay(ctx, base, next, changes); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// testLazy loads the library into a new folder. With no library it skips, or fails when ARBOR_REQUIRE_POLYGLOT=1.
func testLazy(t *testing.T) *polyglot.Lazy {
	t.Helper()
	z := polyglot.NewLazy(t.TempDir())
	if _, err := z.Lib(context.Background()); err != nil {
		skipNoLib(t, err)
	}
	t.Cleanup(func() { _ = z.Close() }) // the test is done; a close error changes nothing
	return z
}

func benchLazy(b *testing.B) *polyglot.Lazy {
	b.Helper()
	z := polyglot.NewLazy(b.TempDir())
	if _, err := z.Lib(context.Background()); err != nil {
		skipNoLib(b, err)
	}
	b.Cleanup(func() { _ = z.Close() }) // the benchmark is done; a close error changes nothing
	return z
}

func skipNoLib(tb testing.TB, err error) {
	tb.Helper()
	if errors.Is(err, polyglot.ErrNotEmbedded) || errors.Is(err, polyglot.ErrUnsupported) {
		if os.Getenv("ARBOR_REQUIRE_POLYGLOT") == "1" {
			tb.Fatalf("ARBOR_REQUIRE_POLYGLOT=1: %v", err)
		}
		tb.Skipf("no polyglot library: %v (run scripts/polyglot.sh build)", err)
	}
	tb.Fatal(err)
}

func newBuilder(s *SQL) *codemap.Builder {
	now := func() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) }
	return codemap.NewBuilder(codemap.BuilderOptions{Now: now, Frontends: []codemap.Frontend{s}, Queries: s})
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

// treeOf writes the files into a new folder and gives its DirTree.
func treeOf(t *testing.T, files map[string]string) *codemap.DirTree {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dirTree(t, dir)
}

// analyzeAll runs Analyze on each query in a pool of GOMAXPROCS goroutines.
func analyzeAll(tb testing.TB, s *SQL, queries []codemap.Query) {
	tb.Helper()
	next := make(chan codemap.Query)
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for q := range next {
				if _, _, err := s.Analyze(context.Background(), q); err != nil {
					tb.Error(err)
				}
			}
		})
	}
	for _, q := range queries {
		next <- q
	}
	close(next)
	wg.Wait()
}
