package ops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/changes"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

func TestChangesOp(t *testing.T) {
	t.Parallel()
	op, root, _ := testChangesOp(t)
	ctx := context.Background()
	raw := map[string]any{"path": root, "part": []string{".wt/t1", ".wt/t2", ".wt/gone"}, "base": "checkout"}
	in, err := op.Input(raw, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := in.List("part"); len(got) != 3 || got[0] != ".wt/t1" || got[1] != ".wt/t2" {
		t.Errorf("parts = %v", got)
	}
	out, err := op.Run(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"parts"`, `"missing"`, `"repos"`, `"key"`, `"behind"`, `"note"`, `"files"`, `".wt/gone"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("output has no %s: %s", key, data)
		}
	}
	if strings.Contains(string(data), "null") {
		t.Errorf("output has null: %s", data)
	}
	text := out.(ChangesResult).Text()
	for _, want := range []string{".wt/t1  T1  1 repos  1 files  +1 -0", "  cli  t1  base main  1 ahead  1 files  +1 -0", "    A c.txt  +1 -0", "missing  .wt/gone", "total  "} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}

	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"not found", map[string]any{"path": filepath.Join(root, "missing")}, "not_found"},
		{"validation", map[string]any{"path": root, "part": []string{"../x"}}, "validation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in, err := op.Input(tc.args, false)
			if err != nil {
				t.Fatal(err)
			}
			_, err = op.Run(ctx, in)
			if Code(err) != tc.code {
				t.Errorf("err = %v, code %q, want %q", err, Code(err), tc.code)
			}
		})
	}
}

func testChangesOp(t *testing.T) (Op, string, *gittest.Repo) {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "cli"))
	repo.Write("a.txt", "a\n")
	repo.Commit("first")
	t1 := repo.Worktree(filepath.Join(root, ".wt", "t1", "cli"), "t1")
	t1.Write("c.txt", "c\n")
	t1.Commit("add c")
	repo.Worktree(filepath.Join(root, ".wt", "t2", "cli"), "t2")
	g := gittest.Runner(t)
	sc := scan.NewService(root, 4, g)
	fs := files.NewService(g, files.DefaultLimits(), nil, nil)
	return ChangesOps(changes.NewService(sc, fs, g, 4))[0], root, repo
}
