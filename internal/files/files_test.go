package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
)

func TestRead(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, Limits{MaxRead: 16, MaxList: 100, MaxDiffLines: 100})
	repo.Write("a.txt", "old\n")
	repo.Write("run.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(repo.Dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo.Write("big.txt", strings.Repeat("x", 40))
	repo.Commit("first")
	repo.Write("a.txt", "new text\n")
	repo.Write("nul.bin", "a\x00b")
	repo.Write("bad.txt", "\xff\xfe")
	repo.Write("empty.txt", "")

	tests := []struct {
		name  string
		c     Checkout
		path  string
		check func(t *testing.T, f File)
	}{
		{"text", Checkout{Dir: repo.Dir}, "a.txt", func(t *testing.T, f File) {
			if f.Text != "new text\n" || f.Revision != Revision([]byte("new text\n")) || f.Size != 9 || f.Mode != "100644" || f.ReadOnly {
				t.Errorf("file = %+v", f)
			}
		}},
		{"nul is binary", Checkout{Dir: repo.Dir}, "nul.bin", func(t *testing.T, f File) {
			if !f.Binary || f.Text != "" || f.Revision == "" {
				t.Errorf("file = %+v", f)
			}
		}},
		{"bad utf8 is binary", Checkout{Dir: repo.Dir}, "bad.txt", func(t *testing.T, f File) {
			if !f.Binary || f.Text != "" {
				t.Errorf("file = %+v", f)
			}
		}},
		{"empty", Checkout{Dir: repo.Dir}, "empty.txt", func(t *testing.T, f File) {
			if f.Binary || f.Size != 0 || f.Revision != Revision(nil) {
				t.Errorf("file = %+v", f)
			}
		}},
		{"too large", Checkout{Dir: repo.Dir}, "big.txt", func(t *testing.T, f File) {
			if !f.TooLarge || f.Text != "" || f.Size != 40 || f.Revision != "" {
				t.Errorf("file = %+v", f)
			}
		}},
		{"too large at a ref", Checkout{Dir: repo.Dir, Ref: "HEAD"}, "big.txt", func(t *testing.T, f File) {
			if !f.TooLarge || f.Text != "" || f.Size != 40 {
				t.Errorf("file = %+v", f)
			}
		}},
		{"ref gives the old text", Checkout{Dir: repo.Dir, Ref: "HEAD"}, "a.txt", func(t *testing.T, f File) {
			if f.Text != "old\n" || !f.ReadOnly || f.Ref != "HEAD" {
				t.Errorf("file = %+v", f)
			}
		}},
		{"executable at a ref", Checkout{Dir: repo.Dir, Ref: "HEAD"}, "run.sh", func(t *testing.T, f File) {
			if f.Mode != "100755" {
				t.Errorf("file = %+v", f)
			}
		}},
		{"executable on disk", Checkout{Dir: repo.Dir}, "run.sh", func(t *testing.T, f File) {
			if f.Mode != "100755" {
				t.Errorf("file = %+v", f)
			}
		}},
		{"main is read only", Checkout{Dir: repo.Dir, Main: true}, "a.txt", func(t *testing.T, f File) {
			if !f.ReadOnly {
				t.Errorf("file = %+v", f)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, err := svc.Read(context.Background(), tc.c, tc.path)
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, f)
		})
	}
}

func TestReadErrors(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	repo.Write("dir/b.txt", "b\n")
	repo.Write("sub/in.txt", "in\n")
	repo.Commit("first")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"out": outside, "outfile": filepath.Join(outside, "secret.txt"), "inlink": "sub/in.txt"} {
		if err := os.Symlink(target, filepath.Join(repo.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("sub", filepath.Join(repo.Dir, "inside")); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		ref  string
		path string
		want error
	}{
		{"dot dot", "", "../x", ErrBadPath},
		{"dot dot inside", "", "dir/../../x", ErrBadPath},
		{"dot dot at ref", "HEAD", "../x", ErrBadPath},
		{"absolute", "", "/etc/hosts", ErrBadPath},
		{"absolute at ref", "HEAD", "/etc/hosts", ErrBadPath},
		{"nul byte", "", "a\x00b", ErrBadPath},
		{"symlink to a folder outside", "", "out/secret.txt", ErrBadPath},
		{"symlink to a file outside", "", "outfile", ErrBadPath},
		{"empty path", "", "", ErrBadPath},
		{"a folder", "", "dir", ErrBadPath},
		{"a folder at ref", "HEAD", "dir", ErrBadPath},
		{"absent", "", "nope.txt", ErrNotFound},
		{"absent in absent folder", "", "no/dir/x.txt", ErrNotFound},
		{"a file as folder", "", "a.txt/x", ErrNotFound},
		{"absent at ref", "HEAD", "nope.txt", ErrNotFound},
		{"unknown ref", "nope", "a.txt", git.ErrUnknownRev},
	}
	for _, tc := range tests {
		_, err := svc.Read(context.Background(), Checkout{Dir: repo.Dir, Ref: tc.ref}, tc.path)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	for _, ok := range []string{"inlink", "inside/in.txt", "./a.txt", "dir//b.txt"} {
		if _, err := svc.Read(context.Background(), Checkout{Dir: repo.Dir}, ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if _, err := svc.Tree(context.Background(), Checkout{Dir: repo.Dir}, TreeQuery{Path: "out", Plain: true}); !errors.Is(err, ErrBadPath) {
		t.Errorf("tree of a link out: %v", err)
	}
	if _, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{Path: "../x"}, ""); !errors.Is(err, ErrBadPath) {
		t.Errorf("diff of ..: %v", err)
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write(".gitignore", "*.log\n")
	repo.Write("a.txt", "a\n")
	repo.Write("gone.txt", "g\n")
	repo.Write("src/b.go", "b\n")
	repo.Commit("first")
	repo.Worktree(".claude/wt", "wt")
	repo.Write("new.txt", "n\n")
	repo.Write("x.log", "ignored\n")
	if err := os.Remove(filepath.Join(repo.Dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got, err := svc.List(ctx, Checkout{Dir: repo.Dir})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".gitignore", "a.txt", "new.txt", "src/b.go"}
	if !slices.Equal(got.Files, want) || got.Truncated {
		t.Errorf("working tree files = %v", got)
	}
	atRef, err := svc.List(ctx, Checkout{Dir: repo.Dir, Ref: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".gitignore", "a.txt", "gone.txt", "src/b.go"}; !slices.Equal(atRef.Files, want) || atRef.Ref != "HEAD" {
		t.Errorf("files at ref = %v", atRef)
	}
	if _, err := svc.List(ctx, Checkout{Dir: repo.Dir, Ref: "nope"}); !errors.Is(err, git.ErrUnknownRev) {
		t.Errorf("unknown ref: %v", err)
	}
	small := NewService(gittest.Runner(t), Limits{MaxList: 2}, nil, nil)
	cut, err := small.List(ctx, Checkout{Dir: repo.Dir})
	if err != nil || len(cut.Files) != 2 || !cut.Truncated {
		t.Errorf("truncated list = %+v, %v", cut, err)
	}
}

func TestTree(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write(".gitignore", "*.log\n")
	repo.Write("src/a.go", "a\n")
	repo.Write("src/b.go", "b\n")
	repo.Write("doc/x.md", "x\n")
	repo.Write("top.txt", "t\n")
	repo.Commit("first")
	repo.Worktree("nested", "nested")
	repo.Write("src/a.go", "changed\n")
	repo.Write("doc/new.md", "n\n")
	repo.Write("x.log", "ignored\n")
	if err := os.Remove(filepath.Join(repo.Dir, "src/b.go")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := Checkout{Dir: repo.Dir}

	root, err := svc.Tree(ctx, c, TreeQuery{})
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]Entry{}
	var names []string
	for _, e := range root.Entries {
		byPath[e.Path] = e
		names = append(names, e.Name)
	}
	if want := []string{"doc", "nested", "src", ".gitignore", "top.txt", "x.log"}; !slices.Equal(names, want) {
		t.Errorf("root order = %v, want %v", names, want)
	}
	for path, check := range map[string]func(Entry) bool{
		"src":     func(e Entry) bool { return e.Kind == KindDir && e.Changed == 2 },
		"doc":     func(e Entry) bool { return e.Kind == KindDir && e.Changed == 1 },
		"nested":  func(e Entry) bool { return e.Kind == KindWorktree && e.Changed == 0 },
		"x.log":   func(e Entry) bool { return e.Ignored && e.Kind == KindFile },
		"top.txt": func(e Entry) bool { return !e.Ignored && e.Status == "" },
	} {
		if e, ok := byPath[path]; !ok || !check(e) {
			t.Errorf("%s = %+v", path, e)
		}
	}
	if _, ok := byPath[".git"]; ok {
		t.Error(".git is in the tree")
	}
	if root.Base != "HEAD" {
		t.Errorf("base = %q", root.Base)
	}

	src, err := svc.Tree(ctx, c, TreeQuery{Path: "src"})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmtEntries(src.Entries); got != "src/a.go:file:M src/b.go:file:D" {
		t.Errorf("src = %s", got)
	}

	only, err := svc.Tree(ctx, c, TreeQuery{ChangedOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmtEntries(only.Entries); got != "doc:dir: src:dir:" {
		t.Errorf("changed only = %s", got)
	}

	atRef, err := svc.Tree(ctx, Checkout{Dir: repo.Dir, Ref: "HEAD"}, TreeQuery{Path: "src"})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmtEntries(atRef.Entries); got != "src/a.go:file: src/b.go:file:" || atRef.Ref != "HEAD" {
		t.Errorf("src at ref = %s", got)
	}
	if _, err := svc.Tree(ctx, Checkout{Dir: repo.Dir, Ref: "HEAD"}, TreeQuery{Path: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("absent folder at ref: %v", err)
	}
	if _, err := svc.Tree(ctx, c, TreeQuery{Path: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("absent folder: %v", err)
	}
	if _, err := svc.Tree(ctx, c, TreeQuery{Base: "nope"}); !errors.Is(err, git.ErrUnknownRev) {
		t.Errorf("unknown base: %v", err)
	}
}

func TestTreePlain(t *testing.T) {
	t.Parallel()
	svc := NewService(gittest.Runner(t), DefaultLimits(), nil, nil)
	root := filepath.Join(t.TempDir(), "proj")
	gittest.New(t, filepath.Join(root, "r1")).Commit("first")
	main := gittest.New(t, filepath.Join(root, "r2"))
	main.Commit("first")
	main.Worktree(filepath.Join(root, "w2"), "w2")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := svc.Tree(context.Background(), Checkout{Dir: real}, TreeQuery{Plain: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := fmtEntries(tree.Entries); got != "docs:dir: r1:repo: r2:repo: w2:worktree: readme.txt:file:" || tree.Base != "" {
		t.Errorf("plain tree = %s (base %q)", got, tree.Base)
	}
}

func TestBase(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	fork := repo.Commit("first")
	wt := repo.Worktree(filepath.Join(filepath.Dir(repo.Dir), "wt"), "feat")
	wt.Write("f.txt", "f\n")
	wt.Commit("feature")
	repo.Write("m.txt", "m\n")
	mainHead := repo.Commit("main moves")
	repo.Git("branch", "other", fork)
	ctx := context.Background()
	c := Checkout{Dir: wt.Dir}
	tests := []struct {
		name           string
		want, fallback string
		wantRef        string
		wantCommit     string
		err            error
	}{
		{"want wins", "main", "other", "main", mainHead, nil},
		{"fallback", "", "other", "other", fork, nil},
		{"head when both are empty", "", "", "HEAD", wt.Git("rev-parse", "HEAD"), nil},
		{"unknown want", "nope", "main", "", "", git.ErrUnknownRev},
		{"unknown fallback", "", "nope", "", "", git.ErrUnknownRev},
	}
	for _, tc := range tests {
		b, err := svc.Base(ctx, c, tc.want, tc.fallback)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		if err != nil {
			continue
		}
		wantMB := wt.Git("merge-base", tc.wantCommit, "HEAD")
		if b.Ref != tc.wantRef || b.Commit != tc.wantCommit || b.MergeBase != wantMB {
			t.Errorf("%s: base = %+v, want ref %s commit %s merge_base %s", tc.name, b, tc.wantRef, tc.wantCommit, wantMB)
		}
	}
	if b, _ := svc.Base(ctx, c, "main", ""); b.MergeBase != fork {
		t.Errorf("merge base = %s, want %s", b.MergeBase, fork)
	}
}

// newRepo makes a repo in a temp folder and a service with the given limits.
func newRepo(t *testing.T, lim Limits) (*Service, *gittest.Repo) {
	t.Helper()
	repo := gittest.New(t, filepath.Join(t.TempDir(), "r"))
	return NewService(gittest.Runner(t), lim, nil, nil), repo
}

func (r Entry) String() string { return r.Path + ":" + r.Kind + ":" + r.Status }

func fmtEntries(entries []Entry) string {
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = e.String()
	}
	return strings.Join(parts, " ")
}
