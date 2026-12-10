package ops

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

func TestFindOps(t *testing.T) {
	t.Parallel()
	byName := findOps(t)
	tests := []struct {
		name string
		args map[string]any
		keys []string
	}{
		{"repo ls", nil, []string{`"root_kind"`, `"common_dir"`, `"repos"`}},
		{"worktree ls", map[string]any{"fresh": true}, []string{`"scanned_at"`, `"nested_in"`, `"lock_reason"`, `"groups"`, `"repos"`}},
		{"worktree ls", map[string]any{"repo": "solo"}, []string{`"worktrees"`, `".wt/g1/solo"`}},
		{"branch ls", map[string]any{"repo": "solo", "remote": true}, []string{`"branches"`, `"committed_at"`, `"free"`}},
		{"branch ls", nil, []string{`"ahead"`, `"upstream"`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			op := byName[tc.name]
			in, err := op.Input(tc.args, false)
			if err != nil {
				t.Fatal(err)
			}
			out, err := op.Run(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range tc.keys {
				if !strings.Contains(string(data), key) {
					t.Errorf("output has no %s: %s", key, data)
				}
			}
			if strings.Contains(string(data), "null") {
				t.Errorf("output has null: %s", data)
			}
			if txt, ok := out.(interface{ Text() string }); !ok || txt.Text() == "" {
				t.Errorf("%T has no text form", out)
			}
		})
	}
}

func TestFindOpsErrors(t *testing.T) {
	t.Parallel()
	byName := findOps(t)
	tests := []struct {
		name string
		args map[string]any
	}{
		{"branch ls", map[string]any{"repo": "nope"}},
		{"worktree ls", map[string]any{"repo": "nope"}},
	}
	for _, tc := range tests {
		op := byName[tc.name]
		in, err := op.Input(tc.args, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := op.Run(context.Background(), in); !errors.Is(err, ErrNotFound) || Code(err) != "not_found" {
			t.Errorf("%s %v: err = %v, want not_found", tc.name, tc.args, err)
		}
	}
}

func TestFindErr(t *testing.T) {
	t.Parallel()
	other := errors.New("other")
	if err := findErr(other); !errors.Is(err, other) || errors.Is(err, ErrNotFound) {
		t.Errorf("other error: %v", err)
	}
	for _, in := range []error{scan.ErrNotFound, git.ErrUnknownRev} {
		if err := findErr(in); !errors.Is(err, ErrNotFound) || !errors.Is(err, in) {
			t.Errorf("findErr(%v) = %v", in, err)
		}
	}
}

func findOps(t *testing.T) map[string]Op {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, "ws")
	repo := gittest.New(t, filepath.Join(root, "solo"))
	repo.Write("a.txt", "a\n")
	repo.Commit("first")
	repo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	repo.Git("branch", "free")
	sc := scan.NewService(root, 4, gittest.Runner(t))
	out := map[string]Op{}
	for _, op := range FindOps(sc) {
		out[op.Name] = op
	}
	return out
}
