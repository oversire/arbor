// Package gittest makes real temporary git repos for tests. Its git calls ignore the config of the user.
package gittest

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git"
)

// Repo is a temporary git repo or one of its linked worktrees.
type Repo struct {
	t   testing.TB
	Dir string
}

// New runs `git init -b main` in dir. dir must be under t.TempDir().
func New(t testing.TB, dir string) *Repo {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("make %s: %v", dir, err)
	}
	r := &Repo{t: t, Dir: resolve(t, dir)}
	r.Git("init", "-q", "-b", "main")
	return r
}

// Exec gives a git.Exec with an isolated environment.
func Exec() git.Exec {
	return git.OSExec("git", isolatedEnv())
}

// Runner gives a git.Runner with an isolated environment.
func Runner(t testing.TB) *git.Runner {
	t.Helper()
	return git.NewRunner(Exec(), 8)
}

// Write writes a file. path is relative to the repo.
func (r *Repo) Write(path, text string) {
	r.t.Helper()
	full := filepath.Join(r.Dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatalf("make dir of %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		r.t.Fatalf("write %s: %v", full, err)
	}
}

// Commit adds all files, commits them and gives the sha.
func (r *Repo) Commit(msg string) string {
	r.t.Helper()
	r.Git("add", "-A")
	r.Git("commit", "-q", "--allow-empty", "-m", msg)
	return r.Git("rev-parse", "HEAD")
}

// Git runs git in the repo and gives the trimmed stdout. It fails the test on an error.
func (r *Repo) Git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	cmd.Env = append(os.Environ(), isolatedEnv()...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		r.t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), r.Dir, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// Worktree adds a linked worktree on a new branch. A relative path starts at the repo.
func (r *Repo) Worktree(path, branch string) *Repo {
	r.t.Helper()
	full := r.abs(path)
	r.Git("worktree", "add", "-q", "-b", branch, full)
	return &Repo{t: r.t, Dir: resolve(r.t, full)}
}

// Remove deletes a folder, to make a gone worktree. A relative path starts at the repo.
func (r *Repo) Remove(path string) {
	r.t.Helper()
	if err := os.RemoveAll(r.abs(path)); err != nil {
		r.t.Fatalf("remove %s: %v", path, err)
	}
}

func (r *Repo) abs(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(r.Dir, path)
}

// resolve follows symlinks: on macOS /var is a link to /private/var.
func resolve(t testing.TB, dir string) string {
	t.Helper()
	out, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve %s: %v", dir, err)
	}
	return out
}

func isolatedEnv() []string {
	return []string{
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=commit.gpgsign",
		"GIT_CONFIG_VALUE_0=false",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_AUTHOR_DATE=2024-01-01T00:00:00Z",
		"GIT_COMMITTER_DATE=2024-01-01T00:00:00Z",
	}
}
