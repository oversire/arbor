package clean

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/scan"
)

// Candidate is one worktree in the plan. Commands are the git commands that Remove runs for it.
type Candidate struct {
	Worktree scan.Worktree `json:"worktree"`
	Verdict
	Selected bool     `json:"selected"`
	Commands []string `json:"commands"`
}

// Plan is the dry run: each worktree under the root, with what the Guard found.
type Plan struct {
	GeneratedAt time.Time   `json:"generated_at"`
	IdleDays    int         `json:"idle_days"`
	Items       []Candidate `json:"items"`
}

// PlanOptions picks the repo (an id, "" for all) and the idle time. Base "" means the base of each repo.
type PlanOptions struct {
	Repo     string
	IdleDays int
	Base     string
}

// RemoveOptions changes a removal. Force allows a dirty worktree or unpushed commits. KeepBranch keeps the branch.
type RemoveOptions struct {
	Force      bool
	KeepBranch bool
	Base       string
}

// RemovePlan is the dry run of Remove: what it would run.
type RemovePlan struct {
	Worktrees []string `json:"worktrees"`
	Commands  []string `json:"commands"`
	Trash     []string `json:"trash"`
}

// Removed is one worktree that is gone. Trash is the folder with the saved patch, or "".
type Removed struct {
	Path          string   `json:"path"`
	Branch        string   `json:"branch"`
	BranchDeleted bool     `json:"branch_deleted"`
	Trash         string   `json:"trash"`
	Warnings      []string `json:"warnings"`
}

// Removal is the result of Remove. Pruned has the repos where `git worktree prune` ran.
type Removal struct {
	Removed          []Removed `json:"removed"`
	Pruned           []string  `json:"pruned"`
	GroupDirsRemoved []string  `json:"group_dirs_removed"`
}

// publisher sends change hints. *events.Hub is one.
type publisher interface{ Publish(events.Event) }

// Planner makes the plan and removes worktrees. It uses only git worktree remove, git worktree prune and git branch -d.
type Planner struct {
	scan  *scan.Service
	git   *git.Runner
	guard *Guard
	pub   publisher
	now   func() time.Time
	log   *slog.Logger
}

// step is one git call of a removal. Branch tells that it deletes the branch: a failure is a warning.
type step struct {
	args   []string
	branch bool
}

// target is a worktree that a removal will touch.
type target struct {
	wt   scan.Worktree
	repo scan.Repo
	v    Verdict
}

var (
	ErrInvalid  = errors.New("clean: invalid input")
	ErrConflict = errors.New("clean: conflict")
)

const wtDirName = ".wt"

// NewPlanner makes a Planner. pub can be nil.
func NewPlanner(s *scan.Service, g *git.Runner, guard *Guard, pub publisher, now func() time.Time) *Planner {
	return &Planner{scan: s, git: g, guard: guard, pub: pub, now: now, log: slog.Default().With("source", "clean")}
}

// Plan checks each worktree under the root, except the main checkouts. Items are sorted by repo, then by path.
func (p *Planner) Plan(ctx context.Context, opt PlanOptions) (*Plan, error) {
	if opt.IdleDays < 1 {
		return nil, fmt.Errorf("%w: idle_days must be 1 or more", ErrInvalid)
	}
	snap, err := p.scan.Snapshot(ctx, true)
	if err != nil {
		return nil, err
	}
	repos := map[string]scan.Repo{}
	for _, r := range snap.Repos {
		repos[r.ID] = r
	}
	if _, ok := repos[opt.Repo]; opt.Repo != "" && !ok {
		return nil, fmt.Errorf("%w: repo %q", scan.ErrNotFound, opt.Repo)
	}
	var list []scan.Worktree
	for _, wt := range snap.Worktrees {
		if !wt.Main && (opt.Repo == "" || wt.Repo == opt.Repo) {
			list = append(list, wt)
		}
	}
	slices.SortFunc(list, func(a, b scan.Worktree) int {
		return cmp.Or(cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Path, b.Path))
	})
	idle := time.Duration(opt.IdleDays) * 24 * time.Hour
	items := make([]Candidate, len(list))
	var wg sync.WaitGroup
	for i, wt := range list {
		wg.Go(func() {
			repo := repos[wt.Repo]
			items[i] = p.candidate(ctx, wt, repo, cmp.Or(opt.Base, repo.Base), idle)
		})
	}
	wg.Wait()
	return &Plan{GeneratedAt: p.now().UTC(), IdleDays: opt.IdleDays, Items: items}, nil
}

// Preview checks the worktrees like Remove does and gives the commands that Remove would run. It changes nothing.
func (p *Planner) Preview(ctx context.Context, refs []string, opt RemoveOptions) (*RemovePlan, error) {
	targets, err := p.prepare(ctx, refs, opt)
	if err != nil {
		return nil, err
	}
	plan := &RemovePlan{Worktrees: []string{}, Commands: []string{}, Trash: []string{}}
	pruned := map[string]bool{}
	for _, t := range targets {
		plan.Worktrees = append(plan.Worktrees, t.wt.ID)
		for _, s := range steps(t.wt, t.v, opt) {
			c := command(repoDir(t.repo), s)
			if t.v.Has(SignalGone) && pruned[c] {
				continue
			}
			pruned[c] = true
			plan.Commands = append(plan.Commands, c)
		}
		if t.v.DirtyFiles > 0 && !t.v.Has(SignalGone) {
			plan.Trash = append(plan.Trash, t.wt.ID)
		}
	}
	return plan, nil
}

// Remove removes the worktrees. It checks all of them first: one that is blocked stops the whole call.
// The check runs again here, so a worktree that became dirty after the plan stops it too.
func (p *Planner) Remove(ctx context.Context, refs []string, opt RemoveOptions) (*Removal, error) {
	targets, err := p.prepare(ctx, refs, opt)
	if err != nil {
		return nil, err
	}
	trash := map[string]string{}
	for _, t := range targets {
		if t.v.DirtyFiles == 0 || t.v.Has(SignalGone) {
			continue
		}
		if trash[t.wt.ID], err = p.saveTrash(ctx, t); err != nil {
			return nil, err
		}
	}
	out := &Removal{Removed: []Removed{}, Pruned: []string{}, GroupDirsRemoved: []string{}}
	err = p.run(ctx, targets, opt, trash, out)
	out.GroupDirsRemoved = p.removeGroupDirs(targets, out)
	if p.pub != nil && len(out.Removed) > 0 {
		p.pub.Publish(events.Event{Kind: "scan.changed"})
	}
	if _, scanErr := p.scan.Snapshot(ctx, true); scanErr != nil {
		p.log.Warn("scan after removal failed", "err", scanErr)
	}
	return out, err
}

// candidate checks one worktree. A git error blocks the worktree: the plan shows it, and Remove refuses it.
func (p *Planner) candidate(ctx context.Context, wt scan.Worktree, repo scan.Repo, base string, idle time.Duration) Candidate {
	v, err := p.guard.Check(ctx, wt, base, idle)
	if err != nil {
		p.log.Warn("check failed", "worktree", wt.ID, "err", err)
		v.Blocked = true
		v.Reasons = append(v.Reasons, "could not check: "+err.Error())
	}
	c := Candidate{Worktree: wt, Verdict: v, Commands: []string{}}
	c.Selected = !v.Blocked && !v.NeedsForce && (v.Has(SignalGone) || v.Has(SignalMerged) || v.Has(SignalNoCommits))
	if !v.Blocked {
		for _, s := range steps(wt, v, RemoveOptions{}) {
			c.Commands = append(c.Commands, command(repoDir(repo), s))
		}
	}
	return c
}

// run does the git calls. Worktrees go first, then their branches. A stop gives the partial result and the error.
func (p *Planner) run(ctx context.Context, targets []target, opt RemoveOptions, trash map[string]string, out *Removal) error {
	for _, t := range targets {
		r := Removed{Path: t.wt.Path, Branch: t.wt.Branch, Trash: trash[t.wt.ID], Warnings: []string{}}
		for _, s := range steps(t.wt, t.v, opt) {
			dir := repoDir(t.repo)
			if t.v.Has(SignalGone) {
				if slices.Contains(out.Pruned, dir) {
					continue
				}
				out.Pruned = append(out.Pruned, dir)
			}
			_, err := p.git.Run(ctx, git.Cmd{Dir: dir, Args: s.args, Write: true})
			switch {
			case err == nil:
				r.BranchDeleted = r.BranchDeleted || s.branch
			case s.branch:
				r.Warnings = append(r.Warnings, fmt.Sprintf("the branch %s stays: %v", t.wt.Branch, err))
			default:
				return fmt.Errorf("remove %s: %w", t.wt.Path, err)
			}
		}
		out.Removed = append(out.Removed, r)
	}
	return nil
}

// prepare resolves the refs and checks each worktree again.
func (p *Planner) prepare(ctx context.Context, refs []string, opt RemoveOptions) ([]target, error) {
	if len(refs) == 0 {
		return nil, fmt.Errorf("%w: give at least one worktree", ErrInvalid)
	}
	snap, err := p.scan.Snapshot(ctx, true)
	if err != nil {
		return nil, err
	}
	var targets []target
	seen := map[string]bool{}
	for _, ref := range refs {
		wt, err := p.scan.Resolve(ctx, ref)
		if err != nil {
			return nil, err
		}
		if seen[wt.ID] {
			continue
		}
		seen[wt.ID] = true
		var repo scan.Repo
		for _, r := range snap.Repos {
			if r.ID == wt.Repo {
				repo = r
			}
		}
		v, err := p.guard.Check(ctx, wt, cmp.Or(opt.Base, repo.Base), 0)
		if err != nil {
			return nil, err
		}
		if err := refuse(wt, v, opt); err != nil {
			return nil, err
		}
		targets = append(targets, target{wt: wt, repo: repo, v: v})
	}
	return targets, nil
}

func refuse(wt scan.Worktree, v Verdict, opt RemoveOptions) error {
	switch {
	case wt.Main:
		return fmt.Errorf("%w: the main checkout is never removed", ErrInvalid)
	case wt.Locked:
		return fmt.Errorf("%w: the worktree %s is locked: %s", ErrConflict, wt.ID, wt.LockReason)
	case v.NeedsForce && !opt.Force:
		return fmt.Errorf("%w: %s is dirty or has unpushed commits. Use force; Arbor saves a patch first", ErrConflict, wt.ID)
	}
	return nil
}

// removeGroupDirs removes the group folders (.wt/<name>) that the removal left empty. It never removes a folder with files.
func (p *Planner) removeGroupDirs(targets []target, out *Removal) []string {
	done := map[string]bool{}
	for _, r := range out.Removed {
		done[r.Path] = true
	}
	removed := []string{}
	seen := map[string]bool{}
	for _, t := range targets {
		dir := filepath.Dir(t.wt.Path)
		if !done[t.wt.Path] || t.wt.Group == "" || seen[dir] || filepath.Base(filepath.Dir(dir)) != wtDirName {
			continue
		}
		seen[dir] = true
		if err := os.Remove(dir); err == nil {
			removed = append(removed, t.wt.Group)
		}
	}
	return removed
}

// steps gives the git calls for one worktree. A gone worktree gets a prune. The others get remove, then branch -d.
func steps(wt scan.Worktree, v Verdict, opt RemoveOptions) []step {
	if v.Has(SignalGone) {
		return []step{{args: []string{"worktree", "prune"}}}
	}
	rm := []string{"worktree", "remove"}
	if v.DirtyFiles > 0 {
		rm = append(rm, "--force")
	}
	out := []step{{args: append(rm, wt.Path)}}
	if !opt.KeepBranch && wt.Branch != "" && v.Unpushed == 0 {
		out = append(out, step{args: []string{"branch", "-d", wt.Branch}, branch: true})
	}
	return out
}

// repoDir gives the folder for the git calls of a repo. It works when the main checkout is gone.
func repoDir(r scan.Repo) string {
	if _, err := os.Stat(r.Path); err == nil {
		return r.Path
	}
	return cmp.Or(r.CommonDir, r.Path)
}

// command shows a step as the shell line that does the same.
func command(dir string, s step) string {
	parts := append([]string{"git", "-C", dir}, s.args...)
	for i, a := range parts {
		if strings.ContainsAny(a, " \t'\"$`\\") {
			parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}

// Text prints the commands of the dry run.
func (r RemovePlan) Text() string {
	return strings.Join(r.Commands, "\n")
}

// Text prints one line for each worktree: the mark, the signals, the path and the reasons.
func (p Plan) Text() string {
	var b strings.Builder
	for _, c := range p.Items {
		mark := " "
		switch {
		case c.Blocked:
			mark = "x"
		case c.Selected:
			mark = "*"
		}
		signals := make([]string, len(c.Signals))
		for i, s := range c.Signals {
			signals[i] = string(s)
		}
		fmt.Fprintf(&b, "%s  %-24s %s  %s  %s\n", mark, strings.Join(signals, ","), c.Worktree.Path, c.Worktree.Branch, strings.Join(c.Reasons, "; "))
	}
	if len(p.Items) == 0 {
		return "no worktrees to check"
	}
	return b.String() + "* is selected, x is blocked"
}

// Text prints one line for each removed worktree.
func (r Removal) Text() string {
	var b strings.Builder
	for _, x := range r.Removed {
		fmt.Fprintf(&b, "removed %s", x.Path)
		if x.BranchDeleted {
			fmt.Fprintf(&b, " (branch %s deleted)", x.Branch)
		}
		if x.Trash != "" {
			fmt.Fprintf(&b, "\n  saved changes in %s", x.Trash)
		}
		for _, w := range x.Warnings {
			fmt.Fprintf(&b, "\n  warning: %s", w)
		}
		b.WriteString("\n")
	}
	for _, d := range r.GroupDirsRemoved {
		fmt.Fprintf(&b, "removed the empty folder %s\n", d)
	}
	return strings.TrimRight(b.String(), "\n")
}
