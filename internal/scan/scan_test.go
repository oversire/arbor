package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/oversire/arbor/internal/git/gittest"
)

// workspace is the test layout of the spec, in temp folders.
type workspace struct {
	root    string
	outside string
	solo    *gittest.Repo
	two     *gittest.Repo
	nested  *gittest.Repo
}

func TestScanWalk(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	snap := snapshot(t, w.service(t, w.root))
	ids := make([]string, 0, len(snap.Worktrees))
	for _, wt := range snap.Worktrees {
		ids = append(ids, wt.ID)
	}
	tests := []struct {
		id     string
		wantIn bool
	}{
		{"solo", true},
		{"two", true},
		{".wt/g1/solo", true},
		{".wt/g1/two", true},
		{"solo/.claude/worktrees/x", true},
		{"gone", true},
		{"locked", true},
		{"detached", true},
		{w.outside, true},
		{"node_modules/dep", false},
		{"link", false},
		{"a/b/c/d/e", false},
	}
	for _, tc := range tests {
		if got := slices.Contains(ids, tc.id); got != tc.wantIn {
			t.Errorf("worktree %q found = %v, want %v (ids %v)", tc.id, got, tc.wantIn, ids)
		}
	}
	if len(snap.Repos) != 2 {
		t.Errorf("repos = %+v, want solo and two", snap.Repos)
	}
	if snap.RootKind != "folder" || snap.Root != w.root {
		t.Errorf("root = %q kind %q", snap.Root, snap.RootKind)
	}
	for _, r := range snap.Repos {
		if r.Base != "main" || r.CommonDir == "" || r.Worktrees < 2 {
			t.Errorf("repo %+v", r)
		}
	}
}

func TestScanWorktreeList(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	snap := snapshot(t, w.service(t, w.root))
	tests := []struct {
		id    string
		check func(wt Worktree) bool
		what  string
	}{
		{w.outside, func(wt Worktree) bool { return !wt.Inside && wt.Repo == "solo" && !wt.Gone }, "outside, absolute id"},
		{"gone", func(wt Worktree) bool { return wt.Gone && wt.Prunable && wt.Branch == "gone" }, "gone and prunable"},
		{"locked", func(wt Worktree) bool { return wt.Locked && wt.LockReason == "r" }, "locked with reason"},
		{"detached", func(wt Worktree) bool { return wt.Detached && wt.Branch == "" && wt.Head != "" }, "detached"},
		{"solo", func(wt Worktree) bool { return wt.Main && wt.Inside && wt.Branch == "main" && wt.Name == "solo" }, "main checkout"},
		{".wt/g1/two", func(wt Worktree) bool { return !wt.Main && wt.Repo == "two" }, "linked worktree of two"},
	}
	for _, tc := range tests {
		wt, ok := byID(snap, tc.id)
		if !ok {
			t.Errorf("%s: %q is missing", tc.what, tc.id)
			continue
		}
		if !tc.check(wt) {
			t.Errorf("%s: %+v", tc.what, wt)
		}
	}
}

func TestScanGroups(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	s := w.service(t, w.root)
	snap := snapshot(t, s)
	if len(snap.Groups) != 1 {
		t.Fatalf("groups = %+v", snap.Groups)
	}
	g := snap.Groups[0]
	if g.ID != ".wt/g1" || g.Name != "g1" || g.Branch != "g1" || !slices.Equal(g.Worktrees, []string{".wt/g1/solo", ".wt/g1/two"}) {
		t.Errorf("group = %+v", g)
	}
	if wt, _ := byID(snap, ".wt/g1/solo"); wt.Group != ".wt/g1" {
		t.Errorf("worktree group = %q", wt.Group)
	}
	got, wts, err := s.Group(context.Background(), ".wt/g1")
	if err != nil || got.ID != ".wt/g1" || len(wts) != 2 {
		t.Errorf("Group = %+v, %d worktrees, %v", got, len(wts), err)
	}
	if _, _, err := s.Group(context.Background(), ".wt/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown group: %v", err)
	}
}

func TestScanGroupBranchesDiffer(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	w.two.Worktree(filepath.Join(w.root, ".wt", "g3", "two"), "g3-two")
	w.solo.Worktree(filepath.Join(w.root, ".wt", "g3", "solo"), "g3-solo")
	snap := snapshot(t, w.service(t, w.root))
	for _, g := range snap.Groups {
		if g.ID == ".wt/g3" && g.Branch != "" {
			t.Errorf("group %s branch = %q, want empty", g.ID, g.Branch)
		}
	}
}

func TestScanNested(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	snap := snapshot(t, w.service(t, w.root))
	tests := map[string]string{
		"solo/.claude/worktrees/x": "solo",
		"solo":                     "",
		".wt/g1/solo":              "",
	}
	for id, want := range tests {
		wt, ok := byID(snap, id)
		if !ok || wt.NestedIn != want {
			t.Errorf("%s: nested_in = %q (found %v), want %q", id, wt.NestedIn, ok, want)
		}
	}
}

func TestScanRootIsRepo(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	snap := snapshot(t, w.service(t, w.solo.Dir))
	if snap.RootKind != "repo" || snap.Root != w.solo.Dir {
		t.Errorf("root = %q kind %q", snap.Root, snap.RootKind)
	}
	main, ok := byID(snap, ".")
	if !ok || !main.Main || main.Name != "solo" {
		t.Errorf("root worktree = %+v, found %v", main, ok)
	}
	if _, ok := byID(snap, ".claude/worktrees/x"); !ok {
		t.Error("nested worktree is missing")
	}
}

func TestScanRootInsideRepo(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	s := w.service(t, filepath.Join(w.solo.Dir, "sub"))
	snap := snapshot(t, s)
	if snap.Root != w.solo.Dir || s.Root() != w.solo.Dir || snap.RootKind != "repo" {
		t.Errorf("root = %q (service %q), kind %q", snap.Root, s.Root(), snap.RootKind)
	}
}

func TestScanRootMissing(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	s := w.service(t, filepath.Join(w.root, "missing"))
	if _, err := s.Snapshot(context.Background(), true); err == nil {
		t.Error("a missing root gives no error")
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	tests := []struct {
		name    string
		root    string
		ref     string
		want    string
		wantErr error
	}{
		{"id", w.root, "two", "two", nil},
		{"path of main", w.root, w.two.Dir, "two", nil},
		{"file in nested", w.root, filepath.Join(w.nested.Dir, "pkg", "a.go"), "solo/.claude/worktrees/x", nil},
		{"file in main", w.root, filepath.Join(w.solo.Dir, "main.go"), "solo", nil},
		{"root dot", w.solo.Dir, ".", ".", nil},
		{"unknown id", w.root, "nope", "", ErrNotFound},
		{"unknown path", w.root, filepath.Join(w.root, "other", "f.go"), "", ErrNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := w.service(t, tc.root).Resolve(context.Background(), tc.ref)
			if !errors.Is(err, tc.wantErr) || got.ID != tc.want {
				t.Errorf("Resolve(%q) = %q, %v; want %q, %v", tc.ref, got.ID, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestResolveRescan(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	s := w.service(t, w.root)
	snapshot(t, s)
	w.two.Worktree(filepath.Join(w.root, "late"), "late")
	got, err := s.Resolve(context.Background(), "late")
	if err != nil || got.Branch != "late" {
		t.Errorf("Resolve(late) = %+v, %v", got, err)
	}
}

func TestSnapshotCache(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	s := w.service(t, w.root)
	ctx := context.Background()
	first, err := s.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Snapshot(ctx, false); again != first {
		t.Error("a second call inside the ttl scans again")
	}
	if fresh, _ := s.Snapshot(ctx, true); fresh == first {
		t.Error("fresh gives the cached snapshot")
	}
}

func TestScanSignature(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t)
	s := w.service(t, w.root)
	ctx := context.Background()
	before, err := s.Signature(ctx, "")
	if err != nil || before == "" {
		t.Fatalf("Signature = %q, %v", before, err)
	}
	if other, _ := s.Signature(ctx, "solo"); other != "" {
		t.Errorf("worktree signature = %q, want empty", other)
	}
	w.two.Worktree(filepath.Join(w.root, "late"), "late")
	if _, err := s.Snapshot(ctx, true); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Signature(ctx, "")
	if after == before {
		t.Error("a new worktree keeps the signature")
	}
	if s.Kind() != "scan.changed" {
		t.Errorf("Kind = %q", s.Kind())
	}
}

func TestParsePorcelain(t *testing.T) {
	t.Parallel()
	in := "worktree /r\x00HEAD aaa\x00branch refs/heads/main\x00\x00" +
		"worktree /r/w\x00HEAD bbb\x00detached\x00locked why not\x00prunable gone\x00\x00" +
		"worktree /bare\x00bare\x00\x00"
	got := parsePorcelain([]byte(in))
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if !got[0].Main || got[0].Branch != "main" || got[0].Head != "aaa" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].Main || !got[1].Detached || got[1].LockReason != "why not" || !got[1].Prunable {
		t.Errorf("second = %+v", got[1])
	}
}

func newWorkspace(t *testing.T) *workspace {
	t.Helper()
	root := filepath.Join(evalDir(t, t.TempDir()), "ws")
	outDir := evalDir(t, t.TempDir())
	solo := gittest.New(t, filepath.Join(root, "solo"))
	solo.Write("main.go", "package main\n")
	solo.Write("sub/note.txt", "note\n")
	solo.Commit("first")
	two := gittest.New(t, filepath.Join(root, "two"))
	two.Write("a.txt", "a\n")
	two.Commit("first")

	solo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	two.Worktree(filepath.Join(root, ".wt", "g1", "two"), "g1")
	nested := solo.Worktree(".claude/worktrees/x", "x")
	solo.Worktree(filepath.Join(outDir, "out"), "out")
	solo.Worktree(filepath.Join(root, "gone"), "gone")
	solo.Remove(filepath.Join(root, "gone"))
	solo.Worktree(filepath.Join(root, "locked"), "locked")
	solo.Git("worktree", "lock", "--reason", "r", filepath.Join(root, "locked"))
	solo.Git("worktree", "add", "-q", "--detach", filepath.Join(root, "detached"))

	skipped := gittest.New(t, filepath.Join(root, "node_modules", "dep"))
	skipped.Commit("dep")
	deep := gittest.New(t, filepath.Join(root, "a", "b", "c", "d", "e"))
	deep.Commit("deep")
	if err := os.Symlink(solo.Dir, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	return &workspace{root: root, outside: filepath.Join(outDir, "out"), solo: solo, two: two, nested: nested}
}

func evalDir(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func (w *workspace) service(t *testing.T, root string) *Service {
	t.Helper()
	return NewService(root, 4, gittest.Runner(t))
}

func snapshot(t *testing.T, s *Service) *Snapshot {
	t.Helper()
	snap, err := s.Snapshot(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func byID(snap *Snapshot, id string) (Worktree, bool) {
	for _, wt := range snap.Worktrees {
		if wt.ID == id {
			return wt, true
		}
	}
	return Worktree{}, false
}
