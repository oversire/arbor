package clean

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git/gittest"
)

func (e *env) item(plan *Plan, wt *gittest.Repo) Candidate {
	e.t.Helper()
	for _, c := range plan.Items {
		if c.Worktree.Path == wt.Dir {
			return c
		}
	}
	e.t.Fatalf("no item for %s", wt.Dir)
	return Candidate{}
}

func (e *env) branches() string {
	return e.repo.Git("branch", "--format=%(refname:short)")
}

func (e *env) listed() string {
	return e.repo.Git("worktree", "list", "--porcelain")
}

func TestPlanSelection(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	merged := e.add("merged")
	merged.Write("m.txt", "m\n")
	merged.Commit("m work")
	e.repo.Git("merge", "-q", "--ff-only", "merged")
	fresh := e.add("fresh")
	dirty := e.add("dirty")
	dirty.Write("a.txt", "dirty\n")
	local := e.add("local")
	local.Write("l.txt", "l\n")
	local.Commit("l work")
	locked := e.add("locked")
	e.repo.Git("worktree", "lock", locked.Dir)
	gone := e.add("gone")
	e.repo.Remove(gone.Dir)

	plan, err := e.planner().Plan(context.Background(), PlanOptions{IdleDays: 14})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 6 {
		t.Fatalf("items = %d, want 6 (the main checkout is not listed)", len(plan.Items))
	}
	rm := func(wt *gittest.Repo, extra ...string) []string {
		return append([]string{"git -C " + e.repo.Dir + " worktree remove " + strings.Join(append(extra, wt.Dir), " ")}, "git -C "+e.repo.Dir+" branch -d "+filepath.Base(filepath.Dir(wt.Dir)))
	}
	tests := []struct {
		name     string
		wt       *gittest.Repo
		selected bool
		blocked  bool
		force    bool
		commands []string
	}{
		{"merged", merged, true, false, false, rm(merged)},
		{"no commits", fresh, true, false, false, rm(fresh)},
		{"dirty", dirty, false, false, true, rm(dirty, "--force")},
		{"unpushed", local, false, false, true, rm(local)[:1]},
		{"locked", locked, false, true, false, []string{}},
		{"gone", gone, true, false, false, []string{"git -C " + e.repo.Dir + " worktree prune"}},
	}
	for _, tc := range tests {
		c := e.item(plan, tc.wt)
		if c.Selected != tc.selected || c.Blocked != tc.blocked || c.NeedsForce != tc.force {
			t.Errorf("%s: selected %v blocked %v force %v", tc.name, c.Selected, c.Blocked, c.NeedsForce)
		}
		if !slices.Equal(c.Commands, tc.commands) {
			t.Errorf("%s: commands %q, want %q", tc.name, c.Commands, tc.commands)
		}
	}
	if !slices.IsSortedFunc(plan.Items, func(a, b Candidate) int { return strings.Compare(a.Worktree.Path, b.Worktree.Path) }) {
		t.Error("items are not sorted by path")
	}
	data, err := json.Marshal(plan.Items[0])
	if err != nil || !strings.Contains(string(data), `"worktree":{`) || !strings.Contains(string(data), `"needs_force"`) {
		t.Errorf("JSON shape: %s %v", data, err)
	}
	if _, err := e.planner().Plan(context.Background(), PlanOptions{IdleDays: 0}); !errors.Is(err, ErrInvalid) {
		t.Errorf("idle_days 0: %v", err)
	}
}

func TestRemoveCleanWorktree(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wt := e.add("done")
	wt.Write("d.txt", "d\n")
	wt.Commit("d work")
	e.repo.Git("merge", "-q", "--ff-only", "done")
	res, err := e.planner().Remove(context.Background(), []string{wt.Dir}, RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("folder stays: %v", err)
	}
	if strings.Contains(e.listed(), wt.Dir) || strings.Contains(e.branches(), "done") {
		t.Errorf("worktree or branch stays:\n%s\n%s", e.listed(), e.branches())
	}
	if len(res.Removed) != 1 || !res.Removed[0].BranchDeleted || res.Removed[0].Trash != "" {
		t.Errorf("result = %+v", res)
	}
	if len(e.pub.got) != 1 || e.pub.got[0].Kind != "scan.changed" {
		t.Errorf("events = %+v", e.pub.got)
	}
	if _, err := os.Stat(filepath.Join(e.root, ".wt", "done")); !os.IsNotExist(err) {
		t.Errorf("the group folder stays: %v", err)
	}
}

func TestRemoveUnmergedKeepsBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	e.repo.Git("init", "-q", "--bare", bare)
	e.repo.Git("remote", "add", "origin", bare)
	wt := e.add("open")
	wt.Write("o.txt", "o\n")
	wt.Commit("o work")
	wt.Git("push", "-q", "origin", "open")
	res, err := e.planner().Remove(context.Background(), []string{wt.Dir}, RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || res.Removed[0].BranchDeleted || len(res.Removed[0].Warnings) != 1 {
		t.Errorf("result = %+v", res.Removed)
	}
	if !strings.Contains(e.branches(), "open") {
		t.Error("the branch is gone")
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("folder stays: %v", err)
	}
}

func TestRemoveDirtyNeedsForce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wt := e.add("dirty")
	wt.Write("a.txt", "dirty\n")
	_, err := e.planner().Remove(context.Background(), []string{wt.Dir}, RemoveOptions{})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "a.txt")); err != nil {
		t.Errorf("a file is gone: %v", err)
	}
}

func TestRemoveDirtyForceWritesTrash(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wt := e.add("dirty")
	wt.Write("a.txt", "one\nchanged\n")
	wt.Write("sub/new.txt", "fresh\n")
	res, err := e.planner().Remove(context.Background(), []string{wt.Dir}, RemoveOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	trash := res.Removed[0].Trash
	if trash == "" || !strings.HasPrefix(trash, filepath.Join(e.repo.Dir, ".git", "arbor", "trash")) {
		t.Fatalf("trash = %q", trash)
	}
	if got, err := os.ReadFile(filepath.Join(trash, "untracked", "sub", "new.txt")); err != nil || string(got) != "fresh\n" {
		t.Errorf("untracked copy: %q %v", got, err)
	}
	var meta trashMeta
	data, err := os.ReadFile(filepath.Join(trash, "meta.json"))
	if err != nil || json.Unmarshal(data, &meta) != nil || meta.Branch != "dirty" || !slices.Contains(meta.Files, "sub/new.txt") {
		t.Errorf("meta: %s %v", data, err)
	}
	fresh := gittest.New(t, filepath.Join(t.TempDir(), "fresh"))
	fresh.Write("a.txt", "one\n")
	fresh.Write("b.txt", "bee\n")
	fresh.Commit("first")
	fresh.Git("apply", filepath.Join(trash, "changes.patch"))
	if got, err := os.ReadFile(filepath.Join(fresh.Dir, "a.txt")); err != nil || string(got) != "one\nchanged\n" {
		t.Errorf("patch result: %q %v", got, err)
	}
	if _, err := os.Stat(wt.Dir); !os.IsNotExist(err) {
		t.Errorf("folder stays: %v", err)
	}
}

func TestRemoveUnpushedForceKeepsBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wt := e.add("local")
	wt.Write("l.txt", "l\n")
	wt.Commit("l work")
	if _, err := e.planner().Remove(context.Background(), []string{wt.Dir}, RemoveOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("without force: %v", err)
	}
	res, err := e.planner().Remove(context.Background(), []string{wt.Dir}, RemoveOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed[0].BranchDeleted || !strings.Contains(e.branches(), "local") || e.repo.Git("log", "-1", "--format=%s", "local") != "l work" {
		t.Errorf("the branch or its commits are gone: %+v", res.Removed)
	}
	if res.Removed[0].Trash != "" {
		t.Errorf("trash for a clean tree: %q", res.Removed[0].Trash)
	}
}

func TestRemoveAllOrNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ok := e.add("ok")
	locked := e.add("locked")
	e.repo.Git("worktree", "lock", locked.Dir)
	_, err := e.planner().Remove(context.Background(), []string{ok.Dir, locked.Dir}, RemoveOptions{})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	for _, wt := range []*gittest.Repo{ok, locked} {
		if _, err := os.Stat(wt.Dir); err != nil {
			t.Errorf("%s was removed", wt.Dir)
		}
	}
}

func TestRemoveGroupDir(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	other := gittest.New(t, filepath.Join(e.root, "other"))
	other.Write("o.txt", "o\n")
	other.Commit("first")
	a := e.add("g")
	b := other.Worktree(filepath.Join(e.root, ".wt", "g", "other"), "g")
	group := filepath.Join(e.root, ".wt", "g")
	res, err := e.planner().Remove(context.Background(), []string{a.Dir}, RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GroupDirsRemoved) != 0 {
		t.Errorf("a group folder with a worktree was removed: %v", res.GroupDirsRemoved)
	}
	if res, err = e.planner().Remove(context.Background(), []string{b.Dir}, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.GroupDirsRemoved, []string{".wt/g"}) {
		t.Errorf("group dirs = %v", res.GroupDirsRemoved)
	}
	if _, err := os.Stat(group); !os.IsNotExist(err) {
		t.Errorf("group folder stays: %v", err)
	}
	keep := e.add("keep")
	if err := os.WriteFile(filepath.Join(filepath.Dir(keep.Dir), "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.planner().Remove(context.Background(), []string{keep.Dir}, RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(keep.Dir), "notes.txt")); err != nil {
		t.Errorf("a file of the group folder is gone: %v", err)
	}
}

func TestRemoveGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.add("a")
	b := e.add("b")
	e.repo.Remove(a.Dir)
	e.repo.Remove(b.Dir)
	res, err := e.planner().Remove(context.Background(), []string{a.Dir, b.Dir}, RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	prunes := 0
	for _, c := range e.exec.calls {
		if len(c) >= 2 && c[0] == "worktree" && c[1] == "prune" {
			prunes++
		}
	}
	if prunes != 1 || len(res.Pruned) != 1 || len(res.Removed) != 2 {
		t.Errorf("prunes %d, result %+v", prunes, res)
	}
	if strings.Contains(e.listed(), "/.wt/") {
		t.Errorf("worktrees stay:\n%s", e.listed())
	}
	if !strings.Contains(e.branches(), "a") {
		t.Error("the branch of a gone worktree must stay")
	}
}

func TestRemoveNeverMain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	_, err := e.planner().Remove(context.Background(), []string{e.repo.Dir}, RemoveOptions{Force: true})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(e.repo.Dir); err != nil {
		t.Errorf("main checkout is gone: %v", err)
	}
}

func TestRemoveNoForbiddenGit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dirty := e.add("dirty")
	dirty.Write("x.txt", "x\n")
	local := e.add("local")
	local.Write("l.txt", "l\n")
	local.Commit("l")
	gone := e.add("gone")
	e.repo.Remove(gone.Dir)
	if _, err := e.planner().Remove(context.Background(), []string{dirty.Dir, local.Dir, gone.Dir}, RemoveOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.exec.calls {
		line := strings.Join(c, " ")
		for _, bad := range []string{"push", "reset --hard", " clean", "branch -D", "rm -rf"} {
			if strings.Contains(" "+line, bad) {
				t.Errorf("forbidden git call: %s", line)
			}
		}
	}
}

func TestPreviewChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	wt := e.add("w")
	plan, err := e.planner().Preview(context.Background(), []string{wt.Dir}, RemoveOptions{})
	if err != nil || len(plan.Commands) != 2 || plan.Worktrees[0] != ".wt/w/r" {
		t.Fatalf("plan = %+v %v", plan, err)
	}
	if _, err := os.Stat(wt.Dir); err != nil {
		t.Errorf("preview removed the folder: %v", err)
	}
}
