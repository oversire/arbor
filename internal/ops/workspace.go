package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/oversire/arbor/internal/home"
)

// WorkspaceOps gives the ops of the workspace list: `workspace ls`, `workspace add` and `workspace rm`.
func WorkspaceOps(ws *home.Workspaces, userHome string, now func() time.Time) []Op {
	return []Op{
		{
			Name: "workspace ls", Summary: "List the workspaces and the state of their workers", Kind: Read, Scope: ScopeHub,
			Method: http.MethodGet, Path: "/v1/workspaces",
			Run: func(context.Context, Input) (any, error) {
				return workspaceList(ws, userHome, now), nil
			},
		},
		{
			Name: "workspace add", Summary: "Add a folder as a workspace of the hub", Kind: Write, Scope: ScopeHub,
			Method: http.MethodPost, Path: "/v1/workspaces/add",
			Args: []Arg{{Name: "path", Type: TypePath, Positional: true, Required: true, Help: "folder to add"}},
			Run: func(ctx context.Context, in Input) (any, error) {
				path := in.String("path")
				added, err := ws.Add(ctx, path)
				if err != nil {
					return nil, workspaceErr(err, userHome, path)
				}
				out := WorkspaceAdded{Root: added.Workspace.Root, Added: added.New, TakenIn: added.TakenIn, userHome: userHome}
				if out.TakenIn == nil {
					out.TakenIn = []string{}
				}
				if added.Holder != "" {
					out.Root = path
					out.Inside = added.Holder
				}
				return out, nil
			},
		},
		{
			Name: "workspace rm", Summary: "Remove a workspace from the list. No file changes", Kind: Write, Scope: ScopeHub,
			Method: http.MethodPost, Path: "/v1/workspaces/remove",
			Args: []Arg{{Name: "path", Type: TypePath, Positional: true, Required: true, Help: "workspace root to remove"}},
			Run: func(ctx context.Context, in Input) (any, error) {
				path := in.String("path")
				removed, err := ws.Remove(ctx, path)
				if errors.Is(err, home.ErrNotWorkspace) {
					return nil, Fail(ErrNotFound, "%s is not a workspace.", Tilde(userHome, path))
				}
				if err != nil {
					return nil, err
				}
				return WorkspaceRemoved{Root: removed.Root, userHome: userHome}, nil
			},
		},
	}
}

// WorkspaceList is the output of `workspace ls`.
type WorkspaceList struct {
	Workspaces []WorkspaceRow `json:"workspaces"`
	userHome   string
	now        time.Time
}

// WorkspaceRow is one row of `workspace ls`.
type WorkspaceRow struct {
	Root       string    `json:"root"`
	Repos      int       `json:"repos"`
	Worktrees  int       `json:"worktrees"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
}

// Text prints the table ROOT REPOS WORKTREES LAST USE. A count of 0 prints -.
func (l WorkspaceList) Text() string {
	rows := make([][]string, 0, len(l.Workspaces)+1)
	rows = append(rows, []string{"ROOT", "REPOS", "WORKTREES", "LAST USE"})
	for _, w := range l.Workspaces {
		rows = append(rows, []string{Tilde(l.userHome, w.Root), count(w.Repos), count(w.Worktrees), ago(l.now, w.LastUsedAt)})
	}
	return table(len(rows), func(i int) []string { return rows[i] })
}

// WorkspaceAdded is the output of `workspace add`.
type WorkspaceAdded struct {
	Root     string   `json:"root"`
	Added    bool     `json:"added"`
	Inside   string   `json:"inside,omitempty"`
	TakenIn  []string `json:"taken_in"`
	userHome string
}

// Text prints one sentence for the result of `workspace add`.
func (r WorkspaceAdded) Text() string {
	switch {
	case r.Inside != "":
		return fmt.Sprintf("%s is in the workspace %s. Nothing changes.\n", Tilde(r.userHome, r.Root), Tilde(r.userHome, r.Inside))
	case !r.Added:
		return fmt.Sprintf("%s is a workspace already. Nothing changes.\n", Tilde(r.userHome, r.Root))
	case len(r.TakenIn) > 0:
		names := make([]string, 0, len(r.TakenIn))
		for _, old := range r.TakenIn {
			name, err := filepath.Rel(r.Root, old)
			if err != nil {
				name = old
			}
			names = append(names, name)
		}
		word := "workspaces"
		if len(names) == 1 {
			word = "workspace"
		}
		return fmt.Sprintf("Arbor adds the workspace %s. It takes in %d %s: %s. Their notes stay: the notes belong to the worktrees.\n",
			Tilde(r.userHome, r.Root), len(names), word, strings.Join(names, ", "))
	default:
		return fmt.Sprintf("Arbor adds the workspace %s.\n", Tilde(r.userHome, r.Root))
	}
}

// WorkspaceRemoved is the output of `workspace rm`.
type WorkspaceRemoved struct {
	Root     string `json:"root"`
	userHome string
}

// Text prints one sentence for the result of `workspace rm`.
func (r WorkspaceRemoved) Text() string {
	return fmt.Sprintf("Arbor removes the workspace %s. No files change.\n", Tilde(r.userHome, r.Root))
}

// Tilde writes ~ for the home folder prefix. An empty home keeps the path.
func Tilde(userHome, path string) string {
	if userHome == "" {
		return path
	}
	home := filepath.Clean(userHome)
	p := filepath.Clean(path)
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return path
}

func workspaceList(ws *home.Workspaces, userHome string, now func() time.Time) WorkspaceList {
	list := ws.List()
	rows := make([]WorkspaceRow, 0, len(list))
	for _, w := range list {
		rows = append(rows, WorkspaceRow{Root: w.Root, Repos: w.Repos, Worktrees: w.Worktrees, LastUsedAt: w.LastUsedAt})
	}
	return WorkspaceList{Workspaces: rows, userHome: userHome, now: now()}
}

func workspaceErr(err error, userHome, path string) error {
	switch {
	case errors.Is(err, home.ErrBadRoot):
		if !filepath.IsAbs(path) {
			return Fail(ErrValidation, "%s is not an absolute path. Give a folder path.", path)
		}
		return Fail(ErrValidation, "The root folder of the disk cannot be a workspace.")
	case errors.Is(err, home.ErrNotFolder) && errors.Is(err, os.ErrNotExist):
		return Fail(ErrNotFound, "Arbor does not find the folder %s.", Tilde(userHome, path))
	case errors.Is(err, home.ErrNotFolder):
		return Fail(ErrValidation, "%s is not a folder.", Tilde(userHome, path))
	}
	return err
}

func count(n int) string {
	if n == 0 {
		return "-"
	}
	return strconv.Itoa(n)
}

// ago prints a time as now, 12 min ago, 3 h ago, yesterday, 3 days ago or never.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	}
	days := calendarDays(now, t)
	switch {
	case days == 1:
		return "yesterday"
	case days <= 0:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%d days ago", days)
}

func calendarDays(now, t time.Time) int {
	n := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	o := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return int(n.Sub(o) / (24 * time.Hour))
}
