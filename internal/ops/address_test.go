package ops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/address"
	"github.com/oversire/arbor/internal/git/gittest"
)

type addressSpaces []string

func (s addressSpaces) Roots(context.Context) ([]string, error) {
	return s, nil
}

func TestResolveOp(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	repo := gittest.New(t, filepath.Join(ws, "arbor"))
	var lines strings.Builder
	for range 300 {
		lines.WriteString("line\n")
	}
	repo.Write("cmd/arbor/local.go", lines.String())
	sha := repo.Commit("Find the server of the root")
	r := address.NewResolver(gittest.Runner(t), addressSpaces{ws}, base, func() string { return "http://127.0.0.1:7691" })
	op := AddressOps(r, base)[0]
	run := func(ctx context.Context, raw map[string]any) (any, error) {
		t.Helper()
		in, err := op.Input(raw, false)
		if err != nil {
			t.Fatal(err)
		}
		return op.Run(ctx, in)
	}

	t.Run("code json keys", func(t *testing.T) {
		t.Parallel()
		ctx := WithOrigin(context.Background(), "http://127.0.0.1:7691")
		out, err := run(ctx, map[string]any{"target": "/~/ws/arbor/cmd/arbor/local.go#L272"})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"workspace": true, "worktree": true, "view": true, "file": true, "line": true, "url": true}
		if len(got) != len(want) {
			t.Errorf("keys = %v", got)
		}
		for key := range want {
			if _, ok := got[key]; !ok {
				t.Errorf("missing key %s in %s", key, data)
			}
		}
		if got["worktree"] != "arbor" || got["view"] != "code" || got["file"] != "cmd/arbor/local.go" || got["line"] != float64(272) {
			t.Errorf("got = %s", data)
		}
		if got["url"] != "http://127.0.0.1:7691/~/ws/arbor/cmd/arbor/local.go#L272" {
			t.Errorf("url = %v", got["url"])
		}
	})

	t.Run("commit text", func(t *testing.T) {
		t.Parallel()
		out := ResolveResult{
			Target: address.Target{
				Workspace: "/Users/fritz/Projects/oversire-workspace",
				Worktree:  "arbor",
				View:      address.ViewCommit,
				Rev:       "a1b2c3d",
				Commit:    "a1b2c3d9e8f7a6b5",
				Subject:   "Find the server of the root",
				File:      "cmd/arbor/local.go",
				Line:      268,
				Side:      address.SideOld,
			},
			home: "/Users/fritz",
		}
		want := "workspace  ~/Projects/oversire-workspace\n" +
			"worktree   arbor            (/Users/fritz/Projects/oversire-workspace/arbor)\n" +
			"view       commit\n" +
			"rev        a1b2c3d          (a1b2c3d9e8f7…, \"Find the server of the root\")\n" +
			"file       cmd/arbor/local.go\n" +
			"line       268, old side\n"
		if got := out.Text(); got != want {
			t.Errorf("Text:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("commit op", func(t *testing.T) {
		t.Parallel()
		out, err := run(context.Background(), map[string]any{"target": "/~/ws/arbor/-/commit/" + sha})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(out)
		if !strings.Contains(string(data), `"subject":"Find the server of the root"`) || !strings.Contains(string(data), `"commit":"`+sha+`"`) {
			t.Errorf("out = %s", data)
		}
	})

	t.Run("not in workspace", func(t *testing.T) {
		t.Parallel()
		dl := filepath.Join(base, "Downloads")
		if err := os.MkdirAll(dl, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dl, "x.md")
		if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := run(context.Background(), map[string]any{"target": file})
		if !errors.Is(err, ErrNotFound) || Code(err) != "not_found" {
			t.Fatalf("err = %v, code %q", err, Code(err))
		}
		want := "~/Downloads/x.md is not in a workspace. Add it with arbor workspace add ~/Downloads."
		if err.Error() != want || strings.Contains(err.Error(), "not found:") {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
	})

	t.Run("origin", func(t *testing.T) {
		t.Parallel()
		ctx := WithOrigin(context.Background(), "http://host.example:7691")
		out, err := run(ctx, map[string]any{"target": "/~/ws/arbor/cmd/arbor/local.go"})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(out)
		if !strings.Contains(string(data), `"url":"http://host.example:7691/`) {
			t.Errorf("out = %s", data)
		}
		plain, err := run(context.Background(), map[string]any{"target": "/~/ws/arbor/cmd/arbor/local.go"})
		if err != nil {
			t.Fatal(err)
		}
		data, _ = json.Marshal(plain)
		if !strings.Contains(string(data), `"url":"http://127.0.0.1:7691/`) {
			t.Errorf("out = %s", data)
		}
	})

	if Origin(context.Background()) != "" {
		t.Error("Origin without a value is not empty")
	}
}
