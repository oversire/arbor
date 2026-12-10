package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/scan"
)

// RepoList is the output of `repo ls`.
type RepoList struct {
	Root     string      `json:"root"`
	RootKind string      `json:"root_kind"`
	Repos    []scan.Repo `json:"repos"`
}

// WorktreeList is the output of `worktree ls`.
type WorktreeList struct {
	Root      string          `json:"root"`
	RootKind  string          `json:"root_kind"`
	ScannedAt time.Time       `json:"scanned_at"`
	Repos     []scan.Repo     `json:"repos"`
	Groups    []scan.Group    `json:"groups"`
	Worktrees []scan.Worktree `json:"worktrees"`
}

// BranchList is the output of `branch ls`.
type BranchList struct {
	Branches []scan.Branch `json:"branches"`
}

// FindOps gives the ops that find repos, worktrees and branches.
func FindOps(sc *scan.Service) []Op {
	fresh := Arg{Name: "fresh", Type: TypeBool, Help: "scan again, do not use the cache"}
	return []Op{
		{
			Name: "repo ls", Summary: "List the repos under the root", Kind: Read, Method: http.MethodGet, Path: "/v1/repos",
			Args: []Arg{fresh},
			Run: func(ctx context.Context, in Input) (any, error) {
				snap, err := sc.Snapshot(ctx, in.Bool("fresh"))
				if err != nil {
					return nil, findErr(err)
				}
				return RepoList{Root: snap.Root, RootKind: snap.RootKind, Repos: snap.Repos}, nil
			},
		},
		{
			Name: "worktree ls", Summary: "List the worktrees and groups under the root", Kind: Read, Method: http.MethodGet, Path: "/v1/worktrees",
			Args: []Arg{fresh, {Name: "repo", Type: TypeString, Help: "only the worktrees of this repo id"}},
			Run: func(ctx context.Context, in Input) (any, error) {
				snap, err := sc.Snapshot(ctx, in.Bool("fresh"))
				if err != nil {
					return nil, findErr(err)
				}
				return worktreeList(snap, in.String("repo"))
			},
		},
		{
			Name: "branch ls", Summary: "List the branches of a repo", Kind: Read, Method: http.MethodGet, Path: "/v1/branches",
			Args: []Arg{
				{Name: "repo", Type: TypeWorktree, Positional: true, Help: "repo id or one of its worktrees, default all repos"},
				{Name: "remote", Type: TypeBool, Help: "add the remote branches"},
			},
			Run: func(ctx context.Context, in Input) (any, error) {
				branches, err := sc.Branches(ctx, in.String("repo"), in.Bool("remote"))
				if err != nil {
					return nil, findErr(err)
				}
				return BranchList{Branches: nonNil(branches)}, nil
			},
		},
	}
}

// worktreeList makes the output of `worktree ls`. repo "" keeps all repos.
func worktreeList(snap *scan.Snapshot, repo string) (WorktreeList, error) {
	out := WorktreeList{
		Root: snap.Root, RootKind: snap.RootKind, ScannedAt: snap.ScannedAt,
		Repos: nonNil(snap.Repos), Groups: nonNil(snap.Groups), Worktrees: nonNil(snap.Worktrees),
	}
	if repo == "" {
		return out, nil
	}
	out.Repos, out.Worktrees, out.Groups = nil, nil, nil
	for _, r := range snap.Repos {
		if r.ID == repo {
			out.Repos = append(out.Repos, r)
		}
	}
	if len(out.Repos) == 0 {
		return out, fmt.Errorf("%w: repo %q", ErrNotFound, repo)
	}
	keep := map[string]bool{}
	for _, wt := range snap.Worktrees {
		if wt.Repo == repo {
			out.Worktrees = append(out.Worktrees, wt)
			keep[wt.ID] = true
		}
	}
	for _, g := range snap.Groups {
		for _, id := range g.Worktrees {
			if keep[id] {
				out.Groups = append(out.Groups, g)
				break
			}
		}
	}
	out.Groups, out.Worktrees = nonNil(out.Groups), nonNil(out.Worktrees)
	return out, nil
}

// findErr maps the errors of the find services to the errors of ops.
func findErr(err error) error {
	if errors.Is(err, scan.ErrNotFound) || errors.Is(err, git.ErrUnknownRev) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

// nonNil gives an empty slice for nil, so that the JSON has [] and not null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Text prints one line for each repo.
func (l RepoList) Text() string {
	return table(len(l.Repos), func(i int) []string {
		r := l.Repos[i]
		return []string{r.ID, r.Base, fmt.Sprintf("%d worktrees", r.Worktrees)}
	})
}

// Text prints one line for each worktree.
func (l WorktreeList) Text() string {
	return table(len(l.Worktrees), func(i int) []string {
		wt := l.Worktrees[i]
		branch := wt.Branch
		if wt.Detached {
			branch = "(detached)"
		}
		var flags []string
		for _, f := range []struct {
			on   bool
			name string
		}{{wt.Locked, "locked"}, {wt.Prunable, "prunable"}, {wt.Gone, "gone"}, {!wt.Inside, "outside"}} {
			if f.on {
				flags = append(flags, f.name)
			}
		}
		return []string{wt.ID, branch, strings.Join(flags, ",")}
	})
}

// Text prints one line for each branch.
func (l BranchList) Text() string {
	return table(len(l.Branches), func(i int) []string {
		b := l.Branches[i]
		return []string{b.Repo, b.Name, fmt.Sprintf("+%d -%d", b.Ahead, b.Behind), b.Worktree}
	})
}

// table prints n rows as aligned columns.
func table(n int, row func(i int) []string) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for i := range n {
		fmt.Fprintln(w, strings.Join(row(i), "\t"))
	}
	w.Flush() //nolint:errcheck // a strings.Builder never fails
	return b.String()
}
