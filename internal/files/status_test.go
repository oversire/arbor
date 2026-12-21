package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
)

func TestStatus(t *testing.T) {
	t.Parallel()
	d := newDiffRepo(t)
	d.repo.Write("conflict.txt", "x\n")
	st, err := d.svc.Status(context.Background(), Checkout{Dir: d.repo.Dir}, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "feat" || st.Detached || st.Head != d.repo.Git("rev-parse", "HEAD") || !st.Dirty {
		t.Errorf("status = %+v", st)
	}
	if st.Staged != 1 || st.Unstaged != 1 || st.Untracked != 2 || st.Conflicted != 0 || st.AheadOfBase != 1 || st.Changed != 5 {
		t.Errorf("counts = %+v", st)
	}
	if st.Base.Ref != "main" || st.Base.MergeBase == "" || st.Upstream != "" || st.Ahead != 0 {
		t.Errorf("base = %+v", st)
	}
}

func TestStatusStates(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	ctx := context.Background()
	c := Checkout{Dir: repo.Dir}
	empty, err := svc.Status(ctx, c, "", "")
	if err != nil || empty.Head != "" || empty.Branch != "main" || empty.Dirty {
		t.Errorf("empty repo = %+v, %v", empty, err)
	}
	repo.Write("a.txt", "a\n")
	repo.Commit("first")
	clean, err := svc.Status(ctx, c, "", "main")
	if err != nil || clean.Dirty || clean.Changed != 0 || clean.AheadOfBase != 0 {
		t.Errorf("clean repo = %+v, %v", clean, err)
	}
	repo.Git("checkout", "-q", "--detach")
	repo.Write("a.txt", "b\n")
	repo.Git("add", "a.txt")
	repo.Write("a.txt", "c\n")
	detached, err := svc.Status(ctx, c, "", "main")
	if err != nil || !detached.Detached || detached.Branch != "" || detached.Staged != 1 || detached.Unstaged != 1 || detached.Changed != 1 {
		t.Errorf("detached = %+v, %v", detached, err)
	}
	if _, err := svc.Status(ctx, c, "nope", ""); err == nil {
		t.Error("unknown base gives no error")
	}
}

func TestStatusConflict(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "base\n")
	repo.Commit("base")
	repo.Git("checkout", "-q", "-b", "other")
	repo.Write("a.txt", "other\n")
	repo.Commit("other")
	repo.Git("checkout", "-q", "main")
	repo.Write("a.txt", "main\n")
	repo.Commit("main")
	ctx := context.Background()
	_, err := gittest.Runner(t).Run(ctx, git.Cmd{Dir: repo.Dir, Args: []string{"merge", "-q", "other"}, Write: true})
	var gitErr *git.Error
	if !errors.As(err, &gitErr) {
		t.Fatalf("merge gives %v, want a conflict", err)
	}
	st, err := svc.Status(ctx, Checkout{Dir: repo.Dir}, "", "main")
	if err != nil || st.Conflicted != 1 || st.Staged != 0 || st.Unstaged != 0 || !st.Dirty {
		t.Errorf("conflict status = %+v, %v", st, err)
	}
}

func TestStatusRename(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("keep.txt", "keep keep keep\nkeep keep\n")
	repo.Commit("keep")
	repo.Git("mv", "keep.txt", "kept.txt")
	st, err := svc.Status(context.Background(), Checkout{Dir: repo.Dir}, "", "main")
	if err != nil || st.Staged != 1 || st.Changed != 1 {
		t.Errorf("rename status = %+v, %v", st, err)
	}
}

func TestSourceSignature(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	repo.Write("sub/b.txt", "b\n")
	repo.Commit("first")
	repo.Write("a.txt", "edit one\n")
	repo.Write("new.txt", "n\n")
	resolve := func(_ context.Context, id string) (string, error) {
		switch id {
		case "wt":
			return repo.Dir, nil
		case "gone":
			return filepath.Join(repo.Dir, "gone"), nil
		}
		return "", errors.New("unknown")
	}
	src := svc.Source(resolve)
	ctx := context.Background()
	sig := func(id string) string {
		t.Helper()
		s, err := src.Signature(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := sig("wt")
	if first == "" || sig("wt") != first {
		t.Error("signature is empty or not stable")
	}
	repo.Write("a.txt", "edit two, longer\n")
	second := sig("wt")
	if second == first {
		t.Error("a second edit of a modified file keeps the signature")
	}
	repo.Write("new.txt", "changed untracked\n")
	if sig("wt") == second {
		t.Error("an edit of an untracked file keeps the signature")
	}
	if err := os.Remove(filepath.Join(repo.Dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	if sig("wt") == second {
		t.Error("a removed file keeps the signature")
	}
	if sig("") != "" || sig("gone") != "gone" || src.Kind() != "worktree.changed" {
		t.Error("root signature, gone signature or kind is wrong")
	}
	if _, err := src.Signature(ctx, "unknown"); err == nil {
		t.Error("unknown worktree gives no error")
	}
}

func TestStatusBehindBase(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	repo.Commit("base")
	repo.Git("checkout", "-q", "-b", "feat")
	repo.Write("feat.txt", "f\n")
	repo.Commit("feat")
	repo.Git("checkout", "-q", "main")
	repo.Write("m1.txt", "1\n")
	repo.Commit("m1")
	repo.Write("m2.txt", "2\n")
	repo.Commit("m2")
	repo.Git("checkout", "-q", "feat")
	st, err := svc.Status(context.Background(), Checkout{Dir: repo.Dir}, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	if st.BehindBase != 2 || st.AheadOfBase != 1 {
		t.Errorf("behind %d ahead %d, want 2 and 1", st.BehindBase, st.AheadOfBase)
	}
	if text := st.Text(); !strings.Contains(text, "2 behind base") || !strings.Contains(text, "1 ahead of base") {
		t.Errorf("text = %q", text)
	}
}
