package codemap

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestScanRules(t *testing.T) {
	t.Parallel()
	empty := marksIndex()
	model := func(readers int, facts ...Fact) *Index {
		syms, calls := readersOf("m#V", readers)
		return withCalls(marksIndex(append(syms, fn("m#V", "m/v.sql", facts...))...), calls)
	}
	tests := []struct {
		rule, name string
		head, base *Index
		diff       bool
		want       string
	}{
		{"sql-in-loop", "direct", marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, inLoop))), empty, false, "sql-in-loop"},
		{"sql-in-loop", "no loop", marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3))), empty, false, ""},
		{"sql-in-loop", "3 edges down", loopChain(3, fact("db", "SELECT t", 3)), empty, false, "sql-in-loop"},
		{"sql-in-loop", "5 levels down", loopChain(5, fact("db", "SELECT t", 3)), empty, false, ""},
		{"out-in-loop", "match", marksIndex(fn("a#S", "a/s.go", fact("out", "http.Get", 3, inLoop))), empty, false, "out-in-loop"},
		{"out-in-loop", "no loop", marksIndex(fn("a#S", "a/s.go", fact("out", "http.Get", 3))), empty, false, ""},
		{"file-in-loop", "match", marksIndex(fn("a#S", "a/s.go", fact("disk", "os.ReadFile", 3, inLoop))), empty, false, "file-in-loop"},
		{"file-in-loop", "no loop", marksIndex(fn("a#S", "a/s.go", fact("disk", "os.ReadFile", 3))), empty, false, ""},
		{"exe-in-loop", "match", marksIndex(fn("a#S", "a/s.go", fact("proc", "exec.Command", 3, inLoop))), empty, false, "exe-in-loop"},
		{"exe-in-loop", "no loop", marksIndex(fn("a#S", "a/s.go", fact("proc", "exec.Command", 3))), empty, false, ""},
		{"go-in-loop-no-limit", "match", marksIndex(fn("a#S", "a/s.go", fact("conc", "go", 3, inLoop, flags("no-limit")))), empty, false, "go-in-loop-no-limit"},
		{"go-in-loop-no-limit", "limited", marksIndex(fn("a#S", "a/s.go", fact("conc", "go", 3, inLoop))), empty, false, ""},
		{
			"incremental-filter-removed", "match",
			marksIndex(fn("m#V", "m/v.sql", fact("mat", "incremental", 1))),
			marksIndex(fn("m#V", "m/v.sql", fact("mat", "incremental", 1), fact("incr", "is_incremental()", 4))), true, "incremental-filter-removed",
		},
		{
			"incremental-filter-removed", "filter kept",
			marksIndex(fn("m#V", "m/v.sql", fact("mat", "incremental", 1), fact("incr", "is_incremental()", 4))),
			marksIndex(fn("m#V", "m/v.sql", fact("mat", "incremental", 1), fact("incr", "is_incremental()", 4))), true, "",
		},
		{"cross-join", "match", marksIndex(fn("a#S", "a/s.sql", fact("join", "users", 2, flags("cross")))), empty, false, "cross-join"},
		{"cross-join", "inner", marksIndex(fn("a#S", "a/s.sql", fact("join", "users", 2))), empty, false, ""},
		{"net-in-request", "8 levels", entryChain(8, "a/a.go", fact("out", "http.Get", 3)), empty, false, "net-in-request"},
		{"net-in-request", "9 levels", entryChain(9, "a/a.go", fact("out", "http.Get", 3)), empty, false, ""},
		{"net-in-request", "test entry", entryChain(0, "a/a_test.go", fact("out", "http.Get", 3)), empty, false, ""},
		{
			"sql-changed", "match",
			marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, detail("SELECT a FROM t")))),
			marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, detail("SELECT b FROM t")))), true, "sql-changed",
		},
		{
			"sql-changed", "same text",
			marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, detail("SELECT a FROM t")))),
			marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 9, detail("SELECT a FROM t")))), true, "",
		},
		{"client-no-timeout", "match", marksIndex(fn("a#S", "a/s.go", fact("out", "http.Get", 3, flags("no-timeout")))), empty, false, "client-no-timeout"},
		{"client-no-timeout", "timeout", marksIndex(fn("a#S", "a/s.go", fact("out", "http.Get", 3))), empty, false, ""},
		{"mat-changed", "match", model(0, fact("mat", "table", 1)), model(0, fact("mat", "view", 1)), true, "mat-changed"},
		{"mat-changed", "same", model(0, fact("mat", "view", 1)), model(0, fact("mat", "view", 1)), true, ""},
		{"new-join", "match", model(0, fact("join", "users", 2)), model(0), true, "new-join"},
		{"new-join", "in base", model(0, fact("join", "users", 2)), model(0, fact("join", "users", 5)), true, ""},
		{"new-scan", "match", model(0, fact("scan", "users", 2, detail("no filter"))), model(0), true, "new-scan"},
		{"new-scan", "in base", model(0, fact("scan", "users", 2, detail("no filter"))), model(0, fact("scan", "users", 2, detail("no filter"))), true, ""},
		{"sort-in-shared-view", "2 readers", model(2, fact("mat", "view", 1), fact("sort", "order", 4)), empty, false, ""},
		{"sort-in-shared-view", "3 readers", model(3, fact("mat", "view", 1), fact("sort", "order", 4)), empty, false, "sort-in-shared-view"},
		{"cpu-in-loop", "match", marksIndex(fn("a#S", "a/s.go", fact("cpu", "regexp.MustCompile", 3, inLoop))), empty, false, "cpu-in-loop"},
		{"cpu-in-loop", "no loop", marksIndex(fn("a#S", "a/s.go", fact("cpu", "regexp.MustCompile", 3))), empty, false, ""},
		{"jinja-loop", "match", model(0, fact("jinja", "for c in cols", 3)), empty, false, "jinja-loop"},
		{"jinja-loop", "go loop", marksIndex(fn("a#S", "a/s.go", fact("loop", "a#S", 3))), empty, false, ""},
		{"star-in-shared-model", "match", model(1, fact("mat", "table", 1), fact("star", "*", 2)), empty, false, "star-in-shared-model"},
		{"star-in-shared-model", "no reader", model(0, fact("mat", "table", 1), fact("star", "*", 2)), empty, false, ""},
		{
			"cost-removed", "match",
			marksIndex(fn("a#S", "a/s.go")),
			marksIndex(fn("a#S", "a/s.go", fact("proc", "exec.Command", 3, inLoop))), true, "cost-removed",
		},
	}
	for _, tc := range tests {
		t.Run(tc.rule+"/"+tc.name, func(t *testing.T) {
			t.Parallel()
			got := scanOf(t, tc.head, tc.base, tc.diff)
			names := ruleNames(got)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("findings = %v, want none", names)
				}
				return
			}
			if len(got) != 1 || got[0].Rule != tc.want {
				t.Fatalf("findings = %v, want [%s]", names, tc.want)
			}
		})
	}
	t.Run("sql-in-loop/hit fields", func(t *testing.T) {
		t.Parallel()
		f := scanOf(t, loopChain(3, fact("db", "SELECT t", 3)), empty, false)[0]
		if f.Symbol != "a#N3" || f.Loop == nil || *f.Loop != (LoopSite{Symbol: "a#L", File: "a/l.go", Line: 5}) {
			t.Errorf("finding = %+v", f)
		}
		if want := []string{"a#L", "a#N0", "a#N1", "a#N2", "a#N3"}; !slices.Equal(f.Path, want) {
			t.Errorf("path = %v, want %v", f.Path, want)
		}
		if want := `new SQL "SELECT t", one time for each pass of the loop at a/l.go:5`; f.Detail != want {
			t.Errorf("detail = %q, want %q", f.Detail, want)
		}
	})
	t.Run("sql-in-loop/direct fields", func(t *testing.T) {
		t.Parallel()
		f := scanOf(t, marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, inLoop))), empty, false)[0]
		if f.Loop == nil || *f.Loop != (LoopSite{Symbol: "a#S", File: "a/s.go", Line: 3}) || !slices.Equal(f.Path, []string{"a#S"}) {
			t.Errorf("finding = %+v", f)
		}
	})
	t.Run("sql-changed/base", func(t *testing.T) {
		t.Parallel()
		f := scanOf(t,
			marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, detail("SELECT a FROM t")))),
			marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, detail("SELECT b FROM t")))), true)[0]
		if f.Mark.State != StateChanged || f.Mark.Base != "SELECT b FROM t" || f.Detail != `the SQL text changed from "SELECT b FROM t" to "SELECT a FROM t"` {
			t.Errorf("finding = %+v", f)
		}
	})
	t.Run("cost-removed/fields", func(t *testing.T) {
		t.Parallel()
		f := scanOf(t, marksIndex(fn("a#S", "a/s.go")), marksIndex(fn("a#S", "a/s.go", fact("proc", "exec.Command", 3, inLoop))), true)[0]
		if f.Risk != RiskGain || f.Mark.State != StateRemoved || f.Check != "" || f.Detail != `exe-in-loop is gone: EXE "exec.Command"` || f.Line != 3 {
			t.Errorf("finding = %+v", f)
		}
	})
}

func TestRuleOneFindingPerSite(t *testing.T) {
	t.Parallel()
	got := scanOf(t, entryChain(2, "a/a.go", fact("out", "http.Get", 3, flags("no-timeout"))), marksIndex(), false)
	if len(got) != 1 {
		t.Fatalf("findings = %v, want one", ruleNames(got))
	}
	f := got[0]
	if f.Rule != "net-in-request" || f.Risk != RiskMedium || !slices.Equal(f.Also, []string{"client-no-timeout"}) {
		t.Errorf("finding = %+v", f)
	}
	if !strings.HasSuffix(f.Detail, "; it has no timeout") || !slices.Equal(f.Entries, []string{"GET /x"}) || f.EntryCount != 1 {
		t.Errorf("detail %q, entries %v", f.Detail, f.Entries)
	}
}

func TestRiskLowersForConf(t *testing.T) {
	t.Parallel()
	name := func(f *Fact) { f.Conf = "name" }
	high := scanOf(t, marksIndex(fn("a#S", "a/s.go", fact("db", "SELECT t", 3, inLoop, name))), marksIndex(), false)[0]
	if high.Risk != RiskMedium || !slices.Equal(high.Lowered, []string{"conf-name"}) || !strings.HasSuffix(high.Detail, "; the match is by name only, so the risk is one step lower") {
		t.Errorf("high finding = %+v", high)
	}
	low := scanOf(t, marksIndex(fn("a#S", "a/s.go", fact("cpu", "sort.Slice", 3, inLoop, func(f *Fact) { f.Conf = "guess" }))), marksIndex(), false)[0]
	if low.Risk != RiskLow || !slices.Equal(low.Lowered, []string{"conf-guess"}) {
		t.Errorf("low finding = %+v", low)
	}
}

func TestRiskLowersForIndex(t *testing.T) {
	t.Parallel()
	head := marksIndex(fn("a#S", "a/s.sql", fact("scan", "users", 2, flags("fn-on-filter"), func(f *Fact) { f.Cols = []string{"users.email"} })))
	head.Tables = []Table{{Name: "Users", Kind: "table", File: "db/schema.sql", Line: 1, Indexes: []TableIndex{
		{Name: "users_name", Columns: []string{"name"}, File: "db/schema.sql", Line: 5},
		{Name: "users_email", Columns: []string{"EMAIL", "name"}, File: "db/schema.sql", Line: 6},
	}}}
	f := scanOf(t, head, marksIndex(), true)[0]
	if f.Rule != "new-scan" || f.Risk != RiskLow || !slices.Equal(f.Lowered, []string{"index"}) {
		t.Errorf("finding = %+v", f)
	}
	if want := "index users_email on Users(EMAIL, name) at db/schema.sql:6"; f.Answered != want {
		t.Errorf("answered = %q, want %q", f.Answered, want)
	}
	head.Tables[0].Indexes = head.Tables[0].Indexes[:1]
	if f := scanOf(t, head, marksIndex(), true)[0]; f.Risk != RiskMedium || f.Answered != "" {
		t.Errorf("no index: finding = %+v", f)
	}
}

func TestFindingIDStable(t *testing.T) {
	t.Parallel()
	at := func(file string, line int) string {
		s := fn("a#S", file, fact("db", "SELECT t", line, inLoop))
		s.Lines = [2]int{line - 1, line + 5}
		return scanOf(t, marksIndex(s), marksIndex(), false)[0].ID
	}
	if a, b := at("a/x.go", 3), at("a/y.go", 30); a != b {
		t.Errorf("a move changes the ID: %s, %s", a, b)
	}
	if !strings.HasPrefix(at("a/x.go", 3), "sql-in-loop:a#S:") {
		t.Errorf("id = %s", at("a/x.go", 3))
	}
	if FindingID("sql-in-loop", "a#S", "sql", "SELECT t", "a#L1") == FindingID("sql-in-loop", "a#S", "sql", "SELECT t", "a#L2") {
		t.Error("another loop owner gives the same ID")
	}
}

func TestFindingCodeHash(t *testing.T) {
	t.Parallel()
	hashOf := func(file, calleeHash string) string {
		ix := loopChain(1, fact("db", "SELECT t", 3))
		for i := range ix.Symbols {
			ix.Symbols[i].Hash = "h-" + ix.Symbols[i].ID
			if ix.Symbols[i].ID == "a#N0" {
				ix.Symbols[i].Hash = calleeHash
				ix.Symbols[i].File = file
			}
		}
		ix.link()
		return scanOf(t, ix, marksIndex(), false)[0].CodeHash
	}
	base := hashOf("a/a.go", "one")
	if len(base) != 16 {
		t.Errorf("code hash %q has not 16 digits", base)
	}
	if hashOf("a/b.go", "one") != base {
		t.Error("a move changes the code hash")
	}
	if hashOf("a/a.go", "two") == base {
		t.Error("a body change of a symbol of the path keeps the code hash")
	}
}

// scanOf runs ScanOf on head against base and gives the findings. It fails the test on an error.
func scanOf(t *testing.T, head, base *Index, diff bool) []Finding {
	t.Helper()
	out, err := ScanOf(&WorktreeIndex{Index: head, Base: base}, nil, ScanOptions{Diff: diff})
	if err != nil {
		t.Fatal(err)
	}
	return out.Findings
}

func ruleNames(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Rule)
	}
	return out
}

// chain makes the symbols a#N0 to a#N<n> with a call from each one to the next. last gets the facts.
func chain(n int, last ...Fact) ([]Symbol, []Call) {
	var syms []Symbol
	var calls []Call
	for i := 0; i <= n; i++ {
		s := fn(fmt.Sprintf("a#N%d", i), "a/a.go")
		if i == n {
			s.Facts = last
		}
		syms = append(syms, s)
		if i > 0 {
			calls = append(calls, Call{From: fmt.Sprintf("a#N%d", i-1), To: fmt.Sprintf("a#N%d", i), Count: 1, Via: "static"})
		}
	}
	return syms, calls
}

// loopChain makes a#L with a loop call of a#N0, and the chain a#N0 to a#N<n>. a#N<n> has the fact.
func loopChain(n int, f Fact) *Index {
	syms, calls := chain(n, f)
	l := fn("a#L", "a/l.go", Fact{Kind: "loop", Value: "a#N0", Line: 5, Src: "static"})
	return withCalls(marksIndex(append(syms, l)...), append(calls, Call{From: "a#L", To: "a#N0", Count: 1, Via: "static"}))
}

// entryChain makes the chain a#N0 to a#N<n> with an http entry on a#N0 in the file entryFile. a#N<n> has the fact.
func entryChain(n int, entryFile string, f Fact) *Index {
	syms, calls := chain(n, f)
	ix := withCalls(marksIndex(syms...), calls)
	ix.Entries = []Entry{{Symbol: "a#N0", Kind: "http", Method: "GET", Route: "/x", File: entryFile, Line: 1}}
	return ix
}

func fact(kind, value string, line int, opts ...func(*Fact)) Fact {
	f := Fact{Kind: kind, Value: value, Line: line, Src: "static"}
	for _, o := range opts {
		o(&f)
	}
	return f
}

func inLoop(f *Fact) { f.InLoop = true }

func flags(fl ...string) func(*Fact) { return func(f *Fact) { f.Flags = fl } }

func detail(d string) func(*Fact) { return func(f *Fact) { f.Detail = d } }

func readersOf(target string, n int) ([]Symbol, []Call) {
	var syms []Symbol
	var calls []Call
	for i := range n {
		id := fmt.Sprintf("m#R%d", i)
		syms = append(syms, fn(id, "m/r.sql"))
		calls = append(calls, Call{From: id, To: target, Count: 1, Via: "static"})
	}
	return syms, calls
}
