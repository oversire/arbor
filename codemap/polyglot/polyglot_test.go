package polyglot

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

// examples are the queries of the scanner spike (scanspike explain).
var examples = []struct{ name, dialect, sql string }{
	{"inner-join", "postgresql", "SELECT o.id, c.name FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.total > 10"},
	{"left-join", "postgresql", "SELECT o.id FROM orders o LEFT JOIN customers c ON c.id = o.customer_id"},
	{"cross-join", "postgresql", "SELECT a.x, b.y FROM a CROSS JOIN b"},
	{"comma-join", "postgresql", "SELECT a.x FROM a, b WHERE a.id = b.id"},
	{"comma-join-no-pred", "postgresql", "SELECT a.x FROM a, b"},
	{"join-no-on", "postgresql", "SELECT a.x FROM a JOIN b ON 1 = 1"},
	{"fn-on-filter", "postgresql", "SELECT id FROM users WHERE lower(email) = 'x' AND created_at > now() - interval '1 day'"},
	{"cast-on-filter", "postgresql", "SELECT id FROM users WHERE CAST(id AS text) = '5' AND name LIKE '%x'"},
	{"plain-filter", "postgresql", "SELECT id FROM users WHERE email = 'x'"},
	{"no-filter-scan", "postgresql", "SELECT id, name FROM big_table"},
	{"star", "postgresql", "SELECT * FROM users"},
	{"qualified-star", "postgresql", "SELECT u.*, o.id FROM users u JOIN orders o ON o.uid = u.id"},
	{"distinct-order", "postgresql", "SELECT DISTINCT name FROM users ORDER BY name"},
	{"group-having", "postgresql", "SELECT dept, count(*) FROM emp GROUP BY dept HAVING count(*) > 2"},
	{"union", "postgresql", "SELECT a FROM t UNION SELECT a FROM u"},
	{"union-all", "postgresql", "SELECT a FROM t UNION ALL SELECT a FROM u"},
	{"window", "postgresql", "SELECT a, row_number() OVER (PARTITION BY b ORDER BY c) AS rn FROM t"},
	{"cte-subquery", "snowflake", "WITH x AS (SELECT id FROM t WHERE id > 1) SELECT x.id FROM x WHERE x.id IN (SELECT id FROM u)"},
	{"create-table", "postgresql", "CREATE TABLE t (id int PRIMARY KEY, name text)"},
	{"create-index", "postgresql", "CREATE UNIQUE INDEX idx_t_name ON t (name)"},
	{"insert", "sqlite", "INSERT INTO t (a, b) VALUES (?, ?)"},
	{"qualify-snowflake", "snowflake", "SELECT id FROM t QUALIFY row_number() OVER (PARTITION BY id ORDER BY ts DESC) = 1"},
}

func TestLoadExtractsAndReuses(t *testing.T) {
	t.Parallel()
	testLib(t)
	dir := t.TempDir()
	l, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Version() != LibVersion {
		t.Fatalf("version %q, want %q", l.Version(), LibVersion)
	}
	first := entries(t, dir)
	if len(first) != 1 {
		t.Fatalf("files after the first load: %v, want one", first)
	}
	info, err := os.Stat(filepath.Join(dir, first[0]))
	if err != nil {
		t.Fatal(err)
	}
	l2, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if got := entries(t, dir); len(got) != 1 || got[0] != first[0] {
		t.Fatalf("files after the second load: %v, want %v", got, first)
	}
	info2, err := os.Stat(filepath.Join(dir, first[0]))
	if err != nil {
		t.Fatal(err)
	}
	if !info2.ModTime().Equal(info.ModTime()) {
		t.Fatal("the second load wrote the file again")
	}
}

func TestLoadReplacesBadFile(t *testing.T) {
	t.Parallel()
	testLib(t)
	dir := t.TempDir()
	base, _ := platformDir()
	sum, err := libFS.ReadFile(base + "/polyglot.sha256")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libPath(dir, strings.TrimSpace(string(sum))), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := l.Parse(context.Background(), "SELECT 1", "generic"); err != nil {
		t.Fatal(err)
	}
}

func TestExtractChecksum(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte("not a library")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	_, err := extract(buf.Bytes(), strings.Repeat("0", 64), dir)
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err %v, want ErrChecksum", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("files %v, want none", got)
	}
}

func TestLoadVersionMismatch(t *testing.T) {
	t.Parallel()
	testLib(t)
	dir := t.TempDir()
	l, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, err = load(filepath.Join(dir, entries(t, dir)[0]), "0.0.0")
	if !errors.Is(err, ErrVersion) {
		t.Fatalf("err %v, want ErrVersion", err)
	}
}

func TestLoadNotEmbedded(t *testing.T) {
	t.Parallel()
	if _, ok := platformDir(); !ok {
		t.Skip("no library on this platform")
	}
	_, err := loadFS(context.Background(), fstest.MapFS{}, t.TempDir())
	if !errors.Is(err, ErrNotEmbedded) {
		t.Fatalf("err %v, want ErrNotEmbedded", err)
	}
}

func TestLoadCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := filepath.Join(t.TempDir(), "lib")
	if _, err := Load(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the cancelled load made %s", dir)
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	ctx := context.Background()
	for _, tc := range []struct{ sql, key string }{
		{"CREATE TABLE t (id int)", "create_table"},
		{"CREATE UNIQUE INDEX i ON t (id)", "create_index"},
		{"INSERT INTO t VALUES (1)", "insert"},
		{"SELECT * FROM a CROSS JOIN b", "select"},
	} {
		raw, err := l.Parse(ctx, tc.sql, "postgresql")
		if err != nil {
			t.Fatalf("%s: %v", tc.sql, err)
		}
		stmts := statements(t, raw)
		if len(stmts) != 1 || stmts[0][tc.key] == nil {
			t.Fatalf("%s: want one %q statement, got %s", tc.sql, tc.key, raw)
		}
	}
	raw, err := l.Parse(ctx, "SELECT * FROM a CROSS JOIN b", "postgresql")
	if err != nil {
		t.Fatal(err)
	}
	var sel struct {
		Joins []struct {
			Kind string `json:"kind"`
		} `json:"joins"`
	}
	if err := json.Unmarshal(statements(t, raw)[0]["select"], &sel); err != nil {
		t.Fatal(err)
	}
	if len(sel.Joins) != 1 || sel.Joins[0].Kind != "Cross" {
		t.Fatalf("joins %+v, want one of kind Cross", sel.Joins)
	}
}

func TestParseError(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	if _, err := l.Parse(context.Background(), "SELECT FROM WHERE", "postgresql"); !errors.Is(err, ErrParse) {
		t.Fatalf("err %v, want ErrParse", err)
	}
}

func TestAnalyze(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	ctx := context.Background()
	analyze := func(sql string) map[string]json.RawMessage {
		t.Helper()
		raw, err := l.Analyze(ctx, sql, "postgresql")
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	nonEmpty := func(m map[string]json.RawMessage, key string) {
		t.Helper()
		var list []json.RawMessage
		if err := json.Unmarshal(m[key], &list); err != nil || len(list) == 0 {
			t.Fatalf("%s is empty: %s (%v)", key, m[key], err)
		}
	}
	nonEmpty(analyze("SELECT id FROM users WHERE lower(email) = 'x'"), "columnUses")
	nonEmpty(analyze("SELECT a FROM t UNION SELECT a FROM u"), "setOperations")
	nonEmpty(analyze("SELECT * FROM users"), "starProjections")

	var base []struct {
		Name string `json:"name"`
	}
	m := analyze("WITH x AS (SELECT id FROM inner_t) SELECT id FROM x")
	if err := json.Unmarshal(m["baseTables"], &base); err != nil {
		t.Fatal(err)
	}
	if len(base) != 1 || base[0].Name != "inner_t" {
		t.Fatalf("baseTables %s, want inner_t", m["baseTables"])
	}
}

func TestAnalyzeBadDialect(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	// Parse checks the dialect name (status 5). Analyze reads it from the options JSON (status 6).
	_, err := l.Parse(context.Background(), "SELECT 1", "nope")
	if !errors.Is(err, ErrCall) || !strings.Contains(err.Error(), "status 5") {
		t.Fatalf("Parse: err %v, want ErrCall with status 5", err)
	}
	_, err = l.Analyze(context.Background(), "SELECT 1", "nope")
	if !errors.Is(err, ErrCall) || !strings.Contains(err.Error(), "status 6") {
		t.Fatalf("Analyze: err %v, want ErrCall with status 6", err)
	}
}

func TestDialects(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	for _, d := range []string{"generic", "postgresql", "mysql", "sqlite", "snowflake", "bigquery", "duckdb", "redshift", "databricks"} {
		if _, err := l.Parse(context.Background(), "SELECT 1", d); err != nil {
			t.Errorf("%s: %v", d, err)
		}
	}
}

func TestAnalyzeDDL(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	_, err := l.Analyze(context.Background(), "CREATE TABLE t (id int)", "postgresql")
	if !errors.Is(err, ErrParse) || !strings.Contains(err.Error(), "requires a SELECT") {
		t.Fatalf("err %v, want ErrParse with \"requires a SELECT\"", err)
	}
}

func TestLazy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	z := NewLazy(t.TempDir())
	if v, tried := z.State(); v != "" || tried {
		t.Fatalf("State() = %q, %v before the first call", v, tried)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := z.Lib(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if _, tried := z.State(); tried {
		t.Fatal("a ctx error was kept")
	}

	// A folder below a file cannot be made, or this build has no library: both errors are kept.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bad := NewLazy(filepath.Join(file, "lib"))
	_, err1 := bad.Lib(ctx)
	_, err2 := bad.Lib(ctx)
	if err1 == nil || err1 != err2 {
		t.Fatalf("errors %v and %v, want one kept error", err1, err2)
	}
	if _, tried := bad.State(); !tried {
		t.Fatal("a load error was not kept")
	}
	if err := bad.Close(); err != nil {
		t.Fatal(err)
	}

	testLib(t)
	libs := make([]*Lib, 8)
	var wg sync.WaitGroup
	for i := range libs {
		wg.Go(func() {
			l, err := z.Lib(ctx)
			if err != nil {
				t.Error(err)
			}
			libs[i] = l
		})
	}
	wg.Wait()
	for _, l := range libs {
		if l == nil || l != libs[0] {
			t.Fatal("the goroutines got different libraries")
		}
	}
	if v, tried := z.State(); v != LibVersion || !tried {
		t.Fatalf("State() = %q, %v, want %q, true", v, tried, LibVersion)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLibParallel(t *testing.T) {
	t.Parallel()
	l := testLib(t)
	ctx := context.Background()
	run := func() [][]byte {
		out := make([][]byte, len(examples))
		for i, e := range examples {
			b, err := l.Analyze(ctx, e.sql, e.dialect)
			if err != nil {
				b = []byte(err.Error())
			}
			out[i] = b
		}
		return out
	}
	want := run()
	got := make([][][]byte, 8)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() { got[i] = run() })
	}
	wg.Wait()
	for g := range got {
		for i, e := range examples {
			if !bytes.Equal(got[g][i], want[i]) {
				t.Fatalf("goroutine %d, %s: the result differs", g, e.name)
			}
		}
	}
}

func TestEmbedded(t *testing.T) {
	t.Parallel()
	testLib(t)
	if !Embedded() {
		t.Fatal("Embedded() is false, but the library loads")
	}
}

// testLib loads the library into a new folder. With no library it skips, or fails when ARBOR_REQUIRE_POLYGLOT=1.
func testLib(t *testing.T) *Lib {
	t.Helper()
	l, err := Load(context.Background(), t.TempDir())
	if errors.Is(err, ErrNotEmbedded) || errors.Is(err, ErrUnsupported) {
		if os.Getenv("ARBOR_REQUIRE_POLYGLOT") == "1" {
			t.Fatalf("ARBOR_REQUIRE_POLYGLOT=1: %v", err)
		}
		t.Skipf("no polyglot library: %v (run scripts/polyglot.sh build)", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() }) // the test is done; a close error changes nothing
	return l
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(des))
	for _, de := range des {
		names = append(names, de.Name())
	}
	return names
}

// statements decodes a parse result: one object for each statement, with the kind as the key.
func statements(t *testing.T, raw []byte) []map[string]json.RawMessage {
	t.Helper()
	var out []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}
