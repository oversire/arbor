package codemap

import (
	"context"
	"fmt"
	"go/ast"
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
		{"cmd#RunServe", "events#Retention.Loop", 19, 1, "static", ""},
		{"cmd#RunServe", "lib#List.Add", 18, 1, "static", ""},
		{"events#Retention.Loop", "events#Retention.Run", 29, 1, "static", ""},
		{"events#Retention.Run", "store#Appender.Append", 43, 1, "interface", ""},
		{"events#Retention.Twice", "events#Retention.walk", 48, 2, "static", ""},
		{"events#Retention.walk", "events#Retention.walk", 55, 1, "static", ""},
		{".#main", "cmd#RunServe", 6, 1, "static", ""},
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
			{Kind: "db", Value: "DELETE events", Detail: "DELETE FROM events WHERE at < ?", Line: 37, Src: "static"},
			{Kind: "db", Value: "SELECT events", Detail: "select id from events", Line: 40, Src: "static"},
		}},
		{"store#SQLStore.Serve", []Fact{{Kind: "in", Value: "http.ListenAndServe", Line: 34, Src: "static"}}},
		{"store#SQLStore.Append", []Fact{{Kind: "disk", Value: "os.WriteFile", Line: 29, Src: "static"}}},
		{"store#SQLStore.Backup", []Fact{
			{Kind: "proc", Value: "exec.Command", Detail: "tar", Line: 40, Src: "static", InLoop: true},
			{Kind: "loop", Value: "store#SQLStore.mark", Line: 43, Src: "static"},
		}},
		{"events#Retention.Loop", []Fact{
			{Kind: "loop", Value: "events#Retention.Run", Line: 29, Src: "static"},
			{Kind: "wait", Value: "time.Sleep", Line: 30, Src: "static", InLoop: true},
		}},
		{"cmd#RunServe", []Fact{{Kind: "conc", Value: "go", Line: 19, Src: "static"}}},
		{"events#Retention.Twice", nil},
	}
	for _, tc := range tests {
		s, _ := part.symbol(tc.id)
		if !reflect.DeepEqual(s.Facts, tc.facts) {
			t.Errorf("%s facts = %+v, want %+v", tc.id, s.Facts, tc.facts)
		}
	}
}

func TestGoIndexerMarkFacts(t *testing.T) {
	t.Parallel()
	const fn = "func F() {\n"
	tests := []struct {
		name, imports, body, id string
		want                    []string
	}{
		{"file read", `"os"`, fn + `os.ReadFile("x")}`, "a#F", []string{"disk os.ReadFile"}},
		{"net noise", `"net"; "net/http"`, fn + `_ = http.StatusText(200); _ = net.JoinHostPort("a", "b")}`, "a#F", nil},
		{"handle func", `"net/http"`, fn + `http.HandleFunc("/x", nil)}`, "a#F", []string{"in http.HandleFunc /x"}},
		{"http get", `"net/http"`, fn + `http.Get("https://a")}`, "a#F", []string{"out http.Get https://a"}},
		{"client do", `"net/http"`, "func F(req *http.Request) {\nc := &http.Client{}\nc.Do(req)}", "a#F", []string{"out Client.Do"}},
		{"default client", `"net/http"`, "func F(req *http.Request) {\nhttp.DefaultClient.Do(req)}", "a#F", []string{"out Client.Do"}},
		{"mux", `"net/http"`, fn + "mux := http.NewServeMux()\n" + `mux.HandleFunc("/y", nil)}`, "a#F", []string{"in http.NewServeMux", "in ServeMux.HandleFunc /y"}},
		{"server", `"net/http"`, fn + `_ = &http.Server{}}`, "a#F", []string{"in http.Server"}},
		{"sleep", `"time"`, fn + `time.Sleep(1)}`, "a#F", []string{"wait time.Sleep"}},
		{"ticker reset", `"time"`, fn + "t := time.NewTicker(1)\nt.Reset(2)}", "a#F", []string{"wait time.NewTicker", "wait Ticker.Reset"}},
		{"go", ``, fn + `go F()}`, "a#F", []string{"conc go"}},
		{"make chan", ``, fn + `_ = make(chan int)}`, "a#F", []string{"conc chan"}},
		{"send and recv", ``, "func F(c chan int) {\nc <- 1\n<-c}", "a#F", []string{"conc send", "conc recv"}},
		{"select", ``, "func F(c chan int) {\nselect {\ncase <-c:\n}}", "a#F", []string{"conc select", "conc recv"}},
		{"range chan", ``, "func F(c chan int) {\nfor range c {}}", "a#F", []string{"conc range chan"}},
		{"mutex field", `"sync"`, "type S struct{ mu sync.Mutex }\nfunc (s *S) F() {\ns.mu.Lock()}", "a#S.F", []string{"conc Mutex.Lock"}},
		{"embedded mutex", `"sync"`, "type S struct{ sync.Mutex }\nfunc (s *S) F() {\ns.Lock()}", "a#S.F", []string{"conc Mutex.Lock"}},
		{"wait group", `"sync"`, fn + "var wg sync.WaitGroup\nwg.Wait()}", "a#F", []string{"conc WaitGroup.Wait"}},
		{"regexp", `"regexp"`, fn + `regexp.MustCompile("a")}`, "a#F", []string{"cpu regexp.MustCompile"}},
		{"regexp in init", `"regexp"`, "func init() {\n" + `regexp.MustCompile("a")}`, "a#init@a.go", nil},
		{"hash and sort", `"crypto/sha256"; "sort"`, fn + `sha256.Sum256(nil); sort.Slice(nil, nil)}`, "a#F", []string{"cpu sha256.Sum256", "cpu sort.Slice"}},
		{"sql chain", `"database/sql"`, "func F(db *sql.DB, cols string) {\n" + `db.Query("SELECT "+cols+" FROM runs")}`, "a#F", []string{"db SELECT runs SELECT ? FROM runs"}},
		{"exec in loop", `"os/exec"`, fn + `for i := 0; i < 2; i++ { exec.Command("git") }}`, "a#F", []string{"proc exec.Command git loop"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			part := indexSource(t, "package a\n\nimport ("+tc.imports+")\n\n"+tc.body+"\n")
			s, ok := part.symbol(tc.id)
			if !ok {
				t.Fatalf("no symbol %s in %+v", tc.id, part.Symbols)
			}
			if got := factTexts(s.Facts); !slices.Equal(got, tc.want) {
				t.Errorf("facts = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGoIndexerStdReceiver(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, src, id string
		want          []string
		call          string
	}{
		{
			"own Lock method", "type M struct{}\n\nfunc (M) Lock() {}\n\nfunc F() {\nmu := M{}\nmu.Lock()\n}\n",
			"a#F", nil, "a#M.Lock",
		},
		{
			"shadowed client", "type other struct{}\n\nfunc (other) Do(*http.Request) {}\n\n" +
				"func F(c *http.Client, req *http.Request) {\nif req != nil {\nc := other{}\nc.Do(req)\n}\n}\n",
			"a#F", nil, "a#other.Do",
		},
		{"client parameter", "func F(c *http.Client, req *http.Request) {\nc.Do(req)\n}\n", "a#F", []string{"out Client.Do"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			part := indexSource(t, "package a\n\nimport \"net/http\"\n\nvar _ http.Header\n\n"+tc.src)
			s, _ := part.symbol(tc.id)
			if got := factTexts(s.Facts); !slices.Equal(got, tc.want) {
				t.Errorf("facts = %q, want %q", got, tc.want)
			}
			if tc.call != "" && !slices.ContainsFunc(part.Calls, func(c Call) bool { return c.From == tc.id && c.To == tc.call }) {
				t.Errorf("no call to %s in %+v", tc.call, part.Calls)
			}
		})
	}
}

func TestSQLText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, expr, want string
		ok               bool
	}{
		{"constant", `"SELECT a FROM t"`, "SELECT a FROM t", true},
		{"named constant", `q`, "DELETE FROM t", true},
		{"chain", `"SELECT "+cols+" FROM runs"`, "SELECT ? FROM runs", true},
		{"sprintf", `fmt.Sprintf("SELECT %s FROM t", cols)`, "SELECT %s FROM t", true},
		{"variable", `cols`, "", false},
		{"number", `1 + 2`, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := "package a\n\nimport \"fmt\"\n\nconst q = \"DELETE FROM t\"\n\nvar _ = fmt.Sprint\n\nfunc F(cols string) any {\n\treturn " + tc.expr + "\n}\n"
			got, ok := sqlTextOf(t, src)
			if got != tc.want || ok != tc.ok {
				t.Errorf("sqlText(%s) = %q, %v; want %q, %v", tc.expr, got, ok, tc.want, tc.ok)
			}
		})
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
		value, _, ok := SQLFact(tc.in)
		if value != tc.value || ok != (tc.value != "") {
			t.Errorf("SQLFact(%q) = %q, %v; want %q", tc.in, value, ok, tc.value)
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
	dt, tf := tempTree(t, skipsAndTagsFiles())
	g := NewGoIndexer()
	if got := unitIDs(t, g, tf); !slices.Equal(got, []string{"a"}) {
		t.Errorf("units = %v", got)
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
	if _, err := g.Index(ctx, dt, files, unitIDs(t, g, files)); err == nil {
		t.Error("a cancelled context must give an error")
	}
}

func TestGoIndexerUnits(t *testing.T) {
	t.Parallel()
	_, tf := tempTree(t, skipsAndTagsFiles())
	g := NewGoIndexer()
	units, err := g.Units(context.Background(), nil, tf)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a/a.go", "a/a_linux.go", "a/a_windows.go", "a/dup_darwin.go", "a/dup_linux.go", "a/either.go", "a/ignore.go", "a/tag.go"}
	if len(units) != 1 || units[0].ID != "a" || !slices.Equal(units[0].Files, want) || units[0].Key != "" {
		t.Errorf("units = %+v", units)
	}
	tests := []struct {
		files []TreeFile
		owns  bool
	}{
		{tf, true},
		{[]TreeFile{{Path: "vendor/v/v.go"}, {Path: "go.mod"}, {Path: "a/x.py"}}, false},
		{[]TreeFile{{Path: "main.go"}}, true},
		{nil, false},
	}
	for _, tc := range tests {
		if got := g.Owns(tc.files); got != tc.owns {
			t.Errorf("Owns(%v) = %v, want %v", tc.files, got, tc.owns)
		}
	}
	for p, want := range map[string]bool{"go.mod": true, "sub/go.mod": true, "go.work": false, "a/a.go": false} {
		if g.Global(p) != want {
			t.Errorf("Global(%q) = %v", p, !want)
		}
	}
	if g.Lang() != "go" || g.Version() != GoIndexerVersion {
		t.Errorf("lang %q version %d", g.Lang(), g.Version())
	}
}

func TestGoQueries(t *testing.T) {
	t.Parallel()
	const loop = `package a

import "database/sql"

func F(db *sql.DB, id string) {
	for i := 0; i < 3; i++ {
		db.Exec("UPDATE t SET x = 1")
	}
	db.Query("SELECT a FROM t WHERE id = " + id)
}
`
	index := func(t *testing.T, files map[string]string) *Part {
		t.Helper()
		dt, tf := tempTree(t, files)
		part, err := NewGoIndexer().Index(context.Background(), dt, tf, []string{"a"})
		if err != nil {
			t.Fatal(err)
		}
		return part
	}
	t.Run("loop and chain", func(t *testing.T) {
		t.Parallel()
		part := index(t, map[string]string{"go.mod": "module example.com/t\n", "a/a.go": loop})
		want := []Query{
			{Symbol: "a#F", File: "a/a.go", Line: 7, Text: "UPDATE t SET x = 1", InLoop: true},
			{Symbol: "a#F", File: "a/a.go", Line: 9, Text: "SELECT a FROM t WHERE id = ?"},
		}
		if !reflect.DeepEqual(part.Queries, want) {
			t.Errorf("queries = %+v", part.Queries)
		}
		sym, _ := part.symbol("a#F")
		if got := factTexts(sym.Facts); !slices.Equal(got, []string{"db UPDATE t UPDATE t SET x = 1 loop", "db SELECT t SELECT a FROM t WHERE id = ?"}) {
			t.Errorf("facts = %q", got)
		}
	})
	dialects := []struct {
		name, gomod, imp, want string
	}{
		{"driver import", "module example.com/t\n", `_ "github.com/jackc/pgx/v5/stdlib"`, "postgresql"},
		{"module require", "module example.com/t\n\nrequire (\n\tmodernc.org/sqlite v1.30.0 // indirect\n)\n", "", "sqlite"},
		{"two families", "module example.com/t\n\nrequire github.com/lib/pq v1.10.0\nrequire github.com/go-sql-driver/mysql v1.8.0\n", "", ""},
		{"import wins", "module example.com/t\n\nrequire modernc.org/sqlite v1.30.0\n", `_ "github.com/go-sql-driver/mysql"`, "mysql"},
	}
	for _, tc := range dialects {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := strings.Replace(loop, `import "database/sql"`, "import (\n\t\"database/sql\"\n\t"+tc.imp+"\n)", 1)
			part := index(t, map[string]string{"go.mod": tc.gomod, "a/a.go": src})
			if len(part.Queries) != 2 || part.Queries[0].Dialect != tc.want || part.Queries[1].Dialect != tc.want {
				t.Errorf("queries = %+v, want dialect %q", part.Queries, tc.want)
			}
		})
	}
}

func TestParseGoMod(t *testing.T) {
	t.Parallel()
	src := `module "example.com/m" // the module

require example.com/one v1.0.0
require (
	example.com/two v1.0.0 // indirect
	"example.com/three" v0.1.0
)

replace example.com/old => ./old
replace (
	example.com/far => ../far
	example.com/remote => example.com/fork v1.0.0
)
`
	mod := parseGoMod([]byte(src))
	if mod.name != "example.com/m" {
		t.Errorf("name = %q", mod.name)
	}
	if !slices.Equal(mod.requires, []string{"example.com/one", "example.com/two", "example.com/three"}) {
		t.Errorf("requires = %q", mod.requires)
	}
	if want := map[string]string{"example.com/old": "./old", "example.com/far": "../far"}; !reflect.DeepEqual(mod.reps, want) {
		t.Errorf("replaces = %v", mod.reps)
	}
}

func TestDriverDialect(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"github.com/jackc/pgx/v5": "postgresql", "github.com/jackc/pgx/v4/stdlib": "postgresql", "github.com/lib/pq": "postgresql",
		"github.com/mattn/go-sqlite3": "sqlite", "modernc.org/sqlite": "sqlite", "github.com/ncruces/go-sqlite3/driver": "sqlite",
		"github.com/go-sql-driver/mysql": "mysql", "github.com/lib/pqx": "", "database/sql": "",
	}
	for p, want := range tests {
		if got := driverDialect(p); got != want {
			t.Errorf("driverDialect(%q) = %q, want %q", p, got, want)
		}
	}
}

func (p *Part) symbol(id string) (Symbol, bool) {
	for _, s := range p.Symbols {
		if s.ID == id {
			return s, true
		}
	}
	return Symbol{}, false
}

func TestGoEntriesHTTP(t *testing.T) {
	t.Parallel()
	src := `package a

import "net/http"

type S struct{}

func (s *S) create(w http.ResponseWriter, r *http.Request) {}

type H struct{}

func (H) ServeHTTP(w http.ResponseWriter, r *http.Request) {}

func f(w http.ResponseWriter, r *http.Request) {}

func Routes(s *S) {
	http.HandleFunc("POST /orders", s.create)
	mux := http.NewServeMux()
	h := H{}
	mux.Handle("/x", h)
	mux.HandleFunc("GET /lit", func(w http.ResponseWriter, r *http.Request) {})
	http.Handle("/f", http.HandlerFunc(f))
}
`
	part := indexSource(t, src)
	var got []string
	for _, e := range part.Entries {
		got = append(got, fmt.Sprintf("%s %s|%s %s %s:%d", e.Kind, e.Method, e.Route, e.Symbol, e.File, e.Line))
	}
	want := []string{
		"http POST|/orders a#S.create a/a.go:16",
		"http |/x a#H.ServeHTTP a/a.go:19",
		"http GET|/lit a#Routes a/a.go:20",
		"http |/f a#f a/a.go:21",
	}
	if !slices.Equal(got, want) {
		t.Errorf("entries =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	dt, tf := tempTree(t, map[string]string{"go.mod": "module example.com/t\n", "a/a.go": "package a\n", "a/a_test.go": strings.Replace(src, "func Routes", "func helperRoutes", 1)})
	testPart, err := NewGoIndexer().Index(context.Background(), dt, tf, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(testPart.Entries) != 0 {
		t.Errorf("a test file gives entries %+v", testPart.Entries)
	}
}

func TestGoEntryMain(t *testing.T) {
	t.Parallel()
	part := indexSource(t, "package main\n\n// main starts.\nfunc main() {}\n")
	if len(part.Entries) != 1 || part.Entries[0] != (Entry{Symbol: "a#main", Kind: "main", File: "a/a.go", Line: 4}) {
		t.Errorf("entries = %+v", part.Entries)
	}
	if part := indexSource(t, "package a\n\nfunc main() {}\n"); len(part.Entries) != 0 {
		t.Errorf("a main of another package gives %+v", part.Entries)
	}
}

func TestGoNoTimeoutFlag(t *testing.T) {
	t.Parallel()
	src := `package a

import (
	"net/http"
	"time"
)

type T struct{ c *http.Client }

func F(req *http.Request, t T) {
	http.Get("u")
	http.DefaultClient.Do(req)
	c := &http.Client{}
	c.Get("u")
	d := &http.Client{Timeout: time.Second}
	d.Head("u")
	t.c.PostForm("u", nil)
}
`
	s, _ := indexSource(t, src).symbol("a#F")
	var got []string
	for _, f := range s.Facts {
		if f.Kind == "out" {
			got = append(got, fmt.Sprintf("%d %s %v", f.Line, f.Value, f.Flags))
		}
	}
	want := []string{
		"11 http.Get [no-timeout]", "12 Client.Do [no-timeout]", "14 Client.Get [no-timeout]", "16 Client.Head []", "17 Client.PostForm []",
	}
	if !slices.Equal(got, want) {
		t.Errorf("out facts = %v, want %v", got, want)
	}
}

func TestGoNoLimitFlag(t *testing.T) {
	t.Parallel()
	src := `package a

type G struct{}

func (G) SetLimit(n int) {}

func Free(xs []int) {
	for range xs {
		go func() {}()
	}
	go func() {}()
}

func Sent(xs []int, ch chan int) {
	ch <- 1
	for range xs {
		go func() {}()
	}
}

func Limited(xs []int, g G) {
	g.SetLimit(4)
	for range xs {
		go func() {}()
	}
}
`
	part := indexSource(t, src)
	flagsOf := func(id string) []string {
		s, _ := part.symbol(id)
		var out []string
		for _, f := range s.Facts {
			if f.Kind == "conc" && f.Value == "go" {
				out = append(out, fmt.Sprintf("%d %v %v", f.Line, f.InLoop, f.Flags))
			}
		}
		return out
	}
	for id, want := range map[string][]string{
		"a#Free":    {"9 true [no-limit]", "11 false []"},
		"a#Sent":    {"17 true []"},
		"a#Limited": {"24 true []"},
	} {
		if got := flagsOf(id); !slices.Equal(got, want) {
			t.Errorf("%s go facts = %v, want %v", id, got, want)
		}
	}
}

// tempTree writes the files into a temporary folder and gives a DirTree of it.
func tempTree(t *testing.T, files map[string]string) (*DirTree, []TreeFile) {
	t.Helper()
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
	t.Cleanup(func() { dt.Close() })
	return dt, tf
}

// indexSource indexes one Go file a/a.go of the module example.com/t.
func indexSource(t *testing.T, src string) *Part {
	t.Helper()
	dt, tf := tempTree(t, map[string]string{"go.mod": "module example.com/t\n", "a/a.go": src})
	part, err := NewGoIndexer().Index(context.Background(), dt, tf, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(part.Errors) > 0 {
		t.Fatalf("parse errors: %+v", part.Errors)
	}
	return part
}

// sqlTextOf checks a/a.go and gives sqlText of the result of the return statement of F.
func sqlTextOf(t *testing.T, src string) (string, bool) {
	t.Helper()
	dt, tf := tempTree(t, map[string]string{"go.mod": "module example.com/t\n", "a/a.go": src})
	r := NewGoIndexer().newRun(context.Background(), dt, tf)
	files := r.dirFiles("a", false)
	u := r.newUnit("a", "example.com/t/a", false, files, nil)
	var ret *ast.ReturnStmt
	ast.Inspect(files[0].ast, func(n ast.Node) bool {
		if x, ok := n.(*ast.ReturnStmt); ok {
			ret = x
		}
		return ret == nil
	})
	if ret == nil {
		t.Fatal("no return statement")
	}
	return u.sqlText(ret.Results[0])
}

// factTexts gives "kind value [detail] [loop]" for each fact.
func factTexts(facts []Fact) []string {
	var out []string
	for _, f := range facts {
		text := f.Kind + " " + f.Value
		if f.Detail != "" {
			text += " " + f.Detail
		}
		if f.InLoop {
			text += " loop"
		}
		out = append(out, text)
	}
	return out
}

func samplePart(t *testing.T) *Part {
	t.Helper()
	dt := sampleDirTree(t)
	g := NewGoIndexer()
	files, _ := dt.Files(context.Background())
	part, err := g.Index(context.Background(), dt, files, unitIDs(t, g, files))
	if err != nil {
		t.Fatal(err)
	}
	return part
}

// skipsAndTagsFiles has Go files in skipped folders and files with build tags.
func skipsAndTagsFiles() map[string]string {
	return map[string]string{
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
}

func unitIDs(t *testing.T, g *GoIndexer, files []TreeFile) []string {
	t.Helper()
	units, err := g.Units(context.Background(), nil, files)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(units))
	for i, u := range units {
		ids[i] = u.ID
	}
	return ids
}
