// Package clean finds the worktrees that are safe to remove, and removes them with git. It never uses rm -rf.
package clean

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/scan"
)

// Signal is one fact about a worktree. The plan shows it as a chip.
type Signal string

// Verdict is what the Guard finds about one worktree.
// Blocked means that Arbor never removes it. NeedsForce means that the user must confirm with force.
type Verdict struct {
	Signals    []Signal  `json:"signals"`
	Blocked    bool      `json:"blocked"`
	NeedsForce bool      `json:"needs_force"`
	Reasons    []string  `json:"reasons"`
	Ahead      int       `json:"ahead"`
	Unpushed   int       `json:"unpushed"`
	DirtyFiles int       `json:"dirty_files"`
	LastChange time.Time `json:"last_change"`
	Base       string    `json:"base"`
}

// Guard decides what is safe to remove. It has no data about agents: it checks git facts only.
type Guard struct {
	git      *git.Runner
	now      func() time.Time
	log      *slog.Logger
	squashed sync.Once
}

const (
	SignalMain      Signal = "main"
	SignalLocked    Signal = "locked"
	SignalGone      Signal = "gone"
	SignalMerged    Signal = "merged"
	SignalNoCommits Signal = "no_commits"
	SignalIdle      Signal = "idle"
	SignalDirty     Signal = "dirty"
	SignalUnpushed  Signal = "unpushed"

	// gitNoOption is the exit code of git for an unknown option, for example --write-tree on git before 2.38.
	gitNoOption = 129
	detachedRef = "HEAD"
)

func NewGuard(g *git.Runner, now func() time.Time) *Guard {
	return &Guard{git: g, now: now, log: slog.Default().With("source", "clean")}
}

// Check gives the verdict for a worktree. base is the ref to compare with. idle 0 turns the idle signal off.
func (g *Guard) Check(ctx context.Context, wt scan.Worktree, base string, idle time.Duration) (Verdict, error) {
	v := Verdict{Base: base, Signals: []Signal{}, Reasons: []string{}}
	switch {
	case wt.Main:
		return v.block(SignalMain, "main checkout"), nil
	case wt.Locked:
		return v.block(SignalLocked, "locked: "+wt.LockReason), nil
	case wt.Prunable || wt.Gone:
		v.Signals = append(v.Signals, SignalGone)
		v.Reasons = append(v.Reasons, "the folder is gone")
		return v, nil
	}
	if err := g.compare(ctx, wt, &v); err != nil {
		return v, err
	}
	dirty, err := g.dirty(ctx, wt)
	if err != nil {
		return v, err
	}
	v.DirtyFiles = len(dirty)
	last, err := g.headTime(ctx, wt.Path)
	if err != nil {
		return v, err
	}
	newest := last
	for _, p := range dirty {
		if info, err := os.Lstat(filepath.Join(wt.Path, p)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	v.LastChange = newest.UTC()
	if idle > 0 && g.now().Sub(v.LastChange) > idle {
		v.Signals = append(v.Signals, SignalIdle)
		v.Reasons = append(v.Reasons, fmt.Sprintf("no change for %d days", int(g.now().Sub(v.LastChange).Hours()/24)))
	}
	if v.DirtyFiles > 0 {
		v.Signals = append(v.Signals, SignalDirty)
		v.NeedsForce = true
		v.Reasons = append(v.Reasons, "uncommitted or untracked files")
	}
	if v.Unpushed > 0 {
		v.Signals = append(v.Signals, SignalUnpushed)
		v.NeedsForce = true
		v.Reasons = append(v.Reasons, fmt.Sprintf("%d commits are not in the base or a remote; the branch stays", v.Unpushed))
	}
	return v, nil
}

// Has tells if the verdict has the signal.
func (v Verdict) Has(s Signal) bool {
	for _, x := range v.Signals {
		if x == s {
			return true
		}
	}
	return false
}

func (v Verdict) block(s Signal, reason string) Verdict {
	v.Signals = []Signal{s}
	v.Blocked = true
	v.Reasons = []string{reason}
	return v
}

// compare sets Ahead, Unpushed and the merged signals. Without a usable base, it sets only Unpushed.
func (g *Guard) compare(ctx context.Context, wt scan.Worktree, v *Verdict) error {
	baseOK := v.Base != "" && v.Base != detachedRef
	if baseOK {
		if _, err := g.git.ResolveCommit(ctx, wt.Path, v.Base); err != nil {
			if !errors.Is(err, git.ErrUnknownRev) {
				return err
			}
			baseOK = false
		}
	}
	args := []string{"rev-list", "--count", "HEAD", "--not", "--remotes"}
	if baseOK {
		args = []string{"rev-list", "--count", "HEAD", "--not", v.Base, "--remotes"}
	}
	n, err := g.count(ctx, wt.Path, args...)
	if err != nil {
		return err
	}
	v.Unpushed = n
	if !baseOK {
		v.Reasons = append(v.Reasons, "no base branch to compare with")
		return nil
	}
	if v.Ahead, err = g.count(ctx, wt.Path, "rev-list", "--count", v.Base+"..HEAD"); err != nil {
		return err
	}
	if v.Ahead == 0 {
		return g.noAhead(ctx, wt, v)
	}
	same, err := g.squashMerged(ctx, wt.Path, v.Base)
	if err != nil {
		return err
	}
	if same {
		v.Signals = append(v.Signals, SignalMerged)
		v.Reasons = append(v.Reasons, "the changes are in "+v.Base+" (squash merge)")
	}
	return nil
}

// noAhead tells if the branch has no commit past the base because it is new, or because it is merged.
func (g *Guard) noAhead(ctx context.Context, wt scan.Worktree, v *Verdict) error {
	if wt.Branch != "" {
		out, err := g.git.Read(ctx, wt.Path, "reflog", "show", "--format=%H", "refs/heads/"+wt.Branch)
		if err != nil {
			return fmt.Errorf("reflog of %s: %w", wt.Branch, err)
		}
		if len(strings.Fields(string(out))) == 1 {
			v.Signals = append(v.Signals, SignalNoCommits)
			v.Reasons = append(v.Reasons, "no commits past "+v.Base)
			return nil
		}
	}
	v.Signals = append(v.Signals, SignalMerged)
	v.Reasons = append(v.Reasons, "the tip is in "+v.Base)
	return nil
}

// squashMerged tells if a merge of HEAD into base gives the tree of base: then base has all the changes.
// It needs git 2.38. On an older git it gives false and logs one time.
func (g *Guard) squashMerged(ctx context.Context, dir, base string) (bool, error) {
	out, err := g.git.Read(ctx, dir, "merge-tree", "--write-tree", base, "HEAD")
	var gitErr *git.Error
	switch {
	case errors.As(err, &gitErr) && gitErr.Code == 1:
		return false, nil
	case errors.As(err, &gitErr) && gitErr.Code == gitNoOption:
		g.squashed.Do(func() { g.log.Warn("git merge-tree --write-tree needs git 2.38: squash merges are not found") })
		return false, nil
	case err != nil:
		return false, fmt.Errorf("merge-tree %s: %w", base, err)
	}
	tree, _, _ := strings.Cut(string(out), "\n")
	want, err := g.git.Read(ctx, dir, "rev-parse", base+"^{tree}")
	if err != nil {
		return false, fmt.Errorf("tree of %s: %w", base, err)
	}
	return strings.TrimSpace(tree) == strings.TrimSpace(string(want)), nil
}

// dirty lists the paths of modified and untracked files. Ignored files do not count.
func (g *Guard) dirty(ctx context.Context, wt scan.Worktree) ([]string, error) {
	out, err := g.git.Read(ctx, wt.Path, "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return nil, fmt.Errorf("status of %s: %w", wt.Path, err)
	}
	var paths []string
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		paths = append(paths, f[3:])
		if f[0] == 'R' || f[0] == 'C' {
			i++
		}
	}
	return paths, nil
}

func (g *Guard) headTime(ctx context.Context, dir string) (time.Time, error) {
	out, err := g.git.Read(ctx, dir, "log", "-1", "--format=%ct", "HEAD")
	if err != nil {
		return time.Time{}, fmt.Errorf("last commit of %s: %w", dir, err)
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("read commit time %q: %w", out, err)
	}
	return time.Unix(sec, 0), nil
}

func (g *Guard) count(ctx context.Context, dir string, args ...string) (int, error) {
	out, err := g.git.Read(ctx, dir, args...)
	if err != nil {
		return 0, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("read count %q: %w", out, err)
	}
	return n, nil
}
