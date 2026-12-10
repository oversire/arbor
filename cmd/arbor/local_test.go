package main

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/git/gittest"
)

func TestOpenLink(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	repo := gittest.New(t, filepath.Join(a.cfg.root, "proj"))
	repo.Write("cmd/main.go", "package main\n")
	repo.Write("my file.txt", "x\n")
	repo.Commit("first")
	outside := gittest.New(t, filepath.Join(t.TempDir(), "other"))
	outside.Write("a.go", "package a\n")
	outside.Commit("first")
	port := serveFor(t, a)
	base := "http://127.0.0.1:" + strconv.Itoa(port) + "/?"

	var opened []string
	a.browse = func(_ context.Context, u string) error { opened = append(opened, u); return nil }
	open := func(args ...string) (string, string, int) {
		var out, errOut bytes.Buffer
		cmd := cli.New(a.reg, a.local(cli.IO{Out: &out, Err: &errOut}), cli.IO{Out: &out, Err: &errOut})
		code := cmd.Run(context.Background(), append([]string{"open", "--port", strconv.Itoa(port)}, args...))
		return strings.TrimSpace(out.String()), errOut.String(), code
	}

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"file with line", []string{filepath.Join(repo.Dir, "cmd/main.go") + ":12", "--print"}, base + "wt=proj&f=cmd%2Fmain.go&kind=code#L12"},
		{"diff", []string{filepath.Join(repo.Dir, "cmd/main.go"), "--diff", "--print"}, base + "wt=proj&f=cmd%2Fmain.go&kind=diff"},
		{"space in name", []string{"--print", filepath.Join(repo.Dir, "my file.txt")}, base + "wt=proj&f=my+file.txt&kind=code"},
		{"folder", []string{filepath.Join(repo.Dir, "cmd"), "--print"}, base + "wt=proj&f=cmd&kind=code"},
		{"worktree top", []string{repo.Dir, "--print"}, base + "wt=proj&kind=code"},
		{"outside the root", []string{filepath.Join(outside.Dir, "a.go"), "--print"}, base + "wt=" + url.QueryEscape(outside.Dir) + "&f=a.go&kind=code"},
	}
	for _, tt := range tests {
		got, _, code := open(tt.args...)
		if code != 0 || got != tt.want {
			t.Errorf("%s: exit %d, link %q, want %q", tt.name, code, got, tt.want)
		}
	}
	if len(opened) != 0 {
		t.Errorf("--print opened the browser: %v", opened)
	}

	got, _, code := open(filepath.Join(repo.Dir, "cmd/main.go"))
	if code != 0 || len(opened) != 1 || opened[0] != got {
		t.Errorf("open: exit %d, opened %v, link %q", code, opened, got)
	}

	if _, _, code := open(filepath.Join(repo.Dir, "missing.go")); code != 3 {
		t.Errorf("missing path: exit %d, want 3", code)
	}
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "n.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, code := open(filepath.Join(plain, "n.txt")); code != 3 {
		t.Errorf("path outside a repo: exit %d, want 3", code)
	}
}

func TestOpenNoServer(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	repo := gittest.New(t, filepath.Join(a.cfg.root, "proj"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	var out, errOut bytes.Buffer
	io := cli.IO{Out: &out, Err: &errOut}
	code := cli.New(a.reg, a.local(io), io).Run(context.Background(), []string{"open", "--port", "1", filepath.Join(repo.Dir, "a.go")})
	if code != 0 || !strings.Contains(errOut.String(), "arbor serve") || !strings.Contains(out.String(), "f=a.go") {
		t.Errorf("exit %d, out %q, err %q", code, &out, &errOut)
	}
}

// serveFor starts a server for the app on a free port and gives the port.
func serveFor(t *testing.T, a *app) int {
	t.Helper()
	srv := api.New(a.reg, api.Options{Port: 0, Token: "t", Version: "dev"})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx) //nolint:errcheck // the test ends the server
	}()
	t.Cleanup(func() { cancel(); <-done })
	_, portText, _ := strings.Cut(srv.Addr(), ":")
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	return port
}
