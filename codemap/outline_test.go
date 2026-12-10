package codemap

import (
	"errors"
	"slices"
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
	if out, err := BuildOutline(ix, Focus{FocusFile, "README.md"}, 2, nil); err != nil || out.Rows == nil || len(out.Rows) != 0 {
		t.Errorf("a file with no symbols: %+v, %v", out, err)
	}
}
