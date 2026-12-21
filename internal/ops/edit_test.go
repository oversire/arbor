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

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/scan"
)

type editEnv struct {
	reg     *ops.Registry
	handler http.Handler
	root    string
	home    home.Home
}

// newEditEnv makes a repo "solo" with a linked worktree ".wt/g1/solo", and a home folder.
func TestFileWriteOpExitCodes(t *testing.T) {
	t.Parallel()
	e := newEditEnv(t)
	const wt = ".wt/g1/solo"
	rev := files.Revision([]byte("one\n"))
	file := filepath.Join(e.root, wt, "a.txt")

	if code, _, errOut := e.cli("", "file", "write", wt, "a.txt", "--if-match", "sha256:old", "--content", "x\n"); code != 4 {
		t.Errorf("stale: exit %d: %s", code, errOut)
	}
	code, out, errOut := e.cli("two\n", "file", "write", wt, "a.txt", "--if-match", rev, "--content", "-", "--json")
	if code != 0 || !strings.Contains(out, `"revision": "`+files.Revision([]byte("two\n"))+`"`) || !strings.Contains(out, `"worktree": ".wt/g1/solo"`) {
		t.Fatalf("stdin write: exit %d (%s): %s", code, errOut, out)
	}
	if data, _ := os.ReadFile(file); string(data) != "two\n" { //nolint:errcheck // the next check fails on a bad read
		t.Errorf("content = %q", data)
	}
	if code, _, _ := e.cli("", "file", "write", "nowhere", "a.txt", "--if-match", rev, "--content", "x"); code != 3 {
		t.Errorf("no worktree: exit %d", code)
	}
	if code, _, _ := e.cli("", "file", "write", wt, "nope.txt", "--if-match", rev, "--content", "x"); code != 3 {
		t.Errorf("no file: exit %d", code)
	}
	for _, args := range [][]string{
		{"file", "write", wt, "../x", "--if-match", rev, "--content", "x"},
		{"file", "write", "solo", "a.txt", "--if-match", rev, "--content", "x"},
		{"file", "write", wt, "a.txt", "--content", "x"},
	} {
		if code, _, _ := e.cli("", args...); code != 1 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestFileWriteAPIIfMatch(t *testing.T) {
	t.Parallel()
	e := newEditEnv(t)
	const wt = ".wt/g1/solo"
	rev := files.Revision([]byte("one\n"))
	status, body := e.api(t, "/v1/file/write", map[string]string{"If-Match": "sha256:old"}, map[string]any{"worktree": wt, "path": "a.txt", "content": "x\n"})
	if status != http.StatusConflict || !strings.Contains(body, `"code": "conflict"`) {
		t.Errorf("stale: %d %s", status, body)
	}
	status, body = e.api(t, "/v1/file/write", map[string]string{"If-Match": rev}, map[string]any{"worktree": wt, "path": "a.txt", "content": "two\n"})
	if status != http.StatusOK || !strings.Contains(body, `"bytes": 4`) {
		t.Errorf("match: %d %s", status, body)
	}
	status, body = e.api(t, "/v1/file/write", nil, map[string]any{"worktree": "solo", "path": "a.txt", "content": "x\n", "if_match": files.Revision([]byte("one\n"))})
	if status != http.StatusBadRequest || !strings.Contains(body, "read-only") {
		t.Errorf("main checkout: %d %s", status, body)
	}
}

func TestConfigOpsAllowMainEdit(t *testing.T) {
	t.Parallel()
	e := newEditEnv(t)
	rev := files.Revision([]byte("one\n"))
	if code, out, _ := e.cli("", "config", "get", "--json"); code != 0 || !strings.Contains(out, `"edit_main": false`) {
		t.Errorf("get: exit %d: %s", code, out)
	}
	if code, _, _ := e.cli("", "file", "write", "solo", "a.txt", "--if-match", rev, "--content", "x\n"); code != 1 {
		t.Errorf("before: exit %d", code)
	}
	if code, out, errOut := e.cli("", "config", "set", "edit_main", "true", "--json"); code != 0 || !strings.Contains(out, `"edit_main": true`) {
		t.Fatalf("set: exit %d (%s): %s", code, errOut, out)
	}
	if code, _, errOut := e.cli("", "file", "write", "solo", "a.txt", "--if-match", rev, "--content", "x\n"); code != 0 {
		t.Errorf("after: exit %d: %s", code, errOut)
	}
	for _, args := range [][]string{{"config", "set", "nope", "1"}, {"config", "set", "edit_main", "maybe"}} {
		if code, _, _ := e.cli("", args...); code != 1 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestConfigList(t *testing.T) {
	t.Parallel()
	e := newEditEnv(t)
	if code, _, errOut := e.cli("", "config", "set", "serve_tailnet", "false"); code != 0 {
		t.Fatalf("set: exit %d: %s", code, errOut)
	}
	code, out, _ := e.cli("", "config", "ls")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 6 {
		t.Fatalf("ls: exit %d:\n%s", code, out)
	}
	col := strings.Index(lines[0], "VALUE")
	if !strings.HasPrefix(lines[0], "KEY ") || col < 0 || !strings.HasPrefix(lines[4], "serve_tailnet") || lines[4][col:col+5] != "false" {
		t.Errorf("ls text is not an aligned table:\n%s", out)
	}
	code, out, _ = e.cli("", "config", "ls", "--json")
	var rows []ops.ConfigRow
	if err := json.Unmarshal([]byte(out), &rows); code != 0 || err != nil || len(rows) != 5 {
		t.Fatalf("ls --json: exit %d, %v: %s", code, err, out)
	}
	want := ops.ConfigRow{Key: "serve_tailnet", Value: "false", Default: "true", Description: rows[3].Description}
	if rows[3] != want || rows[3].Description == "" || rows[0].Key != "edit_main" || rows[1].Key != "hub_idle" || rows[2].Key != "port" || rows[4].Key != "worker_idle" {
		t.Errorf("rows = %+v", rows)
	}
	if code, out, _ := e.cli("", "config", "get"); code != 0 || !strings.Contains(out, "edit_main false\nhub_idle 0\nport 7691\nserve_tailnet false\nworker_idle 30m\nfile ") {
		t.Errorf("get text: %s", out)
	}
}

func newEditEnv(t *testing.T) *editEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	solo := gittest.New(t, filepath.Join(root, "solo"))
	solo.Write("a.txt", "one\n")
	solo.Commit("first")
	solo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	g := gittest.Runner(t)
	sc := scan.NewService(root, 4, g)
	dir := t.TempDir()
	h, err := home.New(func(k string) string {
		if k == "ARBOR_HOME" {
			return dir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	cache := h.NewConfigCache()
	fs := files.NewService(g, files.DefaultLimits(), events.NewHub(0), cache.Get)
	reg := ops.NewRegistry()
	for _, op := range ops.EditOps(sc, fs, h, cache) {
		reg.Add(op)
	}
	for _, op := range ops.FindOps(sc, fs) {
		reg.Add(op)
	}
	if err := reg.Err(); err != nil {
		t.Fatal(err)
	}
	return &editEnv{reg: reg, handler: api.New(reg, api.Options{Port: reviewPort, Token: "tok"}).Handler(), root: root, home: h}
}

func (e *editEnv) cli(stdin string, args ...string) (code int, out, errOut string) {
	var o, er bytes.Buffer
	code = cli.New(e.reg, nil, cli.IO{In: strings.NewReader(stdin), Out: &o, Err: &er}).Run(context.Background(), args)
	return code, o.String(), er.String()
}

func (e *editEnv) api(t *testing.T, path string, header map[string]string, body map[string]any) (int, string) {
	t.Helper()
	var rd bytes.Buffer
	if err := json.NewEncoder(&rd).Encode(body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &rd)
	req.Host = "127.0.0.1:7691"
	req.Header.Set("X-Arbor-Token", "tok")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}
