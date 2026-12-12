package codemap

import (
	"errors"
	"path"
	"slices"
	"strings"
	"testing"
)

func TestMarkKindOf(t *testing.T) {
	t.Parallel()
	tests := []struct{ fact, want string }{
		{"db", MarkSQL}, {"disk", MarkFile}, {"in", MarkIn}, {"out", MarkOut}, {"net", MarkOut}, {"proc", MarkExe},
		{"loop", MarkLoop}, {"wait", MarkWait}, {"conc", MarkConc}, {"cpu", MarkCPU}, {"later", ""}, {"", ""},
		{"mat", MarkMat}, {"jinja", MarkLoop}, {"incr", ""},
	}
	for _, tc := range tests {
		if got := MarkKindOf(Fact{Kind: tc.fact}); got != tc.want {
			t.Errorf("MarkKindOf(%s) = %q, want %q", tc.fact, got, tc.want)
		}
	}
}

func TestFactOp(t *testing.T) {
	t.Parallel()
	tests := []struct{ kind, value, want string }{
		{"db", "INSERT runs", "C"}, {"db", "REPLACE kv", "C"}, {"db", "SELECT runs", "R"}, {"db", "WITH", "R"},
		{"db", "UPDATE runs", "U"}, {"db", "DELETE runs", "D"}, {"db", "CREATE runs", "S"}, {"db", "DROP runs", "S"},
		{"db", "ALTER runs", "S"}, {"db", "PRAGMA", "S"}, {"db", "VACUUM", "S"},
		{"disk", "os.ReadFile", "R"}, {"disk", "filepath.WalkDir", "R"}, {"disk", "os.Stat", "R"},
		{"disk", "os.WriteFile", "W"}, {"disk", "os.MkdirAll", "W"}, {"disk", "os.Remove", "D"}, {"disk", "os.RemoveAll", "D"},
		{"in", "http.HandleFunc", "S"}, {"out", "http.Get", "C"}, {"net", "http.Get", "C"}, {"proc", "exec.Command", "X"},
		{"loop", "p#F", ""}, {"wait", "time.Sleep", ""}, {"conc", "go", ""}, {"cpu", "sort.Slice", ""},
	}
	for _, tc := range tests {
		if got := FactOp(Fact{Kind: tc.kind, Value: tc.value}); got != tc.want {
			t.Errorf("FactOp(%s %s) = %q, want %q", tc.kind, tc.value, got, tc.want)
		}
	}
}

func TestFactOpUsesOp(t *testing.T) {
	t.Parallel()
	if got := FactOp(Fact{Kind: "disk", Value: "fs.readFile", Op: "R"}); got != "R" {
		t.Errorf("FactOp with Op = %q, want R", got)
	}
	if got := FactOp(Fact{Kind: "disk", Value: "fs.readFile"}); got != "W" {
		t.Errorf("FactOp without Op = %q, want W", got)
	}
}

func TestMarksNonGoFileChanged(t *testing.T) {
	t.Parallel()
	head := marksIndex(fn("app/a.py#total", "app/a.py"), fn("app/a.py#keep", "app/a.py"))
	imp := &Impact{
		Symbols: []ImpactSymbol{{ID: "app/a.py#total", File: "app/a.py", Section: "app", Change: "modified"}},
		Files:   []ImpactFile{{Path: "app/a.py", Status: "M", Section: "app"}, {Path: "app/data.csv", Status: "M", Section: "app"}},
	}
	m := &marker{head: head, base: head, imp: imp}
	if got := m.fileChanged("app/a.py"); got != 1 {
		t.Errorf("fileChanged(a.py) = %d, want 1", got)
	}
	if got := m.fileChanged("app/data.csv"); got != 1 {
		t.Errorf("fileChanged(data.csv) = %d, want 1", got)
	}
}

func TestMarksOfStates(t *testing.T) {
	t.Parallel()
	sql := func(detail string, line int) Fact {
		return Fact{Kind: "db", Value: "SELECT runs", Detail: detail, Line: line, Src: "static"}
	}
	write := func(line int) Fact { return Fact{Kind: "disk", Value: "os.WriteFile", Line: line, Src: "static"} }
	tests := []struct {
		name       string
		head, base []Fact
		want       []string
	}{
		{"same", []Fact{write(3)}, []Fact{write(3)}, []string{"file same"}},
		{"only in head", []Fact{write(3)}, nil, []string{"file new"}},
		{"only in base", nil, []Fact{write(3)}, []string{"file removed"}},
		{"other SQL text", []Fact{sql("SELECT a FROM runs", 3)}, []Fact{sql("SELECT b FROM runs", 3)}, []string{"sql changed SELECT b FROM runs"}},
		{"line move", []Fact{write(5)}, []Fact{write(3)}, []string{"file same"}},
		{"one of two removed", []Fact{write(3)}, []Fact{write(3), write(4)}, []string{"file changed"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			head := marksIndex(fn("a#F", "a/x.go", tc.head...))
			base := marksIndex(fn("a#F", "a/x.go", tc.base...))
			out, err := MarksOf(&WorktreeIndex{Index: head, Base: base}, nil, Focus{Kind: FocusFile, ID: "a/x.go"})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range out.Symbols {
				for _, mk := range s.Marks {
					got = append(got, strings.TrimSpace(mk.Kind+" "+mk.State+" "+mk.Base))
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("marks = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMarksLoopReach(t *testing.T) {
	t.Parallel()
	db := Fact{Kind: "db", Value: "SELECT runs", Line: 1, Src: "static"}
	loop := Fact{Kind: "loop", Value: "p#A", Line: 2, Src: "static"}
	chain := func(last string, facts ...Fact) []Symbol {
		var out []Symbol
		for _, n := range strings.Split("ABCDE"[:strings.Index("ABCDE", last)+1], "") {
			s := fn("p#"+n, "p/p.go")
			if n == last {
				s.Facts = facts
			}
			out = append(out, s)
		}
		return out
	}
	calls := func(via string, ids ...string) []Call {
		var out []Call
		for i := 1; i < len(ids); i++ {
			out = append(out, Call{From: "p#" + ids[i-1], To: "p#" + ids[i], Count: 1, Via: via})
		}
		return out
	}
	tests := []struct {
		name       string
		head, base *Index
		want       []string
	}{
		{"db 2 levels down", withCalls(marksIndex(append(chain("C", db), fn("p#F", "p/p.go", loop))...), calls("static", "A", "B", "C")), nil, []string{"p#A new sql"}},
		{"db 3 edges down", withCalls(marksIndex(append(chain("D", db), fn("p#F", "p/p.go", loop))...), calls("static", "A", "B", "C", "D")), nil, []string{"p#A new sql"}},
		{"only through impl", withCalls(marksIndex(append(chain("B", db), fn("p#F", "p/p.go", loop))...), calls("impl", "A", "B")), nil, nil},
		{"5 levels down", withCalls(marksIndex(append(chain("E", db), fn("p#F", "p/p.go", loop))...), calls("static", "A", "B", "C", "D", "E")), nil, nil},
		{"in below", withCalls(marksIndex(append(chain("B", Fact{Kind: "in", Value: "http.HandleFunc", Src: "static"}), fn("p#F", "p/p.go", loop))...), calls("static", "A", "B")), nil, nil},
		{"disk in a loop", marksIndex(fn("p#F", "p/p.go", Fact{Kind: "disk", Value: "os.ReadFile", Line: 3, Src: "static", InLoop: true})), nil, []string{"os.ReadFile new file"}},
		{
			"I/O only in head", marksIndex(fn("p#A", "p/p.go", db), fn("p#F", "p/p.go", loop)),
			marksIndex(fn("p#A", "p/p.go"), fn("p#F", "p/p.go", loop)), []string{"p#A new sql"},
		},
		{"same in both", marksIndex(fn("p#A", "p/p.go", db), fn("p#F", "p/p.go", loop)), marksIndex(fn("p#A", "p/p.go", db), fn("p#F", "p/p.go", loop)), []string{"p#A same sql"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := tc.base
			if base == nil {
				base = marksIndex()
			}
			out, err := MarksOf(&WorktreeIndex{Index: tc.head, Base: base}, nil, Focus{Kind: FocusFile, ID: "p/p.go"})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range out.Symbols {
				for _, mk := range s.Marks {
					if mk.Kind == MarkLoop && s.ID == "p#F" {
						got = append(got, mk.Value+" "+mk.State+" "+strings.Join(mk.Reach, ","))
					}
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("loop marks = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMarksOfFocus(t *testing.T) {
	t.Parallel()
	head := marksIndex(
		fn(".#R", "x.go", Fact{Kind: "disk", Value: "os.WriteFile", Line: 2, Src: "static"}),
		fn("a#Y", "a/y.go", Fact{Kind: "db", Value: "SELECT runs", Detail: "SELECT a FROM runs", Line: 2, Src: "static"}),
		fn("a/b#Z", "a/b/z.go", Fact{Kind: "in", Value: "http.HandleFunc", Detail: "/x", Line: 2, Src: "static"}),
	)
	base := marksIndex(
		fn(".#R", "x.go", Fact{Kind: "disk", Value: "os.WriteFile", Line: 2, Src: "static"}),
		fn("a#Y", "a/y.go", Fact{Kind: "db", Value: "SELECT runs", Detail: "SELECT a FROM runs", Line: 2, Src: "static"}),
		fn("a/b#Z", "a/b/z.go", Fact{Kind: "in", Value: "http.HandleFunc", Detail: "/x", Line: 2, Src: "static"}),
		fn("a/b#Old", "a/b/z.go", Fact{Kind: "proc", Value: "exec.Command", Detail: "git", Line: 9, Src: "static"}),
	)
	wi := &WorktreeIndex{Index: head, Base: base}
	imp := ImpactOf(base, head, []Change{{Path: "a/b/z.go", Status: "M"}})
	mark := func(t *testing.T, f Focus) *Marks {
		t.Helper()
		out, err := MarksOf(wi, imp, f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("root", func(t *testing.T) {
		t.Parallel()
		out := mark(t, Focus{Kind: FocusSection, ID: "."})
		if got := cellIDs(out.Cells); !slices.Equal(got, []string{"a:section", "x.go:file"}) {
			t.Errorf("cells = %v", got)
		}
		var kinds []string
		for _, k := range out.Kinds {
			kinds = append(kinds, k.Kind)
		}
		if !slices.Equal(kinds, markKinds()) {
			t.Errorf("kinds = %v", kinds)
		}
		if exe := out.Kinds[4]; exe.Count != 0 || exe.Removed != 1 || exe.State != StateRemoved {
			t.Errorf("exe count = %+v", exe)
		}
		var nodes []string
		for _, n := range out.Nodes {
			nodes = append(nodes, n.ID+":"+n.Kind+":"+n.State)
		}
		if !slices.Equal(nodes, []string{".:section:same", "a:section:changed"}) {
			t.Errorf("nodes = %v", nodes)
		}
		if got := edgeTexts(out.Edges); !slices.Equal(got, []string{". > file:os.WriteFile same", "a > exe:git removed", "a > sql:runs@a same", "in:HTTP server > a same"}) {
			t.Errorf("edges = %v", got)
		}
		if c := out.Cells[0]; c.Changed != 1 || len(c.Marks) != 3 {
			t.Errorf("cell a = %+v", c)
		}
	})

	t.Run("section", func(t *testing.T) {
		t.Parallel()
		out := mark(t, Focus{Kind: FocusSection, ID: "a"})
		if got := cellIDs(out.Cells); !slices.Equal(got, []string{"a/b:section", "a/y.go:file"}) {
			t.Errorf("cells = %v", got)
		}
		var nodes []string
		for _, n := range out.Nodes {
			nodes = append(nodes, n.ID+":"+n.Kind+":"+n.State)
		}
		if !slices.Equal(nodes, []string{"a#Y:symbol:same", "a/b#Old:symbol:removed", "a/b#Z:symbol:same"}) {
			t.Errorf("nodes = %v", nodes)
		}
		cells := map[string]string{}
		for _, r := range out.Resources {
			cells[r.Key] = strings.Join(r.Cells, ",")
		}
		want := map[string]string{"sql:runs@a": "a/y.go", "in:HTTP server": "a/b", "exe:git": "a/b"}
		for k, v := range want {
			if cells[k] != v {
				t.Errorf("resource %s cells = %q, want %q", k, cells[k], v)
			}
		}
		if len(out.Symbols) != 0 {
			t.Errorf("a section focus has symbols: %+v", out.Symbols)
		}
	})

	t.Run("file", func(t *testing.T) {
		t.Parallel()
		out := mark(t, Focus{Kind: FocusFile, ID: "a/b/z.go"})
		if len(out.Cells) != 0 {
			t.Errorf("cells = %+v", out.Cells)
		}
		var syms []string
		for _, s := range out.Symbols {
			syms = append(syms, s.ID+":"+s.Change)
		}
		if !slices.Equal(syms, []string{"a/b#Old:removed", "a/b#Z:"}) {
			t.Errorf("symbols = %v", syms)
		}
	})

	t.Run("errors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			f    Focus
			want error
		}{
			{Focus{Kind: FocusSection, ID: "nope"}, ErrNotFound},
			{Focus{Kind: FocusFile, ID: "nope.go"}, ErrNotFound},
			{Focus{Kind: FocusSymbol, ID: "a#Y"}, ErrInvalid},
		} {
			if _, err := MarksOf(wi, imp, tc.f); !errors.Is(err, tc.want) {
				t.Errorf("%+v: err = %v, want %v", tc.f, err, tc.want)
			}
		}
	})
}

func TestMarksSkipsTests(t *testing.T) {
	t.Parallel()
	ix := marksIndex(
		fn("a#Helper", "a/y_test.go", Fact{Kind: "disk", Value: "os.WriteFile", Line: 2, Src: "static"}),
		fn("a#Y", "a/y.go"),
	)
	out, err := MarksOf(&WorktreeIndex{Index: ix, Base: ix}, nil, Focus{Kind: FocusSection, ID: "."})
	if err != nil {
		t.Fatal(err)
	}
	if k := out.Kinds[1]; k.Kind != MarkFile || k.Count != 0 || len(out.Resources) != 0 {
		t.Errorf("file kind = %+v, resources %+v", k, out.Resources)
	}
}

func TestMarksGolden(t *testing.T) {
	t.Parallel()
	wi := sampleWorktree(t)
	imp := ImpactOf(wi.Base, wi.Index, wi.Changes)
	for _, tc := range []struct {
		name string
		f    Focus
	}{
		{"marks/sample.json", Focus{Kind: FocusSection, ID: "."}},
		{"marks/sample-file.json", Focus{Kind: FocusFile, ID: "events/retention.go"}},
	} {
		out, err := MarksOf(wi, imp, tc.f)
		if err != nil {
			t.Fatal(err)
		}
		out.Worktree = "sample"
		checkGolden(t, tc.name, out)
	}
}

func TestMarkKindsQuery(t *testing.T) {
	t.Parallel()
	facts := []Fact{
		{Kind: "join", Value: "orders", Detail: "inner", Line: 2, Src: "static", Cols: []string{"orders.uid", "users.id"}},
		{Kind: "scan", Value: "users", Detail: "no filter", Line: 2, Src: "static"},
		{Kind: "star", Value: "*", Line: 2, Src: "static"},
		{Kind: "sort", Value: "order", Detail: "name", Line: 2, Src: "static"},
	}
	for _, f := range facts {
		if got := MarkKindOf(f); got != f.Kind {
			t.Errorf("MarkKindOf(%s) = %q", f.Kind, got)
		}
		if got := FactOp(f); got != "" {
			t.Errorf("FactOp(%s) = %q, want none", f.Kind, got)
		}
	}
	head := marksIndex(fn("a#Q", "a/q.go", facts...))
	out, err := MarksOf(&WorktreeIndex{Index: head, Base: head}, nil, Focus{Kind: FocusSection, ID: "."})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, r := range out.Resources {
		keys = append(keys, r.Key)
	}
	if !slices.Equal(keys, []string{"join:orders", "scan:users", "sort:order", "star:*"}) {
		t.Errorf("resources = %q", keys)
	}
	counts := map[string]int{}
	for _, k := range out.Kinds {
		counts[k.Kind] = k.Count
	}
	for _, k := range []string{MarkJoin, MarkScan, MarkStar, MarkSort} {
		if counts[k] != 1 {
			t.Errorf("count of %s = %d, want 1 (kinds %+v)", k, counts[k], out.Kinds)
		}
	}
	if len(out.Edges) != 0 {
		t.Errorf("edges = %q, want none", edgeTexts(out.Edges))
	}
}

func TestMarksJinjaLoop(t *testing.T) {
	t.Parallel()
	model := fn("m/a.sql#a", "m/a.sql",
		Fact{Kind: "mat", Value: "incremental", Line: 1, Src: "static"},
		Fact{Kind: "incr", Value: "is_incremental", Detail: "where x > 1", Line: 3, Src: "static"},
		Fact{Kind: "jinja", Value: "for c in cols", Line: 5, Src: "static"},
		Fact{Kind: "loop", Value: "m/a.sql#b", Line: 6, Src: "static"},
	)
	model.Kind = "model"
	callee := fn("m/a.sql#b", "m/a.sql", Fact{Kind: "db", Value: "SELECT t", Line: 1, Src: "static"})
	head := marksIndex(model, callee)
	out, err := MarksOf(&WorktreeIndex{Index: head, Base: head}, nil, Focus{Kind: FocusFile, ID: "m/a.sql"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range out.Symbols {
		if s.ID != model.ID {
			continue
		}
		for _, mk := range s.Marks {
			got = append(got, mk.Kind+" "+mk.Fact+" "+mk.Value+" "+strings.Join(mk.Reach, ","))
		}
	}
	want := []string{"mat mat incremental ", "loop jinja for c in cols ", "loop loop m/a.sql#b sql"}
	if !slices.Equal(got, want) {
		t.Errorf("marks = %q, want %q", got, want)
	}
	if FactOp(Fact{Kind: "mat", Value: "table"}) != "" {
		t.Error("FactOp(mat) is not empty")
	}
}

func TestResourceOfScriptSQLDir(t *testing.T) {
	t.Parallel()
	mk := Mark{Kind: MarkSQL, Value: "SELECT users"}
	if r := resourceOf(mk, Symbol{ID: "src/db/users.ts#find", File: "src/db/users.ts"}); r.Dir != "src/db" || r.Key != "sql:users@src/db" {
		t.Errorf("script resource = %+v", r)
	}
	if r := resourceOf(mk, Symbol{ID: "events#Store.Find", File: "events/store.go"}); r.Dir != "events" {
		t.Errorf("go resource = %+v", r)
	}
}

func TestReachIOPaths(t *testing.T) {
	t.Parallel()
	call := func(from, to, via string) Call { return Call{From: from, To: to, Count: 1, Via: via} }
	hits := func(ix *Index, depth int) []string {
		var out []string
		for _, h := range ix.reachIO("a#A", depth) {
			out = append(out, h.Kind+" "+strings.Join(h.Path, ">"))
		}
		return out
	}
	chainIx := withCalls(marksIndex(
		fn("a#A", "a/a.go", fact("out", "http.Get", 2)),
		fn("a#B", "a/a.go"),
		fn("a#C", "a/a.go", fact("db", "SELECT t", 3), fact("disk", "os.ReadFile", 4), fact("db", "DELETE t", 5)),
	), []Call{call("a#A", "a#B", "static"), call("a#B", "a#C", "static")})
	if got, want := hits(chainIx, 4), []string{"out a#A", "sql a#A>a#B>a#C", "file a#A>a#B>a#C"}; !slices.Equal(got, want) {
		t.Errorf("chain = %v, want %v", got, want)
	}
	if got := hits(chainIx, 2); !slices.Equal(got, []string{"out a#A"}) {
		t.Errorf("chain at depth 2 = %v", got)
	}
	diamond := withCalls(marksIndex(
		fn("a#A", "a/a.go"),
		fn("a#B", "a/a.go"),
		fn("a#C", "a/a.go"),
		fn("a#D", "a/a.go", fact("proc", "exec.Command", 2)),
		fn("a#E", "a/a.go", fact("disk", "os.ReadFile", 2)),
	), []Call{
		call("a#A", "a#C", "static"), call("a#A", "a#B", "static"), call("a#B", "a#D", "static"),
		call("a#C", "a#D", "static"), call("a#A", "a#E", "impl"),
	})
	if got, want := hits(diamond, 4), []string{"exe a#A>a#B>a#D"}; !slices.Equal(got, want) {
		t.Errorf("diamond = %v, want %v", got, want)
	}
}

// fn makes a function symbol in a file. The section is the folder of the file.
func fn(id, file string, facts ...Fact) Symbol {
	_, name, _ := strings.Cut(id, "#")
	return Symbol{ID: id, Kind: "func", Name: name, File: file, Lines: [2]int{1, 10}, Section: path.Dir(file), Facts: facts}
}

// marksIndex makes an index of the symbols. Each folder of a file is a section below the root ".".
func marksIndex(syms ...Symbol) *Index {
	ix := &Index{Schema: SchemaVersion, Kind: "commit", Sections: []Section{{ID: ".", Name: "root"}}, Symbols: syms}
	sections, files := map[string]bool{".": true}, map[string]bool{}
	for _, s := range syms {
		if !files[s.File] {
			files[s.File] = true
			ix.Files = append(ix.Files, File{Path: s.File, Lang: "go", Lines: 10, Section: s.Section})
		}
		for d := s.Section; !sections[d]; d = path.Dir(d) {
			sections[d] = true
			ix.Sections = append(ix.Sections, Section{ID: d, Parent: path.Dir(d), Name: path.Base(d)})
		}
	}
	ix.sort()
	ix.link()
	return ix
}

func withCalls(ix *Index, calls []Call) *Index {
	ix.Calls = calls
	ix.sort()
	ix.link()
	return ix
}

func cellIDs(cells []MarkCell) []string {
	var out []string
	for _, c := range cells {
		out = append(out, c.ID+":"+c.Kind)
	}
	return out
}

func edgeTexts(edges []FlowEdge) []string {
	var out []string
	for _, e := range edges {
		out = append(out, e.From+" > "+e.To+" "+e.State)
	}
	return out
}
