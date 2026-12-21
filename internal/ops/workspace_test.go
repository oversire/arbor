package ops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
)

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
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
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
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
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
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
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
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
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
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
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
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
		unknown := filepath.Join(base, "ghost")
		_, err := runOp(t, ops["workspace rm"], map[string]any{"path": unknown})
		if Code(err) != "not_found" || err.Error() != "~/ghost is not a workspace." {
			t.Errorf("rm unknown = %v, code %q", err, Code(err))
		}
	})

	t.Run("add relative", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
		_, err := runOp(t, ops["workspace add"], map[string]any{"path": "rel"})
		if Code(err) != "validation" {
			t.Errorf("add relative = %v, code %q", err, Code(err))
		}
	})

	t.Run("add root", func(t *testing.T) {
		t.Parallel()
		h, base := workspaceTest(t)
		ops := opsByName(WorkspaceOps(h.NewWorkspaces(clock), base, clock))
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
