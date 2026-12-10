// Package git runs the git binary through one Runner. Arbor never pushes and never destroys work.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Exec runs git once. Tests wrap OSExec to record calls.
type Exec func(ctx context.Context, dir string, stdin []byte, args ...string) (stdout, stderr []byte, err error)

// Cmd is one git call. Write calls keep the optional locks of git.
type Cmd struct {
	Dir   string
	Args  []string
	Stdin []byte
	Write bool
}

// Runner runs git with a limit on parallel calls.
type Runner struct {
	exec Exec
	sem  chan struct{}
	log  *slog.Logger
}

// Error is a non-zero exit of git.
type Error struct {
	Dir    string
	Args   []string
	Code   int
	Stderr string
}

var (
	ErrNotRepo    = errors.New("not a git repository")
	ErrUnknownRev = errors.New("unknown revision")
	ErrForbidden  = errors.New("git command is forbidden")
	ErrNoGit      = errors.New("git binary not found")
)

// OSExec runs bin with exec.CommandContext. env adds to the environment of the process.
func OSExec(bin string, env []string) Exec {
	return func(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, []byte, error) {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), env...)
		cmd.WaitDelay = 2 * time.Second
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.Bytes(), stderr.Bytes(), err
	}
}

// NewRunner makes a Runner. limit is the number of git calls that run at the same time.
func NewRunner(ex Exec, limit int) *Runner {
	return &Runner{exec: ex, sem: make(chan struct{}, max(limit, 1)), log: slog.Default().With("source", "git")}
}

// Run runs one git call and gives its stdout.
func (r *Runner) Run(ctx context.Context, c Cmd) ([]byte, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(c.Args, " "), err)
	}
	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	args := c.Args
	if !c.Write {
		args = append([]string{"--no-optional-locks", "-c", "core.quotepath=off"}, args...)
	}
	r.log.Debug("run", "dir", c.Dir, "args", args)
	stdout, stderr, err := r.exec(ctx, c.Dir, c.Stdin, args...)
	if err == nil {
		return stdout, nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(c.Args, " "), ctx.Err())
	}
	if errors.Is(err, exec.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", ErrNoGit, err)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, &Error{Dir: c.Dir, Args: c.Args, Code: exit.ExitCode(), Stderr: strings.TrimSpace(string(stderr))}
	}
	return nil, fmt.Errorf("git %s: %w", strings.Join(c.Args, " "), err)
}

// Read runs a read-only git call in dir.
func (r *Runner) Read(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.Run(ctx, Cmd{Dir: dir, Args: args})
}

// CommonDir gives the absolute git common dir. A repo and its linked worktrees give the same path.
func (r *Runner) CommonDir(ctx context.Context, dir string) (string, error) {
	out, err := r.Read(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("common dir of %s: %w", dir, err)
	}
	path := strings.TrimSpace(string(out))
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	return resolved, nil
}

// GitDir gives the absolute git dir of the worktree at dir.
func (r *Runner) GitDir(ctx context.Context, dir string) (string, error) {
	return r.line(ctx, dir, "git dir", "rev-parse", "--absolute-git-dir")
}

// TopLevel gives the root folder of the worktree that holds dir.
func (r *Runner) TopLevel(ctx context.Context, dir string) (string, error) {
	return r.line(ctx, dir, "top level", "rev-parse", "--show-toplevel")
}

// ResolveCommit gives the full sha of rev.
func (r *Runner) ResolveCommit(ctx context.Context, dir, rev string) (string, error) {
	out, err := r.Read(ctx, dir, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	var gitErr *Error
	if errors.As(err, &gitErr) && gitErr.Code == 1 {
		return "", fmt.Errorf("%w: %s", ErrUnknownRev, rev)
	}
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", rev, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *Runner) line(ctx context.Context, dir, what string, args ...string) (string, error) {
	out, err := r.Read(ctx, dir, args...)
	if err != nil {
		return "", fmt.Errorf("%s of %s: %w", what, dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (e *Error) Error() string {
	msg := fmt.Sprintf("git %s: exit %d", strings.Join(e.Args, " "), e.Code)
	if e.Stderr != "" {
		msg += ": " + e.Stderr
	}
	return msg
}

// Is makes errors.Is(err, ErrNotRepo) true for the "not a git repository" failure of git.
func (e *Error) Is(target error) bool {
	return target == ErrNotRepo && e.Code == 128 && strings.Contains(e.Stderr, "not a git repository")
}

// check refuses the commands that Arbor never runs: push, clean, reset --hard and branch -D.
func (c Cmd) check() error {
	args := c.Args
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case slices.Contains([]string{"-c", "-C", "--git-dir", "--work-tree", "--namespace"}, a):
			i++
		case strings.HasPrefix(a, "-"):
		default:
			rest := args[i+1:]
			if a == "push" || a == "clean" || (a == "reset" && slices.Contains(rest, "--hard")) || (a == "branch" && slices.Contains(rest, "-D")) {
				return fmt.Errorf("%w: git %s", ErrForbidden, strings.Join(args, " "))
			}
			return nil
		}
	}
	return nil
}
