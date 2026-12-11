package ops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

type recordPublisher struct {
	mu   sync.Mutex
	list []events.Event
}

func (p *recordPublisher) Publish(ev events.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = append(p.list, ev)
}

func (p *recordPublisher) kinds() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, ev := range p.list {
		out = append(out, ev.Kind+"@"+ev.Worktree)
	}
	return out
}

func TestMapOps(t *testing.T) {
	t.Parallel()
	ops, pub, solo := mapEnv(t)
	g1 := map[string]any{"worktree": ".wt/g1/solo"}

	t.Run("index writes the file", func(t *testing.T) {
		out, _ := mustMap(t, ops, "map index", map[string]any{"worktree": "solo", "commit": "HEAD"})
		res := out.(MapIndexResult)
		if _, err := os.Stat(res.Path); err != nil || !res.Built || res.Kind != "commit" || res.Symbols != 3 || !strings.HasPrefix(res.Path, filepath.Join(solo, ".git", "codemap")) {
			t.Fatalf("result = %+v, %v", res, err)
		}
		again, _ := mustMap(t, ops, "map index", map[string]any{"worktree": "solo", "commit": "HEAD"})
		if again.(MapIndexResult).Built {
			t.Error("a second index must find the file")
		}
		forced, _ := mustMap(t, ops, "map index", map[string]any{"worktree": "solo", "commit": "HEAD", "force": true})
		if !forced.(MapIndexResult).Built {
			t.Error("force must build again")
		}
		if got := strings.Join(pub.kinds(), ","); got != "map.indexed@solo,map.indexed@solo" {
			t.Errorf("events = %s", got)
		}
	})

	t.Run("index of a worktree", func(t *testing.T) {
		out, _ := mustMap(t, ops, "map index", g1)
		res := out.(MapIndexResult)
		if res.Kind != "worktree" || res.Path != "" || res.Base == "" || res.Worktree != ".wt/g1/solo" || !res.Built {
			t.Errorf("a worktree index has a base and no file: %+v", res)
		}
		clean, _ := mustMap(t, ops, "map index", map[string]any{"worktree": "solo"})
		if res := clean.(MapIndexResult); res.Kind != "commit" || res.Path == "" || res.Built {
			t.Errorf("a clean worktree gives the commit index: %+v", res)
		}
	})

	t.Run("impact lists the modified function", func(t *testing.T) {
		out, data := mustMap(t, ops, "map impact", g1)
		imp := out.(MapImpactResult)
		if len(imp.Symbols) != 1 || imp.Symbols[0].ID != "a#Helper" || imp.Symbols[0].Change != "modified" || imp.Symbols[0].Added != 1 || imp.Symbols[0].Removed != 1 {
			t.Fatalf("symbols = %+v", imp.Symbols)
		}
		if p := imp.Symbols[0].EntryPaths; len(p) != 1 || !p[0].Complete || strings.Join(p[0].IDs, ",") != "a#Entry,a#Helper" {
			t.Errorf("entry paths = %+v", p)
		}
		if !strings.Contains(data, `"worktree":".wt/g1/solo"`) || !strings.Contains(data, `"dirty":false`) {
			t.Errorf("data = %s", data)
		}
	})

	t.Run("impact of a dirty worktree", func(t *testing.T) {
		out, _ := mustMap(t, ops, "map impact", map[string]any{"worktree": "solo"})
		if imp := out.(MapImpactResult); len(imp.Symbols) != 0 || imp.Dirty {
			t.Errorf("clean main: %+v", imp)
		}
	})

	t.Run("outline of a symbol", func(t *testing.T) {
		out, _ := mustMap(t, ops, "map outline", map[string]any{"worktree": ".wt/g1/solo", "symbol": "a#Entry"})
		o := out.(MapOutlineResult)
		if len(o.Rows) != 1 || o.Rows[0].ID != "a#Helper" || o.Rows[0].Change == nil || o.Rows[0].Change.Kind != "modified" || len(o.CalledBy) != 1 || !o.CalledBy[0].Test {
			t.Errorf("outline = %+v", o.Outline)
		}
	})

	t.Run("outline of a file and a section", func(t *testing.T) {
		mustMap(t, ops, "map outline", map[string]any{"worktree": "solo", "file": "a/a.go", "depth": 3})
		mustMap(t, ops, "map outline", map[string]any{"worktree": "solo", "section": "."})
	})

	t.Run("marks of the root and of a file", func(t *testing.T) {
		out, _ := mustMap(t, ops, "map marks", g1)
		root := out.(MapMarksResult)
		if root.Focus != (codemap.Focus{Kind: codemap.FocusSection, ID: "."}) || len(root.Kinds) != 13 || root.Worktree != ".wt/g1/solo" {
			t.Errorf("root marks = %+v", root.Marks)
		}
		file, _ := mustMap(t, ops, "map marks", map[string]any{"worktree": ".wt/g1/solo", "file": "a/a.go"})
		if f := file.(MapMarksResult); f.Focus.Kind != codemap.FocusFile || len(f.Symbols) > 2 || len(f.Cells) != 0 {
			t.Errorf("file marks = %+v", f.Marks)
		}
	})

	t.Run("show gives the symbols of a file", func(t *testing.T) {
		out, _ := mustMap(t, ops, "map show", map[string]any{"worktree": ".wt/g1/solo", "file": "a/a.go"})
		show := out.(MapShowResult)
		if len(show.Symbols) != 2 || show.Worktree != ".wt/g1/solo" || show.Sections[0].Changed != 1 {
			t.Errorf("show = %+v", show.Show)
		}
		plain, data := mustMap(t, ops, "map show", g1)
		if plain.(MapShowResult).Symbols != nil || strings.Contains(data, `"symbols":[{`) {
			t.Errorf("show without a file has symbols: %s", data)
		}
	})
}

func TestMapOpsErrors(t *testing.T) {
	t.Parallel()
	ops, _, _ := mapEnv(t)
	tests := []struct {
		name string
		args map[string]any
		want error
	}{
		{"map outline", map[string]any{"worktree": "solo"}, ErrValidation},
		{"map outline", map[string]any{"worktree": "solo", "symbol": "a#Entry", "file": "a/a.go"}, ErrValidation},
		{"map outline", map[string]any{"worktree": "solo", "symbol": "a#Entry", "depth": 9}, ErrValidation},
		{"map outline", map[string]any{"worktree": "solo", "symbol": "a#Nope"}, ErrNotFound},
		{"map outline", map[string]any{"worktree": "solo", "file": "nope.go"}, ErrNotFound},
		{"map outline", map[string]any{"worktree": "nope", "symbol": "a#Entry"}, ErrNotFound},
		{"map show", map[string]any{"worktree": "solo", "file": "nope.go"}, ErrNotFound},
		{"map show", map[string]any{"worktree": "solo", "base": "nope"}, ErrNotFound},
		{"map impact", map[string]any{"worktree": "nope"}, ErrNotFound},
		{"map marks", map[string]any{"worktree": "solo", "section": ".", "file": "a/a.go"}, ErrValidation},
		{"map marks", map[string]any{"worktree": "solo", "section": "nope"}, ErrNotFound},
		{"map marks", map[string]any{"worktree": "solo", "file": "nope.go"}, ErrNotFound},
		{"map index", map[string]any{"worktree": "solo", "commit": "nope"}, ErrNotFound},
		{"map index", map[string]any{"worktree": "nope"}, ErrNotFound},
	}
	for _, tc := range tests {
		if _, err := runMap(t, ops, tc.name, tc.args); !errors.Is(err, tc.want) {
			t.Errorf("%s %v: err = %v, want %v", tc.name, tc.args, err, tc.want)
		}
	}
}

func TestFindErrCodemap(t *testing.T) {
	t.Parallel()
	if err := findErr(codemap.ErrNotFound); !errors.Is(err, ErrNotFound) || Code(err) != "not_found" {
		t.Errorf("ErrNotFound: %v", err)
	}
	if err := findErr(codemap.ErrInvalid); !errors.Is(err, ErrValidation) || Code(err) != "validation" {
		t.Errorf("ErrInvalid: %v", err)
	}
}

const mapSource = "package a\n\n// Entry starts the work.\nfunc Entry() int {\n\treturn Helper() + 1\n}\n\n// Helper does the work.\nfunc Helper() int {\n\treturn 1\n}\n"

// mapEnv makes a repo with one Go package and a linked worktree "g1" that changes Helper.
func mapEnv(t *testing.T) (map[string]Op, *recordPublisher, string) {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, "ws")
	repo := gittest.New(t, filepath.Join(root, "solo"))
	repo.Write("go.mod", "module example.com/m\n\ngo 1.26\n")
	repo.Write("a/a.go", mapSource)
	repo.Write("a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestEntry(t *testing.T) { Entry() }\n")
	repo.Write("README.md", "hello\n")
	repo.Commit("first")
	g1 := repo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	g1.Write("a/a.go", strings.Replace(mapSource, "return 1\n", "return 2\n", 1))
	g1.Commit("change Helper")
	g := gittest.Runner(t)
	pub := &recordPublisher{}
	sc := scan.NewService(root, 4, g)
	store := codemap.NewStore(g, codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}), codemap.StoreOptions{})
	out := map[string]Op{}
	for _, op := range MapOps(store, sc, files.NewService(g, files.DefaultLimits(), nil, nil), pub) {
		out[op.Name] = op
	}
	return out, pub, filepath.Join(root, "solo")
}

func runMap(t *testing.T, ops map[string]Op, name string, args map[string]any) (any, error) {
	t.Helper()
	in, err := ops[name].Input(args, false)
	if err != nil {
		return nil, err
	}
	return ops[name].Run(context.Background(), in)
}

func mustMap(t *testing.T, ops map[string]Op, name string, args map[string]any) (any, string) {
	t.Helper()
	out, err := runMap(t, ops, name, args)
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "null") {
		t.Errorf("%s output has null: %s", name, data)
	}
	if text := out.(interface{ Text() string }).Text(); text == "" {
		t.Errorf("%s has an empty text form", name)
	}
	return out, string(data)
}
