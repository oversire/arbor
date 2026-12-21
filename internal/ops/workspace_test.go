package ops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/hub"
)

type fakeHub struct {
	status  hub.Status
	statusE error
	stop    hub.Stopped
	stopE   error
}

func (f *fakeHub) Status(context.Context) (hub.Status, error) { return f.status, f.statusE }
func (f *fakeHub) Stop(context.Context) (hub.Stopped, error)  { return f.stop, f.stopE }

func TestWorkspaceOps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	runOp := func(t *testing.T, op Op, raw map[string]any) (any, error) {
		t.Helper()
		in, err := op.Input(raw, false)
		if err != nil {
			t.Fatal(err)
		}
		return op.Run(ctx, in)
	}
	mk := func(t *testing.T, path string) string {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("ls empty", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		out, err := runOp(t, ops["workspace ls"], nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != `{"workspaces":[]}` {
			t.Errorf("ls = %s", data)
		}
	})

	t.Run("add new", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		a := mk(t, filepath.Join(base, "a"))
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		out, err := runOp(t, ops["workspace add"], map[string]any{"path": a})
		if err != nil {
			t.Fatal(err)
		}
		added, ok := out.(WorkspaceAdded)
		if !ok || !added.Added || added.Root != a {
			t.Errorf("add = %+v", out)
		}
	})

	t.Run("add inside", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		a := mk(t, filepath.Join(base, "a"))
		sub := mk(t, filepath.Join(a, "sub"))
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		if _, err := runOp(t, ops["workspace add"], map[string]any{"path": a}); err != nil {
			t.Fatal(err)
		}
		out, err := runOp(t, ops["workspace add"], map[string]any{"path": sub})
		if err != nil {
			t.Fatal(err)
		}
		added := out.(WorkspaceAdded)
		if added.Added || added.Inside != a || added.Root != sub {
			t.Errorf("add inside = %+v", added)
		}
	})

	t.Run("add parent", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		p := mk(t, filepath.Join(base, "p"))
		a := mk(t, filepath.Join(p, "a"))
		b := mk(t, filepath.Join(p, "b"))
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		for _, dir := range []string{a, b} {
			if _, err := runOp(t, ops["workspace add"], map[string]any{"path": dir}); err != nil {
				t.Fatal(err)
			}
		}
		out, err := runOp(t, ops["workspace add"], map[string]any{"path": p})
		if err != nil {
			t.Fatal(err)
		}
		added := out.(WorkspaceAdded)
		if !added.Added || !slices.Equal(added.TakenIn, []string{a, b}) {
			t.Errorf("add parent = %+v", added)
		}
	})

	t.Run("rm root", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		a := mk(t, filepath.Join(base, "a"))
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		if _, err := runOp(t, ops["workspace add"], map[string]any{"path": a}); err != nil {
			t.Fatal(err)
		}
		out, err := runOp(t, ops["workspace rm"], map[string]any{"path": a})
		if err != nil {
			t.Fatal(err)
		}
		if removed, ok := out.(WorkspaceRemoved); !ok || removed.Root != a {
			t.Errorf("rm = %+v", out)
		}
	})

	t.Run("rm unknown", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		unknown := filepath.Join(base, "ghost")
		_, err := runOp(t, ops["workspace rm"], map[string]any{"path": unknown})
		if Code(err) != "not_found" || err.Error() != "~/ghost is not a workspace." {
			t.Errorf("rm unknown = %v, code %q", err, Code(err))
		}
	})

	t.Run("add relative", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		_, err := runOp(t, ops["workspace add"], map[string]any{"path": "rel"})
		if Code(err) != "validation" {
			t.Errorf("add relative = %v, code %q", err, Code(err))
		}
	})

	t.Run("add root", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), &fakeHub{}, base, clock))
		_, err := runOp(t, ops["workspace add"], map[string]any{"path": "/"})
		if Code(err) != "validation" {
			t.Errorf("add / = %v, code %q", err, Code(err))
		}
	})
}

func TestWorkspaceText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		out  interface{ Text() string }
		want string
	}{
		{
			name: "new",
			out:  WorkspaceAdded{Root: "/h/Projects/carromator", Added: true, TakenIn: []string{}, userHome: "/h"},
			want: "Arbor adds the workspace ~/Projects/carromator.\n",
		},
		{
			name: "inside",
			out: WorkspaceAdded{
				Root: "/h/Projects/oversire-workspace/cli", Added: false,
				Inside: "/h/Projects/oversire-workspace", userHome: "/h",
			},
			want: "~/Projects/oversire-workspace/cli is in the workspace ~/Projects/oversire-workspace. Nothing changes.\n",
		},
		{
			name: "takes in",
			out: WorkspaceAdded{
				Root: "/h/Projects", Added: true, userHome: "/h",
				TakenIn: []string{
					"/h/Projects/oversire-workspace", "/h/Projects/sling-workspace",
					"/h/Projects/towertail", "/h/Projects/carromator",
				},
			},
			want: "Arbor adds the workspace ~/Projects. It takes in 4 workspaces: oversire-workspace, sling-workspace, towertail, carromator. Their notes stay: the notes belong to the worktrees.\n",
		},
		{
			name: "same root",
			out:  WorkspaceAdded{Root: "/h/Projects/carromator", Added: false, userHome: "/h"},
			want: "~/Projects/carromator is a workspace already. Nothing changes.\n",
		},
		{
			name: "removed",
			out:  WorkspaceRemoved{Root: "/h/Projects/towertail", userHome: "/h"},
			want: "Arbor removes the workspace ~/Projects/towertail. No files change.\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.out.Text(); got != tc.want {
				t.Errorf("Text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAgo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		at   time.Time
		want string
	}{
		{"seconds", now.Add(-10 * time.Second), "now"},
		{"minutes", now.Add(-12 * time.Minute), "12 min ago"},
		{"hours", now.Add(-3 * time.Hour), "3 h ago"},
		{"yesterday", now.AddDate(0, 0, -1), "yesterday"},
		{"days", now.AddDate(0, 0, -3), "3 days ago"},
		{"never", time.Time{}, "never"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ago(now, tc.at); got != tc.want {
				t.Errorf("ago = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTilde(t *testing.T) {
	t.Parallel()
	tests := []struct {
		userHome, path, want string
	}{
		{"/home", "/home", "~"},
		{"/home", "/home/x", "~/x"},
		{"/home", "/homeother", "/homeother"},
		{"", "/home/x", "/home/x"},
	}
	for _, tc := range tests {
		if got := Tilde(tc.userHome, tc.path); got != tc.want {
			t.Errorf("Tilde(%q, %q) = %q, want %q", tc.userHome, tc.path, got, tc.want)
		}
	}
}

func TestServerStopText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		out  ServerStopped
		want string
	}{
		{"stop", ServerStopped{PID: 50934, Workers: 2, Running: true}, "Arbor stops the hub (pid 50934).\n"},
		{"no hub", ServerStopped{Running: false}, "No hub runs.\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.out.Text(); got != tc.want {
				t.Errorf("Text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestServerStopOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, base := workspaceTest(t)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		st   *fakeHub
	}{
		{"typed", &fakeHub{statusE: nil, stopE: &hub.OtherOwner{PID: 48211, Owner: "oversire"}}},
		{"sentinel", &fakeHub{status: hub.Status{Running: true, PID: 48211, Owner: "oversire"}, stopE: hub.ErrOtherOwner}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ops := opsByName(ServerOps(tc.st, h, base, func() time.Time { return now }))
			_, err := ops["server stop"].Run(ctx, Input{})
			want := "The hub (pid 48211) belongs to oversire. Arbor does not stop or restart it."
			if Code(err) != "conflict" || err == nil || err.Error() != want {
				t.Errorf("err = %v, code %q, want %q", err, Code(err), want)
			}
		})
	}
}

func TestServerStatusText(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	started := now.Add(-(2*time.Hour + 14*time.Minute))
	running := ServerStatus{
		Status: hub.Status{
			Running: true, PID: 48211, Version: "0.3.0", StartedAt: started,
			URLs:     []string{"http://127.0.0.1:7691", "http://mbp.tail8ed2.ts.net:7691"},
			LockFile: "/h/.config/arbor/server.lock", LogFile: "/h/.config/arbor/server.log",
			Workspaces: []hub.WorkerInfo{
				{Root: "/h/Projects/oversire-workspace", Worker: hub.StateRunning, PID: 500, Pages: 2, LastUsedAt: now},
				{Root: "/h/Projects/other", Worker: hub.StateStopped},
			},
		},
		home: "/h", now: now,
	}
	wantRunning := strings.Join([]string{
		"Hub      running · pid 48211 · up 2 h 14 min · version 0.3.0",
		"Listen   127.0.0.1:7691, mbp.tail8ed2.ts.net:7691",
		"Lock     ~/.config/arbor/server.lock (held by pid 48211)",
		"Log      ~/.config/arbor/server.log",
		"",
		"WORKSPACE                      WORKER   PAGES  LAST USE",
		"~/Projects/oversire-workspace  running  2      now",
		"~/Projects/other               stopped  0      never",
		"",
		"",
	}, "\n")
	tests := []struct {
		name string
		out  ServerStatus
		want string
	}{
		{"running", running, wantRunning},
		{"stale", ServerStatus{Status: hub.Status{StalePID: 41022}, home: "/h", now: now},
			"Hub      not running. server.json names pid 41022, but no process holds the lock.\narbor or arbor serve --detach starts the hub.\n"},
		{"no server json", ServerStatus{Status: hub.Status{}, home: "/h", now: now},
			"Hub      not running.\narbor or arbor serve --detach starts the hub.\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.out.Text(); got != tc.want {
				t.Errorf("Text =\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

func TestUptime(t *testing.T) {
	t.Parallel()
	tests := []struct {
		d    time.Duration
		want string
	}{
		{14 * time.Minute, "14 min"},
		{2*time.Hour + 14*time.Minute, "2 h 14 min"},
		{72*time.Hour + 2*time.Hour, "3 days 2 h"},
		{30 * time.Second, "now"},
	}
	for _, tc := range tests {
		if got := uptime(tc.d); got != tc.want {
			t.Errorf("uptime(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestWorkspaceListWorkers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	for _, tc := range []struct {
		name  string
		mode  string
		aWant string
		bWant string
	}{
		{"running and stopped", "run", "running", "stopped"},
		{"error", "error", "unknown", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			h, err := home.New(func(k string) string {
				if k == "ARBOR_HOME" {
					return filepath.Join(base, "arbor")
				}
				return ""
			})
			if err != nil {
				t.Fatal(err)
			}
			a := filepath.Join(base, "a")
			b := filepath.Join(base, "b")
			for _, dir := range []string{a, b} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			ws := h.NewWorkspaces(clock)
			for _, dir := range []string{a, b} {
				if _, err := ws.Add(ctx, dir); err != nil {
					t.Fatal(err)
				}
			}
			var st HubState
			if tc.mode == "run" {
				st = &fakeHub{status: hub.Status{Running: true, Workspaces: []hub.WorkerInfo{
					{Root: a, Worker: hub.StateRunning, PID: 42, Pages: 1},
				}}}
			} else {
				st = &fakeHub{statusE: errors.New("boom")}
			}
			ops := opsByName(WorkspaceOps(ws, st, base, clock))
			out, err := ops["workspace ls"].Run(ctx, Input{})
			if err != nil {
				t.Fatal(err)
			}
			list, ok := out.(WorkspaceList)
			if !ok {
				t.Fatalf("ls = %T", out)
			}
			byRoot := map[string]WorkspaceRow{}
			for _, row := range list.Workspaces {
				byRoot[row.Root] = row
			}
			if got := byRoot[a].Worker; got != tc.aWant {
				t.Errorf("a worker = %q, want %q", got, tc.aWant)
			}
			if got := byRoot[b].Worker; got != tc.bWant {
				t.Errorf("b worker = %q, want %q", got, tc.bWant)
			}
			text := list.Text()
			if !strings.Contains(text, "WORKER") || !strings.Contains(text, tc.aWant) || !strings.Contains(text, tc.bWant) {
				t.Errorf("Text =\n%s", text)
			}
		})
	}
}

func workspaceTest(t *testing.T) (home.Home, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := home.New(func(k string) string {
		if k == "ARBOR_HOME" {
			return filepath.Join(base, "arbor")
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, base
}

func opsByName(ops []Op) map[string]Op {
	out := map[string]Op{}
	for _, op := range ops {
		out[op.Name] = op
	}
	return out
}
