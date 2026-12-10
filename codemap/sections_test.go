package codemap

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestFolderLens(t *testing.T) {
	t.Parallel()
	files := []File{
		{Path: "main.go", Lines: 10},
		{Path: "README.md", Lines: 2},
		{Path: "cmd/a/x.go", Lines: 5},
		{Path: "cmd/b.go", Lines: 3},
	}
	sections, out := FolderLens{Root: "repo"}.Assign(files)
	want := []Section{
		{ID: ".", Name: "repo", Files: 4, Lines: 20},
		{ID: "cmd", Parent: ".", Name: "cmd", Files: 2, Lines: 8},
		{ID: "cmd/a", Parent: "cmd", Name: "a", Files: 1, Lines: 5},
	}
	if !reflect.DeepEqual(sections, want) {
		t.Errorf("sections = %+v", sections)
	}
	for i, w := range []string{".", ".", "cmd/a", "cmd"} {
		if out[i].Section != w {
			t.Errorf("%s section = %q, want %q", out[i].Path, out[i].Section, w)
		}
	}
	if files[0].Section != "" {
		t.Error("Assign must not change its input")
	}
}

func TestFolderLensFullSample(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t, ".atlas", ".atlas/areas.yaml")
	ix, err := newTestBuilder().Full(t.Context(), NewCommitTree(ExecGit{}, dir, commit), commit, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if ix.Lens != "folder" {
		t.Fatalf("lens = %s", ix.Lens)
	}
	var ids []string
	for _, s := range ix.Sections {
		ids = append(ids, s.ID)
	}
	if want := []string{".", "broken", "cmd", "events", "lib", "store"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("sections = %v", ids)
	}
	root, _ := ix.Section(".")
	events, _ := ix.Section("events")
	if root.Files != 12 || root.Symbols != 26 || events.Files != 3 || events.Symbols != 11 {
		t.Errorf("root %+v, events %+v", root, events)
	}
	if s, _ := ix.Symbol("events#Retention.Run"); s.Section != "events" {
		t.Errorf("section of Run = %q", s.Section)
	}
}

func TestAreaLens(t *testing.T) {
	t.Parallel()
	areas := []Area{
		{Name: "Events/Retention", Kind: "core", Paths: []string{"events/retention*.go"}},
		{Name: "Events", Paths: []string{"events/**"}},
		{Name: "Deep/A/B", Paths: []string{"deep/**/*.go"}},
		{Name: "Empty", Paths: []string{"nothing/**"}},
	}
	files := []File{
		{Path: "events/retention.go", Lines: 10},
		{Path: "events/retention_test.go", Lines: 5},
		{Path: "events/other.go", Lines: 2},
		{Path: "deep/x/y/z.go", Lines: 1},
		{Path: "main.go", Lines: 4},
	}
	sections, out := NewAreaLens("repo", areas).Assign(files)
	want := []Section{
		{ID: ".", Name: "repo", Files: 5, Lines: 22},
		{ID: "Deep", Parent: ".", Name: "Deep", Files: 1, Lines: 1},
		{ID: "Deep/A", Parent: "Deep", Name: "A", Files: 1, Lines: 1},
		{ID: "Deep/A/B", Parent: "Deep/A", Name: "B", Files: 1, Lines: 1},
		{ID: "Events", Parent: ".", Name: "Events", Files: 3, Lines: 17},
		{ID: "Events/Retention", Parent: "Events", Name: "Retention", Kind: "core", Files: 2, Lines: 15},
		{ID: "_unassigned", Parent: ".", Name: "No area", Files: 1, Lines: 4},
	}
	if !reflect.DeepEqual(sections, want) {
		t.Errorf("sections = %+v", sections)
	}
	for i, w := range []string{"Events/Retention", "Events/Retention", "Events", "Deep/A/B", "_unassigned"} {
		if out[i].Section != w {
			t.Errorf("%s section = %q, want %q", out[i].Path, out[i].Section, w)
		}
	}
}

func TestParseAreas(t *testing.T) {
	t.Parallel()
	valid := []struct {
		name, in string
		want     []Area
	}{
		{"block list", "version: 1\nareas:\n  - name: A\n    kind: core\n    paths:\n      - a/**\n      - b/*.go\n", []Area{{Name: "A", Kind: "core", Paths: []string{"a/**", "b/*.go"}}}},
		{"flow list", "version: 1\nareas:\n  - name: A/B\n    paths: [a/x, \"b/*.go\", '*.md']\n", []Area{{Name: "A/B", Paths: []string{"a/x", "b/*.go", "*.md"}}}},
		{"comments", "# top\nversion: 1 # one\nareas:\n  # note\n  - name: A # a\n    paths: [\"a#b/**\"] # end\n", []Area{{Name: "A", Paths: []string{"a#b/**"}}}},
		{"dash at column 0", "version: 1\nareas:\n- name: A\n  paths:\n  - a/**\n- name: B\n  paths: [b/**]\n", []Area{{Name: "A", Paths: []string{"a/**"}}, {Name: "B", Paths: []string{"b/**"}}}},
		{"empty list", "version: 1\nareas:\n", nil},
		{"windows line ends", "version: 1\r\nareas:\r\n  - name: A\r\n    paths: [a]\r\n", []Area{{Name: "A", Paths: []string{"a"}}}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseAreas([]byte(tc.in))
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
	invalid := []struct {
		name, in, msg string
	}{
		{"tab indent", "version: 1\nareas:\n\t- name: A\n", "line 3: tab"},
		{"unknown key", "version: 1\nareas:\n  - name: A\n    color: red\n    paths: [a]\n", "line 4: unknown key"},
		{"unknown top key", "version: 1\nextra: 2\n", "line 2: unknown key"},
		{"anchor", "version: 1\nareas:\n  - name: &x A\n    paths: [a]\n", "line 3"},
		{"alias in flow", "version: 1\nareas:\n  - name: A\n    paths: [*a]\n", "line 4"},
		{"block scalar", "version: 1\nareas:\n  - name: A\n    paths: |\n", "line 4"},
		{"bad kind", "version: 1\nareas:\n  - name: A\n    kind: big\n    paths: [a]\n", "line 4: kind"},
		{"duplicate name", "version: 1\nareas:\n  - name: A\n    paths: [a]\n  - name: A\n    paths: [b]\n", "duplicate area"},
		{"duplicate key", "version: 1\nareas:\n  - name: A\n    name: B\n    paths: [a]\n", "line 4: duplicate key"},
		{"no paths", "version: 1\nareas:\n  - name: A\n", "no paths"},
		{"bad glob class", "version: 1\nareas:\n  - name: A\n    paths: [\"a/[x]\"]\n", "line 4: bad glob"},
		{"bad glob braces", "version: 1\nareas:\n  - name: A\n    paths: [\"a/{x,y}\"]\n", "line 4: bad glob"},
		{"embedded double star", "version: 1\nareas:\n  - name: A\n    paths: [\"a**b\"]\n", "line 4: bad glob"},
		{"missing version", "areas:\n  - name: A\n    paths: [a]\n", "version"},
		{"wrong version", "version: 2\nareas:\n", "line 1"},
		{"missing areas", "version: 1\n", "areas"},
		{"reserved name", "version: 1\nareas:\n  - name: _unassigned\n    paths: [a]\n", "reserved"},
		{"empty segment", "version: 1\nareas:\n  - name: A//B\n    paths: [a]\n", "bad area name"},
		{"indented key outside areas", "version: 1\n  areas:\n", "line 2"},
		{"nested flow", "version: 1\nareas:\n  - name: A\n    paths: [[a]]\n", "line 4"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseAreas([]byte(tc.in))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.msg) {
				t.Errorf("err = %v, want ErrInvalid with %q", err, tc.msg)
			}
		})
	}
}

func TestMatchGlob(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern, path string
		want          bool
	}{
		{"main.go", "main.go", true},
		{"main.go", "x/main.go", false},
		{"*.go", "main.go", true},
		{"*.go", "x/main.go", false},
		{"events/*.go", "events/a.go", true},
		{"events/*.go", "events/sub/a.go", false},
		{"events/retention*.go", "events/retention_test.go", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"a?c", "a/c", false},
		{"**/x.go", "x.go", true},
		{"**/x.go", "a/b/x.go", true},
		{"**/x.go", "a/b/y.go", false},
		{"events/**", "events/a.go", true},
		{"events/**", "events/a/b/c.go", true},
		{"events/**", "other/a.go", false},
		{"a/**/z.go", "a/z.go", true},
		{"a/**/z.go", "a/b/c/z.go", true},
		{"a/**/z.go", "b/z.go", false},
		{"**", "anything/at/all", true},
		{"*", "a/b", false},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXbYY", false},
	}
	for _, tc := range tests {
		if got := matchGlob(tc.pattern, tc.path); got != tc.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}
