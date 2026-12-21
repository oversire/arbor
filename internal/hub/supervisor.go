package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/oversire/arbor/internal/home"
)

// Options is the config of the supervisor. Worker is the argv of a worker before its flags.
type Options struct {
	Worker       []string
	Env          []string
	Depth        int
	Log          io.Writer
	Now          func() time.Time
	Tick         time.Duration
	StartTimeout time.Duration
}

// Supervisor starts, stops and watches the worker of each workspace.
type Supervisor struct {
	home    home.Home
	ws      *home.Workspaces
	conf    *home.ConfigCache
	opts    Options
	mu      sync.Mutex
	workers map[string]*worker
	log     *slog.Logger
	wg      sync.WaitGroup
}

// worker is one child process of a workspace.
type worker struct {
	root, socket string
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	rt           *http.Transport
	state        WorkerState
	pages        int
	inflight     int
	lastUsed     time.Time
	touched      time.Time
	starts       []time.Time
	ready        chan struct{}
	done         chan struct{}
	health       Health
	stopping     bool
	startErr     error
	pid          int
}

// prefixWriter writes each line of a worker with a prefix.
type prefixWriter struct {
	mu     sync.Mutex
	buf    []byte
	prefix string
	out    io.Writer
}

const (
	defaultTick         = 5 * time.Second
	defaultStartTimeout = 5 * time.Second
	maxStarts           = 3
	startWindow         = time.Minute
	stopGrace           = 5 * time.Second
	healthTimeout       = time.Second
	startPoll           = 10 * time.Millisecond
)

// ErrStartTimeout says that a worker does not answer its health check.
var ErrStartTimeout = errors.New("the worker does not answer")

// ErrCrashLoop says that a worker stops at start too many times.
var ErrCrashLoop = errors.New("the worker stops at start")

// NewSupervisor makes the supervisor. It does not start workers.
func NewSupervisor(h home.Home, ws *home.Workspaces, conf *home.ConfigCache, opts Options) *Supervisor {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Tick <= 0 {
		opts.Tick = defaultTick
	}
	if opts.StartTimeout <= 0 {
		opts.StartTimeout = defaultStartTimeout
	}
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	return &Supervisor{
		home: h, ws: ws, conf: conf, opts: opts, workers: map[string]*worker{},
		log: slog.Default().With("source", "hub"),
	}
}

// Lookup gives the root of the longest workspace that holds path.
func (s *Supervisor) Lookup(path string) (string, bool) {
	w, ok := s.ws.Lookup(path)
	if !ok {
		return "", false
	}
	return w.Root, true
}

// Roots gives the roots of the workspace list.
func (s *Supervisor) Roots() []string {
	list := s.ws.List()
	roots := make([]string, 0, len(list))
	for _, e := range list {
		roots = append(roots, e.Root)
	}
	return roots
}

// Acquire gives the transport of the worker of root and a release function for the end of the request.
// It starts the worker when it is stopped or crashed.
//
//nolint:gocyclo,funlen // the worker state machine has one branch for each state
func (s *Supervisor) Acquire(ctx context.Context, root string) (http.RoundTripper, func(), error) {
	root = filepath.Clean(root)
	for {
		s.mu.Lock()
		if !s.hasRoot(root) {
			s.mu.Unlock()
			return nil, nil, fmt.Errorf("%w: %s", home.ErrNotWorkspace, root)
		}
		w := s.workers[root]
		if w == nil {
			socket, err := s.home.Socket(root)
			if err != nil {
				s.mu.Unlock()
				return nil, nil, err
			}
			w = &worker{root: root, socket: socket, state: StateStopped}
			s.workers[root] = w
		}
		if w.stopping {
			done := w.done
			s.mu.Unlock()
			if done == nil {
				continue
			}
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		switch w.state {
		case StateRunning, StateIndexing:
			now := s.opts.Now()
			w.inflight++
			if now.After(w.lastUsed) {
				w.lastUsed = now
			}
			touch := w.touched.IsZero() || now.Sub(w.touched) >= time.Minute
			if touch {
				w.touched = now
			}
			rt := w.rt
			release := s.release(w)
			s.mu.Unlock()
			if touch {
				if err := s.ws.Touch(ctx, root, now); err != nil {
					s.log.Debug("touch workspace", "root", root, "err", err)
				}
			}
			return rt, release, nil
		case StateStarting:
			ready := w.ready
			s.mu.Unlock()
			if ready == nil {
				continue
			}
			select {
			case <-ready:
				s.mu.Lock()
				err := w.startErr
				s.mu.Unlock()
				if err != nil {
					return nil, nil, err
				}
				continue
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		default:
			now := s.opts.Now()
			recent := w.starts[:0]
			for _, t := range w.starts {
				if now.Sub(t) < startWindow {
					recent = append(recent, t)
				}
			}
			w.starts = recent
			if len(w.starts) >= maxStarts {
				s.mu.Unlock()
				return nil, nil, fmt.Errorf("%w: %s started %d times in a minute", ErrCrashLoop, root, len(w.starts))
			}
			if w.socket == "" {
				socket, err := s.home.Socket(root)
				if err != nil {
					s.mu.Unlock()
					return nil, nil, err
				}
				w.socket = socket
			}
			w.starts = append(w.starts, now)
			startCount := len(w.starts)
			w.state = StateStarting
			w.ready = make(chan struct{})
			w.startErr = nil
			w.stopping = false
			socket := w.socket
			s.mu.Unlock()
			if err := s.startWorker(ctx, w, socket, startCount); err != nil {
				return nil, nil, err
			}
		}
	}
}

// OpenPage adds one open page to the worker of root. The returned function removes it.
func (s *Supervisor) OpenPage(root string) func() {
	root = filepath.Clean(root)
	s.mu.Lock()
	w := s.workers[root]
	if w == nil {
		socket, err := s.home.Socket(root)
		if err != nil {
			socket = ""
		}
		w = &worker{root: root, socket: socket, state: StateStopped}
		s.workers[root] = w
	}
	w.pages++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if w.pages > 0 {
				w.pages--
			}
			s.mu.Unlock()
		})
	}
}

// Workers gives one entry for each workspace of the list, sorted by root.
func (s *Supervisor) Workers() []WorkerInfo {
	list := s.ws.List()
	out := make([]WorkerInfo, 0, len(list))
	s.mu.Lock()
	for _, e := range list {
		info := WorkerInfo{Root: e.Root, Worker: StateStopped, LastUsedAt: e.LastUsedAt}
		if w := s.workers[e.Root]; w != nil {
			info.Worker = w.state
			if info.Worker == "" {
				info.Worker = StateStopped
			}
			info.Pages = w.pages
			if w.state != StateStopped {
				info.PID = w.pid
			}
			if !w.lastUsed.IsZero() {
				info.LastUsedAt = w.lastUsed
			}
		}
		out = append(out, info)
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b WorkerInfo) int { return strings.Compare(a.Root, b.Root) })
	return out
}

// Pages gives the sum of the open pages of all workers.
func (s *Supervisor) Pages() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, w := range s.workers {
		total += w.pages
	}
	return total
}

// Run ticks until ctx ends. Each tick stops removed and idle workers and reads the health of running workers.
func (s *Supervisor) Run(ctx context.Context) {
	t := time.NewTicker(s.opts.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.stopAll(stopGrace)
			s.wg.Wait()
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Supervisor) hasRoot(root string) bool {
	for _, e := range s.ws.List() {
		if e.Root == root {
			return true
		}
	}
	return false
}

func (s *Supervisor) release(w *worker) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			now := s.opts.Now()
			s.mu.Lock()
			if w.inflight > 0 {
				w.inflight--
			}
			if now.After(w.lastUsed) {
				w.lastUsed = now
			}
			s.mu.Unlock()
		})
	}
}

//nolint:gocyclo,funlen // the start waits for the process and its health
func (s *Supervisor) startWorker(ctx context.Context, w *worker, socket string, startCount int) error {
	if len(s.opts.Worker) == 0 {
		err := errors.New("no worker command")
		s.finishStart(w, StateStopped, err)
		return err
	}
	if err := os.MkdirAll(s.home.RunDir(), 0o700); err != nil {
		err = fmt.Errorf("make %s: %w", s.home.RunDir(), err)
		s.finishStart(w, StateStopped, err)
		return err
	}
	args := slices.Clone(s.opts.Worker[1:])
	args = append(args, "--root", w.root, "--socket", socket, "--depth", strconv.Itoa(s.opts.Depth))
	cmd := exec.Command(s.opts.Worker[0], args...) //nolint:gosec // the worker argv is set by the wiring
	cmd.Env = append(os.Environ(), s.opts.Env...)
	cmd.Env = append(cmd.Env, "ARBOR_HOME="+s.home.Dir())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.finishStart(w, StateStopped, fmt.Errorf("pipe stdin: %w", err))
		return err
	}
	pw := &prefixWriter{prefix: "worker " + w.root + ": ", out: s.opts.Log}
	cmd.Stderr, cmd.Stdout = pw, io.Discard
	if err := cmd.Start(); err != nil {
		s.finishStart(w, StateStopped, fmt.Errorf("start the worker of %s: %w", w.root, err))
		return err
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	rt := &http.Transport{DialContext: dial}
	done := make(chan struct{})
	s.mu.Lock()
	w.cmd, w.stdin, w.rt, w.done = cmd, stdin, rt, done
	w.pid = cmd.Process.Pid
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if waitErr := cmd.Wait(); waitErr != nil {
			s.log.Debug("worker exit", "root", w.root, "err", waitErr)
		}
		pw.flush()
		s.mu.Lock()
		if !w.stopping && w.state != StateStopped {
			w.state = StateCrashed
		}
		if w.done == done {
			close(done)
		}
		s.mu.Unlock()
	}()
	deadline := s.opts.Now().Add(s.opts.StartTimeout)
	for {
		select {
		case <-done:
			err := fmt.Errorf("the worker of %s ends at start", w.root)
			if startCount >= maxStarts {
				err = fmt.Errorf("%w: %s", ErrCrashLoop, w.root)
			}
			s.finishStart(w, StateCrashed, err)
			return err
		case <-ctx.Done():
			s.stopWorker(w, stopGrace)
			s.finishStart(w, StateStopped, ctx.Err())
			return ctx.Err()
		default:
		}
		if !s.opts.Now().Before(deadline) {
			s.stopWorker(w, stopGrace)
			err := fmt.Errorf("%w: %s", ErrStartTimeout, w.root)
			if startCount >= maxStarts {
				err = fmt.Errorf("%w: %s", ErrCrashLoop, w.root)
			}
			s.finishStart(w, StateStopped, err)
			return err
		}
		timeout := 250 * time.Millisecond
		if rem := deadline.Sub(s.opts.Now()); rem > 0 && rem < timeout {
			timeout = rem
		}
		h, err := s.fetchHealth(ctx, rt, timeout)
		if err == nil && h.Kind == "worker" {
			state := StateRunning
			if h.State == StateIndexing {
				state = StateIndexing
			}
			s.mu.Lock()
			w.state, w.health, w.startErr = state, h, nil
			w.lastUsed = s.opts.Now()
			if w.ready != nil {
				close(w.ready)
				w.ready = nil
			}
			s.mu.Unlock()
			return nil
		}
		select {
		case <-done:
		case <-ctx.Done():
		case <-time.After(startPoll):
		}
	}
}

func (s *Supervisor) finishStart(w *worker, state WorkerState, err error) {
	s.mu.Lock()
	w.state = state
	w.startErr = err
	if w.ready != nil {
		close(w.ready)
		w.ready = nil
	}
	s.mu.Unlock()
}

func (s *Supervisor) fetchHealth(ctx context.Context, rt http.RoundTripper, timeout time.Duration) (Health, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, "http://worker/v1/health", nil)
	if err != nil {
		return Health{}, err
	}
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		return Health{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Health{}, fmt.Errorf("health status %d", resp.StatusCode)
	}
	var h Health
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return Health{}, err
	}
	return h, nil
}

//nolint:gocyclo // the tick reconciles, stops idle workers and reads health
func (s *Supervisor) tick(ctx context.Context) {
	roots := map[string]bool{}
	for _, e := range s.ws.List() {
		roots[e.Root] = true
	}
	now := s.opts.Now()
	idle := s.conf.Get().WorkerIdleTime()
	var stop, live []*worker
	s.mu.Lock()
	for root, w := range s.workers {
		if !roots[root] {
			delete(s.workers, root)
			stop = append(stop, w)
			continue
		}
		if w.stopping || w.state == StateStarting || w.state == StateStopped {
			continue
		}
		if w.state == StateRunning || w.state == StateIndexing {
			if idle > 0 && w.pages == 0 && w.inflight == 0 && !w.lastUsed.IsZero() && now.Sub(w.lastUsed) >= idle {
				stop = append(stop, w)
				continue
			}
			live = append(live, w)
		}
	}
	s.mu.Unlock()
	for _, w := range stop {
		s.stopWorker(w, stopGrace)
	}
	for _, w := range live {
		rt := w.rt
		if rt == nil {
			continue
		}
		h, err := s.fetchHealth(ctx, rt, healthTimeout)
		if err != nil {
			s.log.Debug("worker health", "root", w.root, "err", err)
			continue
		}
		if h.Kind != "worker" {
			continue
		}
		s.mu.Lock()
		if w.state == StateRunning || w.state == StateIndexing {
			if h.State == StateIndexing {
				w.state = StateIndexing
			} else {
				w.state = StateRunning
			}
			w.health = h
		}
		s.mu.Unlock()
		if err := s.ws.SetCounts(ctx, w.root, h.Repos, h.Worktrees); err != nil {
			s.log.Debug("set workspace counts", "root", w.root, "err", err)
		}
	}
}

//nolint:gocyclo // the stop closes stdin, signals, waits and kills
func (s *Supervisor) stopWorker(w *worker, grace time.Duration) {
	s.mu.Lock()
	if w.cmd == nil && w.done == nil && w.state == StateStopped {
		s.mu.Unlock()
		return
	}
	w.stopping = true
	stdin, cmd, done := w.stdin, w.cmd, w.done
	s.mu.Unlock()
	if stdin != nil {
		if err := stdin.Close(); err != nil {
			s.log.Debug("close worker stdin", "root", w.root, "err", err)
		}
	}
	if cmd != nil && cmd.Process != nil && done != nil {
		select {
		case <-done:
		default:
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
				s.log.Debug("signal worker", "root", w.root, "err", err)
			}
			select {
			case <-done:
			case <-time.After(grace):
				if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					s.log.Debug("kill worker", "root", w.root, "err", err)
				}
				<-done
			}
		}
	}
	s.mu.Lock()
	if w.done == done {
		w.done = nil
	}
	w.state = StateStopped
	w.cmd, w.stdin, w.stopping = nil, nil, false
	w.pid = 0
	w.pages, w.inflight = 0, 0
	w.health = Health{}
	if w.rt != nil {
		w.rt.CloseIdleConnections()
		w.rt = nil
	}
	s.mu.Unlock()
}

func (s *Supervisor) stopAll(grace time.Duration) {
	s.mu.Lock()
	list := make([]*worker, 0, len(s.workers))
	for _, w := range s.workers {
		list = append(list, w)
	}
	s.mu.Unlock()
	for _, w := range list {
		s.stopWorker(w, grace)
	}
}

func (w *prefixWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		if _, err := fmt.Fprintf(w.out, "%s%s\n", w.prefix, line); err != nil {
			return 0, err
		}
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

func (w *prefixWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		if _, err := fmt.Fprintf(w.out, "%s%s\n", w.prefix, strings.TrimRight(string(w.buf), "\r\n")); err != nil {
			return
		}
		w.buf = nil
	}
}
