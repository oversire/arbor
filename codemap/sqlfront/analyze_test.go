package sqlfront

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/internal/corpus"
	"github.com/oversire/arbor/codemap/polyglot"
)

func TestSQLAnalyzer(t *testing.T) {
	t.Parallel()
	s := New(Options{Lib: testLazy(t)})
	tests := []struct {
		name, dialect, text string
		want                []string
	}{
		{"snowflake-upper-case", "snowflake", "SELECT id FROM users WHERE lower(EMAIL) = 'x'",
			[]string{"scan users LOWER(EMAIL) = 'x' [fn-on-filter] (users.email)"}},
		{"insert", "sqlite", "INSERT INTO t (a) SELECT a.x FROM a JOIN b ON b.id = a.id", []string{"join b inner"}},
		{"cte", "postgresql", "WITH x AS (SELECT id FROM t) SELECT x.id FROM x", []string{"scan t no filter"}},
		{"two-statements", "", "SELECT a.x FROM a JOIN b ON b.id = a.id; SELECT * FROM c", []string{"join b inner"}},
		{"not-sql", "", "SELECT id FROM t WHERE id IN (?", nil},
		{"join-cols", "postgresql", "SELECT o.id FROM orders o LEFT JOIN customers c ON c.id = o.customer_id WHERE o.total > 1",
			[]string{"join customers left (customers.id orders.customer_id)"}},
		{"comma-cross", "", "SELECT a.x FROM a, b", []string{"join b comma [cross]", "scan a no filter", "scan b no filter"}},
		{"comma-filter", "", "SELECT a.x FROM a, b WHERE a.id = b.id", []string{"join b comma (a.id b.id)"}},
		{"star-alias", "", "SELECT u.* FROM users AS u WHERE u.id = 1", []string{"star users"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			facts, tables, err := s.Analyze(context.Background(), codemap.Query{Text: tc.text, Dialect: tc.dialect, Line: 4, InLoop: true})
			if err != nil {
				t.Fatal(err)
			}
			if got := factTexts(facts); !slices.Equal(got, tc.want) {
				t.Errorf("facts = %q, want %q", got, tc.want)
			}
			for _, f := range facts {
				if f.Line != 4 || !f.InLoop || f.Src != "static" {
					t.Errorf("fact %+v has no position of the query", f)
				}
			}
			if len(tables) != 0 {
				t.Errorf("tables = %+v", tables)
			}
		})
	}
}

func TestSQLAnalyzerTables(t *testing.T) {
	t.Parallel()
	text := `CREATE TABLE IF NOT EXISTS "Sales"."Orders" (id int PRIMARY KEY, email text UNIQUE NOT NULL, name text, UNIQUE (name, email));
CREATE UNIQUE INDEX orders_name ON "Sales"."Orders" (name, lower(email))`
	want := []codemap.Table{
		{Name: `"Sales"."Orders"`, Kind: "table", File: "a.go", Line: 7, Symbol: "a#F", Columns: []string{"id", "email", "name"}, Indexes: []codemap.TableIndex{
			{Name: "primary", Columns: []string{"id"}, Unique: true, File: "a.go", Line: 7},
			{Name: "unique:email", Columns: []string{"email"}, Unique: true, File: "a.go", Line: 7},
			{Name: "unique:name,email", Columns: []string{"name", "email"}, Unique: true, File: "a.go", Line: 7},
		}},
		{Name: `"Sales"."Orders"`, File: "a.go", Line: 7, Symbol: "a#F", Indexes: []codemap.TableIndex{
			{Name: "orders_name", Columns: []string{"name", "?"}, Unique: true, File: "a.go", Line: 7},
		}},
	}
	q := codemap.Query{Symbol: "a#F", File: "a.go", Line: 7, Text: text, Dialect: "postgresql"}
	t.Run("library", func(t *testing.T) {
		t.Parallel()
		facts, tables, err := New(Options{Lib: testLazy(t)}).Analyze(context.Background(), q)
		if err != nil || len(facts) != 0 || !reflect.DeepEqual(tables, want) {
			t.Errorf("facts %+v, tables %+v, err %v", facts, tables, err)
		}
	})
	t.Run("fallback", func(t *testing.T) {
		t.Parallel()
		facts, tables, err := New(Options{}).Analyze(context.Background(), q)
		if err != nil || len(facts) != 0 || !reflect.DeepEqual(tables, want) {
			t.Errorf("facts %+v, tables %+v, err %v", facts, tables, err)
		}
	})
}

func TestSQLFallbackNoLib(t *testing.T) {
	t.Parallel()
	s := New(Options{Lib: nil})
	if got := s.Analyzer(); got != "none" {
		t.Errorf("Analyzer() = %q", got)
	}
	q := codemap.Query{Text: "SELECT * FROM a CROSS JOIN b;\nCREATE INDEX t_a ON t (a DESC)", Line: 2}
	facts, tables, err := s.Analyze(context.Background(), q)
	want := []codemap.Table{{Name: "t", Line: 2, Indexes: []codemap.TableIndex{{Name: "t_a", Columns: []string{"a"}, Line: 2}}}}
	if err != nil || len(facts) != 0 || !reflect.DeepEqual(tables, want) {
		t.Errorf("facts %+v, tables %+v, err %v", facts, tables, err)
	}
}

func TestSQLAnalyzerName(t *testing.T) {
	t.Parallel()
	t.Run("nil", func(t *testing.T) {
		t.Parallel()
		if got := New(Options{}).Analyzer(); got != "none" {
			t.Errorf("Analyzer() = %q", got)
		}
	})
	t.Run("loaded", func(t *testing.T) {
		t.Parallel()
		if got := New(Options{Lib: testLazy(t)}).Analyzer(); got != "polyglot/"+polyglot.LibVersion {
			t.Errorf("Analyzer() = %q", got)
		}
	})
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		s := New(Options{Lib: polyglot.NewLazy(filepath.Join(file, "lib"))})
		if _, _, err := s.Analyze(context.Background(), codemap.Query{Text: "SELECT 1"}); err != nil {
			t.Fatal(err)
		}
		if got := s.Analyzer(); got != "none" {
			t.Errorf("Analyzer() = %q", got)
		}
	})
	t.Run("not tried", func(t *testing.T) {
		t.Parallel()
		want := "none"
		if polyglot.Embedded() {
			want = "polyglot/" + polyglot.LibVersion
		}
		if got := New(Options{Lib: polyglot.NewLazy(t.TempDir())}).Analyzer(); got != want {
			t.Errorf("Analyzer() = %q, want %q", got, want)
		}
	})
}

func TestSQLCacheHit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cache := codemap.NewDiskCache(dir, 1<<20)
	q := codemap.Query{Symbol: "a#F", File: "a.go", Line: 3, Text: "CREATE TABLE t (id int)"}
	analyze := func() ([]codemap.Fact, []codemap.Table) {
		t.Helper()
		facts, tables, err := New(Options{Cache: cache}).Analyze(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		return facts, tables
	}
	if _, tables := analyze(); len(tables) != 1 {
		t.Fatalf("tables = %+v", tables)
	}
	file := filepath.Join(dir, "sql", cacheKey(nil, "generic", q.Text)+".json")
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"facts":[{"kind":"scan","value":"t","line":0,"src":""}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	facts, tables := analyze()
	if got := factTexts(facts); !slices.Equal(got, []string{"scan t"}) || facts[0].Line != 3 || len(tables) != 0 {
		t.Errorf("a hit gives facts %q, tables %+v", got, tables)
	}
	if err := os.WriteFile(file, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if facts, tables := analyze(); len(facts) != 0 || len(tables) != 1 {
		t.Errorf("a bad file gives facts %+v, tables %+v", facts, tables)
	}
}

func TestSQLTooLarge(t *testing.T) {
	t.Parallel()
	s := New(Options{MaxBytes: 10})
	facts, tables, err := s.Analyze(context.Background(), codemap.Query{Text: "CREATE TABLE t (id int)"})
	if err != nil || len(facts) != 0 || len(tables) != 0 {
		t.Errorf("facts %+v, tables %+v, err %v", facts, tables, err)
	}
}

func TestSQLAnalyzeCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := New(Options{}).Analyze(ctx, codemap.Query{Text: "SELECT 1"}); err == nil {
		t.Error("a cancelled ctx gives no error")
	}
}

func TestInCall(t *testing.T) {
	t.Parallel()
	tests := []struct {
		expr, column string
		want         bool
	}{
		{"lower(email) = 'x'", "email", true},
		{"email = lower('X')", "email", false},
		{"CAST(id AS TEXT) = '5'", "id", true},
		{"email_lower = 1", "email", false},
		{"LOWER(EMAIL) = 'x'", "email", true},
		{"lower(email) = 'x' AND created_at > NOW()", "created_at", false},
		{"lower(u.email) = email", "email", false},
		{"id IN (1, 2)", "id", false},
		{"(id = 1 OR id = 2)", "id", false},
		{"x = 'email'", "email", false},
	}
	for _, tc := range tests {
		if got := inCall(tc.expr, tc.column); got != tc.want {
			t.Errorf("inCall(%q, %q) = %v, want %v", tc.expr, tc.column, got, tc.want)
		}
	}
}

func BenchmarkSQLAnalyze(b *testing.B) {
	lib := benchLazy(b)
	b.Run("gen-1000", func(b *testing.B) {
		dir := b.TempDir()
		paths, err := corpus.Write(dir, corpus.Spec{Lang: "sql", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
		if err != nil {
			b.Fatal(err)
		}
		part, err := New(Options{}).Index(context.Background(), dirTree(b, dir), nil, paths)
		if err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for range b.N {
			analyzeAll(b, New(Options{Lib: lib}), part.Queries)
		}
	})
}

// factTexts gives "kind value [detail] [flags] (cols)" for each fact.
func factTexts(facts []codemap.Fact) []string {
	var out []string
	for _, f := range facts {
		text := strings.TrimSpace(f.Kind + " " + f.Value + " " + f.Detail)
		if len(f.Flags) > 0 {
			text += fmt.Sprintf(" %v", f.Flags)
		}
		if len(f.Cols) > 0 {
			text += " (" + strings.Join(f.Cols, " ") + ")"
		}
		out = append(out, text)
	}
	return out
}
