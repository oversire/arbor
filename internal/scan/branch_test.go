package scan

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/oversire/arbor/internal/git/gittest"
)

func TestBranches(t *testing.T) {
	t.Parallel()
	root := filepath.Join(evalDir(t, t.TempDir()), "ws")
	repo := gittest.New(t, filepath.Join(root, "r"))
	repo.Write("a.txt", "a\n")
	base := repo.Commit("first")
	repo.Worktree(filepath.Join(root, "wt"), "wt")
	repo.Git("branch", "free")

	repo.Git("checkout", "-q", "-b", "side", base)
	repo.Write("side.txt", "s\n")
	side := repo.Commit("side")
	repo.Git("checkout", "-q", "-b", "b", base)
	repo.Write("b.txt", "b\n")
	repo.Commit("on b")
	repo.Git("checkout", "-q", "main")
	repo.Git("update-ref", "refs/remotes/origin/b", side)
	repo.Git("update-ref", "refs/remotes/origin/main", base)
	repo.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	repo.Git("config", "remote.origin.url", "/nonexistent")
	repo.Git("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	repo.Git("config", "branch.b.remote", "origin")
	repo.Git("config", "branch.b.merge", "refs/heads/b")

	s := NewService(root, 4, gittest.Runner(t))
	ctx := context.Background()
	local, err := s.Branches(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	find := func(list []Branch, name string) Branch {
		for _, b := range list {
			if b.Name == name {
				return b
			}
		}
		t.Fatalf("branch %q is missing in %+v", name, list)
		return Branch{}
	}
	if b := find(local, "wt"); b.Worktree != "wt" || b.Repo != "r" || b.Subject != "first" || b.Remote {
		t.Errorf("wt = %+v", b)
	}
	if b := find(local, "main"); b.Worktree != "r" || b.CommittedAt.IsZero() {
		t.Errorf("main = %+v", b)
	}
	if b := find(local, "free"); b.Worktree != "" || b.Head != base {
		t.Errorf("free = %+v", b)
	}
	if b := find(local, "b"); b.Upstream != "origin/b" || b.Ahead != 1 || b.Behind != 1 {
		t.Errorf("b = %+v", b)
	}
	for _, b := range local {
		if b.Remote {
			t.Errorf("remote branch %q without remote", b.Name)
		}
	}

	all, err := s.Branches(ctx, "r", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(all))
	for _, b := range all {
		names = append(names, b.Name)
	}
	if !slices.Contains(names, "origin/b") || !slices.Contains(names, "origin/main") || slices.Contains(names, "origin/HEAD") {
		t.Errorf("names = %v", names)
	}
	if rem := find(all, "origin/b"); !rem.Remote {
		t.Errorf("origin/b = %+v", rem)
	}
	if last := all[len(all)-1]; !last.Remote {
		t.Errorf("remote branches are not last: %+v", last)
	}

	if via, err := s.Branches(ctx, "wt", false); err != nil || len(via) != len(local) {
		t.Errorf("by worktree: %d branches, %v", len(via), err)
	}
	if _, err := s.Branches(ctx, "nope", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown repo: %v", err)
	}
}

func TestDefaultBase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(r *gittest.Repo)
		want  string
	}{
		{"origin head", func(r *gittest.Repo) {
			r.Git("update-ref", "refs/remotes/origin/main", "HEAD")
			r.Git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
			r.Git("branch", "-m", "work")
		}, "origin/main"},
		{"main", func(*gittest.Repo) {}, "main"},
		{"master", func(r *gittest.Repo) { r.Git("branch", "-m", "master") }, "master"},
		{"neither", func(r *gittest.Repo) { r.Git("branch", "-m", "work") }, "HEAD"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := gittest.New(t, filepath.Join(evalDir(t, t.TempDir()), "r"))
			repo.Write("a.txt", "a\n")
			repo.Commit("first")
			tc.setup(repo)
			s := NewService(repo.Dir, 4, gittest.Runner(t))
			got := s.DefaultBase(context.Background(), Repo{Path: repo.Dir, CommonDir: filepath.Join(repo.Dir, ".git")})
			if got != tc.want {
				t.Errorf("DefaultBase = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBaseFor(t *testing.T) {
	t.Parallel()
	snap := &Snapshot{
		Repos: []Repo{
			{ID: "cli", Name: "cli", Base: "main"},
			{ID: "app", Name: "app", Base: "main"},
			{ID: "gone", Name: "gone", Base: "main"},
			{ID: "nom", Name: "nom", Base: "main"},
		},
		Worktrees: []Worktree{
			{ID: "cli", Repo: "cli", Main: true, Branch: "dev", Head: "111"},
			{ID: "app", Repo: "app", Main: true, Detached: true, Head: "222"},
			{ID: "gone", Repo: "gone", Main: true, Branch: "gone", Gone: true},
		},
	}
	tests := []struct {
		name, repo, rule, wantRef, wantNote string
	}{
		{"default", "cli", "", "main", ""},
		{"checkout", "cli", BaseCheckout, "dev", ""},
		{"checkout detached", "app", BaseCheckout, "222", ""},
		{"checkout gone", "gone", BaseCheckout, "main", "gone has no main checkout. Arbor uses the base main."},
		{"checkout no main", "nom", BaseCheckout, "main", "nom has no main checkout. Arbor uses the base main."},
		{"ref", "cli", "feature/x", "feature/x", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ref, note := snap.BaseFor(tc.repo, tc.rule)
			if ref != tc.wantRef || note != tc.wantNote {
				t.Errorf("BaseFor(%q, %q) = %q, %q; want %q, %q", tc.repo, tc.rule, ref, note, tc.wantRef, tc.wantNote)
			}
		})
	}
}
