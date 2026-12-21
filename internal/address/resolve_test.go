package address

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git/gittest"
)

func TestResolve(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	file := filepath.Join(e.ws, "arbor", "cmd", "arbor", "local.go")
	origin := "http://127.0.0.1:7691"
	tests := []struct {
		name   string
		target string
		origin string
		roots  []string
		check  func(t *testing.T, got Target)
		err    error
		msg    string
	}{
		{
			name:   "code file",
			target: file,
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Workspace != e.ws || got.Worktree != "arbor" || got.View != ViewCode || got.File != "cmd/arbor/local.go" {
					t.Errorf("target = %+v", got)
				}
				if got.URL != origin+"/~/ws/arbor/cmd/arbor/local.go" {
					t.Errorf("url = %q", got.URL)
				}
				if got.Redirect != "/~/ws/arbor/cmd/arbor/local.go" {
					t.Errorf("redirect = %q", got.Redirect)
				}
			},
		},
		{
			name:   "folder in worktree",
			target: filepath.Join(e.ws, "arbor", "cmd"),
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewFolder || got.Worktree != "arbor" || got.File != "cmd" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "plain folder",
			target: filepath.Join(e.ws, "notes"),
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewFolder || got.Worktree != "" || got.Folder != "notes" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "linked worktree",
			target: filepath.Join(e.work, "cmd", "arbor", "local.go"),
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Worktree != ".wt/g/arbor" || got.File != "cmd/arbor/local.go" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "blob ref with slash",
			target: filepath.Join(e.ws, "arbor") + "/-/blob/feature/x/sub/a.go",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewBlob || got.Rev != "feature/x" || got.File != "sub/a.go" || got.Commit != e.sha {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "blob tag",
			target: filepath.Join(e.ws, "arbor") + "/-/blob/v1/a.go",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewBlob || got.Rev != "v1" || got.File != "a.go" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "blob sha",
			target: filepath.Join(e.ws, "arbor") + "/-/blob/" + e.sha + "/sub/a.go",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewBlob || got.Rev != e.sha || got.File != "sub/a.go" || got.Commit != e.sha {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "blob bad rev",
			target: filepath.Join(e.ws, "arbor") + "/-/blob/nope/a.go",
			err:    ErrUnknownRev,
			msg:    "nope is not a commit, a branch or a tag of ~/ws/arbor.",
		},
		{
			name:   "commit",
			target: filepath.Join(e.ws, "arbor") + "/-/commit/" + e.sha,
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewCommit || got.Commit != e.sha || got.Subject != "Find the server of the root" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "commit file old side",
			target: filepath.Join(e.ws, "arbor") + "/-/commit/" + e.sha + "/cmd/arbor/local.go#O3",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewCommit || got.File != "cmd/arbor/local.go" || got.Line != 3 || got.Side != SideOld {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "diff commits",
			target: filepath.Join(e.ws, "arbor") + "/-/diff/a.go?base=main&mode=commits",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewDiff || got.Base != "main" || got.Mode != "commits" || got.File != "a.go" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "diff checkout",
			target: filepath.Join(e.ws, "arbor") + "/-/diff/a.go?base=checkout",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewDiff || got.Base != "checkout" || got.Mode != "" || got.File != "a.go" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "diff bad mode",
			target: filepath.Join(e.ws, "arbor") + "/-/diff?mode=bad",
			err:    ErrBadAddress,
		},
		{
			name:   "compare",
			target: filepath.Join(e.ws, "arbor") + "/-/compare/main...feature/x/sub",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewCompare || got.Base != "main" || got.Rev != "feature/x" || got.File != "sub" || got.Commit != e.sha {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "changes on root",
			target: e.ws + "/-/changes/.wt/g/arbor/a.go?part=.wt/g&base=checkout",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewChanges || got.Folder != "." || got.File != ".wt/g/arbor/a.go" || got.Base != "checkout" || !reflect.DeepEqual(got.Parts, []string{".wt/g"}) {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "changes bad part",
			target: e.ws + "/-/changes?part=../x",
			err:    ErrBadAddress,
		},
		{
			name:   "blob on plain folder",
			target: filepath.Join(e.ws, "notes") + "/-/blob/main/a.go",
			err:    ErrNotWorktree,
		},
		{
			name:   "suffix redirect",
			target: filepath.Join(e.ws, "arbor", "a.go") + ":12",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Line != 12 || got.Redirect != "/~/ws/arbor/a.go#L12" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "real file with colon",
			target: filepath.Join(e.ws, "arbor", "x:12"),
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Line != 0 || got.File != "x:12" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "old side on code",
			target: filepath.Join(e.ws, "arbor", "a.go") + "#O5",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Line != 5 || got.Side != "" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "old side on blob",
			target: filepath.Join(e.ws, "arbor") + "/-/blob/main/a.go#O5",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Line != 5 || got.Side != "" {
					t.Errorf("target = %+v", got)
				}
			},
		},
		{
			name:   "not in workspace",
			target: filepath.Join(e.home, "Downloads", "notes", "todo.md"),
			err:    ErrNotInWorkspace,
			msg:    "~/Downloads/notes/todo.md is not in a workspace. Add it with arbor workspace add ~/Downloads/notes.",
		},
		{
			name:   "folder above two roots",
			target: e.ws,
			roots:  []string{filepath.Join(e.ws, "arbor"), filepath.Join(e.ws, "notes")},
			err:    ErrNotInWorkspace,
		},
		{
			name:   "longest root wins",
			target: filepath.Join(e.ws, "arbor", "a.go"),
			roots:  []string{e.ws, filepath.Join(e.ws, "arbor")},
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.Workspace != filepath.Join(e.ws, "arbor") {
					t.Errorf("workspace = %q", got.Workspace)
				}
			},
		},
		{
			name:   "host origin",
			target: file,
			origin: "http://host.example:7691",
			check: func(t *testing.T, got Target) {
				if !strings.HasPrefix(got.URL, "http://host.example:7691/") {
					t.Errorf("url = %q", got.URL)
				}
			},
		},
		{
			name:   "loopback origin",
			target: file,
			origin: "",
			check: func(t *testing.T, got Target) {
				if !strings.HasPrefix(got.URL, e.loopURL+"/") {
					t.Errorf("url = %q", got.URL)
				}
			},
		},
		{
			name:   "workspaces",
			target: "/",
			origin: origin,
			check: func(t *testing.T, got Target) {
				if got.View != ViewWorkspaces || got.URL != origin+"/" {
					t.Errorf("target = %+v", got)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := e.resolverWith(t, tc.roots...)
			got, err := r.Resolve(context.Background(), tc.target, tc.origin)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				if tc.msg != "" && err.Error() != tc.msg {
					t.Errorf("message = %q, want %q", err.Error(), tc.msg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, got)
		})
	}
}

func TestResolveSymlinkAndAbsoluteHome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	link := filepath.Join(e.base, "link")
	if err := os.Symlink(filepath.Join(e.ws, "arbor"), link); err != nil {
		t.Fatal(err)
	}
	r := e.resolverWith(t)
	got, err := r.Resolve(context.Background(), filepath.Join(link, "a.go"), "http://127.0.0.1:7691")
	if err != nil {
		t.Fatal(err)
	}
	if got.Workspace != e.ws || got.Worktree != "arbor" || got.File != "a.go" {
		t.Errorf("symlink target = %+v", got)
	}
	abs, err := r.Resolve(context.Background(), filepath.Join(e.ws, "arbor", "a.go"), "http://127.0.0.1:7691")
	if err != nil {
		t.Fatal(err)
	}
	if abs.Redirect != "/~/ws/arbor/a.go" {
		t.Errorf("absolute redirect = %q", abs.Redirect)
	}
}

func TestBuild(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	repo := e.repo
	file := filepath.Join(repo.Dir, "cmd", "arbor", "local.go")
	origin := e.loopURL
	tests := []struct {
		name string
		want Want
		url  string
		err  error
		msg  string
	}{
		{
			name: "line",
			want: Want{Path: file + ":272"},
			url:  origin + "/~/ws/arbor/cmd/arbor/local.go#L272",
		},
		{
			name: "at range",
			want: Want{Path: file + ":272-290", At: "main"},
			url:  origin + "/~/ws/arbor/-/blob/main/cmd/arbor/local.go#L272-L290",
		},
		{
			name: "commit old",
			want: Want{Path: file + ":268", Commit: e.sha, Old: true},
			url:  origin + "/~/ws/arbor/-/commit/" + e.sha + "/cmd/arbor/local.go#O268",
		},
		{
			name: "commit top",
			want: Want{Path: repo.Dir, Commit: e.sha},
			url:  origin + "/~/ws/arbor/-/commit/" + e.sha,
		},
		{
			name: "compare folder",
			want: Want{Path: filepath.Join(repo.Dir, "web"), Compare: "main...feature/path-urls"},
			url:  origin + "/~/ws/arbor/-/compare/main...feature/path-urls/web",
		},
		{
			name: "diff file",
			want: Want{Path: file, Diff: true},
			url:  origin + "/~/ws/arbor/-/diff/cmd/arbor/local.go",
		},
		{
			name: "two flags",
			want: Want{Path: file, At: "main", Diff: true},
			err:  ErrBadAddress,
			msg:  "Give only one of --at, --commit, --diff and --compare.",
		},
		{
			name: "old alone",
			want: Want{Path: file, Old: true},
			err:  ErrBadAddress,
			msg:  "--old needs --commit, --diff or --compare.",
		},
		{
			name: "at folder",
			want: Want{Path: filepath.Join(repo.Dir, "web"), At: "main"},
			err:  ErrBadAddress,
			msg:  "--at needs a file.",
		},
		{
			name: "bad rev",
			want: Want{Path: file, At: "nope"},
			err:  ErrUnknownRev,
			msg:  "nope is not a commit, a branch or a tag of ~/ws/arbor.",
		},
		{
			name: "not in workspace",
			want: Want{Path: filepath.Join(e.home, "Downloads", "notes", "todo.md")},
			err:  ErrNotInWorkspace,
			msg:  "~/Downloads/notes/todo.md is not in a workspace. Add it with arbor workspace add ~/Downloads/notes.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := e.resolverWith(t)
			got, err := r.Build(context.Background(), tc.want)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				if tc.msg != "" && err.Error() != tc.msg {
					t.Errorf("message = %q, want %q", err.Error(), tc.msg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.URL != tc.url {
				t.Errorf("URL = %q, want %q", got.URL, tc.url)
			}
		})
	}
}

type fixtureCase struct {
	Name      string `json:"name"`
	Home      string `json:"home"`
	Workspace string `json:"workspace"`
	Target    Target `json:"target"`
	URL       string `json:"url"`
}

func TestLinkFixtures(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "addresses.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []fixtureCase
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("no fixture cases")
	}
	for _, tc := range list {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			r := NewResolver(nil, testSpaces{}, tc.Home, func() string { return "" })
			if got := r.Link(tc.Target, "http://127.0.0.1:7691"); got != tc.URL {
				t.Errorf("Link = %q, want %q", got, tc.URL)
			}
			a, err := Parse(tc.URL, tc.Home)
			if err != nil {
				t.Fatal(err)
			}
			if a.Path != fixturePath(tc.Target) {
				t.Errorf("Path = %q, want %q", a.Path, fixturePath(tc.Target))
			}
			wantView := tc.Target.View
			if wantView == ViewCode || wantView == ViewFolder {
				wantView = ""
			}
			if a.View != wantView {
				t.Errorf("View = %q, want %q", a.View, wantView)
			}
			wantLines := Lines{Line: tc.Target.Line, End: tc.Target.EndLine}
			if tc.Target.Side == SideOld {
				wantLines.Side = SideOld
			}
			if a.Lines != wantLines {
				t.Errorf("Lines = %+v, want %+v", a.Lines, wantLines)
			}
			u, err := url.Parse(tc.URL)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(a.Query, u.Query()) {
				t.Errorf("Query = %v, want %v", a.Query, u.Query())
			}
		})
	}
}

func TestRedirect(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wsA := filepath.Join(e.base, "ws")
	wsB := filepath.Join(e.base, "wsB")
	repoB := gittest.New(t, filepath.Join(wsB, "arbor"))
	repoB.Write("a.go", "package a\n")
	repoB.Commit("first")
	if err := os.WriteFile(filepath.Join(wsA, "arbor", "x:12"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	one := e.resolverWith(t, wsA)
	two := e.resolverWith(t, wsA, wsB)
	ctx := context.Background()
	tests := []struct {
		name    string
		r       *Resolver
		u       string
		referer string
		want    string
		ok      bool
	}{
		{name: "suffix", r: one, u: "/~/p/a.go:12", want: "/~/p/a.go#L12", ok: true},
		{name: "existing colon file", r: one, u: "/~/ws/arbor/x:12", ok: false},
		{name: "blob suffix range", r: one, u: "/~/p/-/blob/main/a.go:3-4", want: "/~/p/-/blob/main/a.go#L3-L4", ok: true},
		{name: "legacy referer", r: one, u: "/?wt=arbor&f=a.go&kind=code", referer: "http://127.0.0.1:7691/~/ws/arbor/cmd/main.go", want: "/~/ws/arbor/a.go", ok: true},
		{name: "legacy one workspace", r: one, u: "/?wt=arbor&f=a.go&kind=code", want: "/~/ws/arbor/a.go", ok: true},
		{name: "legacy two workspaces", r: two, u: "/?wt=arbor&f=a.go&kind=code", want: "/", ok: true},
		{name: "legacy diff", r: one, u: "/?wt=arbor&f=a.go&kind=diff&base=main&mode=commits", want: "/~/ws/arbor/-/diff/a.go?base=main&mode=commits", ok: true},
		{name: "legacy ref", r: one, u: "/?wt=arbor&f=a.go&kind=code&ref=feat%2Fx", want: "/~/ws/arbor/-/blob/feat/x/a.go", ok: true},
		{name: "legacy clean", r: one, u: "/?wt=arbor&kind=clean", want: "/~/ws/arbor/-/clean", ok: true},
		{name: "legacy keep keys", r: one, u: "/?wt=arbor&f=a.go&kind=diff&layout=split&scope=worktrees", want: "/~/ws/arbor/-/diff/a.go?layout=split&scope=worktrees", ok: true},
		{name: "none", r: one, u: "/~/ws/arbor/a.go", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, err := url.Parse(tc.u)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := tc.r.Redirect(ctx, u, tc.referer)
			if ok != tc.ok || got != tc.want {
				t.Errorf("Redirect = %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
			}
			if strings.HasPrefix(got, "//") {
				t.Errorf("Redirect starts with //: %q", got)
			}
		})
	}
}

type testSpaces []string

func (s testSpaces) Roots(context.Context) ([]string, error) {
	return s, nil
}

type testEnv struct {
	base    string
	home    string
	ws      string
	repo    *gittest.Repo
	sha     string
	work    string
	loopURL string
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	repo := gittest.New(t, filepath.Join(ws, "arbor"))
	repo.Write("a.go", "package a\n")
	repo.Write("sub/a.go", "package sub\n")
	repo.Write("x:12", "x\n")
	repo.Write("web/index.html", "<html>\n")
	var big strings.Builder
	for range 300 {
		big.WriteString("line\n")
	}
	repo.Write("cmd/arbor/local.go", big.String())
	sha := repo.Commit("Find the server of the root")
	repo.Git("tag", "feature")
	repo.Git("branch", "feature/x")
	repo.Git("branch", "feature/path-urls")
	repo.Git("tag", "v1")
	repo.Worktree(filepath.Join(ws, ".wt", "g", "arbor"), "g")
	if err := os.MkdirAll(filepath.Join(ws, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	dl := filepath.Join(base, "Downloads", "notes")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dl, "todo.md"), []byte("todo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &testEnv{base: base, home: base, ws: ws, repo: repo, sha: sha, work: filepath.Join(base, "ws", ".wt", "g", "arbor"), loopURL: "http://127.0.0.1:19999"}
}

func (e *testEnv) resolverWith(t *testing.T, roots ...string) *Resolver {
	t.Helper()
	if len(roots) == 0 {
		roots = []string{e.ws}
	}
	return NewResolver(gittest.Runner(t), testSpaces(roots), e.home, func() string { return e.loopURL })
}

func fixturePath(t Target) string {
	if t.View == ViewWorkspaces {
		return "/"
	}
	base := t.Workspace
	switch {
	case t.View == ViewChanges:
		base = joinBelow(t.Workspace, t.Folder)
	case filepath.IsAbs(t.Worktree):
		base = t.Worktree
	case t.Worktree != "" && t.Worktree != ".":
		base = joinBelow(t.Workspace, t.Worktree)
	case t.Worktree == ".":
		base = t.Workspace
	case t.Folder != "":
		base = joinBelow(t.Workspace, t.Folder)
	}
	if (t.View == ViewCode || t.View == ViewFolder) && t.File != "" {
		base = filepath.Join(base, filepath.FromSlash(t.File))
	}
	return filepath.Clean(base)
}
