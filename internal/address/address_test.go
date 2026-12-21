package address

import (
	"errors"
	"net/url"
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	const home = "/home/u"
	tests := []struct {
		name   string
		raw    string
		path   string
		view   View
		rest   string
		lines  Lines
		query  map[string][]string
		suffix bool
		legacy bool
		err    error
	}{
		{name: "root", raw: "/", path: "/", view: ViewWorkspaces},
		{name: "home", raw: "/~/p/a.go", path: "/home/u/p/a.go"},
		{name: "url hash line", raw: "http://127.0.0.1:7691/~/p/a.go#L3", path: "/home/u/p/a.go", lines: Lines{Line: 3}},
		{name: "line range", raw: "/~/p/a.go#L3-L9", path: "/home/u/p/a.go", lines: Lines{Line: 3, End: 9}},
		{name: "old side", raw: "/~/p/a.go#O7", path: "/home/u/p/a.go", lines: Lines{Line: 7, Side: SideOld}},
		{name: "suffix", raw: "/~/p/a.go:12", path: "/home/u/p/a.go", lines: Lines{Line: 12}, suffix: true},
		{name: "suffix range", raw: "/~/p/a.go:12-20", path: "/home/u/p/a.go", lines: Lines{Line: 12, End: 20}, suffix: true},
		{name: "blob", raw: "/~/p/-/blob/feature/x/a.go", path: "/home/u/p", view: ViewBlob, rest: "feature/x/a.go"},
		{name: "diff query", raw: "/~/p/-/diff/a.go?base=checkout", path: "/home/u/p", view: ViewDiff, rest: "a.go", query: map[string][]string{"base": {"checkout"}}},
		{name: "dash segment", raw: "/~/p/%2D/x.go", path: "/home/u/p/-/x.go"},
		{name: "relative", raw: "a.go", err: ErrBadAddress},
		{name: "bad view", raw: "/~/p/-/nope", err: ErrBadAddress},
		{name: "compare no dots", raw: "/~/p/-/compare/main", err: ErrBadAddress},
		{name: "dotdot", raw: "/~/p/../x", err: ErrBadAddress},
		{name: "legacy", raw: "/?wt=arbor&f=a.go&kind=code", path: "/", view: ViewWorkspaces, query: map[string][]string{"wt": {"arbor"}, "f": {"a.go"}, "kind": {"code"}}, legacy: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, err := Parse(tc.raw, home)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if a.Path != tc.path || a.View != tc.view || a.Rest != tc.rest || a.Lines != tc.lines || a.Suffix != tc.suffix || a.Legacy != tc.legacy {
				t.Errorf("Parse = %+v", a)
			}
			if tc.query != nil && !reflect.DeepEqual(map[string][]string(a.Query), tc.query) {
				t.Errorf("Query = %v, want %v", a.Query, tc.query)
			}
		})
	}
}

func TestSplitLines(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in    string
		path  string
		lines Lines
		ok    bool
	}{
		{"a.go:12", "a.go", Lines{Line: 12}, true},
		{"a.go:12-20", "a.go", Lines{Line: 12, End: 20}, true},
		{"a.go", "a.go", Lines{}, false},
		{"a:b.go", "a:b.go", Lines{}, false},
		{"a.go:", "a.go:", Lines{}, false},
		{"C:12x", "C:12x", Lines{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			path, lines, ok := SplitLines(tc.in)
			if path != tc.path || lines != tc.lines || ok != tc.ok {
				t.Errorf("SplitLines(%q) = %q, %+v, %v", tc.in, path, lines, ok)
			}
		})
	}
}

func TestLinesHash(t *testing.T) {
	t.Parallel()
	tests := []struct {
		lines Lines
		want  string
	}{
		{Lines{}, ""},
		{Lines{Line: 272}, "#L272"},
		{Lines{Line: 272, End: 290}, "#L272-L290"},
		{Lines{Line: 268, Side: SideOld}, "#O268"},
		{Lines{Line: 268, End: 270, Side: SideOld}, "#O268-O270"},
	}
	for _, tc := range tests {
		if got := tc.lines.Hash(); got != tc.want {
			t.Errorf("Hash(%+v) = %q, want %q", tc.lines, got, tc.want)
		}
	}
}

func TestParseURLQuery(t *testing.T) {
	t.Parallel()
	u, err := url.Parse("http://127.0.0.1:7691/~/p/-/changes?part=.wt%2Fa&base=checkout")
	if err != nil {
		t.Fatal(err)
	}
	a, err := Parse(u.String(), "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if a.View != ViewChanges || a.Path != "/home/u/p" || a.Rest != "" {
		t.Errorf("address = %+v", a)
	}
	if got := a.Query["part"]; !reflect.DeepEqual(got, []string{".wt/a"}) || a.Query.Get("base") != "checkout" {
		t.Errorf("query = %v", a.Query)
	}
}
