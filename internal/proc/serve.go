package proc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/home"
	ihub "github.com/oversire/arbor/internal/hub"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/tailnet"
	"github.com/oversire/arbor/web"
)

// ServeOptions is the config of the hub serve flow.
type ServeOptions struct {
	Port    int
	Host    string
	Owner   string
	Version string
	Worker  []string
	Env     []string
	AddRoot string
	UI      fs.FS
	Out     io.Writer
	Open    func(ctx context.Context, url string)
	Log     *slog.Logger
}

// HubRunning says that another process holds server.lock.
type HubRunning struct {
	Info home.ServerInfo
}

// hubState is the HubState of this process: the live hub when serve runs, else the client.
type hubState struct {
	client *ihub.Client
	mu     sync.Mutex
	live   func(ctx context.Context) ihub.Status
	stop   func()
	owner  string
}

// hostMode is the kind of the --host value of serve.
type hostMode int

// logWriter sends complete log lines to a logger.
type logWriter struct {
	log *slog.Logger
}

// portInUse is the conflict error of a busy port. It wraps api.ErrPortInUse.
type portInUse struct {
	port int
}

const (
	hostAuto     hostMode = iota // loopback, plus the tailnet when Tailscale is up and serve_tailnet is true
	hostLoopback                 // loopback only
	hostTailnet                  // loopback plus the tailnet, which must be up
	hostToken                    // one address with token access
)

const (
	tokenBytes   = 32
	tailnetEvery = time.Minute
)

// ErrNoWorker says that the hub needs the argv of a worker.
var ErrNoWorker = errors.New("the hub needs the argv of a worker")

// Serve runs the hub until ctx ends or the server stop op stops it.
//
//nolint:gocyclo,funlen // the serve flow has one step for each listener and loop.
func (p *Process) Serve(ctx context.Context, o ServeOptions) error {
	if len(o.Worker) == 0 {
		return ErrNoWorker
	}
	if o.Owner == "" {
		o.Owner = "arbor"
	}
	version := o.Version
	if version == "" {
		version = p.version
	}
	log := o.Log
	if log == nil {
		log = p.log
	}
	p.log = log
	lock, err := p.home.LockServer()
	if err != nil {
		if errors.Is(err, home.ErrLocked) {
			if info, ferr := p.client.Find(ctx); ferr == nil {
				return ops.Fail(ops.ErrConflict, "%w", &HubRunning{Info: info})
			}
			return ops.Fail(ops.ErrConflict, "A hub already runs. Use arbor open, or arbor server restart.")
		}
		return err
	}
	defer func() {
		if err := lock.Unlock(); err != nil {
			log.Debug("unlock server", "err", err)
		}
	}()
	if err := lock.SetPID(os.Getpid()); err != nil {
		return err
	}
	mode := modeOf(o.Host)
	tok, err := p.token()
	if err != nil {
		return err
	}
	ui := o.UI
	if ui == nil {
		ui, err = fs.Sub(web.Dist, "dist")
		if err != nil {
			return fmt.Errorf("open the embedded UI: %w", err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	workerLog := io.Discard
	switch {
	case o.Out != nil:
		workerLog = o.Out
	case o.Log != nil:
		workerLog = logWriter{log: log}
	}
	sup := ihub.NewSupervisor(p.home, p.workspaces, p.config, ihub.Options{
		Worker: o.Worker, Env: o.Env, Depth: p.cfg.Depth, Log: workerLog,
	})
	startedAt := time.Now()
	health := func() any {
		return ihub.Health{Kind: "hub", Version: version, PID: os.Getpid(), StartedAt: startedAt}
	}
	srv := api.New(p.reg, api.Options{
		Port: o.Port, Token: tok, UI: ui, Version: version, Peers: p.tailnet, Workers: sup, Health: health,
		Home: p.getenv("HOME"), Redirect: p.addr.Redirect,
	})
	if err := p.listen(ctx, srv, mode, o.Host); err != nil {
		if errors.Is(err, api.ErrPortInUse) {
			return ops.Fail(ops.ErrConflict, "%w", &portInUse{port: o.Port})
		}
		return err
	}
	actualPort := srvPort(srv, o.Port)
	serverInfo := func(urls []string) home.ServerInfo {
		return home.ServerInfo{
			PID: os.Getpid(), Port: actualPort, Version: version, StartedAt: startedAt,
			URLs: urls, Host: o.Host, Owner: o.Owner, Token: tok,
		}
	}
	if err := p.home.WriteServerInfo(serverInfo(srv.URLs())); err != nil {
		return err
	}
	defer func() {
		if err := p.home.RemoveServerInfo(); err != nil {
			log.Debug("remove server.json", "err", err)
		}
	}()
	p.state.setLive(func(context.Context) ihub.Status {
		return ihub.Status{
			Running: true, PID: os.Getpid(), Owner: o.Owner, Version: version, StartedAt: startedAt,
			Port: actualPort, URLs: srv.URLs(), LockFile: p.home.ServerLock(), LogFile: p.home.ServerLog(),
			Workspaces: sup.Workers(),
		}
	}, cancel, o.Owner)
	defer p.state.setLive(nil, nil, "")
	if o.AddRoot != "" {
		added, err := p.workspaces.Add(ctx, o.AddRoot)
		if err != nil {
			return err
		}
		if added.New && o.Out != nil {
			fmt.Fprintf(o.Out, "Arbor adds the workspace %s.\n", ops.Tilde(p.getenv("HOME"), added.Workspace.Root))
		}
	}
	urls := srv.URLs()
	p.PrintURLs(o.Out, nil, urls)
	if o.Open != nil && len(urls) > 0 {
		o.Open(ctx, withSlash(urls[0]))
	}
	var wg sync.WaitGroup
	wg.Go(func() { sup.Run(ctx) })
	if mode == hostAuto || mode == hostTailnet {
		wg.Go(func() {
			p.tailnetLoop(ctx, srv, mode == hostTailnet, o.Out, func(u []string) {
				if err := p.home.WriteServerInfo(serverInfo(u)); err != nil {
					log.Debug("write server.json", "err", err)
				}
			})
		})
	}
	wg.Go(func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			idle := p.config.Get().HubIdleTime()
			if idle > 0 && sup.Pages() == 0 && time.Since(srv.LastActive()) >= idle {
				cancel()
				return
			}
		}
	})
	err = srv.Serve(ctx)
	cancel()
	wg.Wait()
	return err
}

// HasUI tells if the embedded UI has dist/index.html.
func HasUI() bool {
	_, err := fs.Stat(web.Dist, "dist/index.html")
	return err == nil
}

// FirstURL gives the first URL, or the loopback URL of port.
func FirstURL(urls []string, port int) string {
	if len(urls) > 0 {
		return urls[0]
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// Rebind sets the tailnet listeners from Tailscale and serve_tailnet. forced ignores serve_tailnet.
// A failed read that does not tell that Tailscale is down keeps the listeners.
func (p *Process) Rebind(ctx context.Context, srv *api.Server, forced bool) {
	if !forced && !p.config.Get().Tailnet() {
		srv.Rebind(nil, nil)
		return
	}
	self, err := p.tailnet.Self(ctx)
	switch {
	case err == nil:
		srv.Rebind(self.Addrs, tailnetNames(self.DNSName))
	case errors.Is(err, tailnet.ErrDown), errors.Is(err, tailnet.ErrNoCLI):
		srv.Rebind(nil, nil)
	default:
		p.log.Debug("read the tailnet", "err", err)
	}
}

// PrintURLs prints the first listener set on one line, then a line for each new URL and for each URL that went away.
func (p *Process) PrintURLs(out io.Writer, before, after []string) {
	if out == nil {
		return
	}
	if len(before) == 0 {
		if len(after) > 0 {
			fmt.Fprintf(out, "Arbor serves on %s\n", joinURLs(after))
		}
		return
	}
	for _, u := range after {
		if !slices.Contains(before, u) {
			fmt.Fprintf(out, "Arbor serves on %s\n", u)
		}
	}
	for _, u := range before {
		if !slices.Contains(after, u) {
			fmt.Fprintf(out, "Arbor closes the listener on %s\n", u)
		}
	}
}

// listen opens the listeners of the mode. --host tailnet needs a tailnet address.
func (p *Process) listen(ctx context.Context, srv *api.Server, mode hostMode, host string) error {
	switch mode {
	case hostToken:
		return srv.ListenAddr(host)
	case hostTailnet:
		self, err := p.tailnet.Self(ctx)
		if err == nil && len(self.Addrs) == 0 {
			err = errors.New("no tailnet address")
		}
		if err != nil {
			return fmt.Errorf("serve on the tailnet: %w", err)
		}
		if err := srv.Listen(); err != nil {
			return err
		}
		srv.Rebind(self.Addrs, tailnetNames(self.DNSName))
		return nil
	case hostAuto:
		if err := srv.Listen(); err != nil {
			return err
		}
		p.Rebind(ctx, srv, false)
		return nil
	}
	return srv.Listen()
}

// tailnetLoop reads the tailnet each minute. It opens and closes the tailnet listeners, prints the changed URLs and calls changed.
func (p *Process) tailnetLoop(ctx context.Context, srv *api.Server, forced bool, out io.Writer, changed func(urls []string)) {
	t := time.NewTicker(tailnetEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		before := srv.URLs()
		p.Rebind(ctx, srv, forced)
		after := srv.URLs()
		p.PrintURLs(out, before, after)
		if changed != nil && !slices.Equal(before, after) {
			changed(after)
		}
	}
}

// token gives ARBOR_TOKEN (for the Vite dev server) or a random token.
func (p *Process) token() (string, error) {
	if t := p.getenv("ARBOR_TOKEN"); t != "" {
		return t, nil
	}
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Status gives the state of the live hub, or of the hub that the client finds.
func (s *hubState) Status(ctx context.Context) (ihub.Status, error) {
	s.mu.Lock()
	live := s.live
	s.mu.Unlock()
	if live != nil {
		return live(ctx), nil
	}
	return s.client.Status(ctx)
}

// Stop stops the live hub, or the hub that the client finds. A hub of another owner is refused.
func (s *hubState) Stop(ctx context.Context) (ihub.Stopped, error) {
	s.mu.Lock()
	live, stop, owner := s.live, s.stop, s.owner
	s.mu.Unlock()
	if live == nil {
		return s.client.Stop(ctx)
	}
	st := live(ctx)
	if owner != "" && owner != "arbor" {
		return ihub.Stopped{}, &ihub.OtherOwner{PID: st.PID, Owner: owner}
	}
	workers := 0
	for _, w := range st.Workspaces {
		if w.Worker != ihub.StateStopped {
			workers++
		}
	}
	if stop != nil {
		go stop()
	}
	return ihub.Stopped{PID: st.PID, Workers: workers}, nil
}

func (s *hubState) setLive(f func(ctx context.Context) ihub.Status, stop func(), owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live, s.stop, s.owner = f, stop, owner
}

// Error gives the sentence of the running hub.
func (e *HubRunning) Error() string {
	return fmt.Sprintf("A hub already runs: pid %d on %s. Use arbor open, or arbor server restart.", e.Info.PID, FirstURL(e.Info.URLs, e.Info.Port))
}

// Unwrap gives home.ErrLocked.
func (e *HubRunning) Unwrap() error {
	return home.ErrLocked
}

// Error gives the sentence of the busy port.
func (e *portInUse) Error() string {
	return fmt.Sprintf("Port %d is in use by another program. Set another port with arbor config set port %d.", e.port, e.port+1)
}

// Unwrap gives api.ErrPortInUse.
func (e *portInUse) Unwrap() error {
	return api.ErrPortInUse
}

func (w logWriter) Write(p []byte) (int, error) {
	line := strings.TrimRight(string(p), "\r\n")
	if line != "" {
		w.log.Info(line)
	}
	return len(p), nil
}

func modeOf(host string) hostMode {
	switch host {
	case "":
		return hostAuto
	case "127.0.0.1", "localhost", "::1":
		return hostLoopback
	case "tailnet":
		return hostTailnet
	}
	return hostToken
}

// tailnetNames gives the MagicDNS name and its first label.
func tailnetNames(dns string) []string {
	if dns == "" {
		return nil
	}
	label, _, _ := strings.Cut(dns, ".")
	return []string{dns, label}
}

// joinURLs joins URLs as A, B and C.
func joinURLs(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	if len(urls) == 1 {
		return urls[0]
	}
	return strings.Join(urls[:len(urls)-1], ", ") + " and " + urls[len(urls)-1]
}

// withSlash gives the page link of a URL.
func withSlash(u string) string {
	if strings.Contains(u, "?") {
		return u
	}
	return strings.TrimSuffix(u, "/") + "/"
}

// srvPort gives the port of the first listener of the server, or fallback.
func srvPort(srv *api.Server, fallback int) int {
	_, portText, err := net.SplitHostPort(srv.Addr())
	if err != nil {
		return fallback
	}
	p, err := strconv.Atoi(portText)
	if err != nil || p == 0 {
		return fallback
	}
	return p
}
