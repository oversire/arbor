package ops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/clean"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/scan"
)

type cleanEnv struct {
	reg     *ops.Registry
	handler http.Handler
	root    string
	repo    *gittest.Repo
}

func TestRemoveNeedsConfirm(t *testing.T) {
	t.Parallel()
	e := newCleanEnv(t)
	dir := filepath.Join(e.root, ".wt", "merged", "solo")
	code, out, errOut := e.cli("worktree", "remove", ".wt/merged/solo")
	if code != 2 || !strings.Contains(errOut, "--yes") || !strings.Contains(out, "worktree remove "+dir) {
		t.Errorf("exit %d\nout: %s\nerr: %s", code, out, errOut)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the worktree is gone: %v", err)
	}
	status, body := e.api(t, "/v1/worktrees/remove", map[string]any{"worktree": []string{".wt/merged/solo"}})
	if status != http.StatusPreconditionRequired || !strings.Contains(body, `"confirm_required"`) || !strings.Contains(body, `"commands"`) {
		t.Errorf("API: %d %s", status, body)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the worktree is gone after the API call: %v", err)
	}
	code, out, errOut = e.cli("worktree", "remove", ".wt/merged/solo", "--yes", "--json")
	if code != 0 || !strings.Contains(out, `"branch_deleted": true`) || !strings.Contains(out, `"group_dirs_removed": [`) {
		t.Errorf("confirmed: exit %d (%s): %s", code, errOut, out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the worktree stays: %v", err)
	}
}

func TestRemoveOpExitCodes(t *testing.T) {
	t.Parallel()
	e := newCleanEnv(t)
	tests := []struct {
		name string
		args []string
		code int
	}{
		{"dirty needs force", []string{"worktree", "remove", ".wt/dirty/solo", "--yes"}, 4},
		{"locked", []string{"worktree", "remove", ".wt/locked/solo", "--yes", "--force"}, 4},
		{"main", []string{"worktree", "remove", "solo", "--yes"}, 1},
		{"unknown", []string{"worktree", "remove", "nowhere", "--yes"}, 3},
		{"dirty dry run", []string{"worktree", "remove", ".wt/dirty/solo", "--force"}, 2},
	}
	for _, tc := range tests {
		if code, out, errOut := e.cli(tc.args...); code != tc.code {
			t.Errorf("%s: exit %d, want %d\nout: %s\nerr: %s", tc.name, code, tc.code, out, errOut)
		}
	}
	for _, name := range []string{"dirty", "locked"} {
		if _, err := os.Stat(filepath.Join(e.root, ".wt", name, "solo")); err != nil {
			t.Errorf("%s was removed", name)
		}
	}
}

func TestCleanPlanOp(t *testing.T) {
	t.Parallel()
	e := newCleanEnv(t)
	code, cliOut, errOut := e.cli("clean", "plan", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var plan struct {
		IdleDays int `json:"idle_days"`
		Items    []struct {
			Worktree struct{ ID string } `json:"worktree"`
			Signals  []string            `json:"signals"`
			Selected bool                `json:"selected"`
			Blocked  bool                `json:"blocked"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(cliOut), &plan); err != nil || plan.IdleDays != 14 || len(plan.Items) != 3 {
		t.Fatalf("plan: %v %s", err, cliOut)
	}
	for _, it := range plan.Items {
		want := it.Worktree.ID == ".wt/merged/solo"
		if it.Selected != want || (it.Worktree.ID == ".wt/locked/solo") != it.Blocked {
			t.Errorf("%s: selected %v blocked %v signals %v", it.Worktree.ID, it.Selected, it.Blocked, it.Signals)
		}
	}
	if code, out, _ := e.cli("clean", "plan"); code != 0 || !strings.Contains(out, "merged") || !strings.Contains(out, "* is selected") {
		t.Errorf("text: exit %d: %s", code, out)
	}
	if code, _, _ := e.cli("clean", "plan", "--idle-days", "0"); code != 1 {
		t.Errorf("idle-days 0: exit %d", code)
	}
	if code, _, _ := e.cli("clean", "plan", "--repo", "nope"); code != 3 {
		t.Errorf("unknown repo: exit %d", code)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/clean/plan", nil)
	req.Host = "127.0.0.1:7691"
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	var again map[string]any
	var first map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &again) != nil || json.Unmarshal([]byte(cliOut), &first) != nil {
		t.Fatal("bad JSON")
	}
	delete(again, "generated_at")
	delete(first, "generated_at")
	a, _ := json.Marshal(again) //nolint:errcheck // maps of JSON values always encode
	b, _ := json.Marshal(first) //nolint:errcheck // maps of JSON values always encode
	if !bytes.Equal(a, b) {
		t.Errorf("CLI and API differ:\n%s\n%s", a, b)
	}
}

func (e *cleanEnv) cli(args ...string) (code int, out, errOut string) {
	var o, er bytes.Buffer
	code = cli.New(e.reg, nil, cli.IO{Out: &o, Err: &er}).Run(context.Background(), args)
	return code, o.String(), er.String()
}

func (e *cleanEnv) api(t *testing.T, path string, body map[string]any) (int, string) {
	t.Helper()
	var rd bytes.Buffer
	if err := json.NewEncoder(&rd).Encode(body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &rd)
	req.Host = "127.0.0.1:7691"
	req.Header.Set("X-Arbor-Token", "tok")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// newCleanEnv makes a repo "solo" with the worktrees .wt/merged/solo (merged), .wt/dirty/solo (dirty) and .wt/locked/solo.
func newCleanEnv(t *testing.T) *cleanEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	solo := gittest.New(t, filepath.Join(root, "solo"))
	solo.Write("a.txt", "one\n")
	solo.Commit("first")
	merged := solo.Worktree(filepath.Join(root, ".wt", "merged", "solo"), "merged")
	merged.Write("m.txt", "m\n")
	merged.Commit("m work")
	solo.Git("merge", "-q", "--ff-only", "merged")
	dirty := solo.Worktree(filepath.Join(root, ".wt", "dirty", "solo"), "dirty")
	dirty.Write("a.txt", "changed\n")
	locked := solo.Worktree(filepath.Join(root, ".wt", "locked", "solo"), "locked")
	solo.Git("worktree", "lock", locked.Dir)
	g := gittest.Runner(t)
	sc := scan.NewService(root, 4, g)
	planner := clean.NewPlanner(sc, g, clean.NewGuard(g, time.Now), events.NewHub(0), time.Now)
	reg := ops.NewRegistry()
	for _, op := range ops.CleanOps(planner) {
		reg.Add(op)
	}
	if err := reg.Err(); err != nil {
		t.Fatal(err)
	}
	return &cleanEnv{reg: reg, handler: api.New(reg, api.Options{Port: reviewPort, Token: "tok"}).Handler(), root: root, repo: solo}
}
