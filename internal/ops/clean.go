package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/oversire/arbor/internal/clean"
)

// cleaner runs the clean-up ops.
type cleaner struct {
	pl *clean.Planner
}

// CleanOps gives the ops of the clean-up: `clean plan` (a dry run) and `worktree remove` (a Destroy op).
func CleanOps(pl *clean.Planner) []Op {
	c := &cleaner{pl: pl}
	base := Arg{Name: "base", Type: TypeString, Help: "base ref, default the base of each repo"}
	return []Op{
		{
			Name: "clean plan", Summary: "List the worktrees that are safe to remove, as a dry run", Kind: Read,
			Method: http.MethodGet, Path: "/v1/clean/plan",
			Args: []Arg{
				{Name: "repo", Type: TypeString, Help: "only the worktrees of this repo id"},
				{Name: "idle_days", Type: TypeInt, Default: "14", Help: "days with no change before a worktree is idle"},
				base,
			},
			Run: c.plan,
		},
		{
			Name: "worktree remove", Summary: "Remove worktrees with git worktree remove, and delete their merged branches", Kind: Destroy,
			Method: http.MethodPost, Path: "/v1/worktrees/remove",
			Args: []Arg{
				{Name: "worktree", Type: TypeWorktreeList, Positional: true, Required: true, Help: "worktree ids or paths"},
				{Name: "force", Type: TypeBool, Help: "remove a dirty worktree, after Arbor saves a patch"},
				{Name: "keep_branch", Type: TypeBool, Help: "do not delete the branch"},
				base,
			},
			Run: c.remove,
		},
	}
}

func (c *cleaner) plan(ctx context.Context, in Input) (any, error) {
	plan, err := c.pl.Plan(ctx, clean.PlanOptions{Repo: in.String("repo"), IdleDays: in.Int("idle_days"), Base: in.String("base")})
	if err != nil {
		return nil, cleanErr(err)
	}
	return plan, nil
}

// remove shows the dry run when the call has no confirm, and removes with a confirm.
func (c *cleaner) remove(ctx context.Context, in Input) (any, error) {
	refs := in.List("worktree")
	opt := clean.RemoveOptions{Force: in.Bool("force"), KeepBranch: in.Bool("keep_branch"), Base: in.String("base")}
	if !in.Confirmed() {
		plan, err := c.pl.Preview(ctx, refs, opt)
		if err != nil {
			return nil, cleanErr(err)
		}
		return plan, fmt.Errorf("%w: these git commands would run: %s", ErrConfirmRequired, strings.Join(plan.Commands, "; "))
	}
	res, err := c.pl.Remove(ctx, refs, opt)
	if err != nil {
		return res, cleanErr(err)
	}
	return res, nil
}

// cleanErr maps the errors of the clean service to the errors of ops.
func cleanErr(err error) error {
	switch {
	case errors.Is(err, clean.ErrConflict):
		return fmt.Errorf("%w: %w", ErrConflict, err)
	case errors.Is(err, clean.ErrInvalid):
		return fmt.Errorf("%w: %w", ErrValidation, err)
	}
	return findErr(err)
}
