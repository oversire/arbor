package ops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/review"
	"github.com/oversire/arbor/internal/scan"
)

const reviewPort = 7691

type reviewEnv struct {
	reg     *ops.Registry
	handler http.Handler
}

func TestReviewOps(t *testing.T) {
	t.Parallel()
	e := newReviewEnv(t)
	const wt = ".wt/g1/solo"

	t.Run("note add gives the same JSON in the CLI and the API", func(t *testing.T) {
		code, cliOut, errOut := e.cli(t, "note", "add", wt, "--path", "a.txt", "--line", "2", "--text", "Check this", "--kind", "must", "--json")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		status, apiOut := e.api(t, http.MethodPost, "/v1/notes/add", map[string]any{"worktree": wt, "path": "a.txt", "line": 2, "text": "Check this", "kind": "must"})
		if status != 200 {
			t.Fatalf("status %d: %s", status, apiOut)
		}
		if !reflect.DeepEqual(shape(t, cliOut), shape(t, apiOut)) {
			t.Errorf("CLI and API differ:\ncli: %s\napi: %s", cliOut, apiOut)
		}
		for _, want := range []string{`"revision": "1"`, `"target": "line"`, `"side": "new"`, `"code": "two"`, `"kind": "must"`} {
			if !strings.Contains(cliOut, want) {
				t.Errorf("CLI output lacks %s:\n%s", want, cliOut)
			}
		}
	})

	t.Run("note ls gives the same JSON", func(t *testing.T) {
		code, cliOut, errOut := e.cli(t, "note", "ls", wt, "--json")
		status, apiOut := e.api(t, http.MethodGet, "/v1/notes?worktree="+wt, nil)
		if code != 0 || status != 200 || cliOut != apiOut {
			t.Errorf("exit %d (%s), status %d\ncli: %s\napi: %s", code, errOut, status, cliOut, apiOut)
		}
		if !strings.Contains(cliOut, `"current_line": 2`) || strings.Contains(cliOut, "null") {
			t.Errorf("output: %s", cliOut)
		}
	})

	t.Run("prompt prints the text", func(t *testing.T) {
		code, out, errOut := e.cli(t, "prompt", wt)
		if code != 0 || !strings.HasPrefix(out, "Review notes for branch g1.") || !strings.Contains(out, "Line 2 [must]: Check this") {
			t.Errorf("exit %d (%s): %s", code, errOut, out)
		}
		_, jsonOut, _ := e.cli(t, "prompt", wt, "--json", "--kind", "nit")
		if !strings.Contains(jsonOut, `"notes": 0`) || !strings.Contains(jsonOut, `"scope": "worktree"`) {
			t.Errorf("filtered JSON: %s", jsonOut)
		}
	})

	t.Run("prompt of a group", func(t *testing.T) {
		code, out, errOut := e.cli(t, "prompt", wt, "--scope", "group", "--json")
		if code != 0 || !strings.Contains(out, `"worktrees": [`) || !strings.Contains(out, "solo/a.txt") {
			t.Errorf("exit %d (%s): %s", code, errOut, out)
		}
	})

	t.Run("a stale if-match gives exit 4", func(t *testing.T) {
		if code, _, errOut := e.cli(t, "note", "add", wt, "--text", "late", "--if-match", "0"); code != 4 {
			t.Errorf("exit %d: %s", code, errOut)
		}
		status, body := e.api(t, http.MethodPost, "/v1/notes/add", map[string]any{"worktree": wt, "text": "late", "if_match": "0"})
		if status != http.StatusConflict {
			t.Errorf("status %d: %s", status, body)
		}
	})

	t.Run("an unknown note gives exit 3", func(t *testing.T) {
		if code, _, errOut := e.cli(t, "note", "rm", wt, "n_nothing"); code != 3 {
			t.Errorf("exit %d: %s", code, errOut)
		}
		if code, _, _ := e.cli(t, "note", "ls", "nowhere"); code != 3 {
			t.Errorf("unknown worktree: exit %d", code)
		}
	})

	t.Run("a bad note gives exit 1", func(t *testing.T) {
		if code, _, _ := e.cli(t, "note", "add", wt, "--text", "x", "--path", "a.txt", "--line", "9"); code != 1 {
			t.Errorf("line past the end: exit %d", code)
		}
	})

	t.Run("group scope with no group gives exit 1", func(t *testing.T) {
		code, _, errOut := e.cli(t, "prompt", "alone", "--scope", "group")
		if code != 1 || !strings.Contains(errOut, "no group") {
			t.Errorf("exit %d: %s", code, errOut)
		}
	})

	t.Run("edit, remove and close", func(t *testing.T) {
		_, out, _ := e.cli(t, "note", "ls", wt, "--json")
		var book struct {
			Revision string `json:"revision"`
			Notes    []struct {
				ID string `json:"id"`
			} `json:"notes"`
		}
		if err := json.Unmarshal([]byte(out), &book); err != nil || len(book.Notes) == 0 {
			t.Fatalf("book: %v %s", err, out)
		}
		id := book.Notes[0].ID
		if code, out, errOut := e.cli(t, "note", "edit", wt, id, "--text", "Changed", "--kind", "nit"); code != 0 || !strings.Contains(out, "nit") {
			t.Errorf("edit: exit %d (%s): %s", code, errOut, out)
		}
		if code, _, _ := e.cli(t, "note", "edit", wt, id); code != 1 {
			t.Errorf("edit with no change: exit %d", code)
		}
		if code, out, errOut := e.cli(t, "note", "close", wt, "--json"); code != 0 || !strings.Contains(out, `"round": 2`) || !strings.Contains(out, `"archived": 2`) {
			t.Errorf("close: exit %d (%s): %s", code, errOut, out)
		}
		if code, out, _ := e.cli(t, "note", "ls", wt, "--archived"); code != 0 || !strings.Contains(out, "round 1") {
			t.Errorf("archived ls: exit %d: %s", code, out)
		}
		e.cli(t, "note", "add", wt, "--text", "again")
		_, out, _ = e.cli(t, "note", "ls", wt, "--json")
		var again struct {
			Notes []struct {
				ID string `json:"id"`
			} `json:"notes"`
		}
		if err := json.Unmarshal([]byte(out), &again); err != nil || len(again.Notes) != 1 {
			t.Fatalf("notes after close: %v %s", err, out)
		}
		if code, out, errOut := e.cli(t, "note", "rm", wt, again.Notes[0].ID); code != 0 || !strings.Contains(out, "removed") {
			t.Errorf("rm: exit %d (%s): %s", code, errOut, out)
		}
	})
}

// newReviewEnv makes a repo "solo" with a worktree in the group .wt/g1, and a repo "alone" with no group.
func newReviewEnv(t *testing.T) *reviewEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	solo := gittest.New(t, filepath.Join(root, "solo"))
	solo.Write("a.txt", "one\ntwo\nthree\n")
	solo.Commit("first")
	solo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	other := gittest.New(t, filepath.Join(root, "other"))
	other.Write("x.txt", "x\n")
	other.Commit("first")
	other.Worktree(filepath.Join(root, ".wt", "g1", "other"), "g1")
	alone := gittest.New(t, filepath.Join(root, "alone"))
	alone.Write("a.txt", "one\n")
	alone.Commit("first")

	g := gittest.Runner(t)
	sc := scan.NewService(root, 4, g)
	h, err := home.New(func(string) string { return t.TempDir() })
	if err != nil {
		t.Fatal(err)
	}
	notes := review.NewNoteStore(g, files.NewService(g, files.DefaultLimits(), nil, nil), events.NewHub(time.Second), ops.NewCheckoutResolver(sc), time.Now)
	reg := ops.NewRegistry()
	for _, op := range ops.ReviewOps(sc, notes, h) {
		reg.Add(op)
	}
	if err := reg.Err(); err != nil {
		t.Fatal(err)
	}
	return &reviewEnv{reg: reg, handler: api.New(reg, api.Options{Port: reviewPort, Token: "tok"}).Handler()}
}

func (e *reviewEnv) cli(t *testing.T, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, er bytes.Buffer
	code = cli.New(e.reg, nil, cli.IO{Out: &o, Err: &er}).Run(context.Background(), args)
	return code, o.String(), er.String()
}

func (e *reviewEnv) api(t *testing.T, method, path string, body map[string]any) (int, string) {
	t.Helper()
	var rd bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&rd).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &rd)
	req.Host = "127.0.0.1:7691"
	req.Header.Set("X-Arbor-Token", "tok")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// shape decodes JSON and drops the keys that change on each run.
func shape(t *testing.T, data string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		t.Fatalf("bad JSON %q: %v", data, err)
	}
	delete(v, "revision")
	if n, ok := v["note"].(map[string]any); ok {
		for _, k := range []string{"id", "created_at", "updated_at", "commit"} {
			delete(n, k)
		}
	}
	return v
}
