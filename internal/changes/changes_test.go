package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

func TestList(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tests := []struct {
		name    string
		folder  string
		parts   []string
		base    string
		before  func(t *testing.T)
		after   func(t *testing.T)
		wantErr error
		check   func(t *testing.T, res Result)
	}{
		{
			name:   "root no parts",
			folder: "",
			check: func(t *testing.T, res Result) {
				if res.Folder != f.root {
					t.Errorf("folder = %q, want %q", res.Folder, f.root)
				}
				want := []string{".wt/t1", ".wt/t2", ".claude/worktrees/x", "app"}
				if got := partsIDs(res); !slices.Equal(got, want) {
					t.Errorf("part ids = %v, want %v", got, want)
				}
				if p := partByID(res, ".wt/t1"); p == nil || p.Key != "T1" || p.Name != "t1" || !p.Group {
					t.Errorf("part .wt/t1 = %+v", p)
				} else if len(p.Repos) != 2 {
					t.Errorf("repos of .wt/t1 = %+v", p.Repos)
				}
				if p := partByID(res, ".wt/t2"); p == nil || len(p.Repos) != 1 {
					t.Errorf("part .wt/t2 = %+v", p)
				}
				if p := partByID(res, ".claude/worktrees/x"); p == nil || p.Key != "X" || p.Group {
					t.Errorf("part .claude/worktrees/x = %+v", p)
				}
				if p := partByID(res, "app"); p == nil || len(p.Repos) != 1 || !p.Repos[0].Main {
					t.Errorf("part app = %+v", p)
				}
				if partByID(res, "cli") != nil {
					t.Error("clean main checkout cli is in the list")
				}
			},
		},
		{
			name:   "clean main checkout folder",
			folder: "cli",
			check: func(t *testing.T, res Result) {
				if len(res.Parts) != 1 || res.Parts[0].ID != "." || res.Parts[0].Name != "cli" {
					t.Fatalf("parts = %+v", res.Parts)
				}
				if len(res.Parts[0].Repos) != 1 || res.Parts[0].Repos[0].Worktree != "cli" || !res.Parts[0].Repos[0].Main {
					t.Errorf("repos = %+v", res.Parts[0].Repos)
				}
			},
		},
		{
			name:  "two parts",
			parts: []string{".wt/t1", ".wt/t2"},
			check: func(t *testing.T, res Result) {
				if got := partsIDs(res); !slices.Equal(got, []string{".wt/t1", ".wt/t2"}) {
					t.Errorf("part ids = %v", got)
				}
				if len(res.Missing) != 0 {
					t.Errorf("missing = %v", res.Missing)
				}
			},
		},
		{
			name:  "part order kept",
			parts: []string{".wt/t2", ".wt/t1"},
			check: func(t *testing.T, res Result) {
				if got := partsIDs(res); !slices.Equal(got, []string{".wt/t2", ".wt/t1"}) {
					t.Errorf("part ids = %v", got)
				}
			},
		},
		{
			name:  "missing part",
			parts: []string{".wt/t1", ".wt/gone"},
			check: func(t *testing.T, res Result) {
				if got := partsIDs(res); !slices.Equal(got, []string{".wt/t1"}) {
					t.Errorf("part ids = %v", got)
				}
				if !slices.Equal(res.Missing, []string{".wt/gone"}) {
					t.Errorf("missing = %v", res.Missing)
				}
			},
		},
		{
			name:   "group folder",
			folder: ".wt/t1",
			check: func(t *testing.T, res Result) {
				if len(res.Parts) != 1 {
					t.Fatalf("parts = %+v", res.Parts)
				}
				p := res.Parts[0]
				if p.ID != "." || p.Name != "t1" || p.Key != "T1" || !p.Group {
					t.Errorf("part = %+v", p)
				}
				if len(p.Repos) != 2 {
					t.Errorf("repos = %+v", p.Repos)
				}
			},
		},
		{
			name:   "worktree folder",
			folder: ".wt/t1/cli",
			check: func(t *testing.T, res Result) {
				if len(res.Parts) != 1 {
					t.Fatalf("parts = %+v", res.Parts)
				}
				p := res.Parts[0]
				if p.ID != "." || len(p.Repos) != 1 || p.Repos[0].Worktree != ".wt/t1/cli" {
					t.Errorf("part = %+v", p)
				}
			},
		},
		{
			name:   "folder inside worktree",
			folder: ".wt/t1/cli/sub",
			check: func(t *testing.T, res Result) {
				if len(res.Parts) != 1 {
					t.Fatalf("parts = %+v", res.Parts)
				}
				p := res.Parts[0]
				if p.ID != "." || len(p.Repos) != 1 {
					t.Fatalf("part = %+v", p)
				}
				r := p.Repos[0]
				if r.Worktree != ".wt/t1/cli" || len(r.Files) == 0 {
					t.Fatalf("repo = %+v", r)
				}
				for _, file := range r.Files {
					if !strings.HasPrefix(file.Path, "sub/") {
						t.Errorf("file %q is not below sub", file.Path)
					}
				}
			},
		},
		{
			name: "default base is repo base",
			check: func(t *testing.T, res Result) {
				p := partByID(res, "app")
				if p == nil || len(p.Repos) != 1 {
					t.Fatalf("part app = %+v", p)
				}
				if p.Repos[0].Base.Ref != "main" {
					t.Errorf("app base = %q, want main", p.Repos[0].Base.Ref)
				}
			},
		},
		{
			name: "checkout base",
			base: scan.BaseCheckout,
			check: func(t *testing.T, res Result) {
				p := partByID(res, ".wt/t1")
				if p == nil {
					t.Fatal("part .wt/t1 is missing")
				}
				if r := repoOf(p, ".wt/t1/app"); r == nil || r.Base.Ref != "dev" {
					t.Errorf("app repo = %+v", r)
				}
				if r := repoOf(p, ".wt/t1/cli"); r == nil || r.Base.Ref != "main" {
					t.Errorf("cli repo = %+v", r)
				}
			},
		},
		{
			name: "checkout base detached main",
			base: scan.BaseCheckout,
			before: func(t *testing.T) {
				f.cli.Git("checkout", "-q", "--detach")
			},
			after: func(t *testing.T) {
				f.cli.Git("checkout", "-q", "main")
			},
			check: func(t *testing.T, res Result) {
				p := partByID(res, ".wt/t1")
				if p == nil {
					t.Fatal("part .wt/t1 is missing")
				}
				r := repoOf(p, ".wt/t1/cli")
				if r == nil || r.Base.Ref != f.headCli {
					t.Errorf("cli repo base = %+v, want head %s", r, f.headCli)
				}
			},
		},
		{
			name:   "bad base gives repo errors",
			folder: ".wt/t1",
			base:   "nope",
			check: func(t *testing.T, res Result) {
				for _, p := range res.Parts {
					for _, r := range p.Repos {
						if r.Error == "" || r.Files == nil || len(r.Files) != 0 {
							t.Errorf("repo %s = %+v, want error and files []", r.Worktree, r)
						}
					}
				}
			},
		},
		{
			name: "untracked file counts",
			check: func(t *testing.T, res Result) {
				p := partByID(res, ".wt/t1")
				r := repoOf(p, ".wt/t1/cli")
				if r == nil {
					t.Fatal("repo .wt/t1/cli is missing")
				}
				var found *files.FileDiff
				for i := range r.Files {
					if r.Files[i].Path == "u.txt" {
						found = &r.Files[i]
					}
				}
				if found == nil || found.Status != "untracked" || found.Additions != 2 {
					t.Errorf("u.txt = %+v", found)
				}
			},
		},
		{
			name: "ahead and behind match git",
			check: func(t *testing.T, res Result) {
				for _, p := range res.Parts {
					for _, r := range p.Repos {
						if r.Error != "" {
							continue
						}
						out, err := f.git.Read(context.Background(), r.Path, "rev-list", "--left-right", "--count", r.Base.Ref+"...HEAD")
						if err != nil {
							t.Fatal(err)
						}
						var behind, ahead int
						if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d %d", &behind, &ahead); err != nil {
							t.Fatal(err)
						}
						if r.Behind != behind || r.Ahead != ahead {
							t.Errorf("%s: ahead %d behind %d, want %d and %d", r.Worktree, r.Ahead, r.Behind, ahead, behind)
						}
					}
				}
				p := partByID(res, ".wt/t2")
				if r := repoOf(p, ".wt/t2/cli"); r == nil || r.Behind == 0 {
					t.Errorf("expected a worktree behind its base: %+v", r)
				}
			},
		},
		{
			name: "dirty flag",
			check: func(t *testing.T, res Result) {
				p := partByID(res, ".wt/t1")
				r := repoOf(p, ".wt/t1/cli")
				if r == nil || !r.Dirty {
					t.Errorf("repo .wt/t1/cli = %+v, want dirty", r)
				}
				p2 := partByID(res, ".wt/t2")
				r2 := repoOf(p2, ".wt/t2/cli")
				if r2 == nil || r2.Dirty {
					t.Errorf("repo .wt/t2/cli = %+v, want clean", r2)
				}
			},
		},
		{
			name: "stats are sums",
			check: func(t *testing.T, res Result) {
				var total files.DiffStats
				for _, p := range res.Parts {
					var sum files.DiffStats
					for _, r := range p.Repos {
						sum.Files += r.Stats.Files
						sum.Additions += r.Stats.Additions
						sum.Deletions += r.Stats.Deletions
					}
					if p.Stats != sum {
						t.Errorf("part %s stats = %+v, want %+v", p.ID, p.Stats, sum)
					}
					total.Files += sum.Files
					total.Additions += sum.Additions
					total.Deletions += sum.Deletions
				}
				if res.Stats != total || res.Stats.Files == 0 {
					t.Errorf("result stats = %+v, want %+v", res.Stats, total)
				}
			},
		},
		{
			name:    "part with parent",
			folder:  "",
			parts:   []string{"../x"},
			wantErr: ErrBadQuery,
		},
		{
			name:    "absolute part",
			folder:  "",
			parts:   []string{"/etc"},
			wantErr: ErrBadQuery,
		},
		{
			name:    "missing folder",
			folder:  "no-such-folder",
			wantErr: ErrNotFound,
		},
		{
			name:   "outside scan root",
			folder: "@outside",
			check: func(t *testing.T, res Result) {
				if res.Folder != f.outRoot {
					t.Errorf("folder = %q, want %q", res.Folder, f.outRoot)
				}
				if len(res.Parts) != 1 || len(res.Parts[0].Repos) != 1 || res.Parts[0].Repos[0].Name != "other" {
					t.Errorf("parts = %+v", res.Parts)
				}
			},
		},
		{
			name: "json has no null",
			check: func(t *testing.T, res Result) {
				data, err := json.Marshal(res)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(data), "null") {
					t.Errorf("JSON has null: %s", data)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.before != nil {
				tc.before(t)
			}
			defer func() {
				if tc.after != nil {
					tc.after(t)
				}
			}()
			q := Query{Parts: tc.parts, Base: tc.base}
			switch tc.folder {
			case "":
				q.Folder = ""
			case "@outside":
				q.Folder = f.outRoot
			default:
				q.Folder = filepath.Join(f.root, filepath.FromSlash(tc.folder))
			}
			res, err := f.list(t, q)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.check != nil {
				tc.check(t, res)
			}
		})
	}
}

type fixture struct {
	root     string
	outRoot  string
	cli      *gittest.Repo
	app      *gittest.Repo
	t1cli    *gittest.Repo
	t1app    *gittest.Repo
	t2cli    *gittest.Repo
	solo     *gittest.Repo
	git      *git.Runner
	files    *files.Service
	headCli  string
	mainBase string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cli := gittest.New(t, filepath.Join(root, "cli"))
	cli.Write("a.txt", "a\n")
	cli.Write("sub/b.txt", "b\n")
	cli.Commit("first")
	mainBase := cli.Git("rev-parse", "HEAD")
	t1cli := cli.Worktree(filepath.Join(root, ".wt", "t1", "cli"), "t1")
	t2cli := cli.Worktree(filepath.Join(root, ".wt", "t2", "cli"), "t2")
	solo := cli.Worktree(filepath.Join(root, ".claude", "worktrees", "x"), "x")
	t1cli.Write("c.txt", "c\n")
	t1cli.Commit("add c")
	t1cli.Write("a.txt", "a changed\n")
	t1cli.Write("sub/b.txt", "b changed\n")
	t1cli.Write("u.txt", "one\ntwo\n")
	cli.Write("main2.txt", "m\n")
	cli.Commit("main second")
	headCli := cli.Git("rev-parse", "HEAD")

	app := gittest.New(t, filepath.Join(root, "app"))
	app.Write("a.txt", "a\n")
	app.Commit("first")
	app.Git("checkout", "-q", "-b", "dev")
	app.Write("dev.txt", "d\n")
	app.Commit("on dev")
	t1app := app.Worktree(filepath.Join(root, ".wt", "t1", "app"), "t1app")

	outRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := gittest.New(t, filepath.Join(outRoot, "other"))
	other.Write("a.txt", "a\n")
	other.Commit("first")
	other.Write("a.txt", "b\n")

	g := gittest.Runner(t)
	return &fixture{
		root: root, outRoot: outRoot, cli: cli, app: app, t1cli: t1cli, t1app: t1app, t2cli: t2cli,
		solo: solo, git: g, files: files.NewService(g, files.DefaultLimits(), nil, nil),
		headCli: headCli, mainBase: mainBase,
	}
}

func (f *fixture) list(t *testing.T, q Query) (Result, error) {
	t.Helper()
	sc := scan.NewService(f.root, 4, f.git)
	return NewService(sc, f.files, f.git, 4).List(context.Background(), q)
}

func partByID(res Result, id string) *Part {
	for i := range res.Parts {
		if res.Parts[i].ID == id {
			return &res.Parts[i]
		}
	}
	return nil
}

func repoOf(p *Part, worktree string) *Repo {
	if p == nil {
		return nil
	}
	for i := range p.Repos {
		if p.Repos[i].Worktree == worktree {
			return &p.Repos[i]
		}
	}
	return nil
}

func partsIDs(res Result) []string {
	ids := make([]string, 0, len(res.Parts))
	for _, p := range res.Parts {
		ids = append(ids, p.ID)
	}
	return ids
}
