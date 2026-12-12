package codemap

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestBuildOutlineSymbol(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	out, err := BuildOutline(wi.Index, Focus{Kind: FocusSymbol, ID: "events#Retention.Run"}, 2, imp)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "outline/symbol.json", out)
	if out.Title != "Retention.Run" || out.Symbol == nil || out.SymbolChange == nil || out.SymbolChange.Kind != "modified" {
		t.Errorf("outline = %+v", out)
	}
	var callers []string
	for _, r := range out.CalledBy {
		callers = append(callers, r.ID)
	}
	if want := []string{"events#Retention.Loop", "events#Sweep", "events#TestRetentionDeletesOld", "events#TestRetentionKeepsNew"}; !slices.Equal(callers, want) {
		t.Errorf("called_by = %v, want %v (tests last)", callers, want)
	}
	var walks []Row
	for _, r := range out.Rows {
		if r.ID == "events#Retention.walk" {
			walks = append(walks, r)
		}
		if r.Outside {
			t.Errorf("a symbol focus has no outside row: %+v", r)
		}
	}
	// Run calls walk, and walk calls itself: the second row is a cycle one level below.
	if len(walks) != 2 || walks[0].Depth != 0 || walks[0].Cycle || walks[0].Children != 1 || walks[1].Depth != 1 || !walks[1].Cycle {
		t.Errorf("walk rows = %+v", walks)
	}
}

func TestBuildOutlineSelfCycle(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	out, err := BuildOutline(ix, Focus{Kind: FocusSymbol, ID: "events#Retention.walk"}, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rows) != 1 || !out.Rows[0].Cycle || out.Rows[0].Depth != 0 || out.Rows[0].Via != "static" || out.SymbolChange != nil {
		t.Errorf("rows = %+v", out.Rows)
	}
}

func TestBuildOutlineFile(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	out, err := BuildOutline(wi.Index, Focus{Kind: FocusFile, ID: "events/retention.go"}, 4, imp)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "outline/file.json", out)
	if out.Title != "Entry functions in this file" || out.Symbol != nil || out.CalledBy != nil {
		t.Errorf("outline = %+v", out)
	}
	var roots []string
	var cycle, outside bool
	for _, r := range out.Rows {
		if r.Depth == 0 {
			roots = append(roots, r.ID)
		}
		cycle = cycle || (r.Cycle && r.ID == "events#Retention.walk" && r.Depth == 3)
		outside = outside || (r.Outside && r.ID == "store#Appender.Append" && r.Children > 0)
	}
	if want := []string{"events#NewRetention", "events#Retention.Loop", "events#init@retention.go", "events#init@retention.go.2"}; !slices.Equal(roots, want) {
		t.Errorf("roots = %v, want %v (types are no entries)", roots, want)
	}
	if !outside {
		t.Errorf("Append must be an outside row: %+v", out.Rows)
	}
	if !cycle {
		t.Errorf("walk must close a cycle at the fourth level: %+v", out.Rows)
	}
}

func TestBuildOutlineSection(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	out, err := BuildOutline(wi.Index, Focus{Kind: FocusSection, ID: "Events"}, 3, imp)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "outline/section.json", out)
	if out.Title != "Entry functions of Events" {
		t.Errorf("title = %q", out.Title)
	}
	files := map[string]bool{}
	for _, r := range out.Rows {
		if r.Depth == 0 {
			files[r.File] = true
		}
	}
	if !files["events/retention.go"] || !files["events/sweep.go"] || files["store/store.go"] {
		t.Errorf("root files = %v: a section holds its descendants", files)
	}
	if files["events/retention_test.go"] {
		t.Errorf("root files = %v: test code is not an entry of a section with other code", files)
	}
	root, err := BuildOutline(wi.Index, Focus{Kind: FocusSection, ID: "."}, 1, nil)
	if err != nil || len(root.Rows) <= len(out.Rows)/3 {
		t.Errorf("root section: %d rows, %v", len(root.Rows), err)
	}
}

func TestBuildOutlineErrors(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	tests := []struct {
		name  string
		focus Focus
		depth int
		want  error
	}{
		{"unknown symbol", Focus{FocusSymbol, "events#Nope"}, 2, ErrNotFound},
		{"unknown file", Focus{FocusFile, "events/nope.go"}, 2, ErrNotFound},
		{"unknown section", Focus{FocusSection, "Nope"}, 2, ErrNotFound},
		{"unknown entries section", Focus{FocusEntries, "Nope"}, 2, ErrNotFound},
		{"depth 0", Focus{FocusSymbol, "events#Retention.Run"}, 0, ErrInvalid},
		{"depth 7", Focus{FocusSymbol, "events#Retention.Run"}, 7, ErrInvalid},
		{"bad kind", Focus{"line", "x"}, 2, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := BuildOutline(ix, tc.focus, tc.depth, nil); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := BuildOutline(ix, Focus{"line", "x"}, 2, nil); err == nil || !strings.Contains(err.Error(), "entries") {
		t.Errorf("bad kind err = %v, want a message that names entries", err)
	}
	if out, err := BuildOutline(ix, Focus{FocusFile, "README.md"}, 2, nil); err != nil || out.Rows == nil || len(out.Rows) != 0 {
		t.Errorf("a file with no symbols: %+v, %v", out, err)
	}
}

func TestOutlineAddCosts(t *testing.T) {
	t.Parallel()
	head := costIndex(Fact{Kind: "db", Value: "SELECT users", Line: 3, Src: "static"})
	base := costIndex()
	rows := outlineRows(t, &WorktreeIndex{Index: head, Base: base}, Focus{Kind: FocusSymbol, ID: "p#a"}, 3)
	c, b := rows["p#c"], rows["p#b"]
	if len(c.Marks) != 1 || c.Marks[0].Kind != MarkSQL || c.Marks[0].State != StateNew || len(c.Below) != 0 {
		t.Errorf("c = %+v", c)
	}
	if want := []KindState{{Kind: MarkSQL, Count: 1, State: StateNew}}; !slices.Equal(b.Below, want) || !b.ChangedBelow {
		t.Errorf("b below = %+v, changed %v", b.Below, b.ChangedBelow)
	}
	if b.Callers != 1 {
		t.Errorf("b callers = %d, want 1 (the test does not count)", b.Callers)
	}
	out, err := BuildOutline(head, Focus{Kind: FocusSymbol, ID: "p#a"}, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	out.AddCosts(&WorktreeIndex{Index: head, Base: base}, nil)
	if want := []KindState{{Kind: MarkSQL, Count: 1, State: StateNew}}; out.Root == nil || !slices.Equal(out.Root.Below, want) || !out.Root.ChangedBelow {
		t.Errorf("a root = %+v", out.Root)
	}
}

func TestOutlineBelowDepth(t *testing.T) {
	t.Parallel()
	var syms []Symbol
	var calls []Call
	for i := range 8 {
		var facts []Fact
		if i == 7 {
			facts = []Fact{{Kind: "disk", Value: "os.ReadFile", Line: 2, Src: "static"}}
		}
		syms = append(syms, fn(fmt.Sprintf("p#f%d", i), "p/p.go", facts...))
		if i > 0 {
			calls = append(calls, Call{From: fmt.Sprintf("p#f%d", i-1), To: fmt.Sprintf("p#f%d", i), Count: 1, Via: "static"})
		}
	}
	ix := withCalls(marksIndex(syms...), calls)
	wi := &WorktreeIndex{Index: ix, Base: ix}
	out, err := BuildOutline(ix, Focus{Kind: FocusSymbol, ID: "p#f0"}, 6, nil)
	if err != nil {
		t.Fatal(err)
	}
	out.AddCosts(wi, nil)
	if len(out.Root.Below) != 0 {
		t.Errorf("f0 below = %+v: f7 is 7 levels down, out of reach", out.Root.Below)
	}
	rows := outlineRows(t, wi, Focus{Kind: FocusSymbol, ID: "p#f0"}, 6)
	if want := []KindState{{Kind: MarkFile, Count: 1, State: StateSame}}; !slices.Equal(rows["p#f1"].Below, want) || !slices.Equal(rows["p#f2"].Below, want) || rows["p#f2"].ChangedBelow {
		t.Errorf("f1 below = %+v, f2 below = %+v", rows["p#f1"].Below, rows["p#f2"].Below)
	}
}

func TestOutlineBelowRemoved(t *testing.T) {
	t.Parallel()
	head := costIndex()
	base := costIndex(Fact{Kind: "db", Value: "SELECT users", Line: 3, Src: "static"})
	rows := outlineRows(t, &WorktreeIndex{Index: head, Base: base}, Focus{Kind: FocusSymbol, ID: "p#a"}, 2)
	if want := []KindState{{Kind: MarkSQL, Count: 0, State: StateRemoved}}; !slices.Equal(rows["p#b"].Below, want) {
		t.Errorf("b below = %+v", rows["p#b"].Below)
	}
}

func TestOutlineBelowMemo(t *testing.T) {
	t.Parallel()
	ix := withCalls(marksIndex(fn("p#a", "p/p.go"), fn("p#x", "p/p.go"), fn("p#s", "p/p.go"), fn("p#d", "p/p.go", Fact{Kind: "proc", Value: "exec.Command", Line: 2, Src: "static"})), []Call{
		{From: "p#a", To: "p#s", Count: 1, Via: "static"},
		{From: "p#x", To: "p#s", Count: 1, Via: "static"},
		{From: "p#s", To: "p#d", Count: 1, Via: "static"},
	})
	out, err := BuildOutline(ix, Focus{Kind: FocusSection, ID: "."}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	out.Rows = append(out.Rows, out.Rows...)
	w := &costWalker{m: &marker{head: ix, base: ix, reach: map[string][]string{}}, head: ix, changed: map[string]bool{},
		own: map[string][]Mark{}, below: map[string]belowSet{}, entries: map[string]Entry{}}
	for i := range out.Rows {
		w.fill(&out.Rows[i])
	}
	if len(out.Rows) != 4 || !slices.Equal(out.Rows[0].Below, out.Rows[2].Below) || len(out.Rows[0].Below) != 1 {
		t.Errorf("rows = %+v", out.Rows)
	}
	if len(w.below) != 2 {
		t.Errorf("memo = %v, want one entry for each of a and x", w.below)
	}
}

func TestOutlineAddCostsGolden(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	out, err := BuildOutline(wi.Index, Focus{Kind: FocusSection, ID: "."}, 2, imp)
	if err != nil {
		t.Fatal(err)
	}
	out.AddCosts(wi, imp)
	checkGolden(t, "outline/costs.json", out)
}

func TestBuildOutlineEntries(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	out, err := BuildOutline(wi.Index, Focus{Kind: FocusEntries, ID: "."}, 2, imp)
	if err != nil {
		t.Fatal(err)
	}
	out.AddCosts(wi, imp)
	checkGolden(t, "outline/entries.json", out)
	var mains []string
	for _, e := range wi.Index.Entries {
		if e.Kind == "main" {
			mains = append(mains, e.Symbol)
		}
	}
	var roots []string
	for _, r := range out.Rows {
		if r.Depth == 0 {
			roots = append(roots, r.ID)
		}
		if r.Outside {
			t.Errorf("an entries focus has no outside row: %+v", r)
		}
	}
	if out.Title != "All entry points" || len(mains) == 0 || !slices.Equal(roots, mains) {
		t.Errorf("title %q, roots %v, want the main entries %v", out.Title, roots, mains)
	}
	if out.Rows[0].Entry != "main" {
		t.Errorf("badge = %q", out.Rows[0].Entry)
	}
	bare := wi.Index.Clone()
	bare.Entries = nil
	fallback, err := BuildOutline(bare, Focus{Kind: FocusEntries, ID: "."}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	section, err := BuildOutline(bare, Focus{Kind: FocusSection, ID: "."}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Title != "Entry functions of sample" || !slices.EqualFunc(fallback.Rows, section.Rows, func(a, b Row) bool { return a.ID == b.ID }) {
		t.Errorf("fallback: title %q, %d rows, want %d", fallback.Title, len(fallback.Rows), len(section.Rows))
	}
}

func TestBuildOutlineRoot(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	out, err := BuildOutline(ix, Focus{Kind: FocusSymbol, ID: "events#Retention.Run"}, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Root == nil || out.Root.ID != "events#Retention.Run" || out.Root.Children != len(ix.Callees("events#Retention.Run")) || out.Root.Depth != 0 {
		t.Errorf("root = %+v", out.Root)
	}
	sec, err := BuildOutline(ix, Focus{Kind: FocusSection, ID: "."}, 1, nil)
	if err != nil || sec.Root != nil {
		t.Errorf("a section focus has no root: %+v, %v", sec.Root, err)
	}
}

func TestOutlineEntryPathsLabel(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	out, err := BuildOutline(wi.Index, Focus{Kind: FocusSymbol, ID: "cmd#RunServe"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.EntryPaths != nil {
		t.Errorf("BuildOutline sets no entry paths: %+v", out.EntryPaths)
	}
	out.AddCosts(wi, nil)
	if len(out.EntryPaths) == 0 || out.EntryPaths[0].IDs[0] != ".#main" || out.EntryPaths[0].Entry != "main" {
		t.Errorf("entry paths = %+v", out.EntryPaths)
	}
}

// costIndex makes the head and the base of TestOutlineAddCosts: a calls b, b calls c, the test t calls b. c has a db
// fact in head that base does not have.
func costIndex(cFacts ...Fact) *Index {
	test := fn("p#t", "p/p_test.go")
	test.Test = true
	return withCalls(marksIndex(fn("p#a", "p/p.go"), fn("p#b", "p/p.go"), fn("p#c", "p/p.go", cFacts...), test), []Call{
		{From: "p#a", To: "p#b", Count: 1, Via: "static"},
		{From: "p#b", To: "p#c", Count: 1, Via: "static"},
		{From: "p#t", To: "p#b", Count: 1, Via: "static"},
	})
}

func outlineRows(t *testing.T, wi *WorktreeIndex, f Focus, depth int) map[string]Row {
	t.Helper()
	out, err := BuildOutline(wi.Index, f, depth, nil)
	if err != nil {
		t.Fatal(err)
	}
	out.AddCosts(wi, nil)
	rows := map[string]Row{}
	for _, r := range out.Rows {
		if _, ok := rows[r.ID]; !ok {
			rows[r.ID] = r
		}
	}
	return rows
}
