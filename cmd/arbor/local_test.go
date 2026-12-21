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
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
)

func TestParseOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	colon := filepath.Join(dir, "x:3")
	if err := os.WriteFile(colon, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		args    []string
		want    openRequest
		wantErr bool
	}{
		{"default", nil, openRequest{Path: "."}, false},
		{"line", []string{"a.go:12"}, openRequest{Path: "a.go", Line: 12}, false},
		{"line range", []string{"a.go:12-20"}, openRequest{Path: "a.go", Line: 12, End: 20}, false},
		{"reversed range", []string{"a.go:20-12"}, openRequest{}, true},
		{"existing colon file", []string{colon}, openRequest{Path: colon}, false},
		{"at", []string{"--at", "main", "a.go"}, openRequest{Path: "a.go", At: "main"}, false},
		{"commit without path", []string{"--commit", "abc"}, openRequest{Path: ".", Commit: "abc"}, false},
		{"compare", []string{"--compare", "main...feature/x", "web"}, openRequest{Path: "web", Compare: "main...feature/x"}, false},
		{"compare without dots", []string{"--compare", "main"}, openRequest{}, true},
		{"bad flag", []string{"--port", "1"}, openRequest{}, true},
		{"two paths", []string{"a", "b"}, openRequest{}, true},
		{"flags after path", []string{"a.go", "--diff", "--print"}, openRequest{Path: "a.go", Diff: true, Print: true}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseOpen(tc.args, os.Stat)
			if tc.wantErr {
				if !errors.Is(err, cli.ErrUsage) {
					t.Fatalf("err = %v, want ErrUsage", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("parseOpen(%v) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

func TestOpenAddress(t *testing.T) {
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	repo := gittest.New(t, filepath.Join(root, "arbor"))
	var lines strings.Builder
	for range 300 {
		lines.WriteString("line\n")
	}
	repo.Write("cmd/arbor/local.go", lines.String())
	repo.Write("web/index.html", "<html>\n</html>\n")
	repo.Write("gone.go", "package main\n")
	repo.Write("my file.txt", "x\n")
	sha := repo.Commit("first")
	repo.Git("branch", "feature/path-urls")
	if err := os.Remove(filepath.Join(repo.Dir, "gone.go")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo.Dir)
	outside := gittest.New(t, filepath.Join(t.TempDir(), "other"))
	outside.Write("a.go", "package a\n")
	outside.Commit("first")

	info, _ := startDetached(t, a)
	origin := "http://127.0.0.1:" + strconv.Itoa(info.Port)
	repoSlash := filepath.ToSlash(repo.Dir)
	var opened []string
	a.browse = func(_ context.Context, u string) error { opened = append(opened, u); return nil }

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"line", []string{"cmd/arbor/local.go:272", "--print"}, origin + repoSlash + "/cmd/arbor/local.go#L272"},
		{"at range", []string{"cmd/arbor/local.go:272-290", "--at", "main", "--print"}, origin + repoSlash + "/-/blob/main/cmd/arbor/local.go#L272-L290"},
		{"commit old", []string{"cmd/arbor/local.go:268", "--commit", sha, "--old", "--print"}, origin + repoSlash + "/-/commit/" + sha + "/cmd/arbor/local.go#O268"},
		{"commit top", []string{"--commit", sha, "--print"}, origin + repoSlash + "/-/commit/" + sha},
		{"compare", []string{"web", "--compare", "main...feature/path-urls", "--print"}, origin + repoSlash + "/-/compare/main...feature/path-urls/web"},
		{"diff file", []string{"cmd/arbor/local.go", "--diff", "--print"}, origin + repoSlash + "/-/diff/cmd/arbor/local.go"},
		{"at deleted", []string{filepath.Join(repo.Dir, "gone.go"), "--at", "main", "--print"}, origin + repoSlash + "/-/blob/main/gone.go"},
		{"space in name", []string{"my file.txt", "--print"}, origin + repoSlash + "/my%20file.txt"},
		{"folder", []string{"cmd", "--print"}, origin + repoSlash + "/cmd"},
		{"outside worktree", []string{filepath.Join(outside.Dir, "a.go"), "--print"}, origin + filepath.ToSlash(outside.Dir) + "/a.go"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, code := openRun(a, tc.args...)
			if code != 0 || strings.TrimSpace(out) != tc.want {
				t.Errorf("exit %d, out %q, err %q, want %q", code, strings.TrimSpace(out), errOut, tc.want)
			}
		})
	}
	if len(opened) != 0 {
		t.Errorf("--print opened the browser: %v", opened)
	}
	lineURL := origin + repoSlash + "/cmd/arbor/local.go#L272"
	out, errOut, code := openRun(a, "cmd/arbor/local.go:272")
	if code != 0 || out != "Opens "+lineURL+"\n" || len(opened) != 1 || opened[0] != lineURL {
		t.Errorf("open: exit %d, out %q, err %q, opened %v", code, out, errOut, opened)
	}
	roots, err := a.p.Workspaces().Roots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range roots {
		if r == outside.Dir {
			found = true
		}
	}
	if !found {
		t.Errorf("workspaces = %v, want the folder of the outside worktree", roots)
	}
}

func TestLocalCommandHelp(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	openHelp := "Usage: arbor open [PATH[:LINE[-END]]] [--at REV | --commit SHA | --diff | --compare BASE...HEAD]\n" +
		"                  [--old] [--print] [--json]\n\n" +
		"Open a file, a line, a commit or a diff in the hub. Start the hub when no hub runs\n\n" +
		"Arguments:\n" +
		"  PATH                   file or folder, default the current folder. :LINE and :LINE-END mark lines\n" +
		"  --at                   show the file at this commit, branch or tag. Read-only\n" +
		"  --commit               show the change of the file in this commit. No PATH: the whole commit\n" +
		"  --diff                 show the changes of the file against its base\n" +
		"  --compare              show the diff between two refs, as BASE...HEAD\n" +
		"  --old                  the line is on the old side of the diff\n\n" +
		"Options:\n" +
		"  --print                print the address and do not open the browser\n" +
		"  --json                 print the target as JSON, the same as arbor resolve --json\n"
	serveHelp := "Usage: arbor serve [--port PORT] [--host HOST] [--open] [--detach]\n\n" +
		"Run the hub in the foreground. Stop it with Ctrl-C. arbor and arbor open start the hub for you\n\n" +
		"Arguments:\n" +
		"  --port                 port of the hub, default the config key port (7691)\n" +
		"  --host                 127.0.0.1, tailnet, or an address with token access. Default: 127.0.0.1\n" +
		"                         and the tailnet\n" +
		"  --open                 open the workspace list in the browser\n" +
		"  --detach               start the hub in the background and return when it answers\n"
	tests := []struct {
		name string
		want string
	}{
		{"open", openHelp},
		{"serve", serveHelp},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			io := cli.IO{Out: &out, Err: &errOut}
			code := cli.New(a.p.Registry(), a.local(io), io).Run(context.Background(), []string{tc.name, "--help"})
			if code != 0 || out.String() != tc.want || errOut.Len() != 0 {
				t.Errorf("exit %d\ngot:\n%s\nwant:\n%s\nerr: %s", code, &out, tc.want, &errOut)
			}
		})
	}
}

func TestOpenStartsHub(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	port := freePort(t)
	if _, err := a.p.Config().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	t.Cleanup(func() {
		run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: io.Discard, Err: io.Discard}) //nolint:errcheck // cleanup
	})
	file := filepath.Join(repo.Dir, "a.go")
	out, errOut, code := openRun(a, "--print", file)
	addr := strings.TrimSpace(out)
	if code != 0 || !strings.HasPrefix(addr, "http://127.0.0.1:"+strconv.Itoa(port)) || !strings.HasSuffix(addr, "/proj/a.go") {
		t.Fatalf("first open: exit %d, out %q, err %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "Arbor adds the workspace ") {
		t.Errorf("stderr misses the add line: %q", errOut)
	}
	if !strings.Contains(errOut, "Arbor starts the hub in the background (pid ") {
		t.Errorf("stderr misses the start line: %q", errOut)
	}
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	info, err := h.ReadServerInfo()
	if err != nil || info.Port != port || info.PID == 0 {
		t.Errorf("server.json = %+v, %v; want port %d", info, err, port)
	}
	out, errOut, code = openRun(a, "--print", file)
	if code != 0 || strings.TrimSpace(out) != addr || errOut != "" {
		t.Errorf("second open: exit %d, out %q, err %q; want address %q and no stderr", code, out, errOut, addr)
	}
	var stopOut, stopErr bytes.Buffer
	if code := run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: &stopOut, Err: &stopErr}); code != 0 {
		t.Errorf("server stop exit %d: %s", code, &stopErr)
	}
}

func TestStaleServerJSON(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	port := freePort(t)
	if _, err := a.p.Config().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	stale := home.ServerInfo{PID: 999999, Port: 1, Version: "0.0.1", Token: "tok"}
	if err := h.WriteServerInfo(stale); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	t.Cleanup(func() {
		run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: io.Discard, Err: io.Discard}) //nolint:errcheck // cleanup
	})
	out, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go"))
	if code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
	info, err := h.ReadServerInfo()
	if err != nil || info.PID == stale.PID || info.PID == 0 {
		t.Errorf("server.json = %+v, %v; want a new pid", info, err)
	}
}

func TestOpenRace(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	if _, err := h.NewConfigCache().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	file := filepath.Join(repo.Dir, "a.go")
	t.Cleanup(func() {
		run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: io.Discard, Err: io.Discard}) //nolint:errcheck // cleanup
	})
	type result struct {
		out, errOut string
		code        int
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			cmd := exec.Command(os.Args[0], "open", "--print", file)
			cmd.Dir = repo.Dir
			cmd.Env = append(os.Environ(), "ARBOR_TEST_MAIN=1", "ARBOR_HOME="+h.Dir())
			var out, errOut bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errOut
			err := cmd.Run()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				code = 1
			}
			results <- result{out: out.String(), errOut: errOut.String(), code: code}
		}()
	}
	first, second := <-results, <-results
	if first.code != 0 || second.code != 0 {
		t.Fatalf("open race: first exit %d err %q, second exit %d err %q", first.code, first.errOut, second.code, second.errOut)
	}
	if strings.TrimSpace(first.out) != strings.TrimSpace(second.out) {
		t.Errorf("addresses differ: %q and %q", first.out, second.out)
	}
	if want := "127.0.0.1:" + strconv.Itoa(port) + "/"; !strings.Contains(first.out, want) {
		t.Errorf("address %q does not use port %d", first.out, port)
	}
	info, err := h.ReadServerInfo()
	if err != nil || info.Port != port || info.PID == 0 {
		t.Errorf("server.json = %+v, %v; want port %d", info, err, port)
	}
	if st, err := h.ServerLocked(); err != nil || !st {
		t.Errorf("lock after race: %v, %v; want held", st, err)
	}
}

func TestOpenHubNoAnswer(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "ARBOR_TEST_LOCK=1", "ARBOR_HOME="+h.Dir(), "ARBOR_TEST_READY="+ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill() //nolint:errcheck // cleanup
		}
		_ = cmd.Wait() //nolint:errcheck // cleanup
	})
	waitUntil(t, 3*time.Second, "the lock helper", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	port := freePort(t)
	info := home.ServerInfo{PID: cmd.Process.Pid, Port: port, Version: "dev", Token: "tok"}
	if err := h.WriteServerInfo(info); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	a := testAppFor(t, root, getenv)
	_, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go"))
	want := fmt.Sprintf("The hub (pid %d) holds the lock but does not answer. Run arbor server restart.\n", cmd.Process.Pid)
	if code != 1 || errOut != want {
		t.Errorf("exit %d, err %q, want 1 and %q", code, errOut, want)
	}
}

func TestOpenVersionSkew(t *testing.T) {
	tests := []struct {
		name       string
		cliVersion string
		hubVersion string
		wantWarn   string
	}{
		{"newer hub", "0.3.1", "0.0.1", "The hub runs 0.0.1. This CLI is 0.3.1. Run arbor server restart to use 0.3.1.\n"},
		{"hub dev", "0.3.1", "dev", ""},
		{"cli dev", "dev", "0.0.1", ""},
		{"same version", "0.3.1", "0.3.1", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root, getenv := testEnv(t)
			h, err := home.New(getenv)
			if err != nil {
				t.Fatal(err)
			}
			repo := gittest.New(t, filepath.Join(root, "proj"))
			repo.Write("a.go", "package a\n")
			repo.Commit("first")
			if _, err := h.NewWorkspaces(nil).Add(context.Background(), root); err != nil {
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
			if err := lock.SetPID(os.Getpid()); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/health":
					_ = json.NewEncoder(w).Encode(map[string]any{"kind": "hub", "version": tc.hubVersion}) //nolint:errcheck // test response
				case "/v1/workspaces/add":
					_ = json.NewEncoder(w).Encode(map[string]any{"root": root, "added": false, "taken_in": []string{}}) //nolint:errcheck // test response
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.Atoi(u.Port())
			if err != nil {
				t.Fatal(err)
			}
			info := home.ServerInfo{PID: os.Getpid(), Port: port, Version: tc.hubVersion, Token: "tok", URLs: []string{srv.URL}}
			if err := h.WriteServerInfo(info); err != nil {
				t.Fatal(err)
			}
			old := version
			version = tc.cliVersion
			t.Cleanup(func() { version = old })
			a := testAppFor(t, root, getenv)
			out, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go"))
			if code != 0 || !strings.HasPrefix(strings.TrimSpace(out), srv.URL+"/") {
				t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
			}
			if errOut != tc.wantWarn {
				t.Errorf("stderr = %q, want %q", errOut, tc.wantWarn)
			}
		})
	}
}

func TestLegacyServer(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ops", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"root": repo.Dir}) //nolint:errcheck // test response
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.NewConfigCache().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("An Arbor 0.2 server serves %s on port %d.\nStop it (Ctrl-C in its terminal), then run arbor again.\n", repo.Dir, port)
	a := testAppFor(t, root, getenv)
	_, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go"))
	if code != 4 || errOut != want {
		t.Errorf("open: exit %d, err %q, want 4 and %q", code, errOut, want)
	}
	if resp, err := http.Get(srv.URL + "/v1/ops"); err != nil {
		t.Errorf("the legacy server does not answer after open: %v", err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("legacy ops status = %d", resp.StatusCode)
		}
	}
	var out, errServe bytes.Buffer
	code = run(context.Background(), []string{"serve", "--port", strconv.Itoa(port), "--host", "127.0.0.1"}, getenv, cli.IO{Out: &out, Err: &errServe})
	if code != 4 || errServe.String() != want {
		t.Errorf("serve: exit %d, err %q, want 4 and %q", code, &errServe, want)
	}
	if resp, err := http.Get(srv.URL + "/v1/ops"); err != nil {
		t.Errorf("the legacy server does not answer after serve: %v", err)
	} else {
		resp.Body.Close()
	}
}

func TestOpenPortBusy(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Log(err)
		}
	})
	port := ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	if _, err := h.NewConfigCache().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	a := testAppFor(t, root, getenv)
	_, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go"))
	want := fmt.Sprintf("Port %d is in use by another program. Set another port with arbor config set port %d.\n", port, port+1)
	if code != 4 || errOut != want {
		t.Errorf("exit %d, err %q, want 4 and %q", code, errOut, want)
	}
}

func TestOpenJSON(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	port := freePort(t)
	if _, err := a.p.Config().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n\n\n")
	repo.Commit("first")
	t.Cleanup(func() {
		run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: io.Discard, Err: io.Discard}) //nolint:errcheck // cleanup
	})
	opened := false
	a.browse = func(context.Context, string) error { opened = true; return nil }
	file := filepath.Join(repo.Dir, "a.go") + ":3"
	var out, errOut bytes.Buffer
	io := cli.IO{Out: &out, Err: &errOut}
	code := cli.New(a.p.Registry(), a.local(io), io).Run(context.Background(), []string{"open", "--json", file})
	if code != 0 {
		t.Fatalf("open --json exit %d: %s", code, &errOut)
	}
	var resOut, resErr bytes.Buffer
	if code := run(context.Background(), []string{"resolve", file, "--json"}, getenv, cli.IO{Out: &resOut, Err: &resErr}); code != 0 {
		t.Fatalf("resolve --json exit %d: %s", code, &resErr)
	}
	if out.String() != resOut.String() {
		t.Errorf("open --json differs from resolve --json:\nopen: %s\nresolve: %s", &out, &resOut)
	}
	if opened {
		t.Error("open --json opened the browser")
	}
}

func TestOpenUnknownRev(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	port := freePort(t)
	if _, err := a.p.Config().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	t.Cleanup(func() {
		run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: io.Discard, Err: io.Discard}) //nolint:errcheck // cleanup
	})
	_, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go")+":40", "--at", "nope")
	want := "nope is not a commit, a branch or a tag of " + repo.Dir + ".\n"
	if code != 3 || !strings.HasSuffix(errOut, want) {
		t.Errorf("exit %d, err %q, want 3 and suffix %q", code, errOut, want)
	}
}

func TestOpenBadFlags(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	port := freePort(t)
	if _, err := a.p.Config().Set("port", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	t.Cleanup(func() {
		run(context.Background(), []string{"server", "stop"}, getenv, cli.IO{Out: io.Discard, Err: io.Discard}) //nolint:errcheck // cleanup
	})
	file := filepath.Join(repo.Dir, "a.go")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"two views", []string{file, "--at", "main", "--diff"}, "Give only one of --at, --commit, --diff and --compare."},
		{"old alone", []string{file, "--old"}, "--old needs --commit, --diff or --compare."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, errOut, code := openRun(a, append([]string{"--print"}, tc.args...)...)
			if code != 1 || !strings.Contains(errOut, tc.want) {
				t.Errorf("exit %d, err %q, want 1 and %q", code, errOut, tc.want)
			}
		})
	}
}

func TestEnsureHubOwnerLine(t *testing.T) {
	root, getenv := testEnv(t)
	h, err := home.New(getenv)
	if err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	if _, err := h.NewWorkspaces(nil).Add(context.Background(), root); err != nil {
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
	if err := lock.SetPID(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"kind": "hub", "version": "0.3.0"}) //nolint:errcheck // test response
		case "/v1/workspaces/add":
			_ = json.NewEncoder(w).Encode(map[string]any{"root": root, "added": false, "taken_in": []string{}}) //nolint:errcheck // test response
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	info := home.ServerInfo{PID: os.Getpid(), Port: port, Version: "0.3.0", Owner: "oversire", Token: "tok", URLs: []string{srv.URL}}
	if err := h.WriteServerInfo(info); err != nil {
		t.Fatal(err)
	}
	old := version
	version = "0.3.1"
	t.Cleanup(func() { version = old })
	a := testAppFor(t, root, getenv)
	out, errOut, code := openRun(a, "--print", filepath.Join(repo.Dir, "a.go"))
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(out), srv.URL+"/") {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
	want := "The hub of oversire runs 0.3.0. This CLI is 0.3.1.\n"
	if errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
	if strings.Contains(errOut, "arbor server restart") {
		t.Errorf("stderr gives restart advice for the hub of another owner: %q", errOut)
	}
}

func runTestLock() {
	h, err := home.New(os.Getenv)
	if err != nil {
		os.Exit(2)
	}
	lock, err := h.LockServer()
	if err != nil {
		os.Exit(2)
	}
	if err := lock.SetPID(os.Getpid()); err != nil {
		os.Exit(2)
	}
	if ready := os.Getenv("ARBOR_TEST_READY"); ready != "" {
		if err := os.WriteFile(ready, []byte("ready"), 0o600); err != nil {
			os.Exit(2)
		}
	}
	select {}
}

// openRun runs `arbor open` with the app and gives stdout, stderr and the exit code.
func openRun(a *app, args ...string) (string, string, int) {
	var out, errOut bytes.Buffer
	io := cli.IO{Out: &out, Err: &errOut}
	code := cli.New(a.p.Registry(), a.local(io), io).Run(context.Background(), append([]string{"open"}, args...))
	return out.String(), errOut.String(), code
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
