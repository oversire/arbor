//go:build darwin || linux

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/oversire/arbor/internal/git/gittest"
	arborhome "github.com/oversire/arbor/internal/home"
)

func TestMain(m *testing.M) {
	if os.Getenv("ARBOR_HUB_TEST_WORKER") == "1" {
		if record := os.Getenv("ARBOR_HUB_TEST_RECORD"); record != "" {
			data, err := json.Marshal(struct {
				Args []string `json:"args"`
				Env  []string `json:"env"`
			}{Args: os.Args, Env: os.Environ()})
			if err != nil {
				fmt.Fprintf(os.Stderr, "encode worker record: %v\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(record, data, 0o600); err != nil {
				fmt.Fprintf(os.Stderr, "write worker record: %v\n", err)
				os.Exit(1)
			}
		}
		if err := RunWorker(context.Background(), os.Args[1:], WorkerOptions{}); err != nil {
			fmt.Fprintf(os.Stderr, "worker: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type hubRun struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func (r *hubRun) wait(t *testing.T) error {
	t.Helper()
	select {
	case <-r.done:
		return r.err
	case <-time.After(8 * time.Second):
		t.Fatal("the hub does not stop")
		return nil
	}
}

func (r *hubRun) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	return r.wait(t)
}

func TestRunServes(t *testing.T) {
	t.Parallel()
	dir := shortHome(t)
	port := freePort(t)
	o := Options{
		Home: dir, Port: port, Host: "127.0.0.1", Owner: "oversire-test",
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
		Getenv: envFor(dir, t.TempDir()),
	}
	info, run := startHub(t, o)
	if info.Owner != "oversire-test" || info.Port != port || info.URLs == nil || len(info.URLs) == 0 {
		t.Errorf("info = %+v, want owner oversire-test on port %d", info, port)
	}
	if info.Loopback() == "" {
		t.Errorf("info has no loopback URL: %+v", info)
	}
	c := testClient(t, dir)
	h, err := c.Health(context.Background(), info)
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if h.Kind != "hub" || h.PID != os.Getpid() {
		t.Errorf("health = %+v, want hub of pid %d", h, os.Getpid())
	}
	if err := run.stop(t); err != nil {
		t.Errorf("Run: %v", err)
	}
	hf, err := arborhome.New(o.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hf.ServerJSON()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("server.json after stop = %v, want not exist", err)
	}
	if locked, err := hf.ServerLocked(); err != nil || locked {
		t.Errorf("lock after stop: locked %v, err %v", locked, err)
	}
}

func TestRunHubRunning(t *testing.T) {
	t.Parallel()
	dir := shortHome(t)
	o := Options{
		Home: dir, Port: freePort(t), Host: "127.0.0.1", Owner: "oversire-test",
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
		Getenv: envFor(dir, t.TempDir()),
	}
	info, run := startHub(t, o)
	second := Options{
		Home: dir, Port: freePort(t), Host: "127.0.0.1",
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
		Getenv: o.Getenv,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	err := Run(ctx, second)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrHubRunning) {
		t.Errorf("second Run = %v, want ErrHubRunning", err)
	}
	if elapsed >= time.Second {
		t.Errorf("second Run took %v, want less than 1 s", elapsed)
	}
	hf, err := arborhome.New(o.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	got, err := hf.ReadServerInfo()
	if err != nil {
		t.Fatalf("read server.json: %v", err)
	}
	if got.PID != info.PID {
		t.Errorf("server.json pid = %d, want %d", got.PID, info.PID)
	}
	if err := run.stop(t); err != nil {
		t.Errorf("Run: %v", err)
	}
}

func TestRunNoWorker(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "arb")
	err := Run(context.Background(), Options{Home: dir, Getenv: envFor(dir, t.TempDir())})
	if !errors.Is(err, ErrNoWorker) {
		t.Errorf("Run = %v, want ErrNoWorker", err)
	}
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		t.Errorf("Run made files in the home: %v", entries)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadDir: %v", err)
	}
}

func TestRunPortInUse(t *testing.T) {
	t.Parallel()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	dir := shortHome(t)
	o := Options{
		Home: dir, Port: port, Host: "127.0.0.1",
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
		Getenv: envFor(dir, t.TempDir()),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = Run(ctx, o)
	if !errors.Is(err, ErrPortInUse) {
		t.Fatalf("Run = %v, want ErrPortInUse", err)
	}
	want := fmt.Sprintf("Port %d is in use by another program. Set another port with arbor config set port %d.", port, port+1)
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want %q", err, want)
	}
	hf, err := arborhome.New(o.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if locked, err := hf.ServerLocked(); err != nil || locked {
		t.Errorf("lock after a busy port: locked %v, err %v", locked, err)
	}
}

func TestRunWorkerArgv(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "repo"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	dir := shortHome(t)
	record := filepath.Join(t.TempDir(), "record")
	env := []string{"ARBOR_HUB_TEST_WORKER=1", "ARBOR_HUB_TEST_RECORD=" + record, "ARBOR_HUB_TEST_MARK=1"}
	o := Options{
		Home: dir, Port: freePort(t), Host: "127.0.0.1",
		Worker: []string{os.Args[0]}, Env: env,
		Getenv: envFor(dir, t.TempDir()),
	}
	info, run := startHub(t, o)
	defer func() {
		if err := run.stop(t); err != nil {
			t.Errorf("Run: %v", err)
		}
	}()
	c := testClient(t, dir)
	ctx := context.Background()
	if _, err := c.AddWorkspace(ctx, info, root); err != nil {
		t.Fatalf("AddWorkspace: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, info.Loopback()+"/v1/worktrees", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Arbor-Workspace", root)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("worktrees: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("worktrees: status %d, err %v, body %s", resp.StatusCode, err, body)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read worker record: %v", err)
	}
	var got struct {
		Args []string `json:"args"`
		Env  []string `json:"env"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "run", arborhome.WorkspaceID(root)+".sock")
	wantArgs := []string{os.Args[0], "--root", root, "--socket", socket, "--depth", "4"}
	if !slices.Equal(got.Args, wantArgs) {
		t.Errorf("worker argv = %v, want %v", got.Args, wantArgs)
	}
	envMap := map[string]string{}
	for _, entry := range got.Env {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			envMap[k] = v
		}
	}
	if envMap["ARBOR_HOME"] != dir {
		t.Errorf("worker ARBOR_HOME = %q, want %q", envMap["ARBOR_HOME"], dir)
	}
	for _, entry := range env {
		k, v, _ := strings.Cut(entry, "=")
		if envMap[k] != v {
			t.Errorf("worker env %s = %q, want %q", k, envMap[k], v)
		}
	}
}

func TestRunWorkerStdin(t *testing.T) {
	t.Parallel()
	dir := shortHome(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "w.sock")
	r, w := io.Pipe()
	defer r.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		errc <- RunWorker(ctx, []string{"--root", root, "--socket", socket, "--depth", "1"}, WorkerOptions{
			Stdin: r, Getenv: envFor(dir, t.TempDir()),
		})
	}()
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	waitFor(t, 5*time.Second, "the worker health", func() bool {
		resp, err := client.Get("http://worker/v1/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errc:
		if err != nil {
			t.Errorf("RunWorker = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunWorker does not end")
	}
}

func TestRunUI(t *testing.T) {
	t.Parallel()
	dir := shortHome(t)
	page := []byte("<html><head></head><body>page</body></html>")
	o := Options{
		Home: dir, Port: freePort(t), Host: "127.0.0.1",
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
		UI:     fstest.MapFS{"index.html": &fstest.MapFile{Data: page}},
		Getenv: envFor(dir, t.TempDir()),
	}
	info, run := startHub(t, o)
	defer func() {
		if err := run.stop(t); err != nil {
			t.Errorf("Run: %v", err)
		}
	}()
	resp, err := http.Get(info.Loopback() + "/any/path")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, body %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "<body>page</body>") {
		t.Errorf("body misses the UI page: %s", body)
	}
	meta := `<meta name="arbor-token" content="` + info.token + `">`
	if !strings.Contains(string(body), meta) {
		t.Errorf("body misses the token meta %s", meta)
	}
}

func TestOwnerStop(t *testing.T) {
	t.Parallel()
	t.Run("other owner", func(t *testing.T) {
		dir := shortHome(t)
		o := Options{
			Home: dir, Port: freePort(t), Host: "127.0.0.1", Owner: "oversire-test",
			Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
			Getenv: envFor(dir, t.TempDir()),
		}
		info, run := startHub(t, o)
		defer func() {
			if err := run.stop(t); err != nil {
				t.Errorf("Run: %v", err)
			}
		}()
		resp, body := postStop(t, info)
		if resp.StatusCode != http.StatusConflict {
			t.Errorf("status = %d, want 409; body %s", resp.StatusCode, body)
		}
		var fault struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if err := json.Unmarshal(body, &fault); err != nil {
			t.Fatalf("decode error body %s: %v", body, err)
		}
		want := fmt.Sprintf("The hub (pid %d) belongs to oversire-test. Arbor does not stop or restart it.", info.PID)
		if fault.Error.Code != "conflict" || fault.Error.Message != want {
			t.Errorf("error = %+v, want conflict %q", fault.Error, want)
		}
		if _, err := testClient(t, dir).Health(context.Background(), info); err != nil {
			t.Errorf("the hub stopped after the refused stop: %v", err)
		}
	})
	t.Run("arbor owner", func(t *testing.T) {
		dir := shortHome(t)
		o := Options{
			Home: dir, Port: freePort(t), Host: "127.0.0.1", Owner: "arbor",
			Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
			Getenv: envFor(dir, t.TempDir()),
		}
		info, run := startHub(t, o)
		resp, body := postStop(t, info)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body %s", resp.StatusCode, body)
		}
		var stopped struct {
			PID     int  `json:"pid"`
			Running bool `json:"running"`
		}
		if err := json.Unmarshal(body, &stopped); err != nil {
			t.Fatal(err)
		}
		if stopped.PID != info.PID || !stopped.Running {
			t.Errorf("stop answer = %+v, want pid %d", stopped, info.PID)
		}
		if err := run.wait(t); err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	})
}

func TestClient(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(ws, "child")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(ws, "repo"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	file := filepath.Join(repo.Dir, "a.go")
	dir := shortHome(t)
	o := Options{
		Home: dir, Port: freePort(t), Host: "127.0.0.1", Owner: "oversire-test",
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_TEST_WORKER=1"},
		Getenv: envFor(dir, t.TempDir()),
	}
	info, run := startHub(t, o)
	defer func() {
		if err := run.stop(t); err != nil {
			t.Errorf("Run: %v", err)
		}
	}()
	c := testClient(t, dir)
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "add workspace",
			run: func(t *testing.T) {
				added, err := c.AddWorkspace(ctx, info, ws)
				if err != nil {
					t.Fatalf("AddWorkspace: %v", err)
				}
				if !added.Added || added.Root != ws || added.Inside != "" {
					t.Errorf("added = %+v, want added root %s", added, ws)
				}
			},
		},
		{
			name: "add inside",
			run: func(t *testing.T) {
				added, err := c.AddWorkspace(ctx, info, child)
				if err != nil {
					t.Fatalf("AddWorkspace: %v", err)
				}
				if added.Added || added.Inside != ws {
					t.Errorf("added = %+v, want inside %s", added, ws)
				}
			},
		},
		{
			name: "workspaces list",
			run: func(t *testing.T) {
				list, err := c.Workspaces(ctx, info)
				if err != nil {
					t.Fatalf("Workspaces: %v", err)
				}
				if !slices.ContainsFunc(list, func(w Workspace) bool { return w.Root == ws }) {
					t.Errorf("workspaces = %+v, want root %s", list, ws)
				}
			},
		},
		{
			name: "resolve file line",
			run: func(t *testing.T) {
				target, err := c.Resolve(ctx, info, file+":12")
				if err != nil {
					t.Fatalf("Resolve: %v", err)
				}
				if target.View != "code" || target.Line != 12 || target.Workspace != ws {
					t.Errorf("target = %+v, want code at line 12 in %s", target, ws)
				}
				if !strings.HasPrefix(target.URL, info.Loopback()+"/") {
					t.Errorf("url = %q, want loopback prefix %q", target.URL, info.Loopback())
				}
			},
		},
		{
			name: "resolve outside a workspace",
			run: func(t *testing.T) {
				_, err := c.Resolve(ctx, info, filepath.Join(t.TempDir(), "no.go"))
				var ce *CallError
				if !errors.As(err, &ce) || ce.Code != "not_found" || ce.Status != http.StatusNotFound {
					t.Errorf("Resolve error = %#v, want CallError not_found 404", err)
				}
			},
		},
		{
			name: "find empty home",
			run: func(t *testing.T) {
				empty := shortHome(t)
				c2, err := NewClient(empty, envFor(empty, t.TempDir()))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := c2.Find(ctx); !errors.Is(err, ErrNoHub) {
					t.Errorf("Find = %v, want ErrNoHub", err)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.run)
	}
}

func TestInfoAddresses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		info     Info
		loopback string
		tailnet  string
	}{
		{
			name:     "loopback and tailnet",
			info:     Info{URLs: []string{"http://127.0.0.1:7691", "http://mbp.tail1.ts.net:7691"}},
			loopback: "http://127.0.0.1:7691",
			tailnet:  "http://mbp.tail1.ts.net:7691",
		},
		{
			name:     "loopback only",
			info:     Info{URLs: []string{"http://127.0.0.1:7691"}},
			loopback: "http://127.0.0.1:7691",
			tailnet:  "",
		},
		{
			name:     "token host is not tailnet",
			info:     Info{Host: "0.0.0.0", URLs: []string{"http://127.0.0.1:7691", "http://mbp.local:7691"}},
			loopback: "http://127.0.0.1:7691",
			tailnet:  "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.info.Loopback(); got != tc.loopback {
				t.Errorf("Loopback() = %q, want %q", got, tc.loopback)
			}
			if got := tc.info.Tailnet(); got != tc.tailnet {
				t.Errorf("Tailnet() = %q, want %q", got, tc.tailnet)
			}
		})
	}
}

func TestTargetAddress(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "changes address",
			url:  "http://127.0.0.1:7691/~/p/-/changes?part=.wt%2Fx&base=checkout#L3",
			want: "/~/p/-/changes?part=.wt%2Fx&base=checkout#L3",
		},
		{
			name: "plain path",
			url:  "http://127.0.0.1:7691/~/p",
			want: "/~/p",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := (Target{URL: tc.url}).Address(); got != tc.want {
				t.Errorf("Address() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestModuleVersion(t *testing.T) {
	t.Parallel()
	if got := ModuleVersion(); got != "dev" {
		t.Errorf("ModuleVersion() = %q, want dev", got)
	}
}

func shortHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "arb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Log(err)
		}
	})
	return dir
}

func envFor(arborHome, userHome string) func(string) string {
	return func(k string) string {
		switch k {
		case "ARBOR_HOME":
			return arborHome
		case "HOME":
			return userHome
		}
		return ""
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func testClient(t *testing.T, dir string) *Client {
	t.Helper()
	c, err := NewClient(dir, envFor(dir, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func startHub(t *testing.T, o Options) (Info, *hubRun) {
	t.Helper()
	if o.Getenv == nil {
		o.Getenv = envFor(o.Home, t.TempDir())
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &hubRun{cancel: cancel, done: make(chan struct{})}
	go func() {
		run.err = Run(ctx, o)
		close(run.done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-run.done:
		case <-time.After(2 * time.Second):
		}
	})
	c := testClient(t, o.Home)
	var info Info
	waitFor(t, 5*time.Second, "the hub to answer", func() bool {
		select {
		case <-run.done:
			t.Fatalf("Run ended before the hub answered: %v", run.err)
		default:
		}
		callCtx, callCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer callCancel()
		i, err := c.Find(callCtx)
		if err != nil {
			return false
		}
		info = i
		return true
	})
	return info, run
}

func postStop(t *testing.T, info Info) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, info.Loopback()+"/v1/server/stop", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Arbor-Token", info.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func waitFor(t *testing.T, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}
