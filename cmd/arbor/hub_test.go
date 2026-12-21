package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/hub"
)

func TestServePortBusy(t *testing.T) {
	t.Parallel()
	_, getenv := testEnv(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"serve", "--port", strconv.Itoa(port), "--host", "127.0.0.1"}, getenv, cli.IO{Out: &out, Err: &errOut})
	if code != 4 {
		t.Errorf("exit %d, want 4; err %q", code, &errOut)
	}
	want := fmt.Sprintf("Port %d is in use by another program. Set another port with arbor config set port %d.", port, port+1)
	if !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr = %q, want %q", &errOut, want)
	}
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if locked, err := h.ServerLocked(); err != nil || locked {
		t.Errorf("lock after a busy port: locked %v, err %v", locked, err)
	}
}

func TestServeRootAddsWorkspace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		withRoot bool
		wantAdd  bool
	}{
		{"root adds", true, true},
		{"no root adds nothing", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, getenv := testEnv(t)
			dir := filepath.Join(root, "d")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			a := testAppFor(t, root, getenv)
			if tc.withRoot {
				a.cfg.root = real
				a.cfg.rootGiven = true
			}
			ctx, cancel := context.WithCancel(context.Background())
			stderr := &syncBuffer{}
			errc := make(chan error, 1)
			go func() {
				errc <- a.serve(ctx, cli.IO{Out: io.Discard, Err: stderr}, []string{"--port", "0", "--host", "127.0.0.1"})
			}()
			waitURL(t, regexp.MustCompile(`on (http://127\.0\.0\.1:\d+)`), stderr)
			cancel()
			if err := <-errc; err != nil {
				t.Fatalf("serve: %v", err)
			}
			list := a.p.Workspaces().List()
			if tc.wantAdd {
				if len(list) != 1 || list[0].Root != real {
					t.Errorf("workspaces = %+v, want [%s]", list, real)
				}
				if !strings.Contains(stderr.String(), "Arbor adds the workspace "+real+".") {
					t.Errorf("stderr misses the add line: %q", stderr)
				}
			} else {
				if len(list) != 0 {
					t.Errorf("workspaces = %+v, want none", list)
				}
				if strings.Contains(stderr.String(), "Arbor adds the workspace") {
					t.Errorf("stderr has an add line: %q", stderr)
				}
			}
		})
	}
}

func TestServeDetach(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	info, out := startDetached(t, a)
	if !strings.Contains(out, fmt.Sprintf("Arbor starts the hub in the background (pid %d). Log: %s", info.PID, a.p.Home().ServerLog())) {
		t.Errorf("out = %q", out)
	}
	if err := syscall.Kill(info.PID, 0); err != nil {
		t.Errorf("the detached hub does not run: %v", err)
	}
	if locked, err := a.p.Home().ServerLocked(); err != nil || !locked {
		t.Errorf("lock = %v, %v; want held", locked, err)
	}
	var outBuf, errBuf bytes.Buffer
	code := run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: &outBuf, Err: &errBuf})
	if code != 0 {
		t.Fatalf("server stop exit %d: %s", code, &errBuf)
	}
	if got, want := outBuf.String(), fmt.Sprintf("Arbor stops the hub (pid %d).\n", info.PID); got != want {
		t.Errorf("server stop = %q, want %q", got, want)
	}
	waitUntil(t, 3*time.Second, "the detached hub to stop", func() bool {
		locked, err := a.p.Home().ServerLocked()
		return err == nil && !locked
	})
	if _, err := a.p.Home().ReadServerInfo(); !errors.Is(err, home.ErrNoServer) {
		t.Errorf("server.json after stop = %v, want ErrNoServer", err)
	}
	waitUntil(t, 3*time.Second, "the process to end", func() bool {
		return errors.Is(syscall.Kill(info.PID, 0), syscall.ESRCH)
	})
}

func TestServerStopNoHub(t *testing.T) {
	t.Parallel()
	_, getenv := testEnv(t)
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: &out, Err: &errOut})
	if code != 0 || out.String() != "No hub runs.\n" {
		t.Errorf("exit %d, out %q, err %q", code, &out, &errOut)
	}
}

func TestServerRestart(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	for _, name := range []string{"w1", "w2"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := a.p.Workspaces().Add(context.Background(), dir); err != nil {
			t.Fatal(err)
		}
	}
	oldInfo, _ := startDetached(t, a)
	b := testAppFor(t, root, getenv)
	var out, errOut bytes.Buffer
	cmd := cli.New(b.p.Registry(), b.local(cli.IO{Out: &out, Err: &errOut}), cli.IO{Out: &out, Err: &errOut})
	if code := cmd.Run(context.Background(), []string{"server", "restart"}); code != 0 {
		t.Fatalf("server restart exit %d: %s\n%s", code, &errOut, &out)
	}
	wantStop := fmt.Sprintf("Arbor stops the hub (pid %d) and its 0 workers.\n", oldInfo.PID)
	if !strings.Contains(out.String(), wantStop) {
		t.Errorf("out misses %q:\n%s", wantStop, &out)
	}
	m := regexp.MustCompile(`Arbor starts the hub dev \(pid (\d+)\)\. The 2 workspaces stay\.`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("out misses the start line:\n%s", &out)
	}
	newPID, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(newPID, syscall.SIGKILL) //nolint:errcheck // cleanup of the test hub
	}()
	if newPID == oldInfo.PID {
		t.Errorf("pid did not change: %d", newPID)
	}
	info, err := a.p.Home().ReadServerInfo()
	if err != nil || info.PID != newPID {
		t.Errorf("server.json = %+v, %v; want pid %d", info, err, newPID)
	}
	waitUntil(t, 3*time.Second, "the old hub to end", func() bool {
		return errors.Is(syscall.Kill(oldInfo.PID, 0), syscall.ESRCH)
	})
	if list := a.p.Workspaces().List(); len(list) != 2 {
		t.Errorf("workspaces = %+v, want 2", list)
	}
	if err := syscall.Kill(newPID, 0); err != nil {
		t.Errorf("the new hub does not run: %v", err)
	}
}

func TestServerRestartOwner(t *testing.T) {
	t.Parallel()
	_, getenv := testEnv(t)
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := h.LockServer()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.Unlock(); err != nil {
			t.Log(err)
		}
	}()
	info := home.ServerInfo{PID: 48211, Port: 7691, Version: "0.3.0", Owner: "oversire", Token: "tok"}
	if err := h.WriteServerInfo(info); err != nil {
		t.Fatal(err)
	}
	want := "The hub (pid 48211) belongs to oversire. Arbor does not stop or restart it."
	for _, args := range [][]string{{"server", "restart"}, {"server", "stop"}} {
		var out, errOut bytes.Buffer
		code := run(context.Background(), args, getenv, cli.IO{Out: &out, Err: &errOut})
		if code != 4 {
			t.Errorf("%v: exit %d, want 4; out %q err %q", args, code, &out, &errOut)
		}
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("%v: stderr = %q, want %q", args, &errOut, want)
		}
	}
	if locked, err := h.ServerLocked(); err != nil || !locked {
		t.Errorf("the lock of the other owner was dropped: locked %v, err %v", locked, err)
	}
}

func TestServerLog(t *testing.T) {
	t.Parallel()
	t.Run("no file", func(t *testing.T) {
		t.Parallel()
		a := testApp(t)
		var out bytes.Buffer
		if err := a.serverLog(context.Background(), cli.IO{Out: &out, Err: io.Discard}, nil); err != nil {
			t.Fatal(err)
		}
		if out.Len() != 0 {
			t.Errorf("out = %q, want empty", &out)
		}
	})
	t.Run("file", func(t *testing.T) {
		t.Parallel()
		a := testApp(t)
		if err := a.p.Home().Ensure(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.p.Home().ServerLog(), []byte("hello log\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := a.serverLog(context.Background(), cli.IO{Out: &out, Err: io.Discard}, nil); err != nil {
			t.Fatal(err)
		}
		if out.String() != "hello log\n" {
			t.Errorf("out = %q", &out)
		}
	})
	t.Run("follow", func(t *testing.T) {
		t.Parallel()
		a := testApp(t)
		if err := a.p.Home().Ensure(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.p.Home().ServerLog(), []byte("one\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		out := &syncBuffer{}
		errc := make(chan error, 1)
		go func() {
			errc <- a.serverLog(ctx, cli.IO{Out: out, Err: io.Discard}, []string{"--follow"})
		}()
		waitUntil(t, 3*time.Second, "the first line", func() bool { return out.String() == "one\n" })
		f, err := os.OpenFile(a.p.Home().ServerLog(), os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("two\n"); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 3*time.Second, "the new line", func() bool { return out.String() == "one\ntwo\n" })
		cancel()
		select {
		case err := <-errc:
			if err != nil {
				t.Errorf("server log --follow: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("server log --follow does not end")
		}
	})
}

func TestServerStatusCLI(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"server", "status"}, getenv, cli.IO{Out: &out, Err: &errOut})
	want := "Hub      not running.\narbor or arbor serve --detach starts the hub.\n"
	if code != 0 || out.String() != want {
		t.Errorf("no hub: exit %d, out %q, err %q", code, &out, &errOut)
	}
	a := testAppFor(t, root, getenv)
	info, _ := startDetached(t, a)
	out.Reset()
	errOut.Reset()
	code = run(context.Background(), []string{"server", "status", "--json"}, getenv, cli.IO{Out: &out, Err: &errOut})
	if code != 0 {
		t.Fatalf("server status --json exit %d: %s", code, &errOut)
	}
	var st struct {
		Running  bool     `json:"running"`
		PID      int      `json:"pid"`
		URLs     []string `json:"urls"`
		LockFile string   `json:"lock_file"`
		LogFile  string   `json:"log_file"`
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("status json %q: %v", &out, err)
	}
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Running || st.PID != info.PID || len(st.URLs) == 0 || !strings.HasPrefix(st.URLs[0], "http://127.0.0.1:") ||
		st.LockFile != h.ServerLock() || st.LogFile != h.ServerLog() {
		t.Errorf("status = %+v, want running pid %d", st, info.PID)
	}
	var stopOut, stopErr bytes.Buffer
	if code := run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: &stopOut, Err: &stopErr}); code != 0 {
		t.Errorf("server stop exit %d: %s", code, &stopErr)
	}
}

func TestHubLock(t *testing.T) {
	t.Parallel()
	_, getenv := testEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		code   int
		errOut string
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			var out, errOut bytes.Buffer
			code := run(ctx, []string{"serve", "--port", "0", "--host", "127.0.0.1"}, getenv, cli.IO{Out: &out, Err: &errOut})
			results <- result{code: code, errOut: errOut.String()}
		}()
	}
	var loser result
	select {
	case loser = <-results:
	case <-time.After(5 * time.Second):
		t.Fatal("neither serve returned")
	}
	if loser.code != 4 {
		t.Fatalf("loser exit %d, want 4; err %q", loser.code, loser.errOut)
	}
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	var info home.ServerInfo
	waitUntil(t, 3*time.Second, "server.json", func() bool {
		got, err := h.ReadServerInfo()
		info = got
		return err == nil
	})
	want := fmt.Sprintf("A hub already runs: pid %d on %s. Use arbor open, or arbor server restart.", info.PID, info.URLs[0])
	if !strings.Contains(loser.errOut, want) {
		t.Errorf("loser stderr = %q, want %q", loser.errOut, want)
	}
	cancel()
	select {
	case winner := <-results:
		if winner.code != 0 {
			t.Errorf("winner exit %d: %q", winner.code, winner.errOut)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the winner does not stop")
	}
}

func TestHubIdle(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	if _, err := a.p.Config().Set("hub_idle", "200ms"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stderr := &syncBuffer{}
	errc := make(chan error, 1)
	go func() {
		errc <- a.serve(ctx, cli.IO{Out: io.Discard, Err: stderr}, []string{"--port", "0", "--host", "127.0.0.1"})
	}()
	waitURL(t, regexp.MustCompile(`on (http://127\.0\.0\.1:\d+)`), stderr)
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the idle hub does not stop")
	}
	if _, err := a.p.Home().ReadServerInfo(); !errors.Is(err, home.ErrNoServer) {
		t.Errorf("server.json = %v, want ErrNoServer", err)
	}
	if locked, err := a.p.Home().ServerLocked(); err != nil || locked {
		t.Errorf("lock after idle stop: locked %v, err %v", locked, err)
	}
}

func TestHubForwardsToWorker(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	arbHome, err := os.MkdirTemp("", "arb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(arbHome); err != nil {
			t.Log(err)
		}
	})
	getenv := func(k string) string {
		if k == "ARBOR_HOME" {
			return arbHome
		}
		return ""
	}
	a := testAppFor(t, root, getenv)
	var roots []string
	for _, name := range []string{"ws1", "ws2"} {
		dir := filepath.Join(root, name)
		repo := gittest.New(t, filepath.Join(dir, "repo"+name))
		repo.Write("a.go", "package a\n")
		repo.Commit("first")
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, real)
		if _, err := a.p.Workspaces().Add(context.Background(), real); err != nil {
			t.Fatal(err)
		}
	}
	url, stop := startServing(t, a, "--port", "0", "--host", "127.0.0.1")
	waitUntil(t, 3*time.Second, "the hub health", func() bool {
		resp, err := http.Get(url + "/v1/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		var h hub.Health
		return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&h) == nil && h.Kind == "hub"
	})
	for _, root := range roots {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url+"/v1/worktrees", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Arbor-Workspace", root)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var list struct {
			Root      string `json:"root"`
			Worktrees []struct {
				Path string `json:"path"`
			} `json:"worktrees"`
		}
		err = json.NewDecoder(resp.Body).Decode(&list)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("worktrees of %s: status %d, err %v", root, resp.StatusCode, err)
		}
		if list.Root != root || len(list.Worktrees) == 0 {
			t.Errorf("worktrees of %s = %+v", root, list)
		}
		for _, wt := range list.Worktrees {
			if !strings.HasPrefix(wt.Path, root+string(filepath.Separator)) {
				t.Errorf("worktree %s is outside %s", wt.Path, root)
			}
		}
	}
	var st struct {
		Running    bool `json:"running"`
		Workspaces []struct {
			Root   string `json:"root"`
			Worker string `json:"worker"`
			PID    int    `json:"pid"`
		} `json:"workspaces"`
	}
	waitUntil(t, 12*time.Second, "two running workers", func() bool {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), []string{"server", "status", "--json"}, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
			return false
		}
		st = struct {
			Running    bool `json:"running"`
			Workspaces []struct {
				Root   string `json:"root"`
				Worker string `json:"worker"`
				PID    int    `json:"pid"`
			} `json:"workspaces"`
		}{}
		if err := json.Unmarshal(out.Bytes(), &st); err != nil {
			return false
		}
		if !st.Running || len(st.Workspaces) != 2 {
			return false
		}
		for _, w := range st.Workspaces {
			if w.Worker != "running" || w.PID == 0 {
				return false
			}
		}
		return st.Workspaces[0].PID != st.Workspaces[1].PID
	})
	stop()
}

func TestWorkerCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	sockDir, err := os.MkdirTemp("", "arb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(sockDir); err != nil {
			t.Log(err)
		}
	})
	sock := filepath.Join(sockDir, "w.sock")
	arbHome, err := os.MkdirTemp("", "arb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(arbHome); err != nil {
			t.Log(err)
		}
	})
	cmd := exec.Command(os.Args[0], "worker", "--root", dir, "--socket", sock, "--depth", "2")
	cmd.Env = append(os.Environ(), "ARBOR_TEST_MAIN=1", "ARBOR_HOME="+arbHome)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
	var h hub.Health
	waitUntil(t, 5*time.Second, "the worker health", func() bool {
		resp, err := client.Get("http://worker/v1/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&h) == nil
	})
	if h.Kind != "worker" || h.Root != real {
		t.Errorf("health = %+v, want worker of %s", h, real)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("worker exit: %v; stderr %q", err, &stderr)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the worker does not end; stderr %q", &stderr)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, what string, ok func() bool) {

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

func startDetached(t *testing.T, a *app, args ...string) (home.ServerInfo, string) {

	t.Helper()

	stderr := &syncBuffer{}

	serveArgs := append([]string{"--port", "0", "--host", "127.0.0.1", "--detach"}, args...)

	if err := a.serve(context.Background(), cli.IO{Out: io.Discard, Err: stderr}, serveArgs); err != nil {

		t.Fatalf("serve --detach: %v", err)

	}

	m := regexp.MustCompile(`pid (\d+)`).FindStringSubmatch(stderr.String())

	if m == nil {

		t.Fatalf("no pid in %q", stderr)

	}

	pid, err := strconv.Atoi(m[1])

	if err != nil {

		t.Fatal(err)

	}

	t.Cleanup(func() {

		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {

			t.Log(err)

		}

	})

	if !strings.Contains(stderr.String(), "Arbor serves on http://127.0.0.1:") {

		t.Errorf("detach output = %q", stderr)

	}

	info, err := a.p.Home().ReadServerInfo()

	if err != nil {

		t.Fatal(err)

	}

	if info.PID != pid {

		t.Errorf("server.json pid = %d, want %d", info.PID, pid)

	}

	return info, stderr.String()

}

func startServing(t *testing.T, a *app, args ...string) (string, func()) {

	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	stderr := &syncBuffer{}

	errc := make(chan error, 1)

	go func() {

		errc <- a.serve(ctx, cli.IO{Out: io.Discard, Err: stderr}, args)

	}()

	url := waitURL(t, regexp.MustCompile(`on (http://127\.0\.0\.1:\d+)`), stderr)

	var once sync.Once

	stop := func() {

		once.Do(func() {

			cancel()

			select {

			case err := <-errc:

				if err != nil {

					t.Errorf("serve: %v", err)

				}

			case <-time.After(8 * time.Second):

				t.Errorf("serve does not stop")

			}

		})

	}

	t.Cleanup(stop)

	return url, stop

}
