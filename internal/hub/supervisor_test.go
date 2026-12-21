package hub

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
)

func TestMain(m *testing.M) {
	switch {
	case os.Getenv("ARBOR_HUB_FAKE") != "":
		runFakeWorker()
		os.Exit(0)
	case os.Getenv("ARBOR_HUB_HELPER") != "":
		runHubHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestSupervisorLazyStart(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	conf := h.NewConfigCache()
	record := filepath.Join(t.TempDir(), "record")
	root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
	sup := newTestSupervisor(t, h, conf, "serve", "ARBOR_HUB_FAKE_RECORD="+record, "ARBOR_HUB_FAKE_MARK=1")
	if _, err := sup.ws.Add(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if ws := sup.Workers(); len(ws) != 1 || ws[0].Worker != StateStopped || ws[0].PID != 0 {
		t.Fatalf("workers before Acquire = %+v", ws)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a worker started before Acquire: %v", err)
	}
	runSupervisor(t, sup)
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, release, err := sup.Acquire(context.Background(), root)
			if err != nil {
				errs <- err
				return
			}
			release()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Acquire: %v", err)
	}
	records := readRecords(t, record)
	if len(records) != 1 {
		t.Fatalf("starts = %d, want 1", len(records))
	}
	rec := records[0]
	if rec["root"] != root || rec["depth"] != float64(2) {
		t.Errorf("record = %v", rec)
	}
	wantSocket, err := h.Socket(root)
	if err != nil {
		t.Fatal(err)
	}
	if rec["socket"] != wantSocket || rec["arbor_home"] != h.Dir() || rec["mark"] != "1" {
		t.Errorf("record env/socket = %v, want socket %s and arbor_home %s", rec, wantSocket, h.Dir())
	}
	args, _ := rec["args"].([]any)
	var gotArgs []string
	for _, a := range args {
		gotArgs = append(gotArgs, a.(string))
	}
	wantArgs := []string{"--root", root, "--socket", wantSocket, "--depth", "2"}
	if len(gotArgs) < len(wantArgs) || strings.Join(gotArgs[len(gotArgs)-len(wantArgs):], "|") != strings.Join(wantArgs, "|") {
		t.Errorf("args = %v, want tail %v", gotArgs, wantArgs)
	}
	ws := sup.Workers()
	if len(ws) != 1 || ws[0].Worker != StateRunning || ws[0].PID == 0 {
		t.Errorf("workers after Acquire = %+v", ws)
	}
}

func TestWorkerRestart(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	conf := h.NewConfigCache()
	root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
	sup := newTestSupervisor(t, h, conf, "serve")
	if _, err := sup.ws.Add(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	runSupervisor(t, sup)
	rt, release, err := sup.Acquire(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	release()
	first := sup.Workers()[0]
	if first.PID == 0 || first.Worker != StateRunning {
		t.Fatalf("first worker = %+v", first)
	}
	if err := syscall.Kill(first.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "crashed state", func() bool {
		return sup.Workers()[0].Worker == StateCrashed
	})
	rt2, release2, err := sup.Acquire(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	second := sup.Workers()[0]
	if second.PID == first.PID || second.Worker != StateRunning || second.PID == 0 {
		t.Errorf("second worker = %+v, first pid %d", second, first.PID)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://worker/v1/echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		t.Fatalf("first transport: %v", err)
	}
	resp.Body.Close()
	resp, err = (&http.Client{Transport: rt2}).Do(req)
	if err != nil {
		t.Fatalf("second transport: %v", err)
	}
	resp.Body.Close()
}

func TestCrashLoop(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	conf := h.NewConfigCache()
	root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
	sup := newTestSupervisor(t, h, conf, "crash")
	if _, err := sup.ws.Add(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		_, _, err := sup.Acquire(context.Background(), root)
		if err == nil {
			t.Fatalf("start %d gave no error", i)
		}
		if errors.Is(err, ErrCrashLoop) {
			t.Fatalf("start %d gave ErrCrashLoop already", i)
		}
	}
	_, _, err := sup.Acquire(context.Background(), root)
	if !errors.Is(err, ErrCrashLoop) {
		t.Errorf("third start error = %v, want ErrCrashLoop", err)
	}
}

func TestStartTimeout(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	conf := h.NewConfigCache()
	record := filepath.Join(t.TempDir(), "record")
	root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
	sup := NewSupervisor(h, h.NewWorkspaces(nil), conf, Options{
		Worker: []string{os.Args[0]}, Env: []string{"ARBOR_HUB_FAKE=slow", "ARBOR_HUB_FAKE_RECORD=" + record},
		Depth: 2, StartTimeout: 50 * time.Millisecond, Tick: 20 * time.Millisecond,
	})
	if _, err := sup.ws.Add(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	_, _, err := sup.Acquire(context.Background(), root)
	if !errors.Is(err, ErrStartTimeout) {
		t.Fatalf("Acquire error = %v, want ErrStartTimeout", err)
	}
	records := readRecords(t, record)
	pid := int(records[0]["pid"].(float64))
	waitFor(t, 2*time.Second, "the process to stop", func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
	if ws := sup.Workers(); len(ws) != 1 || ws[0].Worker != StateStopped {
		t.Errorf("workers = %+v, want stopped", ws)
	}
}

func TestWorkerIdleStop(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		idle      string
		holdPage  bool
		wantStops bool
	}{
		{"idle stops", "50ms", false, true},
		{"open page keeps", "50ms", true, false},
		{"never", "0", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := shortHome(t)
			conf := h.NewConfigCache()
			if _, err := conf.Set("worker_idle", tc.idle); err != nil {
				t.Fatal(err)
			}
			root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
			sup := newTestSupervisor(t, h, conf, "serve")
			if _, err := sup.ws.Add(context.Background(), root); err != nil {
				t.Fatal(err)
			}
			runSupervisor(t, sup)
			_, release, err := sup.Acquire(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if tc.holdPage {
				unpage := sup.OpenPage(root)
				defer unpage()
			}
			if tc.wantStops {
				waitFor(t, 3*time.Second, "the idle worker to stop", func() bool {
					return sup.Workers()[0].Worker == StateStopped && sup.Workers()[0].PID == 0
				})
				return
			}
			time.Sleep(150 * time.Millisecond)
			if got := sup.Workers()[0].Worker; got != StateRunning {
				t.Errorf("worker = %s, want running", got)
			}
		})
	}
}

func TestReconcileRemove(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	conf := h.NewConfigCache()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := makeDir(t, filepath.Join(base, "a"))
	p := makeDir(t, filepath.Join(base, "p"))
	b := makeDir(t, filepath.Join(p, "b"))
	sup := newTestSupervisor(t, h, conf, "serve")
	if _, err := sup.ws.Add(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if _, err := sup.ws.Add(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	runSupervisor(t, sup)
	for _, root := range []string{a, b} {
		_, release, err := sup.Acquire(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	var pidA, pidB int
	for _, w := range sup.Workers() {
		if w.Root == a {
			pidA = w.PID
		}
		if w.Root == b {
			pidB = w.PID
		}
	}
	if pidA == 0 || pidB == 0 {
		t.Fatalf("workers did not start: %+v", sup.Workers())
	}
	if _, err := sup.ws.Remove(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "worker A to stop", func() bool {
		return errors.Is(syscall.Kill(pidA, 0), syscall.ESRCH)
	})
	if _, err := sup.ws.Add(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "worker B to stop", func() bool {
		return errors.Is(syscall.Kill(pidB, 0), syscall.ESRCH)
	})
	if ws := sup.Workers(); len(ws) != 1 || ws[0].Root != p || ws[0].Worker != StateStopped {
		t.Errorf("workers after reconcile = %+v", ws)
	}
}

func TestSupervisorStop(t *testing.T) {
	t.Parallel()
	t.Run("all workers end", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		conf := h.NewConfigCache()
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		a := makeDir(t, filepath.Join(base, "a"))
		b := makeDir(t, filepath.Join(base, "b"))
		sup := newTestSupervisor(t, h, conf, "serve")
		for _, root := range []string{a, b} {
			if _, err := sup.ws.Add(context.Background(), root); err != nil {
				t.Fatal(err)
			}
		}
		stop := runSupervisor(t, sup)
		for _, root := range []string{a, b} {
			_, release, err := sup.Acquire(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			release()
		}
		pids := []int{}
		for _, w := range sup.Workers() {
			pids = append(pids, w.PID)
		}
		stop()
		for _, pid := range pids {
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("pid %d still runs: %v", pid, err)
			}
		}
	})
	t.Run("ignores SIGTERM", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		conf := h.NewConfigCache()
		root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
		sup := newTestSupervisor(t, h, conf, "serve", "ARBOR_HUB_FAKE_IGNORE_TERM=1")
		if _, err := sup.ws.Add(context.Background(), root); err != nil {
			t.Fatal(err)
		}
		stop := runSupervisor(t, sup)
		_, release, err := sup.Acquire(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		release()
		pid := sup.Workers()[0].PID
		if pid == 0 {
			t.Fatal("no worker pid")
		}
		start := time.Now()
		stop()
		if elapsed := time.Since(start); elapsed < stopGrace {
			t.Errorf("stop took %v, want at least %v", elapsed, stopGrace)
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("pid %d still runs: %v", pid, err)
		}
	})
}

func TestSupervisorCounts(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	conf := h.NewConfigCache()
	root := makeDir(t, filepath.Join(t.TempDir(), "ws"))
	sup := newTestSupervisor(t, h, conf, "serve")
	if _, err := sup.ws.Add(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	runSupervisor(t, sup)
	_, release, err := sup.Acquire(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	release()
	waitFor(t, 3*time.Second, "the workspace counts", func() bool {
		list := sup.ws.List()
		return len(list) == 1 && list[0].Repos == 2 && list[0].Worktrees == 3
	})
}

func runFakeWorker() {

	mode := os.Getenv("ARBOR_HUB_FAKE")

	fs := flag.NewFlagSet("fake-worker", flag.ContinueOnError)

	root := fs.String("root", "", "")

	socket := fs.String("socket", "", "")

	depth := fs.Int("depth", 0, "")

	if err := fs.Parse(os.Args[1:]); err != nil {

		os.Exit(2)

	}

	if rec := os.Getenv("ARBOR_HUB_FAKE_RECORD"); rec != "" {

		data, err := json.Marshal(map[string]any{

			"args": os.Args, "root": *root, "socket": *socket, "depth": *depth,

			"arbor_home": os.Getenv("ARBOR_HOME"), "mark": os.Getenv("ARBOR_HUB_FAKE_MARK"),

			"pid": os.Getpid(),
		})

		if err != nil {

			os.Exit(2)

		}

		f, err := os.OpenFile(rec, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)

		if err != nil {

			os.Exit(2)

		}

		if _, err := f.Write(append(data, '\n')); err != nil {

			os.Exit(2)

		}

		if err := f.Close(); err != nil {

			os.Exit(2)

		}

	}

	switch mode {

	case "crash":

		os.Exit(1)

	case "slow":

		for {

			time.Sleep(time.Hour)

		}

	case "serve":

		if os.Getenv("ARBOR_HUB_FAKE_IGNORE_TERM") != "" {

			signal.Ignore(syscall.SIGTERM)

		}

		_ = os.Remove(*socket)

		ln, err := net.Listen("unix", *socket)

		if err != nil {

			os.Exit(2)

		}

		if err := os.Chmod(*socket, 0o600); err != nil {

			os.Exit(2)

		}

		mux := http.NewServeMux()

		mux.HandleFunc("/v1/health", func(w http.ResponseWriter, _ *http.Request) {

			w.Header().Set("Content-Type", "application/json")

			_ = json.NewEncoder(w).Encode(Health{

				Kind: "worker", Version: "fake", PID: os.Getpid(), StartedAt: time.Now().UTC(),

				Root: *root, State: StateRunning, Repos: 2, Worktrees: 3,
			})

		})

		mux.HandleFunc("/v1/echo", func(w http.ResponseWriter, r *http.Request) {

			w.Header().Set("Content-Type", "application/json")

			_ = json.NewEncoder(w).Encode(map[string]string{"root": *root, "path": r.URL.RawQuery, "depth": strconv.Itoa(*depth)})

		})

		srv := &http.Server{Handler: mux}

		go func() { _ = srv.Serve(ln) }()

		if os.Getenv("ARBOR_HUB_FAKE_IGNORE_TERM") != "" {

			for {

				time.Sleep(time.Hour)

			}

		}

		buf := make([]byte, 64)

		for {

			if _, err := os.Stdin.Read(buf); err != nil {

				break

			}

		}

		_ = srv.Close()

		os.Exit(0)

	default:

		os.Exit(2)

	}

}

func runHubHelper() {

	h, err := home.New(os.Getenv)

	if err != nil {

		os.Exit(2)

	}

	ready := os.Getenv("ARBOR_HELPER_READY")

	switch os.Getenv("ARBOR_HUB_HELPER") {

	case "lock":

		lock, err := h.LockServer()

		if err != nil {

			os.Exit(2)

		}

		if err := lock.SetPID(os.Getpid()); err != nil {

			os.Exit(2)

		}

		if ready != "" {

			_ = os.WriteFile(ready, []byte("ready"), 0o600)

		}

		for {

			time.Sleep(time.Hour)

		}

	case "hub":

		lock, err := h.LockServer()

		if err != nil {

			os.Exit(2)

		}

		if err := lock.SetPID(os.Getpid()); err != nil {

			os.Exit(2)

		}

		ln, err := net.Listen("tcp", "127.0.0.1:0")

		if err != nil {

			os.Exit(2)

		}

		port := ln.Addr().(*net.TCPAddr).Port

		const token = "tok"

		info := home.ServerInfo{

			PID: os.Getpid(), Port: port, Version: "test", StartedAt: time.Now().UTC(),

			URLs: []string{"http://127.0.0.1:" + strconv.Itoa(port)}, Owner: "arbor", Token: token,
		}

		if err := h.WriteServerInfo(info); err != nil {

			os.Exit(2)

		}

		sigFile := os.Getenv("ARBOR_HELPER_SIGNAL")

		sig := make(chan os.Signal, 1)

		signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)

		go func() {

			<-sig

			if sigFile != "" {

				_ = os.WriteFile(sigFile, []byte("signal"), 0o600)

			}

			os.Exit(1)

		}()

		stopCh := make(chan struct{})

		var once sync.Once

		mux := http.NewServeMux()

		mux.HandleFunc("/v1/server/stop", func(w http.ResponseWriter, r *http.Request) {

			if r.Method != http.MethodPost || r.Header.Get("X-Arbor-Token") != token {

				w.WriteHeader(http.StatusForbidden)

				return

			}

			w.Header().Set("Content-Type", "application/json")

			_, _ = w.Write([]byte(`{"pid":` + strconv.Itoa(os.Getpid()) + `,"workers":2}`))

			once.Do(func() { close(stopCh) })

		})

		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

		go func() { _ = srv.Serve(ln) }()

		if ready != "" {

			_ = os.WriteFile(ready, []byte("ready"), 0o600)

		}

		<-stopCh

		time.Sleep(30 * time.Millisecond)

		_ = srv.Close()

		if err := lock.Unlock(); err != nil {

			os.Exit(2)

		}

		if free := os.Getenv("ARBOR_HELPER_FREE"); free != "" {

			_ = os.WriteFile(free, []byte("free"), 0o600)

		}

		os.Exit(0)

	default:

		os.Exit(2)

	}

}

func shortHome(t *testing.T) home.Home {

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

	h, err := home.New(func(k string) string {

		if k == "ARBOR_HOME" {

			return dir

		}

		return ""

	})

	if err != nil {

		t.Fatal(err)

	}

	return h

}

func makeDir(t *testing.T, path string) string {

	t.Helper()

	if err := os.MkdirAll(path, 0o755); err != nil {

		t.Fatal(err)

	}

	real, err := filepath.EvalSymlinks(path)

	if err != nil {

		t.Fatal(err)

	}

	return real

}

func newTestSupervisor(t *testing.T, h home.Home, conf *home.ConfigCache, mode string, extra ...string) *Supervisor {

	t.Helper()

	ws := h.NewWorkspaces(nil)

	env := append([]string{"ARBOR_HUB_FAKE=" + mode}, extra...)

	return NewSupervisor(h, ws, conf, Options{

		Worker: []string{os.Args[0]}, Env: env, Depth: 2, Tick: 10 * time.Millisecond,

		StartTimeout: 2 * time.Second, Log: os.Stderr,
	})

}

func runSupervisor(t *testing.T, s *Supervisor) func() {

	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})

	go func() {

		defer close(done)

		s.Run(ctx)

	}()

	var once sync.Once

	stop := func() {

		once.Do(func() {

			cancel()

			<-done

		})

	}

	t.Cleanup(stop)

	return stop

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

func readRecords(t *testing.T, path string) []map[string]any {

	t.Helper()

	data, err := os.ReadFile(path)

	if err != nil {

		t.Fatal(err)

	}

	var out []map[string]any

	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {

		if line == "" {

			continue

		}

		var rec map[string]any

		if err := json.Unmarshal([]byte(line), &rec); err != nil {

			t.Fatal(err)

		}

		out = append(out, rec)

	}

	return out

}

func waitReady(t *testing.T, path string) {

	t.Helper()

	waitFor(t, 3*time.Second, path, func() bool {

		_, err := os.Stat(path)

		return err == nil

	})

}
