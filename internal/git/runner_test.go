package git_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
)

func TestRunnerRead(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	var mu sync.Mutex
	var calls [][]string
	inner := gittest.Exec()
	rec := func(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, []byte, error) {
		mu.Lock()
		calls = append(calls, slices.Clone(args))
		mu.Unlock()
		return inner(ctx, dir, stdin, args...)
	}
	r := git.NewRunner(rec, 2)
	out, err := r.Read(context.Background(), repo.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != repo.Git("rev-parse", "HEAD")+"\n" {
		t.Errorf("rev-parse HEAD = %q", got)
	}
	if _, err := r.Run(context.Background(), git.Cmd{Dir: repo.Dir, Args: []string{"status", "--short"}, Write: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(calls[0], "--no-optional-locks") {
		t.Errorf("read call has no --no-optional-locks: %v", calls[0])
	}
	if slices.Contains(calls[1], "--no-optional-locks") {
		t.Errorf("write call has --no-optional-locks: %v", calls[1])
	}
}

func TestRunnerExit(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	_, err := gittest.Runner(t).Read(context.Background(), repo.Dir, "show", "nope:file")
	var gitErr *git.Error
	if !errors.As(err, &gitErr) || gitErr.Code == 0 || gitErr.Stderr == "" {
		t.Errorf("err = %v, want *git.Error", err)
	}
}

func TestRunnerForbidden(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		args  []string
		write bool
	}{
		{"push", []string{"push", "origin", "main"}, false},
		{"push write", []string{"push"}, true},
		{"push with option", []string{"-c", "x=y", "push"}, true},
		{"reset hard", []string{"reset", "--hard", "HEAD"}, true},
		{"clean", []string{"clean", "-fd"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var n atomic.Int32
			r := git.NewRunner(func(context.Context, string, []byte, ...string) ([]byte, []byte, error) {
				n.Add(1)
				return nil, nil, nil
			}, 1)
			_, err := r.Run(context.Background(), git.Cmd{Dir: t.TempDir(), Args: tc.args, Write: tc.write})
			if !errors.Is(err, git.ErrForbidden) {
				t.Errorf("err = %v, want ErrForbidden", err)
			}
			if n.Load() != 0 {
				t.Error("exec was called")
			}
		})
	}
	// Soft reset and a path named like a command stay allowed.
	var n atomic.Int32
	r := git.NewRunner(func(context.Context, string, []byte, ...string) ([]byte, []byte, error) {
		n.Add(1)
		return nil, nil, nil
	}, 1)
	for _, args := range [][]string{{"reset", "--soft", "HEAD"}, {"log", "--", "push"}} {
		if _, err := r.Run(context.Background(), git.Cmd{Dir: t.TempDir(), Args: args, Write: true}); err != nil {
			t.Errorf("git %v: %v", args, err)
		}
	}
}

func TestCommonDir(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	wt := repo.Worktree("wt/feature", "feature")
	r := gittest.Runner(t)
	ctx := context.Background()
	main, err := r.CommonDir(ctx, repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	linked, err := r.CommonDir(ctx, wt.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if main != linked || main != filepath.Join(repo.Dir, ".git") {
		t.Errorf("common dirs differ: %q, %q", main, linked)
	}
	if top, err := r.TopLevel(ctx, wt.Dir); err != nil || top != wt.Dir {
		t.Errorf("TopLevel = %q, %v", top, err)
	}
	if gd, err := r.GitDir(ctx, wt.Dir); err != nil || gd == main {
		t.Errorf("GitDir = %q, %v", gd, err)
	}
	if _, err := r.CommonDir(ctx, t.TempDir()); !errors.Is(err, git.ErrNotRepo) {
		t.Errorf("plain folder: err = %v, want ErrNotRepo", err)
	}
	repo.Remove("wt/feature")
	if _, err := r.CommonDir(ctx, wt.Dir); err == nil {
		t.Error("a removed worktree gives no error")
	}
}

func TestResolveCommit(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	r := gittest.Runner(t)
	sha, err := r.ResolveCommit(context.Background(), repo.Dir, "HEAD")
	if err != nil || sha != repo.Git("rev-parse", "HEAD") {
		t.Errorf("HEAD = %q, %v", sha, err)
	}
	if _, err := r.ResolveCommit(context.Background(), repo.Dir, "nope"); !errors.Is(err, git.ErrUnknownRev) {
		t.Errorf("err = %v, want ErrUnknownRev", err)
	}
}

func TestRunnerLimit(t *testing.T) {
	t.Parallel()
	const limit = 3
	var running, peak atomic.Int32
	release := make(chan struct{})
	r := git.NewRunner(func(context.Context, string, []byte, ...string) ([]byte, []byte, error) {
		n := running.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		<-release
		running.Add(-1)
		return nil, nil, nil
	}, limit)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := r.Read(context.Background(), t.TempDir(), "status"); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(100 * time.Millisecond)
	if got := running.Load(); got != limit {
		t.Errorf("running = %d, want %d", got, limit)
	}
	close(release)
	wg.Wait()
	if peak.Load() > limit {
		t.Errorf("peak = %d, limit = %d", peak.Load(), limit)
	}
}

func TestRunnerCancel(t *testing.T) {
	t.Parallel()
	r := git.NewRunner(func(context.Context, string, []byte, ...string) ([]byte, []byte, error) {
		return nil, nil, nil
	}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Read(ctx, t.TempDir(), "status"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func newRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	repo := gittest.New(t, filepath.Join(t.TempDir(), "repo"))
	repo.Write("a.txt", "one\n")
	repo.Commit("first")
	return repo
}
