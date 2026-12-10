package codemap

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestGoIndexerSymbols(t *testing.T) {
	t.Parallel()
	part := samplePart(t)
	tests := []struct {
		id        string
		kind      string
		lines     [2]int
		signature string
		purpose   string
		exported  bool
	}{
		{".#main", "func", [2]int{5, 7}, "func main()", "", false},
		{"events#NewRetention", "func", [2]int{22, 24}, "func NewRetention(a store.Appender, db *sql.DB, keep time.Duration) *Retention", "NewRetention makes a Retention that keeps rows for the keep window.", true},
		{"events#Retention", "type", [2]int{15, 19}, "type Retention struct", "Retention deletes old events.", true},
		{"events#Retention.Run", "method", [2]int{36, 44}, "func (r *Retention) Run(ctx context.Context) error", "Run deletes events older than the keep window.", true},
		{"events#Retention.walk", "method", [2]int{51, 56}, "func (r *Retention) walk(n int) int", "", false},
		{"events#init@retention.go", "func", [2]int{58, 58}, "func init()", "", false},
		{"events#init@retention.go.2", "func", [2]int{60, 60}, "func init()", "", false},
		{"events#_test:TestExported", "func", [2]int{10, 12}, "func TestExported(t *testing.T)", "", true},
		{"events#TestRetentionKeepsNew", "func", [2]int{16, 21}, "func TestRetentionKeepsNew(t *testing.T)", "", true},
		{"lib#List", "type", [2]int{4, 4}, "type List[T any] struct", "List holds items.", true},
		{"lib#List.Add", "method", [2]int{7, 7}, "func (l *List[T]) Add(x T)", "Add appends x.", true},
		{"store#Appender", "type", [2]int{14, 17}, "type Appender interface", "Appender adds one row.", true},
		{"store#Appender.Append", "method", [2]int{16, 16}, "Append(ctx context.Context, e Event) error", "Append adds e.", true},
		{"store#Version", "func", [2]int{6, 6}, "func Version() string", "Version is the generated version.", true},
	}
	for _, tc := range tests {
		s, ok := part.symbol(tc.id)
		if !ok {
			t.Errorf("no symbol %s", tc.id)
			continue
		}
		if s.Kind != tc.kind || s.Lines != tc.lines || s.Signature != tc.signature || s.Purpose != tc.purpose || s.Exported != tc.exported {
			t.Errorf("%s = %s %v %q %q %v", tc.id, s.Kind, s.Lines, s.Signature, s.Purpose, s.Exported)
		}
		if s.Hash == "" || len(s.Hash) != 16 || s.Section != "" || s.TestCount != 0 || s.Tests != nil {
			t.Errorf("%s: hash %q, section %q, tests %v", tc.id, s.Hash, s.Section, s.Tests)
		}
	}
	flags := []struct {
		id                    string
		test, abstract, iface bool
		recv                  string
		methods               []string
	}{
		{"events#_test:TestExported", true, false, false, "", nil},
		{"store#Appender.Append", false, true, false, "Appender", nil},
		{"store#Appender", false, false, true, "", []string{"Append"}},
		{"store#SQLStore", false, false, false, "", []string{"Append", "Backup", "Serve", "mark"}},
		{"lib#List", false, false, false, "", []string{"Add", "Len"}},
		{"events#Retention.Run", false, false, false, "Retention", nil},
	}
	for _, tc := range flags {
		s, _ := part.symbol(tc.id)
		if s.Test != tc.test || s.Abstract != tc.abstract || s.Interface != tc.iface || s.Recv != tc.recv || !slices.Equal(s.Methods, tc.methods) {
			t.Errorf("%s: test %v abstract %v interface %v recv %q methods %v", tc.id, s.Test, s.Abstract, s.Interface, s.Recv, s.Methods)
		}
	}
}

func TestGoIndexerHashIgnoresMove(t *testing.T) {
	t.Parallel()
	part := samplePart(t)
	a, _ := part.symbol("events#init@retention.go")
	b, _ := part.symbol("events#init@retention.go.2")
	if a.Hash != b.Hash {
		t.Error("two equal declarations must have equal hashes")
	}
	run, _ := part.symbol("events#Retention.Run")
	walk, _ := part.symbol("events#Retention.walk")
	if run.Hash == walk.Hash {
		t.Error("different declarations must have different hashes")
	}
}

func TestGoIndexerCalls(t *testing.T) {
	t.Parallel()
	part := samplePart(t)
	want := []Call{
		{"cmd#RunServe", "events#Retention.Loop", 19, 1, "static"},
		{"cmd#RunServe", "lib#List.Add", 18, 1, "static"},
		{"events#Retention.Loop", "events#Retention.Run", 29, 1, "static"},
		{"events#Retention.Run", "store#Appender.Append", 43, 1, "interface"},
		{"events#Retention.Twice", "events#Retention.walk", 48, 2, "static"},
		{"events#Retention.walk", "events#Retention.walk", 55, 1, "static"},
		{".#main", "cmd#RunServe", 6, 1, "static"},
	}
	for _, w := range want {
		if !slices.Contains(part.Calls, w) {
			t.Errorf("missing call %+v", w)
		}
	}
	for _, c := range part.Calls {
		if c.Via == "impl" {
			t.Errorf("the indexer must not add impl edges: %+v", c)
		}
		dir, _, _ := strings.Cut(c.To, "#")
		if !slices.Contains([]string{".", "cmd", "events", "lib", "store"}, dir) {
			t.Errorf("edge to a package outside the repo: %+v", c)
		}
	}
}

func TestGoIndexerImplEdge(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	want := Call{From: "store#Appender.Append", To: "store#SQLStore.Append", Count: 1, Via: "impl"}
	if got := ix.Callees("store#Appender.Append"); !slices.Contains(got, want) {
		t.Errorf("callees = %+v", got)
	}
}

func TestGoIndexerFacts(t *testing.T) {
	t.Parallel()
	part := samplePart(t)
	tests := []struct {
		id    string
		facts []Fact
	}{
		{"events#Retention.Run", []Fact{
			{"db", "DELETE events", "DELETE FROM events WHERE at < ?", 37, "static"},
			{"db", "SELECT events", "select id from events", 40, "static"},
		}},
		{"store#SQLStore.Serve", []Fact{{"net", "http.ListenAndServe", "", 34, "static"}}},
		{"store#SQLStore.Append", []Fact{{"disk", "os.WriteFile", "", 29, "static"}}},
		{"store#SQLStore.Backup", []Fact{
			{"proc", "exec.Command", "", 40, "static"},
			{"loop", "store#SQLStore.mark", "", 43, "static"},
		}},
		{"events#Retention.Loop", []Fact{{"loop", "events#Retention.Run", "", 29, "static"}}},
		{"events#Retention.Twice", nil},
	}
	for _, tc := range tests {
		s, _ := part.symbol(tc.id)
		if !reflect.DeepEqual(s.Facts, tc.facts) {
			t.Errorf("%s facts = %+v, want %+v", tc.id, s.Facts, tc.facts)
		}
	}
}

func TestSQLFact(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, value string }{
		{"SELECT a FROM  users WHERE x", "SELECT users"},
		{"insert or replace into `kv`(a, b) values (?, ?)", "INSERT kv"},
		{"UPDATE jobs SET x = 1", "UPDATE jobs"},
		{"CREATE TABLE IF NOT EXISTS events (id int)", "CREATE events"},
		{"DROP TABLE old;", "DROP old"},
		{"PRAGMA foreign_keys = ON", "PRAGMA"},
		{"WITH x AS (SELECT 1) SELECT * FROM x", "WITH"},
		{"hello world", ""},
		{"", ""},
	}
	for _, tc := range tests {
		value, _, ok := sqlFact(tc.in)
		if value != tc.value || ok != (tc.value != "") {
			t.Errorf("sqlFact(%q) = %q, %v; want %q", tc.in, value, ok, tc.value)
		}
	}
}

func TestGoIndexerParseError(t *testing.T) {
	t.Parallel()
	part := samplePart(t)
	want := []IndexError{{File: "broken/broken.go", Line: 3, Message: "expected ')', found '{'"}}
	if !reflect.DeepEqual(part.Errors, want) {
		t.Errorf("errors = %+v", part.Errors)
	}
	for _, s := range part.Symbols {
		if s.File == "broken/broken.go" {
			t.Errorf("symbol in a file with a parse error: %s", s.ID)
		}
	}
	if len(part.Symbols) < 20 {
		t.Errorf("the other files must have symbols, got %d", len(part.Symbols))
	}
}

func TestGoIndexerSkipsAndTags(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"go.mod":            "module example.com/t\n",
		"a/a.go":            "package a\n\nfunc A() {}\n",
		"a/a_windows.go":    "package a\n\nfunc W() {}\n",
		"a/a_linux.go":      "package a\n\nfunc L() {}\n",
		"a/tag.go":          "//go:build windows\n\npackage a\n\nfunc T() {}\n",
		"a/either.go":       "//go:build darwin || linux\n\npackage a\n\nfunc E() {}\n",
		"a/dup_darwin.go":   "package a\n\nfunc D() {}\n",
		"a/dup_linux.go":    "package a\n\nfunc D() {}\n",
		"vendor/v/v.go":     "package v\n\nfunc V() {}\n",
		"a/testdata/x/x.go": "package x\n\nfunc X() {}\n",
		".hidden/h.go":      "package h\n\nfunc H() {}\n",
		"_skip/s.go":        "package s\n\nfunc S() {}\n",
		"a/ignore.go":       "//go:build ignore\n\npackage main\n\nfunc main() {}\n",
	}
	dir := t.TempDir()
	var tf []TreeFile
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		tf = append(tf, TreeFile{Path: p, Hash: BlobHash([]byte(c)), Size: int64(len(c))})
	}
	dt, err := NewDirTree(dir, tf)
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	g := NewGoIndexer()
	if got := g.Dirs(tf); !slices.Equal(got, []string{"a"}) {
		t.Errorf("dirs = %v", got)
	}
	part, err := g.Index(context.Background(), dt, tf, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range part.Symbols {
		ids = append(ids, path.Base(s.ID))
	}
	slices.Sort(ids)
	if want := []string{"a#A", "a#D", "a#E", "a#L"}; !slices.Equal(ids, want) {
		for i := range ids {
			ids[i] = strings.TrimPrefix(ids[i], "a#")
		}
		t.Errorf("symbols = %v", ids)
	}
}

func TestGoIndexerCancelled(t *testing.T) {
	t.Parallel()
	dt := sampleDirTree(t)
	files, _ := dt.Files(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := NewGoIndexer()
	if _, err := g.Index(ctx, dt, files, g.Dirs(files)); err == nil {
		t.Error("a cancelled context must give an error")
	}
}

func samplePart(t *testing.T) *Part {
	t.Helper()
	dt := sampleDirTree(t)
	g := NewGoIndexer()
	files, _ := dt.Files(context.Background())
	part, err := g.Index(context.Background(), dt, files, g.Dirs(files))
	if err != nil {
		t.Fatal(err)
	}
	return part
}

func (p *Part) symbol(id string) (Symbol, bool) {
	for _, s := range p.Symbols {
		if s.ID == id {
			return s, true
		}
	}
	return Symbol{}, false
}
