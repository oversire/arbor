package codemap

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestScanBaselineVsDiff(t *testing.T) {
	t.Parallel()
	same := fn("a#Same", "a/a.go", fact("proc", "exec.Command", 3, inLoop))
	base := marksIndex(
		same,
		fn("a#Gone", "a/a.go", fact("out", "http.Get", 9, inLoop)),
		fn("a#Text", "a/a.go", fact("disk", "os.ReadFile", 20, inLoop, detail("a.txt"))),
	)
	head := marksIndex(
		same,
		fn("a#Gone", "a/a.go"),
		fn("a#Text", "a/a.go", fact("disk", "os.ReadFile", 20, inLoop, detail("b.txt"))),
		fn("a#New", "a/a.go", fact("db", "SELECT t", 30, inLoop), fact("join", "users", 31)),
	)
	states := func(fs []Finding) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Rule+"@"+f.Symbol+"="+f.Mark.State)
		}
		slices.Sort(out)
		return out
	}
	baseline := states(scanOf(t, head, base, false))
	want := []string{"exe-in-loop@a#Same=same", "file-in-loop@a#Text=changed", "sql-in-loop@a#New=new"}
	if !slices.Equal(baseline, want) {
		t.Errorf("baseline = %v, want %v", baseline, want)
	}
	diff := states(scanOf(t, head, base, true))
	want = []string{"cost-removed@a#Gone=removed", "file-in-loop@a#Text=changed", "new-join@a#New=new", "sql-in-loop@a#New=new"}
	if !slices.Equal(diff, want) {
		t.Errorf("diff = %v, want %v", diff, want)
	}
	for _, f := range scanOf(t, head, base, true) {
		if f.Rule == "file-in-loop" && (f.Mark.Base != "a.txt" || !strings.HasPrefix(f.Detail, "changed FILE")) {
			t.Errorf("changed finding = %+v", f)
		}
	}
	if got := scanOf(t, head, head, true); len(got) != 0 {
		t.Errorf("no change gives %v", ruleNames(got))
	}
}

func TestScanKindsFilter(t *testing.T) {
	t.Parallel()
	ix := marksIndex(
		fn("a#A", "a/a.go", fact("out", "http.Get", 3, inLoop)),
		fn("a#B", "a/a.go", fact("out", "http.Get", 9, flags("no-timeout"))),
		fn("a#C", "a/a.go", fact("proc", "exec.Command", 20, inLoop)),
	)
	wi := &WorktreeIndex{Index: ix, Base: marksIndex()}
	for _, tc := range []struct {
		kinds []string
		want  []string
	}{
		{[]string{"out"}, []string{"client-no-timeout", "out-in-loop"}},
		{[]string{"loop"}, []string{"exe-in-loop", "out-in-loop"}},
		{[]string{"exe", "out"}, []string{"client-no-timeout", "exe-in-loop", "out-in-loop"}},
	} {
		out, err := ScanOf(wi, nil, ScanOptions{Kinds: tc.kinds})
		if err != nil {
			t.Fatal(err)
		}
		got := ruleNames(out.Findings)
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("kinds %v = %v, want %v", tc.kinds, got, tc.want)
		}
	}
	if _, err := ScanOf(wi, nil, ScanOptions{Kinds: []string{"nope"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown kind: err = %v", err)
	}
	if _, err := ScanOf(wi, nil, ScanOptions{Limit: -1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("negative limit: err = %v", err)
	}
}

func TestScanAcceptedComesBack(t *testing.T) {
	t.Parallel()
	mk := func(hash string) *WorktreeIndex {
		s := fn("a#S", "a/a.go", fact("out", "http.Get", 3, inLoop))
		s.Hash = hash
		return &WorktreeIndex{Index: marksIndex(s), Base: marksIndex()}
	}
	first, err := ScanOf(mk("one"), nil, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f := first.Findings[0]
	accepted := map[string]string{f.ID: f.CodeHash}
	hidden, err := ScanOf(mk("one"), nil, ScanOptions{Accepted: accepted})
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.Findings) != 0 || hidden.Summary.Accepted != 1 || hidden.Summary.High != 0 || hidden.Summary.Shown != 0 {
		t.Errorf("hidden = %+v", hidden.Summary)
	}
	shown, err := ScanOf(mk("one"), nil, ScanOptions{Accepted: accepted, ShowAccepted: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(shown.Findings) != 1 || !shown.Findings[0].Accepted || shown.Summary.Accepted != 1 || shown.Summary.High != 0 {
		t.Errorf("shown = %+v", shown)
	}
	back, err := ScanOf(mk("two"), nil, ScanOptions{Accepted: accepted})
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Findings) != 1 || back.Findings[0].Accepted || back.Summary.High != 1 || back.Summary.Accepted != 0 {
		t.Errorf("after a body change = %+v", back)
	}
}

func TestScanSortAndLimit(t *testing.T) {
	t.Parallel()
	ix := marksIndex(
		fn("a#Low", "a/a.go", fact("cpu", "sort.Slice", 2, inLoop)),
		fn("a#Med", "a/a.go", fact("out", "http.Get", 4, flags("no-timeout"))),
		fn("a#One", "a/a.go", fact("proc", "exec.Command", 6, inLoop)),
		fn("a#Two", "a/a.go", fact("proc", "exec.Command", 8, inLoop)),
		fn("a#H", "a/a.go"),
	)
	ix = withCalls(ix, []Call{{From: "a#H", To: "a#Two", Count: 1, Via: "static"}})
	ix.Entries = []Entry{{Symbol: "a#H", Kind: "main", File: "a/a.go", Line: 1}}
	wi := &WorktreeIndex{Index: ix, Base: marksIndex()}
	out, err := ScanOf(wi, nil, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range out.Findings {
		got = append(got, f.Symbol)
	}
	if want := []string{"a#Two", "a#One", "a#Med", "a#Low"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	limited, err := ScanOf(wi, nil, ScanOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if s := limited.Summary; len(limited.Findings) != 2 || s.High != 2 || s.Medium != 1 || s.Low != 1 || s.Shown != 2 {
		t.Errorf("limit 2 = %d findings, summary %+v", len(limited.Findings), s)
	}
}

func TestScanDeterministic(t *testing.T) {
	t.Parallel()
	var out []string
	for _, workers := range []int{1, 8} {
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}, Workers: workers})
		ix, err := b.Full(context.Background(), sampleDirTree(t), fixedCommit, "sample")
		if err != nil {
			t.Fatal(err)
		}
		rep, err := ScanOf(&WorktreeIndex{Index: ix, Base: ix}, nil, ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(rep)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(data))
	}
	if out[0] != out[1] {
		t.Error("Workers 1 and Workers 8 give different reports")
	}
}

func TestScanFixtures(t *testing.T) {
	t.Parallel()
	wi := scanWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	for _, tc := range []struct {
		name string
		diff bool
	}{{"scan/baseline.json", false}, {"scan/diff.json", true}} {
		rep, err := ScanOf(wi, imp, ScanOptions{Diff: tc.diff})
		if err != nil {
			t.Fatal(err)
		}
		rep.Worktree = "sample"
		rep.Base.Ref, rep.Head.Ref = "main", "feature"
		checkGolden(t, tc.name, rep)
	}
}

func TestScanSummaryAtOrAbove(t *testing.T) {
	t.Parallel()
	s := ScanSummary{High: 1, Medium: 2, Low: 4, Gain: 8, Accepted: 16}
	for risk, want := range map[string]int{RiskHigh: 1, RiskMedium: 3, RiskLow: 7, RiskGain: 0, "nope": 0} {
		if got := s.AtOrAbove(risk); got != want {
			t.Errorf("AtOrAbove(%s) = %d, want %d", risk, got, want)
		}
	}
}

// scanWorktree is sampleWorktree with cost changes: a loop of HTTP calls under a new route, a changed query and a
// removed process loop.
func scanWorktree(t *testing.T) *WorktreeIndex {
	t.Helper()
	return sampleWorktreeWith(t, func(dir string) {
		write(t, dir, "events/notify.go", "package events\n\nimport \"net/http\"\n\n// Notify calls each hook.\nfunc Notify(urls []string) error {\n\tfor _, u := range urls {\n\t\tresp, err := http.Get(u)\n\t\tif err != nil {\n\t\t\treturn err\n\t\t}\n\t\tresp.Body.Close()\n\t}\n\treturn nil\n}\n")
		write(t, dir, "events/retention.go", strings.Replace(read(t, dir, "events/retention.go"), "select id from events", "select id, kind from events", 1))
		serve := read(t, dir, "cmd/serve.go")
		serve = strings.Replace(serve, "import (\n", "import (\n\t\"net/http\"\n", 1)
		serve = strings.Replace(serve, "\t_ = st.Serve()", "\thttp.HandleFunc(\"POST /notify\", func(http.ResponseWriter, *http.Request) { _ = events.Notify(nil) })\n\t_ = st.Serve()", 1)
		write(t, dir, "cmd/serve.go", serve)
		store := read(t, dir, "store/store.go")
		store = strings.Replace(store, "\tfor _, p := range paths {\n\t\tif err := exec.Command(\"tar\", p).Run(); err != nil {\n\t\t\treturn err\n\t\t}\n\t\ts.mark(p)\n\t}\n\treturn nil", "\tfor _, p := range paths {\n\t\ts.mark(p)\n\t}\n\treturn exec.Command(\"tar\", paths...).Run()", 1)
		write(t, dir, "store/store.go", store)
	})
}
