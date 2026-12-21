package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/tailnet"
)

var update = flag.Bool("update", false, "rewrite web/src/api/ops.gen.ts")

const (
	defaultPort = 7691
	genPath     = "../../web/src/api/ops.gen.ts"
	readmePath  = "../../README.md"
	opsStart    = "<!-- ops:start -->"
	opsEnd      = "<!-- ops:end -->"
)

// syncBuffer is a bytes.Buffer that a test and a goroutine can use at the same time.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestMain(m *testing.M) {
	switch {
	case os.Getenv("ARBOR_TEST_LOCK") == "1":
		runTestLock()
	case os.Getenv("ARBOR_TEST_MAIN") == "1":
		main()
	default:
		os.Exit(m.Run())
	}
}

func TestShortForm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "scan"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := ops.NewRegistry()
	reg.Add(ops.Op{Name: "scan", Kind: ops.Read, Method: "GET", Path: "/v1/scan", Run: func(context.Context, ops.Input) (any, error) {
		return nil, nil
	}})
	c := cli.New(reg, nil, cli.IO{Out: io.Discard, Err: io.Discard})
	stat := func(p string) (os.FileInfo, error) { return os.Stat(filepath.Join(dir, p)) }
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"command wins", []string{"scan"}, []string{"scan"}},
		{"existing path", []string{"./scan"}, []string{"open", "./scan"}},
		{"path with line", []string{"README.md:12"}, []string{"open", "README.md:12"}},
		{"missing path", []string{"nope"}, []string{"nope"}},
		{"help", []string{"help"}, []string{"help"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := shortForm(c, tc.args, stat)
			if !slices.Equal(got, tc.want) {
				t.Errorf("shortForm(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestRunNoArgs(t *testing.T) {
	root, getenv := testEnv(t)
	a := testAppFor(t, root, getenv)
	startDetached(t, a)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	testHookOpenArgs = []string{"--print"}
	t.Cleanup(func() { testHookOpenArgs = nil })
	var out, errOut bytes.Buffer
	if code := run(context.Background(), nil, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	got := strings.TrimSpace(out.String())
	if !strings.HasSuffix(got, filepath.ToSlash(dir)) {
		t.Errorf("address %q does not end with %q", got, dir)
	}
}

func TestOpsParity(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	stdio := cli.IO{Out: io.Discard, Err: io.Discard}
	locals := a.local(stdio)
	commands := cli.New(a.reg, locals, stdio).Commands()
	routes := api.New(a.reg, api.Options{Port: defaultPort}).Routes()

	localNames := map[string]bool{}
	allowedLocals := []string{"serve", "open", "version", "server restart", "server log", "worker"}
	for _, l := range locals {
		localNames[l.Name] = true
		if !slices.Contains(allowedLocals, l.Name) {
			t.Errorf("local command %q is not allowed", l.Name)
		}
	}
	if slices.Contains(commands, "worker") {
		t.Error("worker is in the help list")
	}
	if op, ok := a.reg.Lookup("server stop"); !ok || !slices.Contains(routes, op.Method+" "+op.Path) {
		t.Errorf("server stop op = %+v, ok %v", op, ok)
	}
	opRoutes := map[string]bool{}
	for _, op := range a.reg.All() {
		route := op.Method + " " + op.Path
		opRoutes[route] = true
		if !slices.Contains(commands, op.Name) {
			t.Errorf("op %q has no command", op.Name)
		}
		if !slices.Contains(routes, route) {
			t.Errorf("op %q has no route %s", op.Name, route)
		}
		if localNames[op.Name] {
			t.Errorf("op %q is also a local command", op.Name)
		}
	}
	for _, r := range routes {
		if !opRoutes[r] {
			t.Errorf("route %s has no op", r)
		}
	}
	for _, c := range commands {
		if _, ok := a.reg.Lookup(c); !ok && !localNames[c] {
			t.Errorf("command %q is not an op and not local", c)
		}
	}
}

func TestOpsJSONSame(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--root", root, "ops", "--json"}, getenv, cli.IO{Out: &out, Err: &errOut})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	a, err := wire(config{root: root}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	srv := api.New(a.reg, api.Options{Port: defaultPort})
	req := httptest.NewRequest(http.MethodGet, "/v1/ops", nil)
	req.Host = "127.0.0.1:7691"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != out.String() {
		t.Errorf("API body differs from CLI output:\napi: %s\ncli: %s", rec.Body, &out)
	}
	if !strings.Contains(out.String(), `"root": "`+root+`"`) {
		t.Errorf("output has no root: %s", &out)
	}
}

func TestWorkspaceCLI(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	dir := filepath.Join(root, "a")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stdio := cli.IO{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	if code := run(context.Background(), []string{"workspace", "add", dir}, getenv, stdio); code != 0 {
		t.Fatalf("workspace add: exit %d, err %v", code, stdio.Err)
	}
	if code := run(context.Background(), []string{"workspace", "rm", filepath.Join(root, "other")}, getenv, stdio); code != 3 {
		t.Errorf("workspace rm of another path: exit %d, want 3", code)
	}
	var out bytes.Buffer
	if code := run(context.Background(), []string{"workspace", "ls", "--json"}, getenv, cli.IO{Out: &out, Err: io.Discard}); code != 0 {
		t.Fatalf("workspace ls: exit %d", code)
	}
	a, err := wire(config{root: root, depth: defaultDepth}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	srv := api.New(a.reg, api.Options{Port: defaultPort})
	req := httptest.NewRequest(http.MethodGet, "/v1/workspaces", nil)
	req.Host = "127.0.0.1:7691"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != out.String() {
		t.Errorf("API body differs from CLI output:\napi: %s\ncli: %s", rec.Body, &out)
	}
}

func TestOpsGenTS(t *testing.T) {
	a := testApp(t)
	got := a.reg.TypeScript()
	if *update {
		if err := os.WriteFile(genPath, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(genPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Error("web/src/api/ops.gen.ts is stale. Run: go test ./cmd/arbor -run TestOpsGenTS -update")
	}
}

func TestReadmeOps(t *testing.T) {
	a := testApp(t)
	want := opsTable(a)
	readme, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(readme)
	start := strings.Index(text, opsStart)
	end := strings.Index(text, opsEnd)
	if start < 0 || end < start {
		t.Fatalf("README.md needs %s and %s around the command table", opsStart, opsEnd)
	}
	from := start + len(opsStart) + 1
	if *update {
		text = text[:from] + "\n" + want + text[end:]
		if err := os.WriteFile(readmePath, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got := strings.TrimPrefix(text[from:end], "\n"); got != want {
		t.Errorf("the command table in README.md is stale. Run: go test ./cmd/arbor -run TestReadmeOps -update\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunVersion(t *testing.T) {
	t.Parallel()
	_, getenv := testEnv(t)
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"version"}, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 || out.String() != "dev\n" {
		t.Errorf("exit %d, out %q, err %q", code, &out, &errOut)
	}
}

func TestParseGlobal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, rest, err := parseGlobal([]string{"--root", root, "--depth", "2", "map", "outline", "--depth", "3"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.root != resolved || cfg.depth != 2 || strings.Join(rest, " ") != "map outline --depth 3" {
		t.Errorf("cfg = %+v, rest = %v", cfg, rest)
	}
	if cfg, _, _ := parseGlobal(nil); cfg.depth != defaultDepth || cfg.root == "" {
		t.Errorf("defaults = %+v", cfg)
	}
	if _, rest, err := parseGlobal([]string{"--help"}); err != nil || rest[0] != "help" {
		t.Errorf("--help: %v, %v", rest, err)
	}
	if _, _, err := parseGlobal([]string{"--root", filepath.Join(root, "missing")}); err == nil {
		t.Error("a missing root gives no error")
	}
	if _, _, err := parseGlobal([]string{"--bad"}); err == nil {
		t.Error("an unknown global flag gives no error")
	}
}

func TestRunErrors(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"--root", "/nonexistent-arbor"}, func(string) string { return "" }, cli.IO{Out: &out, Err: &errOut}); code != 1 {
		t.Errorf("exit %d", code)
	}
	if code := run(context.Background(), []string{"version"}, func(string) string { return "" }, cli.IO{Out: &out, Err: &errOut}); code != 1 || !strings.Contains(errOut.String(), "ARBOR_HOME") {
		t.Errorf("no home: exit %d, err %q", code, &errOut)
	}
}

func TestServe(t *testing.T) {
	t.Parallel()
	urlRe := regexp.MustCompile(`on (http://127\.0\.0\.1:\d+)`)
	a := testApp(t)
	var mu sync.Mutex
	var opened []string
	a.browse = func(_ context.Context, url string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, url)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stderr := &syncBuffer{}
	errc := make(chan error, 1)
	go func() { errc <- a.serve(ctx, cli.IO{Out: io.Discard, Err: stderr}, []string{"--port", "0", "--open"}) }()
	url := waitURL(t, urlRe, stderr)
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := http.Get(url + "/v1/health")
		if err == nil {
			var h struct{ Kind string }
			_ = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if resp.StatusCode == 200 && h.Kind == "hub" {
				break
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("health does not answer at %s", url)
		}
		time.Sleep(10 * time.Millisecond)
	}
	info, err := a.home.ReadServerInfo()
	if err != nil {
		t.Fatal(err)
	}
	if info.PID != os.Getpid() || info.Token == "" || info.Owner != "arbor" {
		t.Errorf("server.json = %+v", info)
	}
	if st, err := os.Stat(a.home.ServerJSON()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("server.json mode = %v, %v", st, err)
	}
	mu.Lock()
	if len(opened) != 1 || opened[0] != url+"/" {
		t.Errorf("opened = %v, want [%s/]", opened, url)
	}
	mu.Unlock()
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Errorf("serve ended with %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("serve does not stop")
	}
	if _, err := a.home.ReadServerInfo(); !errors.Is(err, home.ErrNoServer) {
		t.Errorf("server.json after serve = %v, want ErrNoServer", err)
	}
	if locked, err := a.home.ServerLocked(); err != nil || locked {
		t.Errorf("lock after serve: locked %v, err %v", locked, err)
	}
}

func TestServeHost(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	fake := &fakeTailnet{self: tailnet.Self{DNSName: "mbp.example.ts.net", Addrs: []netip.Addr{netip.MustParseAddr("100.64.0.1")}}}
	a.tailnet = fake
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &syncBuffer{}
	errc := make(chan error, 1)
	go func() {
		errc <- a.serve(ctx, cli.IO{Out: io.Discard, Err: stderr}, []string{"--port", "0", "--host", "127.0.0.1"})
	}()
	for i := 0; i < 200 && !strings.Contains(stderr.String(), "Arbor serves"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-errc; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if lines := strings.Count(stderr.String(), "Arbor serves"); lines != 1 || fake.count() != 0 {
		t.Errorf("--host 127.0.0.1: %d URL lines, %d tailnet reads: %q", lines, fake.count(), stderr)
	}

	down := testApp(t)
	err := down.serve(context.Background(), cli.IO{Out: io.Discard, Err: io.Discard}, []string{"--port", "0", "--host", "tailnet"})
	if !errors.Is(err, tailnet.ErrDown) {
		t.Errorf("--host tailnet with no tailnet: %v", err)
	}
	none := testApp(t)
	none.tailnet = &fakeTailnet{self: tailnet.Self{UserID: 1}}
	if err := none.serve(context.Background(), cli.IO{Out: io.Discard, Err: io.Discard}, []string{"--port", "0", "--host", "tailnet"}); err == nil {
		t.Error("--host tailnet with no address gives no error")
	}
}

func TestModeAndNames(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]hostMode{"": hostAuto, "127.0.0.1": hostLoopback, "localhost": hostLoopback, "::1": hostLoopback, "tailnet": hostTailnet, "0.0.0.0": hostToken, "192.168.1.5": hostToken} {
		if got := modeOf(host); got != want {
			t.Errorf("modeOf(%q) = %d, want %d", host, got, want)
		}
	}
	if got := tailnetNames("mbp.example.ts.net"); !slices.Equal(got, []string{"mbp.example.ts.net", "mbp"}) {
		t.Errorf("tailnetNames = %v", got)
	}
	if tailnetNames("") != nil {
		t.Error("tailnetNames of an empty name is not nil")
	}
}

func TestRebindSetting(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	fake := &fakeTailnet{err: tailnet.ErrDown}
	a.tailnet = fake
	srv := api.New(a.reg, api.Options{Port: 0, Token: "t"})
	if _, err := a.config.Set("serve_tailnet", "false"); err != nil {
		t.Fatal(err)
	}
	a.rebind(context.Background(), srv, false)
	if fake.count() != 0 {
		t.Error("serve_tailnet false still reads the tailnet")
	}
	a.rebind(context.Background(), srv, true)
	if fake.count() != 1 {
		t.Error("a forced rebind does not read the tailnet")
	}
	var out bytes.Buffer
	a.printURLs(&out, []string{"http://a:1", "http://b:1"}, []string{"http://a:1", "http://c:1"})
	want := "Arbor serves on http://c:1\nArbor closes the listener on http://b:1\n"
	if out.String() != want {
		t.Errorf("printURLs = %q, want %q", &out, want)
	}
}

func TestMapIndexSQL(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "db", "schema.sql"), []byte("CREATE TABLE t (id int);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	var out, errOut bytes.Buffer
	args := []string{"--root", root, "map", "index", repo, "--commit", "HEAD", "--json"}
	if code := run(context.Background(), args, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("exit %d, err %q", code, &errOut)
	}
	var res struct{ Path string }
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Path == "" {
		t.Fatalf("result %q: %v", &out, err)
	}
	b, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	var ix struct {
		Indexers []struct{ Lang, Analyzer string }
	}
	if err := json.Unmarshal(b, &ix); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(ix.Indexers, func(in struct{ Lang, Analyzer string }) bool { return in.Lang == "sql" })
	if i < 0 || (ix.Indexers[i].Analyzer != "none" && !strings.HasPrefix(ix.Indexers[i].Analyzer, "polyglot/")) {
		t.Errorf("indexers = %+v", ix.Indexers)
	}
}

// TestWireFrontends checks that wire gives the builder each front end. The builder is not on app, so the test
// indexes a repo with one file of each language and reads the indexers of the index.
func TestWireFrontends(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	repo := gittest.New(t, filepath.Join(root, "repo"))
	for p, body := range map[string]string{
		"a.go":                   "package a\n",
		"shop/dbt_project.yml":   "name: shop\nversion: '1.0'\nprofile: shop\nmodel-paths: [models]\n",
		"shop/models/orders.sql": "select 1 as id\n",
		"db/schema.sql":          "CREATE TABLE t (id int);\n",
		"web/app.js":             "export function f() {}\n",
		"tools/run.py":           "def f():\n    return 1\n",
		"web/public/index.html":  "<title>App</title>\n<script>function g() {}</script>\n",
	} {
		repo.Write(p, body)
	}
	repo.Commit("init")
	var out, errOut bytes.Buffer
	args := []string{"--root", root, "map", "index", repo.Dir, "--commit", "HEAD", "--json"}
	if code := run(context.Background(), args, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("exit %d, err %q", code, &errOut)
	}
	var res struct{ Path string }
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Path == "" {
		t.Fatalf("result %q: %v", &out, err)
	}
	b, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	var ix struct{ Indexers []struct{ Lang string } }
	if err := json.Unmarshal(b, &ix); err != nil {
		t.Fatal(err)
	}
	var langs []string
	for _, in := range ix.Indexers {
		langs = append(langs, in.Lang)
	}
	if want := []string{"dbt", "go", "html", "js", "py", "sql"}; !slices.Equal(langs, want) {
		t.Errorf("indexers = %q, want %q", langs, want)
	}
}

func TestMapBuiltPublishes(t *testing.T) {
	t.Parallel()
	a := testApp(t)
	t.Cleanup(a.close)
	repo := gittest.New(t, filepath.Join(a.cfg.root, "repo"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wt, err := a.scan.Resolve(ctx, repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	ch := a.hub.Subscribe(ctx, []string{wt.ID})
	if ev := <-ch; ev.Kind != events.KindHello {
		t.Fatalf("first event = %+v", ev)
	}
	a.mapBuilt(ctx, t.TempDir())
	a.mapBuilt(ctx, repo.Dir)
	select {
	case ev := <-ch:
		if ev.Kind != "map.indexed" || ev.Worktree != wt.ID {
			t.Errorf("event = %+v, want map.indexed of %s", ev, wt.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	select {
	case ev := <-ch:
		t.Errorf("an unknown folder must publish nothing, got %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}
}

// TestNoGrammarRegistry checks that the binary links only the grammars that it uses, not the registry of all grammars.
func TestNoGrammarRegistry(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "github.com/odvcencio/gotreesitter/grammars"
	allowed := []string{"javascript", "typescript", "tsx", "python", "runtime", "grammar_blobs", "internal/pythonruntime"}
	linked := map[string]bool{}
	for p := range strings.SplitSeq(string(out), "\n") {
		if p == prefix {
			t.Errorf("the binary links the grammar registry %s", p)
		}
		if rest, ok := strings.CutPrefix(p, prefix+"/"); ok {
			linked[rest] = true
			if !slices.Contains(allowed, rest) {
				t.Errorf("the binary links the grammar %s", p)
			}
		}
	}
	for _, g := range allowed[:4] {
		if !linked[g] {
			t.Errorf("the binary does not link the grammar %s", g)
		}
	}
}

// opsTable renders one row for each op: command, route, kind and summary.
// TestScanFailOnExit checks that a finding at --fail-on gives exit 5, in the text and the JSON output.
func TestScanFailOnExit(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	scanRepo(t, root)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--root", root, "scan", "solo", "--fail-on", "high"}, "exit 5 (--fail-on high)"},
		{[]string{"--root", root, "scan", "solo", "--fail-on", "high", "--json"}, `"failed": true`},
	} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), tc.args, getenv, cli.IO{Out: &out, Err: &errOut}); code != 5 {
			t.Errorf("%v: exit %d, err %q", tc.args, code, &errOut)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: output misses %q:\n%s", tc.args, tc.want, &out)
		}
	}
}

// TestScanHTTP200 checks that the API gives findings as a result with 200, not as an error.
func TestScanHTTP200(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	scanRepo(t, root)
	a, err := wire(config{root: root, depth: defaultDepth}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)
	srv := api.New(a.reg, api.Options{Port: defaultPort})
	req := httptest.NewRequest(http.MethodGet, "/v1/scan?worktree=solo&fail_on=high", nil)
	req.Host = "127.0.0.1:7691"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"failed": true`) {
		t.Errorf("status %d, body %s", rec.Code, rec.Body)
	}
}

func TestResolveExit(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(base, "home")
	ws := filepath.Join(base, "W")
	if err := os.MkdirAll(filepath.Join(userHome, "Downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userHome, "Downloads", "x.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := gittest.New(t, filepath.Join(ws, "arbor"))
	repo.Write("cmd/arbor/local.go", "package main\n")
	repo.Commit("first")
	vars := map[string]string{"ARBOR_HOME": filepath.Join(base, "arbor"), "HOME": userHome}
	getenv := func(k string) string { return vars[k] }

	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--root", ws, "resolve", "/~/Downloads/x.md"}, getenv, cli.IO{Out: &out, Err: &errOut})
	wantMsg := "~/Downloads/x.md is not in a workspace. Add it with arbor workspace add ~/Downloads.\n"
	if code != 3 || errOut.String() != wantMsg {
		t.Errorf("exit %d, stderr %q, want 3 and %q", code, &errOut, wantMsg)
	}

	stdio := cli.IO{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	if code := run(context.Background(), []string{"--root", ws, "workspace", "add", ws}, getenv, stdio); code != 0 {
		t.Fatalf("workspace add: exit %d: %v", code, stdio.Err)
	}
	out.Reset()
	errOut.Reset()
	file := filepath.Join(ws, "arbor", "cmd", "arbor", "local.go")
	if code := run(context.Background(), []string{"--root", ws, "resolve", file + ":272", "--json"}, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("resolve: exit %d: %s", code, &errOut)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, &out)
	}
	want := map[string]bool{"workspace": true, "worktree": true, "view": true, "file": true, "line": true, "url": true}
	for key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("missing key %s in %s", key, &out)
		}
	}
	if u, _ := got["url"].(string); !strings.HasPrefix(u, "http://127.0.0.1:7691/") {
		t.Errorf("url = %v", got["url"])
	}
	if r, _ := got["redirect"].(string); !strings.HasSuffix(r, "/cmd/arbor/local.go#L272") {
		t.Errorf("redirect = %v", got["redirect"])
	}
	if got["line"] != float64(272) || got["worktree"] != "arbor" || got["view"] != "code" {
		t.Errorf("got = %s", &out)
	}
}

func TestChangesCLI(t *testing.T) {
	t.Parallel()
	root, getenv := testEnv(t)
	cliRepo := gittest.New(t, filepath.Join(root, "cli"))
	cliRepo.Write("a.txt", "a\n")
	cliRepo.Commit("first")
	t1 := cliRepo.Worktree(filepath.Join(root, ".wt", "t1", "cli"), "t1")
	t1.Write("c.txt", "c\n")
	t1.Commit("add c")
	cliRepo.Worktree(filepath.Join(root, ".wt", "t2", "cli"), "t2")
	app := gittest.New(t, filepath.Join(root, "app"))
	app.Write("a.txt", "a\n")
	app.Commit("first")
	app.Git("checkout", "-q", "-b", "dev")
	app.Write("dev.txt", "d\n")
	app.Commit("on dev")
	app.Worktree(filepath.Join(root, ".wt", "t1", "app"), "t1app")

	ctx := context.Background()
	var out, errOut bytes.Buffer
	args := []string{"--root", root, "changes", root, "--part", ".wt/t1", "--part", ".wt/t2", "--base", "checkout", "--json"}
	if code := run(ctx, args, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("exit %d, err %q", code, &errOut)
	}
	a, err := wire(config{root: root, depth: defaultDepth}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)
	op, ok := a.reg.Lookup("changes")
	if !ok {
		t.Fatal("the changes op is missing")
	}
	in, err := op.Input(map[string]any{"path": root, "part": []string{".wt/t1", ".wt/t2"}, "base": "checkout"}, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := op.Run(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	if err := ops.Encode(&want, res); err != nil {
		t.Fatal(err)
	}
	if out.String() != want.String() {
		t.Errorf("CLI JSON differs from the op:\ncli: %s\nop: %s", &out, &want)
	}

	// A relative PATH becomes absolute.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(cwd, root)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"--root", root, "changes", rel, "--part", ".wt/t1", "--base", "checkout", "--json"}, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("relative path: exit %d, err %q", code, &errOut)
	}
	var got struct{ Folder string }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Folder != root {
		t.Errorf("folder = %q, want %q", got.Folder, root)
	}

	// A diff with base checkout uses the branch of the main checkout.
	out.Reset()
	errOut.Reset()
	wtPath := filepath.Join(root, ".wt", "t1", "app")
	if code := run(ctx, []string{"--root", root, "diff", wtPath, "--base", "checkout", "--json"}, getenv, cli.IO{Out: &out, Err: &errOut}); code != 0 {
		t.Fatalf("diff: exit %d, err %q", code, &errOut)
	}
	var diff struct {
		Base struct{ Ref string }
	}
	if err := json.Unmarshal(out.Bytes(), &diff); err != nil {
		t.Fatal(err)
	}
	if diff.Base.Ref != "dev" {
		t.Errorf("diff base = %q, want dev", diff.Base.Ref)
	}
}

func opsTable(a *app) string {
	var b strings.Builder
	b.WriteString("| Command | Route | Kind | Summary |\n| --- | --- | --- | --- |\n")
	for _, op := range a.reg.All() {
		fmt.Fprintf(&b, "| `arbor %s` | `%s %s` | %s | %s |\n", op.Name, op.Method, op.Path, op.Kind, op.Summary)
	}
	return b.String()
}

func testEnv(t *testing.T) (root string, getenv func(string) string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"ARBOR_HOME": t.TempDir()}
	return root, func(k string) string { return vars[k] }
}

func testApp(t *testing.T) *app {
	t.Helper()
	root, getenv := testEnv(t)
	return testAppFor(t, root, getenv)
}

func testAppFor(t *testing.T, root string, getenv func(string) string) *app {
	t.Helper()
	a, err := wire(config{root: root, depth: defaultDepth}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.reg.Err(); err != nil {
		t.Fatal(err)
	}
	a.tailnet = &fakeTailnet{err: tailnet.ErrDown}
	a.spawnEnv = []string{"ARBOR_TEST_MAIN=1"}
	return a
}

func waitURL(t *testing.T, re *regexp.Regexp, stderr *syncBuffer) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(stderr.String()); m != nil {
			return m[1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no URL in output: %q", stderr)
	return ""
}

// fakeTailnet gives a fixed Self and counts the calls. No peer is own.
type fakeTailnet struct {
	mu    sync.Mutex
	self  tailnet.Self
	err   error
	calls int
}

func (f *fakeTailnet) Self(context.Context) (tailnet.Self, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.self, f.err
}

func (f *fakeTailnet) Own(context.Context, netip.Addr) (bool, error) {
	return false, nil
}

func (f *fakeTailnet) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// scanRepo makes a repo "solo" with an exec call in a loop: one high finding.
func scanRepo(t *testing.T, root string) {
	t.Helper()
	repo := gittest.New(t, filepath.Join(root, "solo"))
	repo.Write("go.mod", "module example.com/m\n\ngo 1.26\n")
	repo.Write("a/a.go", "package a\n\nimport \"os/exec\"\n\n// Run packs each file.\nfunc Run(xs []string) {\n\tfor _, x := range xs {\n\t\texec.Command(\"tar\", x).Run()\n\t}\n}\n")
	repo.Commit("first")
}
