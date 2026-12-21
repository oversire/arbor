package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/hub"
	"github.com/oversire/arbor/internal/ops"
)

// hubState is the HubState of this process: the live hub when serve runs, else the client.
type hubState struct {
	client *hub.Client
	mu     sync.Mutex
	live   func(ctx context.Context) hub.Status
	stop   func()
	owner  string
}

func (s *hubState) Status(ctx context.Context) (hub.Status, error) {
	s.mu.Lock()
	live := s.live
	s.mu.Unlock()
	if live != nil {
		return live(ctx), nil
	}
	return s.client.Status(ctx)
}

func (s *hubState) Stop(ctx context.Context) (hub.Stopped, error) {
	s.mu.Lock()
	live, stop, owner := s.live, s.stop, s.owner
	s.mu.Unlock()
	if live == nil {
		return s.client.Stop(ctx)
	}
	st := live(ctx)
	if owner != "" && owner != "arbor" {
		return hub.Stopped{}, &hub.OtherOwner{PID: st.PID, Owner: owner}
	}
	workers := 0
	for _, w := range st.Workspaces {
		if w.Worker != hub.StateStopped {
			workers++
		}
	}
	if stop != nil {
		go stop()
	}
	return hub.Stopped{PID: st.PID, Workers: workers}, nil
}

func (s *hubState) setLive(f func(ctx context.Context) hub.Status, stop func(), owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live, s.stop, s.owner = f, stop, owner
}

// startDetached starts a hub in the background with a new session and waits for its health answer.
//
//nolint:gocyclo,funlen // the start waits for the child, its health and the log.
func (a *app) startDetached(ctx context.Context, stdio cli.IO, args []string) (home.ServerInfo, bool, error) {
	if err := a.home.Ensure(); err != nil {
		return home.ServerInfo{}, false, err
	}
	logPath := a.home.ServerLog()
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return home.ServerInfo{}, false, fmt.Errorf("open %s: %w", logPath, err)
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		logFile.Close()
		return home.ServerInfo{}, false, fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	argv := append([]string{"--depth", strconv.Itoa(a.cfg.depth), "serve", "--detached"}, args...)
	cmd := exec.Command(a.exe, argv...) //nolint:gosec // the exe is the wired arbor binary
	env := append(os.Environ(), a.spawnEnv...)
	env = append(env, "ARBOR_HOME="+a.home.Dir())
	if userHome := a.getenv("HOME"); userHome != "" {
		env = append(env, "HOME="+userHome)
	}
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		logFile.Close()
		devnull.Close()
		return home.ServerInfo{}, false, fmt.Errorf("start the hub: %w", err)
	}
	logFile.Close()
	devnull.Close()
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	var exitErr error
	exited := false
	for {
		if !exited {
			select {
			case exitErr = <-waitCh:
				exited = true
			default:
			}
		}
		if exited {
			code := 0
			var ee *exec.ExitError
			if errors.As(exitErr, &ee) {
				code = ee.ExitCode()
			} else if exitErr != nil {
				return home.ServerInfo{}, false, exitErr
			}
			if code == 4 {
				locked, lerr := a.home.ServerLocked()
				if lerr == nil && locked {
					info, ferr := a.client.Find(ctx)
					if ferr != nil {
						return home.ServerInfo{}, false, ferr
					}
					return info, false, nil
				}
				line := lastLogLine(logPath)
				if line == "" {
					line = "the hub does not start"
				}
				return home.ServerInfo{}, false, ops.Fail(ops.ErrConflict, "%s", line)
			}
			line := lastLogLine(logPath)
			if line == "" {
				line = fmt.Sprintf("the hub exits with code %d", code)
			}
			return home.ServerInfo{}, false, errors.New(line)
		}
		if info, err := a.home.ReadServerInfo(); err == nil && info.PID == cmd.Process.Pid {
			if _, herr := a.client.Health(ctx, info); herr == nil {
				return info, true, nil
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return home.ServerInfo{}, false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return home.ServerInfo{}, false, fmt.Errorf("The hub does not start in 5 s. See %s.", ops.Tilde(a.getenv("HOME"), logPath)) //nolint:staticcheck // the message is a full sentence for a person
}

func (a *app) serverRestart(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("server restart", flag.ContinueOnError)
	fset.SetOutput(stdio.Err)
	if err := fset.Parse(args); err != nil {
		return err
	}
	oldInfo, infoErr := a.home.ReadServerInfo()
	if infoErr == nil {
		if owner := oldInfo.OwnedBy(); owner != "arbor" {
			return ops.Fail(ops.ErrConflict, "The hub (pid %d) belongs to %s. Arbor does not stop or restart it.", oldInfo.PID, owner)
		}
	}
	status, err := a.client.Status(ctx)
	if err != nil {
		return clientErr(err)
	}
	if !status.Running {
		fmt.Fprintln(stdio.Out, "No hub runs.")
		return a.restartStart(ctx, stdio, nil)
	}
	workers := 0
	for _, w := range status.Workspaces {
		if w.Worker != hub.StateStopped {
			workers++
		}
	}
	stopped, err := a.client.Stop(ctx)
	if err != nil {
		return clientErr(err)
	}
	fmt.Fprintf(stdio.Out, "Arbor stops the hub (pid %d) and its %d %s.\n", stopped.PID, workers, plural(workers, "worker", "workers"))
	var flags []string
	if infoErr == nil && oldInfo.Host != "" {
		flags = append(flags, "--host", oldInfo.Host)
	}
	if infoErr == nil && oldInfo.Port != 0 {
		flags = append(flags, "--port", strconv.Itoa(oldInfo.Port))
	}
	return a.restartStart(ctx, stdio, flags)
}

func (a *app) restartStart(ctx context.Context, stdio cli.IO, flags []string) error {
	info, started, err := a.startDetached(ctx, stdio, flags)
	if err != nil {
		return err
	}
	if !started {
		return ops.Fail(ops.ErrConflict, "A hub already runs: pid %d on %s. Use arbor open, or arbor server restart.", info.PID, firstURL(info.URLs, info.Port))
	}
	n := len(a.workspaces.List())
	fmt.Fprintf(stdio.Out, "Arbor starts the hub %s (pid %d). The %d %s stay.\n", version, info.PID, n, plural(n, "workspace", "workspaces"))
	return nil
}

func (a *app) serverLog(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("server log", flag.ContinueOnError)
	fset.SetOutput(stdio.Err)
	follow := fset.Bool("follow", false, "keep printing new lines")
	if err := fset.Parse(args); err != nil {
		return err
	}
	var offset int64
	for {
		f, err := os.Open(a.home.ServerLog())
		switch {
		case errors.Is(err, os.ErrNotExist):
			if !*follow {
				return nil
			}
		case err != nil:
			return fmt.Errorf("open %s: %w", a.home.ServerLog(), err)
		default:
			if st, serr := f.Stat(); serr == nil && st.Size() < offset {
				offset = 0
			}
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				f.Close()
				return fmt.Errorf("seek %s: %w", a.home.ServerLog(), err)
			}
			if _, err := io.Copy(stdio.Out, f); err != nil {
				f.Close()
				return fmt.Errorf("read %s: %w", a.home.ServerLog(), err)
			}
			if cur, err := f.Seek(0, io.SeekCurrent); err == nil {
				offset = cur
			}
			f.Close()
		}
		if !*follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (a *app) worker(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("worker", flag.ContinueOnError)
	fset.SetOutput(stdio.Err)
	root := fset.String("root", "", "folder to serve")
	socket := fset.String("socket", "", "Unix socket to listen on")
	depth := fset.Int("depth", defaultDepth, "scan depth")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if *socket == "" {
		return errors.New("worker: --socket is required")
	}
	dir, err := resolveRoot(*root)
	if err != nil {
		return err
	}
	w, err := wire(config{root: dir, depth: *depth}, a.getenv)
	if err != nil {
		return err
	}
	if err := w.reg.Err(); err != nil {
		w.close()
		return err
	}
	defer w.close()
	startedAt := time.Now()
	health := func() any {
		h := hub.Health{Kind: "worker", Version: version, PID: os.Getpid(), StartedAt: startedAt, Root: dir, State: hub.StateIndexing}
		if snap := w.scan.Last(); snap != nil {
			h.State = hub.StateRunning
			h.Repos = len(snap.Repos)
			h.Worktrees = len(snap.Worktrees)
		}
		return h
	}
	srv := api.New(w.reg, api.Options{Version: version, Health: health})
	if err := srv.ListenUnix(*socket); err != nil {
		return err
	}
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stdin := stdio.In
	if stdin == nil {
		stdin = os.Stdin
	}
	go func() {
		_, _ = io.Copy(io.Discard, stdin) //nolint:errcheck // end of file stops the worker
		cancel()
	}()
	go func() {
		if _, err := w.scan.Snapshot(serveCtx, true); err != nil {
			w.log.Debug("first scan of the worker", "err", err)
		}
	}()
	return srv.Serve(serveCtx)
}

// clientErr turns errors of the hub client into op errors with the right exit code.
func clientErr(err error) error {
	var other *hub.OtherOwner
	if errors.As(err, &other) {
		return ops.Fail(ops.ErrConflict, "The hub (pid %d) belongs to %s. Arbor does not stop or restart it.", other.PID, other.Owner)
	}
	if errors.Is(err, hub.ErrOtherOwner) {
		return ops.Fail(ops.ErrConflict, "The hub belongs to another program. Arbor does not stop or restart it.")
	}
	var ce *hub.CallError
	if errors.As(err, &ce) {
		return ops.FromCode(ce.Code, ce.Message)
	}
	if errors.Is(err, hub.ErrNoHub) {
		return nil
	}
	return err
}

func lastLogLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > 4096 {
		if _, err := f.Seek(-4096, io.SeekEnd); err != nil {
			return ""
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line
		}
	}
	return ""
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func firstURL(urls []string, port int) string {
	if len(urls) > 0 {
		return urls[0]
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}
