package codemap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const goldenHead = "7d1e0a5b3c9f8e2d4a6b1c0f9e8d7c6b5a493827"

func TestImpactOf(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	imp.Dirty = wi.Dirty
	checkGolden(t, "impact/sample.json", imp)

	got := map[string]ImpactSymbol{}
	for _, s := range imp.Symbols {
		got[s.ID] = s
	}
	want := map[string]ImpactSymbol{
		"events#Retention.Run":   {Change: "modified", Added: 1, Removed: 0, TestCount: 2},
		"events#Retention.Loop":  {Change: "modified", Untested: true},
		"events#Retention.Twice": {Change: "removed", Removed: 3},
		"events#Sweep":           {Change: "added", Added: 3, Untested: true},
	}
	if len(got) != len(want) {
		t.Errorf("symbols = %d, want %d: %+v", len(got), len(want), imp.Symbols)
	}
	for id, w := range want {
		g := got[id]
		if g.Change != w.Change || g.Added != w.Added || g.Removed != w.Removed || g.TestCount != w.TestCount || g.Untested != w.Untested {
			t.Errorf("%s = %+v, want %+v", id, g, w)
		}
	}
	if len(got["events#Sweep"].EntryPaths) == 0 || len(got["events#Retention.Twice"].EntryPaths) != 0 {
		t.Errorf("entry paths: Sweep %v, Twice %v", got["events#Sweep"].EntryPaths, got["events#Retention.Twice"].EntryPaths)
	}
	wantPaths := []EntryPath{
		{IDs: []string{"events#Sweep", "events#Retention.Run"}, Complete: true},
		{IDs: []string{".#main", "cmd#RunServe", "events#Retention.Loop", "events#Retention.Run"}, Complete: true},
	}
	if paths := got["events#Retention.Run"].EntryPaths; !reflect.DeepEqual(paths, wantPaths) {
		t.Errorf("Run entry paths = %+v", paths)
	}
	if imp.Summary != (ImpactSummary{Symbols: 4, Files: 3, Sections: 3, Untested: 2}) || !imp.Dirty {
		t.Errorf("summary = %+v", imp.Summary)
	}
	if imp.Commit != goldenHead || imp.Base != fixedCommit {
		t.Errorf("commit %s base %s", imp.Commit, imp.Base)
	}
	files := map[string]ImpactFile{}
	for _, f := range imp.Files {
		files[f.Path] = f
	}
	if files["README.md"].Status != "M" || files["events/sweep.go"].Status != "A" || files["events/retention.go"].Symbols != 3 {
		t.Errorf("files = %+v", imp.Files)
	}
}

func TestImpactMovedSymbolIsNoChange(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	retention := read(t, dir, "events/retention.go")
	start := strings.Index(retention, "// NewRetention makes")
	end := strings.Index(retention, "// Loop runs")
	write(t, dir, "events/retention.go", retention[:start]+retention[end:])
	write(t, dir, "events/make.go", "package events\n\nimport (\n\t\"time\"\n\n\t\"example.com/sample/store\"\n\t\"database/sql\"\n)\n\n"+retention[start:end])
	s, _ := newCountingStore()
	wi, err := s.Worktree(context.Background(), Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	if len(imp.Symbols) != 0 || imp.Summary.Files != 2 {
		t.Errorf("a move inside a package must show no symbol: %+v", imp)
	}
}

func TestImpactCleanWorktree(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	imp := ImpactOf(ix, ix, nil)
	if imp.Summary != (ImpactSummary{}) || imp.Symbols == nil || imp.Files == nil || imp.Sections == nil {
		t.Errorf("impact = %+v", imp)
	}
}

func TestEntryPaths(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		ids   []string
		tests []string
		calls [][2]string // caller, callee
		id    string
		depth int
		want  []EntryPath
	}{
		{"chain to an entry", []string{"c", "b", "a"}, nil, [][2]string{{"b", "a"}, {"c", "b"}}, "a", 8,
			[]EntryPath{{IDs: ids("c", "b", "a"), Complete: true}}},
		{"cycle with no entry", []string{"a", "b"}, nil, [][2]string{{"a", "b"}, {"b", "a"}}, "a", 8,
			[]EntryPath{{IDs: ids("b", "a"), Complete: false}}},
		{"depth limit", []string{"a", "b", "c", "d"}, nil, [][2]string{{"b", "a"}, {"c", "b"}, {"d", "c"}}, "a", 3,
			[]EntryPath{{IDs: ids("c", "b", "a"), Complete: false}}},
		{"only test callers", []string{"a", "t"}, []string{"t"}, [][2]string{{"t", "a"}}, "a", 8,
			[]EntryPath{{IDs: ids("a"), Complete: true}}},
		{"helper in a test file", []string{"a", "help_test"}, nil, [][2]string{{"help_test", "a"}}, "a", 8,
			[]EntryPath{{IDs: ids("a"), Complete: true}}},
		{"three entries at most", []string{"a", "e1", "e2", "e3", "e4"}, nil, [][2]string{{"e1", "a"}, {"e2", "a"}, {"e3", "a"}, {"e4", "a"}}, "a", 8,
			[]EntryPath{{IDs: ids("e1", "a"), Complete: true}, {IDs: ids("e2", "a"), Complete: true}, {IDs: ids("e3", "a"), Complete: true}}},
		{"shortest first, a seen entry ends the other chain", []string{"a", "m", "x", "y", "e"}, nil, [][2]string{{"m", "a"}, {"e", "m"}, {"x", "a"}, {"y", "x"}, {"e", "y"}}, "a", 8,
			[]EntryPath{{IDs: ids("e", "m", "a"), Complete: true}, {IDs: ids("y", "x", "a"), Complete: false}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ix := graphIndex(tc.ids, tc.tests, tc.calls)
			got := EntryPaths(ix, "p#"+tc.id, 3, tc.depth)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("EntryPaths = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestShowOfChangedCounts(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	show, err := ShowOf(wi, imp, "events/retention.go")
	if err != nil {
		t.Fatal(err)
	}
	show.Worktree = "sample"
	checkGolden(t, "show/sample-file.json", show)
	changed := map[string]int{}
	for _, s := range show.Sections {
		changed[s.ID] = s.Changed
	}
	want := map[string]int{".": 5, "Events": 4, "Events/Retention": 3, "Store": 0, "_unassigned": 1}
	if !reflect.DeepEqual(changed, want) {
		t.Errorf("changed = %v, want %v", changed, want)
	}
	if show.Kind != "worktree" || show.Base != fixedCommit || len(show.Symbols) == 0 {
		t.Errorf("show = %+v", show)
	}
	plain, err := ShowOf(wi, imp, "")
	if err != nil || plain.Symbols != nil {
		t.Errorf("no file: %v, symbols %v", err, plain.Symbols)
	}
	if _, err := ShowOf(wi, imp, "no/such.go"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown file: %v", err)
	}
	clean := &WorktreeIndex{Index: wi.Base, Base: wi.Base}
	if s, err := ShowOf(clean, ImpactOf(wi.Base, wi.Base, nil), ""); err != nil || s.Kind != "commit" || s.Sections[0].Changed != 0 {
		t.Errorf("clean show = %+v, %v", s, err)
	}
}

func TestOutlineImpactShowFixturesRoundTrip(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		dir string
		new func() any
	}{
		{"show", func() any { return new(Show) }},
		{"outline", func() any { return new(Outline) }},
		{"impact", func() any { return new(Impact) }},
		{"marks", func() any { return new(Marks) }},
	} {
		files, err := filepath.Glob(filepath.Join("testdata", "fixtures", tc.dir, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s fixtures = %v, %v", tc.dir, files, err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			v := tc.new()
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.DisallowUnknownFields()
			if err := dec.Decode(v); err != nil {
				t.Errorf("%s: %v", f, err)
				continue
			}
			out, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(asAny(t, b), asAny(t, out)) {
				t.Errorf("%s does not round trip", f)
			}
		}
	}
}

func TestImpactNonGoSymbols(t *testing.T) {
	t.Parallel()
	py := func(hash string) *Index {
		s := fn("app/a.py#total", "app/a.py")
		s.Hash = hash
		ix := marksIndex(s, fn("app/a.py#keep", "app/a.py"))
		ix.Files = append(ix.Files, File{Path: "README.md", Lang: "md", Lines: 1, Section: "."})
		ix.sort()
		return ix
	}
	base, head := py("old"), py("new")
	imp := ImpactOf(base, head, []Change{{Path: "app/a.py", Status: "M"}, {Path: "README.md", Status: "M"}})
	if len(imp.Symbols) != 1 || imp.Symbols[0].ID != "app/a.py#total" || imp.Symbols[0].Change != "modified" {
		t.Fatalf("symbols = %+v", imp.Symbols)
	}
	got := imp.changedCounts(head, head, base)
	if want := map[string]int{".": 2, "app": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("changed counts = %v, want %v", got, want)
	}
}

func TestImpactModuleNotUntested(t *testing.T) {
	t.Parallel()
	mk := func(hash string) *Index {
		mod := fn("src/a.ts#__module__", "src/a.ts")
		mod.Kind, mod.Hash = "module", hash
		alias := fn("src/a.ts#b", "src/a.ts")
		alias.Kind, alias.Hash = "alias", hash
		ix := marksIndex(mod, alias)
		ix.sort()
		return ix
	}
	base, head := mk("old"), mk("new")
	imp := ImpactOf(base, head, []Change{{Path: "src/a.ts", Status: "M"}})
	if len(imp.Symbols) != 2 {
		t.Fatalf("symbols = %+v", imp.Symbols)
	}
	for _, s := range imp.Symbols {
		if s.Untested {
			t.Errorf("%s is untested", s.ID)
		}
	}
}

// ids makes the IDs of graphIndex symbols.
func ids(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "p#" + n
	}
	return out
}

// graphIndex makes an index of empty functions with the given call edges. The names in tests are tests.
// A name with the suffix "_test" is in a test file.
func graphIndex(names, tests []string, calls [][2]string) *Index {
	ix := &Index{Schema: SchemaVersion, Kind: "commit", Sections: []Section{{ID: ".", Name: "g"}}}
	for _, n := range names {
		file := "p/p.go"
		if strings.HasSuffix(n, "_test") {
			file = "p/p_test.go"
		}
		ix.Symbols = append(ix.Symbols, Symbol{ID: "p#" + n, Kind: "func", Name: n, File: file, Lines: [2]int{1, 2}, Section: ".", Test: slices.Contains(tests, n)})
	}
	for _, c := range calls {
		ix.Calls = append(ix.Calls, Call{From: "p#" + c[0], To: "p#" + c[1], Count: 1, Via: "static"})
	}
	ix.sort()
	ix.link()
	return ix
}

// sampleWorktree gives a worktree of the sample with one change of each kind: a changed body, a changed doc comment,
// a removed function, a new file and a changed README. The commits and the root name are fixed.
func sampleWorktree(t *testing.T) *WorktreeIndex {
	t.Helper()
	return sampleWorktreeWith(t, nil)
}

// sampleWorktreeWith is sampleWorktree with more changes: edit runs on the folder before the index.
func sampleWorktreeWith(t *testing.T, edit func(dir string)) *WorktreeIndex {
	t.Helper()
	dir, _ := sampleRepo(t)
	retention := read(t, dir, "events/retention.go")
	retention = strings.Replace(retention, "\treturn r.app.Append(ctx, store.Event{Kind: \"sweep\"})", "\tr.walk(1)\n\treturn r.app.Append(ctx, store.Event{Kind: \"sweep\"})", 1)
	retention = strings.Replace(retention, "// Twice walks two times.\nfunc (r *Retention) Twice() int {\n\treturn r.walk(1) + r.walk(2)\n}\n\n", "", 1)
	retention = strings.Replace(retention, "each hour", "every hour", 1)
	write(t, dir, "events/retention.go", retention)
	write(t, dir, "events/sweep.go", "package events\n\nimport \"context\"\n\n// Sweep runs one sweep.\nfunc Sweep(r *Retention) error {\n\treturn r.Run(context.Background())\n}\n")
	write(t, dir, "README.md", read(t, dir, "README.md")+"More text.\n")
	if edit != nil {
		edit(dir)
	}
	s, _ := newCountingStore()
	wi, err := s.Worktree(context.Background(), Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	ix, base := wi.Index.Clone(), wi.Base.Clone()
	ix.Commit, ix.Base, base.Commit = goldenHead, fixedCommit, fixedCommit
	for _, in := range []*Index{ix, base} {
		in.Sections[0].Name = "sample" // the root section has the name of the temporary folder
	}
	return &WorktreeIndex{Index: ix, Base: base, Changes: wi.Changes, Dirty: true}
}

// checkGolden compares v with a fixture as JSON. With -update it writes the fixture first.
func checkGolden(t *testing.T, name string, v any) {
	t.Helper()
	path := filepath.Join("testdata", "fixtures", name)
	var compact bytes.Buffer
	enc := json.NewEncoder(&compact)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	if *update {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, compact.Bytes(), "", "  "); err != nil {
			t.Fatal(err)
		}
		pretty.WriteByte('\n')
		if err := os.WriteFile(path, pretty.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asAny(t, want), asAny(t, compact.Bytes())) {
		t.Errorf("output differs from %s; run with -update and check the diff", path)
	}
}
