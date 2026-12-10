package clean

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

var epoch = time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC)

type pubLog struct{ got []events.Event }

func (p *pubLog) Publish(ev events.Event) { p.got = append(p.got, ev) }

// env is a repo "r" under a root, with worktrees in .wt/<name>/r. The commits are dated 2024-01-01.
type env struct {
	t     *testing.T
	root  string
	repo  *gittest.Repo
	run   *git.Runner
	sc    *scan.Service
	clock time.Time
	pub   *pubLog
	exec  *recordExec
}

// recordExec wraps the git exec and keeps each call.
type recordExec struct {
	inner git.Exec
	mu    sync.Mutex
	calls [][]string
}

func (r *recordExec) run(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, []byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{}, args...))
	r.mu.Unlock()
	return r.inner(ctx, dir, stdin, args...)
}

// all gives a copy of the calls.
func (r *recordExec) all() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// add makes a worktree .wt/<name>/r on a new branch of the same name.
func (e *env) add(name string) *gittest.Repo {
	e.t.Helper()
	return e.repo.Worktree(filepath.Join(e.root, ".wt", name, "r"), name)
}

func (e *env) resolve(wt *gittest.Repo) scan.Worktree {
	e.t.Helper()
	got, err := e.sc.Resolve(context.Background(), wt.Dir)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func (e *env) guard() *Guard {
	return NewGuard(e.run, func() time.Time { return e.clock })
}

func (e *env) planner() *Planner {
	return NewPlanner(e.sc, e.run, e.guard(), e.pub, func() time.Time { return e.clock })
}

func TestGuardSignals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	e.repo.Git("init", "-q", "--bare", bare)
	e.repo.Git("remote", "add", "origin", bare)

	ff := e.add("ff")
	ff.Write("ff.txt", "x\n")
	ff.Commit("ff work")
	sq := e.add("sq")
	sq.Write("a.txt", "one changed\n")
	sq.Commit("sq work")
	nc := e.add("nc")
	idle := e.add("idle")
	modified := e.add("modified")
	untracked := e.add("untracked")
	ignored := e.add("ignored")
	unpushed := e.add("unpushed")
	unpushed.Write("u.txt", "u\n")
	unpushed.Commit("u work")
	pushed := e.add("pushed")
	pushed.Write("p.txt", "p\n")
	pushed.Commit("p work")
	pushed.Git("push", "-q", "origin", "pushed")
	locked := e.add("locked")
	e.repo.Git("worktree", "lock", "--reason", "agent", locked.Dir)
	gone := e.add("gone")
	e.repo.Remove(gone.Dir)
	e.repo.Git("merge", "-q", "--ff-only", "ff")
	e.repo.Write("a.txt", "one changed\n")
	e.repo.Commit("squash of sq")

	modified.Write("a.txt", "dirty\n")
	untracked.Write("new.txt", "n\n")
	ignored.Write("x.log", "log\n")

	tests := []struct {
		name     string
		wt       scan.Worktree
		now      time.Time
		has      []Signal
		not      []Signal
		blocked  bool
		force    bool
		wantDirt int
	}{
		{name: "merged by fast forward", wt: e.resolve(ff), has: []Signal{SignalMerged}, not: []Signal{SignalDirty, SignalUnpushed}},
		{name: "merged by squash", wt: e.resolve(sq), has: []Signal{SignalMerged, SignalUnpushed}, force: true},
		{name: "no commits", wt: e.resolve(nc), has: []Signal{SignalNoCommits}, not: []Signal{SignalMerged, SignalIdle}},
		{name: "idle", wt: e.resolve(idle), now: time.Date(2024, 1, 16, 0, 0, 0, 0, time.UTC), has: []Signal{SignalIdle, SignalNoCommits}},
		{name: "not idle", wt: e.resolve(idle), not: []Signal{SignalIdle}},
		{name: "modified file", wt: e.resolve(modified), has: []Signal{SignalDirty}, force: true, wantDirt: 1},
		{name: "untracked file", wt: e.resolve(untracked), has: []Signal{SignalDirty}, force: true, wantDirt: 1},
		{name: "ignored file only", wt: e.resolve(ignored), not: []Signal{SignalDirty}},
		{name: "unpushed", wt: e.resolve(unpushed), has: []Signal{SignalUnpushed}, force: true},
		{name: "pushed", wt: e.resolve(pushed), not: []Signal{SignalUnpushed}},
		{name: "locked", wt: e.resolve(locked), has: []Signal{SignalLocked}, blocked: true},
		{name: "gone", wt: e.resolve(gone), has: []Signal{SignalGone}},
		{name: "main checkout", wt: e.resolveMain(), has: []Signal{SignalMain}, blocked: true},
	}
	for _, tc := range tests {
		e.clock = cmpTime(tc.now)
		v, err := e.guard().Check(context.Background(), tc.wt, "main", 10*24*time.Hour)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		for _, s := range tc.has {
			if !v.Has(s) {
				t.Errorf("%s: no signal %s in %v (%v)", tc.name, s, v.Signals, v.Reasons)
			}
		}
		for _, s := range tc.not {
			if v.Has(s) {
				t.Errorf("%s: signal %s in %v", tc.name, s, v.Signals)
			}
		}
		if v.Blocked != tc.blocked || v.NeedsForce != tc.force || v.DirtyFiles != tc.wantDirt {
			t.Errorf("%s: blocked %v force %v dirty %d, want %v %v %d", tc.name, v.Blocked, v.NeedsForce, v.DirtyFiles, tc.blocked, tc.force, tc.wantDirt)
		}
	}
	if v, err := e.guard().Check(context.Background(), e.resolve(locked), "main", 0); err != nil || !slices.Contains(v.Reasons, "locked: agent") {
		t.Errorf("locked reason: %v %v", v.Reasons, err)
	}
}

func TestGuardNoBase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wt := e.add("w")
	wt.Write("w.txt", "w\n")
	wt.Commit("w work")
	for _, base := range []string{"", "HEAD", "nope"} {
		v, err := e.guard().Check(context.Background(), e.resolve(wt), base, 0)
		if err != nil || v.Has(SignalMerged) || v.Has(SignalNoCommits) {
			t.Errorf("base %q: %v %v", base, v.Signals, err)
		}
	}
}

func (e *env) resolveMain() scan.Worktree {
	e.t.Helper()
	got, err := e.sc.Resolve(context.Background(), e.repo.Dir)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// cmpTime gives the zero value as the base time of the tests.
func cmpTime(t time.Time) time.Time {
	if t.IsZero() {
		return epoch
	}
	return t
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "r"))
	repo.Write(".gitignore", "*.log\n")
	repo.Write("a.txt", "one\n")
	repo.Write("b.txt", "bee\n")
	repo.Commit("first")
	rec := &recordExec{inner: gittest.Exec()}
	g := git.NewRunner(rec.run, 8)
	return &env{t: t, root: root, repo: repo, run: g, sc: scan.NewService(root, 4, g), clock: epoch, pub: &pubLog{}, exec: rec}
}
