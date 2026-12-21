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
	"github.com/oversire/arbor/internal/hub"
)

// HubState is the hub as the ops see it: the live hub in the hub process, or the client in the CLI.
type HubState interface {
	Status(ctx context.Context) (hub.Status, error)
	Stop(ctx context.Context) (hub.Stopped, error)
}

// WorkspaceOps gives the ops of the workspace list: `workspace ls`, `workspace add` and `workspace rm`.
func WorkspaceOps(ws *home.Workspaces, st HubState, userHome string, now func() time.Time) []Op {
	return []Op{
		{
			Name: "workspace ls", Summary: "List the workspaces and the state of their workers", Kind: Read, Scope: ScopeHub,
			Method: http.MethodGet, Path: "/v1/workspaces",
			Run: func(ctx context.Context, _ Input) (any, error) {
				return workspaceList(ctx, ws, st, userHome, now), nil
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
	Worker     string    `json:"worker"`
	PID        int       `json:"pid,omitempty"`
	Pages      int       `json:"pages"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
}

// Text prints the table ROOT REPOS WORKTREES WORKER LAST USE. A count of 0 prints -.
func (l WorkspaceList) Text() string {
	rows := make([][]string, 0, len(l.Workspaces)+1)
	rows = append(rows, []string{"ROOT", "REPOS", "WORKTREES", "WORKER", "LAST USE"})
	for _, w := range l.Workspaces {
		rows = append(rows, []string{Tilde(l.userHome, w.Root), count(w.Repos), count(w.Worktrees), w.Worker, ago(l.now, w.LastUsedAt)})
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

// ServerStopped is the output of `server stop`.
type ServerStopped struct {
	PID     int  `json:"pid"`
	Workers int  `json:"workers"`
	Running bool `json:"running"`
}

// Text prints the stop sentence, or that no hub runs.
func (s ServerStopped) Text() string {
	if !s.Running {
		return "No hub runs.\n"
	}
	return fmt.Sprintf("Arbor stops the hub (pid %d).\n", s.PID)
}

// ServerStatus is the output of `server status`.
type ServerStatus struct {
	hub.Status
	home string
	now  time.Time
}

// Text prints the hub, its listeners, the lock, the log and the worker of each workspace.
func (s ServerStatus) Text() string {
	if !s.Running {
		hubLine := "Hub      not running."
		if s.StalePID > 0 {
			hubLine = fmt.Sprintf("Hub      not running. server.json names pid %d, but no process holds the lock.", s.StalePID)
		}
		return hubLine + "\narbor or arbor serve --detach starts the hub.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-9s%s\n", "Hub", fmt.Sprintf("running · pid %d · up %s · version %s", s.PID, uptime(s.now.Sub(s.StartedAt)), s.Version))
	listen := make([]string, 0, len(s.URLs))
	for _, u := range s.URLs {
		u = strings.TrimPrefix(u, "http://")
		u = strings.TrimPrefix(u, "https://")
		listen = append(listen, u)
	}
	fmt.Fprintf(&b, "%-9s%s\n", "Listen", strings.Join(listen, ", "))
	lock := Tilde(s.home, s.LockFile)
	if s.PID != 0 {
		lock += fmt.Sprintf(" (held by pid %d)", s.PID)
	}
	fmt.Fprintf(&b, "%-9s%s\n", "Lock", lock)
	fmt.Fprintf(&b, "%-9s%s\n", "Log", Tilde(s.home, s.LogFile))
	b.WriteString("\n")
	rows := make([][]string, 0, len(s.Workspaces)+1)
	rows = append(rows, []string{"WORKSPACE", "WORKER", "PAGES", "LAST USE"})
	for _, w := range s.Workspaces {
		worker := string(w.Worker)
		if worker == "" {
			worker = string(hub.StateStopped)
		}
		rows = append(rows, []string{Tilde(s.home, w.Root), worker, strconv.Itoa(w.Pages), ago(s.now, w.LastUsedAt)})
	}
	b.WriteString(table(len(rows), func(i int) []string { return rows[i] }))
	b.WriteString("\n")
	return b.String()
}

// ServerOps gives the ops of the hub: `server status` and `server stop`.
func ServerOps(st HubState, h home.Home, userHome string, now func() time.Time) []Op {
	return []Op{
		{
			Name: "server status", Summary: "Show the hub, its listeners and the worker of each workspace", Kind: Read, Scope: ScopeHub,
			Method: http.MethodGet, Path: "/v1/server",
			Run: func(ctx context.Context, _ Input) (any, error) {
				status, err := st.Status(ctx)
				if err != nil {
					return nil, hubErr(err)
				}
				out := ServerStatus{Status: status, home: userHome, now: now()}
				if out.LockFile == "" {
					out.LockFile = h.ServerLock()
				}
				if out.LogFile == "" {
					out.LogFile = h.ServerLog()
				}
				return out, nil
			},
		},
		{
			Name: "server stop", Summary: "Stop the hub and its workers", Kind: Write, Scope: ScopeHub,
			Method: http.MethodPost, Path: "/v1/server/stop",
			Run: func(ctx context.Context, _ Input) (any, error) {
				stopped, err := st.Stop(ctx)
				if err != nil {
					if errors.Is(err, hub.ErrNoHub) {
						return ServerStopped{Running: false}, nil
					}
					return nil, stopErr(ctx, st, err)
				}
				return ServerStopped{PID: stopped.PID, Workers: stopped.Workers, Running: true}, nil
			},
		},
	}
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

func workspaceList(ctx context.Context, ws *home.Workspaces, st HubState, userHome string, now func() time.Time) WorkspaceList {
	list := ws.List()
	workers := map[string]hub.WorkerInfo{}
	unknown := false
	if st == nil {
		unknown = true
	} else if status, err := st.Status(ctx); err != nil {
		unknown = true
	} else if status.Running {
		for _, wi := range status.Workspaces {
			workers[wi.Root] = wi
		}
	}
	rows := make([]WorkspaceRow, 0, len(list))
	for _, w := range list {
		row := WorkspaceRow{Root: w.Root, Repos: w.Repos, Worktrees: w.Worktrees, Worker: string(hub.StateStopped), LastUsedAt: w.LastUsedAt}
		switch {
		case unknown:
			row.Worker = "unknown"
		default:
			if wi, ok := workers[w.Root]; ok && wi.Root != "" {
				row.Worker = string(wi.Worker)
				if row.Worker == "" {
					row.Worker = string(hub.StateStopped)
				}
				row.PID, row.Pages = wi.PID, wi.Pages
			}
		}
		rows = append(rows, row)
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

// hubErr turns a CallError of the hub into an op error with the same code.
func hubErr(err error) error {
	var ce *hub.CallError
	if errors.As(err, &ce) {
		return FromCode(ce.Code, ce.Message)
	}
	return err
}

// stopErr maps the errors of Stop to the owner sentence, a CallError or the original error.
func stopErr(ctx context.Context, st HubState, err error) error {
	var other *hub.OtherOwner
	if errors.As(err, &other) {
		return Fail(ErrConflict, "The hub (pid %d) belongs to %s. Arbor does not stop or restart it.", other.PID, other.Owner)
	}
	if errors.Is(err, hub.ErrOtherOwner) {
		pid, owner := 0, "another program"
		if status, serr := st.Status(ctx); serr == nil {
			pid = status.PID
			if status.Owner != "" {
				owner = status.Owner
			}
		}
		return Fail(ErrConflict, "The hub (pid %d) belongs to %s. Arbor does not stop or restart it.", pid, owner)
	}
	return hubErr(err)
}

// uptime prints a duration as 14 min, 2 h 14 min or 3 days 2 h.
func uptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	days := int(d / (24 * time.Hour))
	hours := int(d%(24*time.Hour)) / int(time.Hour)
	mins := int(d%time.Hour) / int(time.Minute)
	switch {
	case days > 0:
		s := fmt.Sprintf("%d days", days)
		if days == 1 {
			s = "1 day"
		}
		if hours > 0 {
			s += fmt.Sprintf(" %d h", hours)
		}
		return s
	case hours > 0:
		if mins > 0 {
			return fmt.Sprintf("%d h %d min", hours, mins)
		}
		return fmt.Sprintf("%d h", hours)
	case mins > 0:
		return fmt.Sprintf("%d min", mins)
	}
	return "now"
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
