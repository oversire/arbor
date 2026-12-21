package home_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
)

func TestWorkspacesAdd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("new", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		ws := h.NewWorkspaces(func() time.Time { return now })
		added, err := ws.Add(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if !added.New || added.Workspace.Root != a || len(added.TakenIn) != 0 {
			t.Errorf("added = %+v", added)
		}
		if got := roots(ws.List()); !slices.Equal(got, []string{a}) {
			t.Errorf("list = %v, want [%s]", got, a)
		}
		if !added.Workspace.AddedAt.Equal(now) {
			t.Errorf("AddedAt = %v, want %v", added.Workspace.AddedAt, now)
		}
	})

	t.Run("inside", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		sub := mkdir(t, filepath.Join(a, "sub"))
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Add(ctx, a); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(h.WorkspacesFile())
		if err != nil {
			t.Fatal(err)
		}
		added, err := ws.Add(ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		if added.New || added.Holder != a {
			t.Errorf("added = %+v, want holder %s", added, a)
		}
		after, err := os.ReadFile(h.WorkspacesFile())
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("the file changed:\nbefore: %s\nafter: %s", before, after)
		}
	})

	t.Run("takes in", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		p := mkdir(t, filepath.Join(base, "p"))
		a := mkdir(t, filepath.Join(p, "a"))
		b := mkdir(t, filepath.Join(p, "b"))
		ws := h.NewWorkspaces(nil)
		for _, dir := range []string{a, b} {
			if _, err := ws.Add(ctx, dir); err != nil {
				t.Fatal(err)
			}
		}
		added, err := ws.Add(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if !added.New || !slices.Equal(added.TakenIn, []string{a, b}) {
			t.Errorf("added = %+v, want TakenIn [%s %s]", added, a, b)
		}
		if got := roots(ws.List()); !slices.Equal(got, []string{p}) {
			t.Errorf("list = %v, want [%s]", got, p)
		}
	})

	t.Run("same root", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
		ws := h.NewWorkspaces(func() time.Time { return now })
		if _, err := ws.Add(ctx, a); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Hour)
		added, err := ws.Add(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if added.New || added.Holder != "" {
			t.Errorf("added = %+v", added)
		}
		if !added.Workspace.LastUsedAt.Equal(now) {
			t.Errorf("LastUsedAt = %v, want %v", added.Workspace.LastUsedAt, now)
		}
	})

	t.Run("above and sibling", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		ax := mkdir(t, filepath.Join(a, "x"))
		c := mkdir(t, filepath.Join(base, "c"))
		ws := h.NewWorkspaces(nil)
		for _, dir := range []string{ax, c} {
			if _, err := ws.Add(ctx, dir); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ws.Add(ctx, a); err != nil {
			t.Fatal(err)
		}
		want := []string{a, c}
		if got := roots(ws.List()); !slices.Equal(got, want) {
			t.Errorf("list = %v, want %v", got, want)
		}
	})

	t.Run("missing folder", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		ws := h.NewWorkspaces(nil)
		_, err := ws.Add(ctx, filepath.Join(base, "nope"))
		if !errors.Is(err, home.ErrNotFolder) || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("err = %v, want ErrNotFolder and os.ErrNotExist", err)
		}
	})

	t.Run("file", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		file := filepath.Join(base, "file")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Add(ctx, file); !errors.Is(err, home.ErrNotFolder) {
			t.Errorf("err = %v, want ErrNotFolder", err)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		real := mkdir(t, filepath.Join(base, "real"))
		link := filepath.Join(base, "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		ws := h.NewWorkspaces(nil)
		added, err := ws.Add(ctx, link)
		if err != nil {
			t.Fatal(err)
		}
		if added.Workspace.Root != real {
			t.Errorf("root = %q, want real path %q", added.Workspace.Root, real)
		}
	})

	t.Run("relative", func(t *testing.T) {
		t.Parallel()
		h, _ := homeWithBase(t)
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Add(ctx, "carromator"); err == nil {
			t.Error("a relative path gives no error")
		}
	})

	t.Run("root folder", func(t *testing.T) {
		t.Parallel()
		h, _ := homeWithBase(t)
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Add(ctx, "/"); !errors.Is(err, home.ErrBadRoot) {
			t.Errorf("err = %v, want ErrBadRoot", err)
		}
	})
}

func TestWorkspacesRemove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("root", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		b := mkdir(t, filepath.Join(base, "b"))
		ws := h.NewWorkspaces(nil)
		for _, dir := range []string{a, b} {
			if _, err := ws.Add(ctx, dir); err != nil {
				t.Fatal(err)
			}
		}
		removed, err := ws.Remove(ctx, a)
		if err != nil || removed.Root != a {
			t.Fatalf("Remove = %+v, %v", removed, err)
		}
		if got := roots(ws.List()); !slices.Equal(got, []string{b}) {
			t.Errorf("list = %v, want [%s]", got, b)
		}
	})

	t.Run("inside", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		sub := mkdir(t, filepath.Join(a, "sub"))
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Add(ctx, a); err != nil {
			t.Fatal(err)
		}
		if _, err := ws.Remove(ctx, sub); !errors.Is(err, home.ErrNotWorkspace) {
			t.Errorf("err = %v, want ErrNotWorkspace", err)
		}
		if got := roots(ws.List()); !slices.Equal(got, []string{a}) {
			t.Errorf("list = %v, want [%s]", got, a)
		}
	})

	t.Run("unknown", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Remove(ctx, filepath.Join(base, "nope")); !errors.Is(err, home.ErrNotWorkspace) {
			t.Errorf("err = %v, want ErrNotWorkspace", err)
		}
	})

	t.Run("deleted folder", func(t *testing.T) {
		t.Parallel()
		h, base := homeWithBase(t)
		a := mkdir(t, filepath.Join(base, "a"))
		ws := h.NewWorkspaces(nil)
		if _, err := ws.Add(ctx, a); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(a); err != nil {
			t.Fatal(err)
		}
		if _, err := ws.Remove(ctx, a); err != nil {
			t.Errorf("Remove of a deleted folder: %v", err)
		}
		if got := ws.List(); len(got) != 0 {
			t.Errorf("list = %v, want empty", got)
		}
	})
}

func TestWorkspacesLookup(t *testing.T) {
	t.Parallel()
	h, _ := homeWithBase(t)
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	file := `{"version":1,"workspaces":[{"root":"/w"},{"root":"/w/inner"}]}`
	if err := os.WriteFile(h.WorkspacesFile(), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := h.NewWorkspaces(nil)
	tests := []struct {
		path string
		want string
		ok   bool
	}{
		{"/w/inner/x", "/w/inner", true},
		{"/w/x", "/w", true},
		{"/w", "/w", true},
		{"/wx", "", false},
		{"/", "", false},
	}
	for _, tc := range tests {
		got, ok := ws.Lookup(tc.path)
		if ok != tc.ok || (ok && got.Root != tc.want) {
			t.Errorf("Lookup(%q) = %q, %v, want %q, %v", tc.path, got.Root, ok, tc.want, tc.ok)
		}
	}
}

func TestWorkspacesReload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, base := homeWithBase(t)
	a := mkdir(t, filepath.Join(base, "a"))
	first := h.NewWorkspaces(nil)
	second := h.NewWorkspaces(nil)
	if _, err := first.Add(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := roots(second.List()); !slices.Equal(got, []string{a}) {
		t.Errorf("second list = %v, want [%s]", got, a)
	}
	if err := os.WriteFile(h.WorkspacesFile(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := roots(second.List()); !slices.Equal(got, []string{a}) {
		t.Errorf("bad file: list = %v, want the last good [%s]", got, a)
	}
}

func TestWorkspacesConcurrent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, base := homeWithBase(t)
	var lists [2]*home.Workspaces
	for i := range lists {
		lists[i] = h.NewWorkspaces(nil)
	}
	var wg sync.WaitGroup
	errc := make(chan error, 20)
	for i := range 20 {
		dir := mkdir(t, filepath.Join(base, fmt.Sprintf("w%02d", i)))
		ws := lists[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ws.Add(ctx, dir); err != nil {
				errc <- err
			}
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Errorf("Add: %v", err)
	}
	list := h.NewWorkspaces(nil).List()
	if len(list) != 20 {
		t.Errorf("list has %d roots, want 20", len(list))
	}
	if _, err := os.Stat(h.WorkspacesFile() + ".lock"); err != nil {
		t.Errorf("lock file: %v", err)
	}
}

func TestWorkspacesTouch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, base := homeWithBase(t)
	a := mkdir(t, filepath.Join(base, "a"))
	unknown := mkdir(t, filepath.Join(base, "other"))
	ws := h.NewWorkspaces(nil)
	if _, err := ws.Add(ctx, a); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
	if err := ws.Touch(ctx, a, at); err != nil {
		t.Fatal(err)
	}
	list := ws.List()
	if len(list) != 1 || !list[0].LastUsedAt.Equal(at) {
		t.Errorf("list = %+v, want LastUsedAt %v", list, at)
	}
	if err := ws.Touch(ctx, unknown, at); err != nil {
		t.Errorf("Touch of an unknown root: %v", err)
	}
	if got := ws.List(); len(got) != 1 {
		t.Errorf("Touch of an unknown root made an entry: %+v", got)
	}
}

func homeWithBase(t *testing.T) (home.Home, string) {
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

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func roots(list []home.Workspace) []string {
	out := make([]string, 0, len(list))
	for _, e := range list {
		out = append(out, e.Root)
	}
	return out
}
