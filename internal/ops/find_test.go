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
	"github.com/oversire/arbor/internal/changes"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

func TestFindOps(t *testing.T) {
	t.Parallel()
	byName, heads := findOpsAt(t)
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
		{"worktree ls", map[string]any{"status": true, "repo": "solo"}, []string{`"status":{`, `"staged":1`, `"ahead_of_base"`}},
		{"tree", map[string]any{"worktree": ".wt/g1/solo"}, []string{`"entries"`, `"base":"main"`, `"status":"M"`, `"changed"`}},
		{"tree", map[string]any{"worktree": ".wt/g1/solo", "changed_only": true}, []string{`"name":"a.txt"`, `"name":"sub"`}},
		{"tree", map[string]any{"worktree": ".wt/g1/solo", "path": "sub", "ref": "HEAD"}, []string{`"path":"sub/b.txt"`, `"ref":"HEAD"`}},
		{"tree", nil, []string{`"worktree":""`, `"kind":"repo"`, `"worktree":"solo"`}},
		{"file ls", map[string]any{"worktree": ".wt/g1/solo"}, []string{`"files":["a.txt"`, `"truncated":false`}},
		{"file ls", map[string]any{"worktree": ".wt/g1/solo", "ref": "main"}, []string{`"ref":"main"`}},
		{"file read", map[string]any{"worktree": ".wt/g1/solo", "path": "a.txt"}, []string{`"revision":"sha256:`, `"read_only":false`, `"text":"a changed`}},
		{"file read", map[string]any{"worktree": "solo", "path": "a.txt"}, []string{`"read_only":true`}},
		{"file read", map[string]any{"path": "root.txt"}, []string{`"worktree":""`, `"read_only":true`, `"text":"at root`}},
		{"diff", map[string]any{"worktree": ".wt/g1/solo"}, []string{`"merge_base"`, `"hunks":[{`, `"stats"`, `"commits":[{`, `"status":"untracked"`, `"no_newline_old"`}},
		{"diff", map[string]any{"worktree": ".wt/g1/solo", "mode": "commits", "context": 0}, []string{`"mode":"commits"`, `"path":"c.txt"`}},
		{"diff", map[string]any{"worktree": ".wt/g1/solo", "stat": true, "ignore_whitespace": true, "base": "main"}, []string{`"files":[`}},
		{"diff", map[string]any{"worktree": ".wt/d1/dev", "base": "checkout"}, []string{`"base":{"ref":"dev"`, `"mode":"all"`, `"status":"untracked"`, `"path":"u.txt"`}},
		{"diff", map[string]any{"worktree": ".wt/x1/det", "base": "checkout"}, []string{`"base":{"ref":"` + heads.det + `"`, `"mode":"all"`}},
		{"status", map[string]any{"worktree": ".wt/g1/solo"}, []string{`"worktree":".wt/g1/solo"`, `"branch":"g1"`, `"ahead_of_base":1`, `"behind_base":0`, `"base":{"ref":"main"`}},
		{"commit show", map[string]any{"worktree": "hist", "rev": heads.commit}, []string{`"sha":"` + heads.commit + `"`, `"parents":["`, `"author_email":"test@example.com"`, `"files":[{`, `"stats"`, `"body":"body of add b"`}},
		{"commit show", map[string]any{"worktree": "hist", "rev": heads.commit, "path": "b.txt"}, []string{`"path":"b.txt"`}},
		{"commit show", map[string]any{"worktree": "hist", "rev": heads.merge}, []string{`"side.txt"`}},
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

func TestCommitShowFiles(t *testing.T) {
	t.Parallel()
	byName, heads := findOpsAt(t)
	tests := []struct {
		name   string
		args   map[string]any
		has    string
		absent string
	}{
		{"path keeps only that file", map[string]any{"worktree": "hist", "rev": heads.commit, "path": "b.txt"}, `"path":"b.txt"`, `"path":"a.txt"`},
		{"merge diffs against the first parent", map[string]any{"worktree": "hist", "rev": heads.merge}, `"path":"side.txt"`, `"path":"main.txt"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			op := byName["commit show"]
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
			if !strings.Contains(string(data), tc.has) {
				t.Errorf("output has no %s: %s", tc.has, data)
			}
			if strings.Contains(string(data), tc.absent) {
				t.Errorf("output has %s: %s", tc.absent, data)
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
		{"tree", map[string]any{"worktree": "nope"}},
		{"tree", map[string]any{"worktree": "g1-gone"}},
		{"tree", map[string]any{"worktree": "solo", "path": "nope"}},
		{"tree", map[string]any{"worktree": "solo", "base": "nope"}},
		{"file ls", map[string]any{"worktree": "nope"}},
		{"file ls", map[string]any{"worktree": "solo", "ref": "nope"}},
		{"file read", map[string]any{"worktree": "nope", "path": "a.txt"}},
		{"file read", map[string]any{"worktree": "solo", "path": "nope.txt"}},
		{"file read", map[string]any{"worktree": "solo", "path": "a.txt", "ref": "nope"}},
		{"file read", map[string]any{"path": "nope.txt"}},
		{"diff", map[string]any{"worktree": "nope"}},
		{"diff", map[string]any{"worktree": "solo", "base": "nope"}},
		{"status", map[string]any{"worktree": "nope"}},
		{"status", map[string]any{"worktree": "solo", "base": "nope"}},
		{"commit show", map[string]any{"worktree": "hist", "rev": "nope"}},
		{"commit show", map[string]any{"worktree": "nope", "rev": "main"}},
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

func TestFindOpsValidation(t *testing.T) {
	t.Parallel()
	byName := findOps(t)
	tests := []struct {
		name string
		args map[string]any
	}{
		{"file read", map[string]any{"worktree": "solo", "path": "../x"}},
		{"file read", map[string]any{"worktree": "solo", "path": "/etc/hosts"}},
		{"file read", map[string]any{"worktree": "solo", "path": "a.txt", "ref": "main", "extra": 1}},
		{"file read", map[string]any{"worktree": "solo"}},
		{"file read", map[string]any{}},
		{"file read", map[string]any{"path": "../x"}},
		{"file read", map[string]any{"path": "root.txt", "ref": "main"}},
		{"tree", map[string]any{"worktree": "solo", "path": "../x"}},
		{"tree", map[string]any{"ref": "main"}},
		{"tree", map[string]any{"path": "../.."}},
		{"diff", map[string]any{"worktree": "solo", "path": "../x"}},
		{"diff", map[string]any{"worktree": "solo", "mode": "weird"}},
		{"diff", map[string]any{"worktree": "solo", "mode": "commit"}},
		{"diff", map[string]any{"worktree": "solo", "ref": "main", "mode": "commits"}},
		{"diff", map[string]any{"worktree": "solo", "context": "x"}},
	}
	for _, tc := range tests {
		op := byName[tc.name]
		in, err := op.Input(tc.args, false)
		if err == nil {
			_, err = op.Run(context.Background(), in)
		}
		if !errors.Is(err, ErrValidation) || Code(err) != "validation" {
			t.Errorf("%s %v: err = %v, want validation", tc.name, tc.args, err)
		}
	}
}

func TestFindOpsText(t *testing.T) {
	t.Parallel()
	byName, heads := findOpsAt(t)
	run := func(name string, args map[string]any) string {
		t.Helper()
		op := byName[name]
		in, err := op.Input(args, false)
		if err != nil {
			t.Fatal(err)
		}
		out, err := op.Run(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		return out.(interface{ Text() string }).Text()
	}
	tests := []struct {
		name string
		args map[string]any
		want []string
	}{
		{"file read", map[string]any{"worktree": ".wt/g1/solo", "path": "a.txt"}, []string{"a changed\n"}},
		{"file read", map[string]any{"path": "root.txt"}, []string{"at root\n"}},
		{"file ls", map[string]any{"worktree": ".wt/g1/solo"}, []string{"a.txt\n", "c.txt"}},
		{"tree", map[string]any{"worktree": ".wt/g1/solo"}, []string{"~1", "sub/", "M  ", "a.txt"}},
		{"diff", map[string]any{"worktree": ".wt/g1/solo"}, []string{"modified a.txt", "-a\n", "+a changed", "untracked d.txt", "added c.txt"}},
		{"status", map[string]any{"worktree": ".wt/g1/solo"}, []string{"g1: 1 ahead of base", "1 staged", "base main ("}},
		{"worktree ls", map[string]any{"status": true, "repo": "solo"}, []string{"g1: 1 ahead of base"}},
		{"commit show", map[string]any{"worktree": "hist", "rev": heads.commit}, []string{"commit " + heads.commit + "\n", "Author: Test <test@example.com>", "    add b\n", "1 files, +1 -0"}},
	}
	for _, tc := range tests {
		got := run(tc.name, tc.args)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s text has no %q:\n%s", tc.name, w, got)
			}
		}
	}
}

func TestWorktreeStatusIsNotCached(t *testing.T) {
	t.Parallel()
	byName := findOps(t)
	op := byName["worktree ls"]
	for i, args := range []map[string]any{{"status": true}, {}} {
		in, err := op.Input(args, false)
		if err != nil {
			t.Fatal(err)
		}
		out, err := op.Run(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		hasStatus := false
		for _, wt := range out.(WorktreeList).Worktrees {
			hasStatus = hasStatus || wt.Status != nil
			if wt.Gone && wt.Status != nil {
				t.Errorf("gone worktree %s has a status", wt.ID)
			}
		}
		if hasStatus != (i == 0) {
			t.Errorf("run %d: has status = %v", i, hasStatus)
		}
	}
}

func TestFindErr(t *testing.T) {
	t.Parallel()
	other := errors.New("other")
	if err := findErr(other); !errors.Is(err, other) || errors.Is(err, ErrNotFound) {
		t.Errorf("other error: %v", err)
	}
	for _, in := range []error{scan.ErrNotFound, git.ErrUnknownRev, files.ErrNotFound, changes.ErrNotFound} {
		if err := findErr(in); !errors.Is(err, ErrNotFound) || !errors.Is(err, in) {
			t.Errorf("findErr(%v) = %v", in, err)
		}
	}
	for _, in := range []error{files.ErrBadPath, files.ErrBadQuery, changes.ErrBadQuery} {
		if err := findErr(in); !errors.Is(err, ErrValidation) || !errors.Is(err, in) {
			t.Errorf("findErr(%v) = %v", in, err)
		}
	}
	addrTests := []struct {
		kind error
		code string
	}{
		{address.ErrBadAddress, "validation"},
		{address.ErrNotInWorkspace, "not_found"},
		{address.ErrUnknownRev, "not_found"},
		{address.ErrNotWorktree, "not_found"},
	}
	for _, tc := range addrTests {
		in := &address.Error{Kind: tc.kind, Msg: "The message."}
		err := findErr(in)
		if Code(err) != tc.code || err.Error() != "The message." {
			t.Errorf("findErr(%v) = %v, code %q", tc.kind, err, Code(err))
		}
	}
}

type findHeads struct{ det, commit, merge string }

func findOps(t *testing.T) map[string]Op {
	t.Helper()
	ops, _ := findOpsAt(t)
	return ops
}

func findOpsAt(t *testing.T) (map[string]Op, findHeads) {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "root.txt"), []byte("at root\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "solo"))
	repo.Write("a.txt", "a\n")
	repo.Write("sub/b.txt", "b\n")
	repo.Commit("first")
	g1 := repo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	repo.Git("branch", "free")
	repo.Worktree(filepath.Join(root, "g1-gone"), "g1-gone")
	repo.Remove(filepath.Join(root, "g1-gone"))
	g1.Write("c.txt", "c\n")
	g1.Commit("add c")
	g1.Write("a.txt", "a changed\n")
	g1.Git("add", "a.txt")
	g1.Write("sub/b.txt", "b changed\n")
	g1.Write("d.txt", "d\n")
	dev := gittest.New(t, filepath.Join(root, "dev"))
	dev.Write("a.txt", "a\n")
	dev.Commit("first")
	dev.Git("checkout", "-q", "-b", "dev")
	dev.Write("dev.txt", "d\n")
	dev.Commit("on dev")
	devWT := dev.Worktree(filepath.Join(root, ".wt", "d1", "dev"), "d1")
	devWT.Write("u.txt", "u\n")
	det := gittest.New(t, filepath.Join(root, "det"))
	det.Write("a.txt", "a\n")
	det.Commit("first")
	det.Git("checkout", "-q", "-b", "dev")
	det.Write("dev.txt", "d\n")
	det.Commit("on dev")
	detHead := det.Git("rev-parse", "HEAD")
	det.Git("checkout", "-q", "--detach")
	det.Worktree(filepath.Join(root, ".wt", "x1", "det"), "x1")
	hist := gittest.New(t, filepath.Join(root, "hist"))
	hist.Write("a.txt", "a\n")
	hist.Commit("root")
	hist.Write("b.txt", "b\n")
	commit := hist.Commit("add b\n\nbody of add b")
	hist.Git("tag", "v1", commit)
	hist.Git("checkout", "-q", "-b", "side")
	hist.Write("side.txt", "s\n")
	hist.Commit("side change")
	hist.Git("checkout", "-q", "main")
	hist.Write("main.txt", "m\n")
	hist.Commit("main change")
	hist.Git("merge", "--no-ff", "-q", "-m", "merge side", "side")
	merge := hist.Git("rev-parse", "HEAD")
	g := gittest.Runner(t)
	sc := scan.NewService(root, 4, g)
	out := map[string]Op{}
	for _, op := range FindOps(sc, files.NewService(g, files.DefaultLimits(), nil, nil)) {
		out[op.Name] = op
	}
	return out, findHeads{det: detHead, commit: commit, merge: merge}
}
