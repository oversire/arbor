package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oversire/arbor/internal/address"
	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/hub"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/scan"
	"github.com/oversire/arbor/internal/tailnet"
	"github.com/oversire/arbor/web"
)

// tailscale is the Tailscale state that serve reads. *tailnet.Tailnet implements it.
type tailscale interface {
	Self(ctx context.Context) (tailnet.Self, error)
	Own(ctx context.Context, peer netip.Addr) (bool, error)
}

// hostMode is the kind of the --host value of serve.
type hostMode int

// openRequest is the target of arbor open.
type openRequest struct {
	Path                   string
	Line, End              int
	At, Commit, Compare    string
	Diff, Old, Print, JSON bool
}

const (
	hostAuto     hostMode = iota // loopback, plus the tailnet when Tailscale is up and serve_tailnet is true
	hostLoopback                 // loopback only
	hostTailnet                  // loopback plus the tailnet, which must be up
	hostToken                    // one address with token access
)

const (
	probeTimeout = time.Second
	tokenBytes   = 32
	tailnetEvery = time.Minute
)

// lineRe splits PATH:LINE or PATH:LINE-END.
var lineRe = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)

// local gives the commands that are not ops: serve, open, version, server restart, server log and worker.
func (a *app) local(stdio cli.IO) []cli.Local {
	return []cli.Local{
		{
			Name: "serve", Summary: "Run the hub in the foreground. arbor and arbor open start it for you",
			Usage: "arbor serve [--port PORT] [--host HOST] [--open] [--detach]",
			Long:  "Run the hub in the foreground. Stop it with Ctrl-C. arbor and arbor open start the hub for you",
			Args: []cli.Flag{
				{Name: "--port", Help: "port of the hub, default the config key port (7691)"},
				{Name: "--host", Help: "127.0.0.1, tailnet, or an address with token access. Default: 127.0.0.1\nand the tailnet"},
				{Name: "--open", Help: "open the workspace list in the browser"},
				{Name: "--detach", Help: "start the hub in the background and return when it answers"},
			},
			Run: func(ctx context.Context, args []string) error { return a.serve(ctx, stdio, args) },
		},
		{
			Name: "open", Summary: "Open a file, a line, a commit or a diff in the hub",
			Usage: "arbor open [PATH[:LINE[-END]]] [--at REV | --commit SHA | --diff | --compare BASE...HEAD]\n                  [--old] [--print] [--json]",
			Long:  "Open a file, a line, a commit or a diff in the hub. Start the hub when no hub runs",
			Args: []cli.Flag{
				{Name: "PATH", Help: "file or folder, default the current folder. :LINE and :LINE-END mark lines"},
				{Name: "--at", Help: "show the file at this commit, branch or tag. Read-only"},
				{Name: "--commit", Help: "show the change of the file in this commit. No PATH: the whole commit"},
				{Name: "--diff", Help: "show the changes of the file against its base"},
				{Name: "--compare", Help: "show the diff between two refs, as BASE...HEAD"},
				{Name: "--old", Help: "the line is on the old side of the diff"},
			},
			Options: []cli.Flag{
				{Name: "--print", Help: "print the address and do not open the browser"},
				{Name: "--json", Help: "print the target as JSON, the same as arbor resolve --json"},
			},
			Run: func(ctx context.Context, args []string) error { return a.open(ctx, stdio, args) },
		},
		{
			Name: "version", Summary: "Print the version", Usage: "arbor version",
			Run: func(context.Context, []string) error {
				_, err := fmt.Fprintln(stdio.Out, version)
				return err
			},
		},
		{
			Name: "server restart", Summary: "Stop the hub and start it again with this version", Usage: "arbor server restart",
			Run: func(ctx context.Context, args []string) error { return a.serverRestart(ctx, stdio, args) },
		},
		{
			Name: "server log", Summary: "Print the log of the hub", Usage: "arbor server log [--follow]",
			Args: []cli.Flag{{Name: "--follow", Help: "wait for new lines and print them"}},
			Run:  func(ctx context.Context, args []string) error { return a.serverLog(ctx, stdio, args) },
		},
		{
			Name: "worker", Summary: "Serve one workspace on a private socket for the hub", Usage: "arbor worker --root DIR --socket PATH [--depth N]",
			Args: []cli.Flag{
				{Name: "--root", Help: "folder of the workspace"},
				{Name: "--socket", Help: "path of the Unix socket"},
				{Name: "--depth", Help: "scan depth, default 4"},
			},
			Hidden: true,
			Run:    func(ctx context.Context, args []string) error { return a.worker(ctx, stdio, args) },
		},
	}
}

// parseLocal reads the flags of a local command. It gives flag.ErrHelp for -h, and wraps other errors with cli.ErrUsage.
func parseLocal(fset *flag.FlagSet, args []string) error {
	fset.SetOutput(io.Discard)
	if err := fset.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return flag.ErrHelp
		}
		return fmt.Errorf("%w: %w", cli.ErrUsage, err)
	}
	return nil
}

func (a *app) serve(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := fset.Int("port", a.config.Get().HubPort(), "port to listen on")
	host := fset.String("host", "", "127.0.0.1 for loopback only, tailnet, or an address with token access (for example 0.0.0.0). Default: 127.0.0.1 and the tailnet")
	open := fset.Bool("open", false, "open the page in the browser")
	detach := fset.Bool("detach", false, "run the hub in the background")
	detached := fset.Bool("detached", false, "")
	if err := parseLocal(fset, args); err != nil {
		return err
	}
	if *detach && !*detached {
		return a.detach(ctx, stdio, *port, *host, *open)
	}
	logOut := stdio.Err
	if *detached {
		lw, err := a.home.OpenServerLog(10 << 20)
		if err != nil {
			return err
		}
		defer lw.Close()
		logOut = lw
		stdio.Err, stdio.Out = lw, lw
		level := slog.LevelInfo
		if a.getenv("ARBOR_LOG") == "debug" {
			level = slog.LevelDebug
		}
		slog.SetDefault(slog.New(slog.NewTextHandler(lw, &slog.HandlerOptions{Level: level})))
	}
	lock, err := a.home.LockServer()
	if err != nil {
		if errors.Is(err, home.ErrLocked) {
			if info, ferr := a.client.Find(ctx); ferr == nil {
				return ops.Fail(ops.ErrConflict, "A hub already runs: pid %d on %s. Use arbor open, or arbor server restart.", info.PID, firstURL(info.URLs, info.Port))
			}
			return ops.Fail(ops.ErrConflict, "A hub already runs. Use arbor open, or arbor server restart.")
		}
		return err
	}
	defer func() {
		if err := lock.Unlock(); err != nil {
			a.log.Debug("unlock server", "err", err)
		}
	}()
	if err := lock.SetPID(os.Getpid()); err != nil {
		return err
	}
	mode := modeOf(*host)
	token, err := a.token()
	if err != nil {
		return err
	}
	ui, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return fmt.Errorf("open the embedded UI: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sup := hub.NewSupervisor(a.home, a.workspaces, a.config, hub.Options{
		Worker: []string{a.exe, "worker"}, Env: a.spawnEnv, Depth: a.cfg.depth, Log: logOut,
	})
	startedAt := time.Now()
	health := func() any {
		return hub.Health{Kind: "hub", Version: version, PID: os.Getpid(), StartedAt: startedAt}
	}
	srv := api.New(a.reg, api.Options{
		Port: *port, Token: token, UI: ui, Version: version, Peers: a.tailnet, Workers: sup, Health: health,
		Home: a.getenv("HOME"), Redirect: a.addr.Redirect,
	})
	if err := a.listen(ctx, srv, mode, *host); err != nil {
		if errors.Is(err, api.ErrPortInUse) {
			if lerr := a.legacy(ctx, *port); lerr != nil {
				return lerr
			}
			return ops.Fail(ops.ErrConflict, "Port %d is in use by another program. Set another port with arbor config set port %d.", *port, *port+1)
		}
		return err
	}
	actualPort := srvPort(srv, *port)
	serverInfo := func(urls []string) home.ServerInfo {
		return home.ServerInfo{
			PID: os.Getpid(), Port: actualPort, Version: version, StartedAt: startedAt,
			URLs: urls, Host: *host, Owner: "arbor", Token: token,
		}
	}
	if err := a.home.WriteServerInfo(serverInfo(srv.URLs())); err != nil {
		return err
	}
	defer func() {
		if err := a.home.RemoveServerInfo(); err != nil {
			a.log.Debug("remove server.json", "err", err)
		}
	}()
	a.state.setLive(func(context.Context) hub.Status {
		return hub.Status{
			Running: true, PID: os.Getpid(), Owner: "arbor", Version: version, StartedAt: startedAt,
			Port: actualPort, URLs: srv.URLs(), LockFile: a.home.ServerLock(), LogFile: a.home.ServerLog(),
			Workspaces: sup.Workers(),
		}
	}, cancel, "arbor")
	defer a.state.setLive(nil, nil, "")
	if a.cfg.rootGiven {
		added, err := a.workspaces.Add(ctx, a.cfg.root)
		if err != nil {
			return err
		}
		if added.New {
			fmt.Fprintf(logOut, "Arbor adds the workspace %s.\n", ops.Tilde(a.getenv("HOME"), added.Workspace.Root))
		}
	}
	urls := srv.URLs()
	a.printURLs(logOut, nil, urls)
	if *open && len(urls) > 0 {
		a.openPage(ctx, withSlash(urls[0]))
	}
	var wg sync.WaitGroup
	wg.Go(func() { sup.Run(ctx) })
	if mode == hostAuto || mode == hostTailnet {
		wg.Go(func() {
			a.tailnetLoop(ctx, srv, mode == hostTailnet, logOut, func(u []string) {
				if err := a.home.WriteServerInfo(serverInfo(u)); err != nil {
					a.log.Debug("write server.json", "err", err)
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
			idle := a.config.Get().HubIdleTime()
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

// detach starts a hub in the background and prints how to find it.
func (a *app) detach(ctx context.Context, stdio cli.IO, port int, host string, open bool) error {
	out := stdio.Err
	if a.cfg.rootGiven {
		added, err := a.workspaces.Add(ctx, a.cfg.root)
		if err != nil {
			return err
		}
		if added.New {
			fmt.Fprintf(out, "Arbor adds the workspace %s.\n", ops.Tilde(a.getenv("HOME"), added.Workspace.Root))
		}
	}
	flags := []string{"--port", strconv.Itoa(port)}
	if host != "" {
		flags = append(flags, "--host", host)
	}
	if open {
		flags = append(flags, "--open")
	}
	info, started, err := a.startDetached(ctx, stdio, flags)
	if err != nil {
		return err
	}
	if !started {
		return ops.Fail(ops.ErrConflict, "A hub already runs: pid %d on %s. Use arbor open, or arbor server restart.", info.PID, firstURL(info.URLs, info.Port))
	}
	fmt.Fprintf(out, "Arbor starts the hub in the background (pid %d). Log: %s\n", info.PID, ops.Tilde(a.getenv("HOME"), a.home.ServerLog()))
	a.printURLs(out, nil, info.URLs)
	if open && len(info.URLs) > 0 {
		a.openPage(ctx, withSlash(info.URLs[0]))
	}
	return nil
}

// listen opens the listeners of the mode. --host tailnet needs a tailnet address.
func (a *app) listen(ctx context.Context, srv *api.Server, mode hostMode, host string) error {
	switch mode {
	case hostToken:
		return srv.ListenAddr(host)
	case hostTailnet:
		self, err := a.tailnet.Self(ctx)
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
		a.rebind(ctx, srv, false)
		return nil
	}
	return srv.Listen()
}

// tailnetLoop reads the tailnet each minute. It opens and closes the tailnet listeners, prints the changed URLs and calls changed.
func (a *app) tailnetLoop(ctx context.Context, srv *api.Server, forced bool, out io.Writer, changed func(urls []string)) {
	t := time.NewTicker(tailnetEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		before := srv.URLs()
		a.rebind(ctx, srv, forced)
		after := srv.URLs()
		a.printURLs(out, before, after)
		if changed != nil && !slices.Equal(before, after) {
			changed(after)
		}
	}
}

// rebind sets the tailnet listeners from Tailscale and serve_tailnet. forced ignores serve_tailnet.
// A failed read that does not tell that Tailscale is down keeps the listeners.
func (a *app) rebind(ctx context.Context, srv *api.Server, forced bool) {
	if !forced && !a.config.Get().Tailnet() {
		srv.Rebind(nil, nil)
		return
	}
	self, err := a.tailnet.Self(ctx)
	switch {
	case err == nil:
		srv.Rebind(self.Addrs, tailnetNames(self.DNSName))
	case errors.Is(err, tailnet.ErrDown), errors.Is(err, tailnet.ErrNoCLI):
		srv.Rebind(nil, nil)
	default:
		a.log.Debug("read the tailnet", "err", err)
	}
}

// printURLs prints the first listener set on one line, then a line for each new URL and for each URL that went away.
func (a *app) printURLs(out io.Writer, before, after []string) {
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

// token gives ARBOR_TOKEN (for the Vite dev server) or a random token.
func (a *app) token() (string, error) {
	if t := a.getenv("ARBOR_TOKEN"); t != "" {
		return t, nil
	}
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// parseOpen reads the flags and one PATH of arbor open.
func parseOpen(args []string, stat func(string) (fs.FileInfo, error)) (openRequest, error) {
	fset := flag.NewFlagSet("open", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	req := openRequest{Path: "."}
	fset.StringVar(&req.At, "at", "", "")
	fset.StringVar(&req.Commit, "commit", "", "")
	fset.BoolVar(&req.Diff, "diff", false, "")
	fset.StringVar(&req.Compare, "compare", "", "")
	fset.BoolVar(&req.Old, "old", false, "")
	fset.BoolVar(&req.Print, "print", false, "")
	fset.BoolVar(&req.JSON, "json", false, "")
	pos, err := parseMixed(fset, args)
	if err != nil {
		return openRequest{}, err
	}
	if len(pos) > 1 {
		return openRequest{}, fmt.Errorf("%w: open: give one PATH", cli.ErrUsage)
	}
	if len(pos) == 1 {
		target := pos[0]
		if _, serr := stat(target); serr != nil {
			if m := lineRe.FindStringSubmatch(target); m != nil {
				target = m[1]
				req.Line, _ = strconv.Atoi(m[2]) //nolint:errcheck // the pattern allows only digits
				if m[3] != "" {
					req.End, _ = strconv.Atoi(m[3]) //nolint:errcheck // the pattern allows only digits
				}
			}
		}
		req.Path = target
	}
	if req.End > 0 && req.End < req.Line {
		return openRequest{}, fmt.Errorf("%w: open: the end line is before the line", cli.ErrUsage)
	}
	if req.Compare != "" && !strings.Contains(req.Compare, "...") {
		return openRequest{}, fmt.Errorf("%w: open: give --compare as BASE...HEAD", cli.ErrUsage)
	}
	return req, nil
}

// parseMixed reads flags and positional words in any order.
func parseMixed(fset *flag.FlagSet, args []string) ([]string, error) {
	fset.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fset.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, flag.ErrHelp
			}
			return nil, fmt.Errorf("%w: %w", cli.ErrUsage, err)
		}
		if fset.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fset.Arg(0))
		args = fset.Args()[1:]
	}
}

// open starts the hub when needed, adds the workspace and opens the page or prints its address.
func (a *app) open(ctx context.Context, stdio cli.IO, args []string) error {
	req, err := parseOpen(args, os.Stat)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(req.Path)
	if err != nil {
		return fmt.Errorf("make %s absolute: %w", req.Path, err)
	}
	if err := checkOpenPath(req, abs); err != nil {
		return err
	}
	info, err := a.ensureHub(ctx, stdio)
	if err != nil {
		return err
	}
	root, err := a.workspaceRoot(ctx, abs)
	if err != nil {
		return err
	}
	added, err := a.addWorkspace(ctx, info, root)
	if err != nil {
		return err
	}
	if added.Added {
		fmt.Fprintf(stdio.Err, "Arbor adds the workspace %s.\n", ops.Tilde(a.getenv("HOME"), added.Root))
	}
	t, err := a.buildOpen(ctx, req, abs, info.Port)
	if err != nil {
		return err
	}
	return a.showOpen(ctx, stdio, req, t)
}

func checkOpenPath(req openRequest, abs string) error {
	if req.At != "" || req.Commit != "" {
		return nil
	}
	if _, err := os.Stat(abs); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s does not exist", ops.ErrNotFound, abs)
		}
		return fmt.Errorf("stat %s: %w", abs, err)
	}
	return nil
}

func (a *app) buildOpen(ctx context.Context, req openRequest, abs string, port int) (address.Target, error) {
	wantPath := abs
	if req.Line > 0 {
		wantPath += ":" + strconv.Itoa(req.Line)
		if req.End > 0 {
			wantPath += "-" + strconv.Itoa(req.End)
		}
	}
	t, err := a.addr.Build(ctx, address.Want{
		Path: wantPath, At: req.At, Commit: req.Commit, Diff: req.Diff, Compare: req.Compare, Old: req.Old,
	})
	if err != nil {
		return address.Target{}, buildErr(err)
	}
	t.URL = a.addr.Link(t, "http://127.0.0.1:"+strconv.Itoa(port))
	return t, nil
}

func (a *app) showOpen(ctx context.Context, stdio cli.IO, req openRequest, t address.Target) error {
	switch {
	case req.JSON:
		if err := ops.Encode(stdio.Out, t); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	case req.Print:
		if _, err := fmt.Fprintln(stdio.Out, t.URL); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	default:
		fmt.Fprintf(stdio.Out, "Opens %s\n", t.URL)
		a.openPage(ctx, t.URL)
	}
	return nil
}

func buildErr(err error) error {
	switch {
	case errors.Is(err, address.ErrNotInWorkspace), errors.Is(err, address.ErrUnknownRev), errors.Is(err, address.ErrNotWorktree):
		return ops.Fail(ops.ErrNotFound, "%w", err)
	case errors.Is(err, address.ErrBadAddress):
		return ops.Fail(ops.ErrValidation, "%w", err)
	}
	return err
}

// ensureHub finds the running hub or starts it in the background, then checks its health and version.
func (a *app) ensureHub(ctx context.Context, stdio cli.IO) (home.ServerInfo, error) {
	info, err := a.client.Find(ctx)
	switch {
	case errors.Is(err, hub.ErrNoHub):
		if lerr := a.legacy(ctx, a.config.Get().HubPort()); lerr != nil {
			return home.ServerInfo{}, lerr
		}
		var started bool
		info, started, err = a.startDetached(ctx, stdio, nil)
		if err != nil {
			return home.ServerInfo{}, err
		}
		if started {
			fmt.Fprintf(stdio.Err, "Arbor starts the hub in the background (pid %d).\n", info.PID)
		}
	case errors.Is(err, hub.ErrNoAnswer):
		pid, perr := a.home.ServerLockPID()
		if perr != nil {
			return home.ServerInfo{}, perr
		}
		return home.ServerInfo{}, hubNoAnswer(pid)
	case err != nil:
		return home.ServerInfo{}, err
	}
	health, err := a.client.Health(ctx, info)
	if err != nil {
		if errors.Is(err, hub.ErrNoAnswer) {
			return home.ServerInfo{}, hubNoAnswer(info.PID)
		}
		return home.ServerInfo{}, err
	}
	if health.Version != version && health.Version != "dev" && version != "dev" {
		fmt.Fprintf(stdio.Err, "The hub runs %s. This CLI is %s. Run arbor server restart to use %s.\n", health.Version, version, version)
	}
	return info, nil
}

func hubNoAnswer(pid int) error {
	return ops.Fail(ops.ErrValidation, "The hub (pid %d) holds the lock but does not answer. Run arbor server restart.", pid)
}

// legacy gives the conflict message of an Arbor 0.2 server on the port. It does not stop the server.
func (a *app) legacy(ctx context.Context, port int) error {
	if port == 0 {
		return nil
	}
	base := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if probeHub(ctx, base) {
		return nil
	}
	root, ok := probeLegacyRoot(ctx, base)
	if !ok {
		return nil
	}
	return ops.Fail(ops.ErrConflict, "An Arbor 0.2 server serves %s on port %d.\nStop it (Ctrl-C in its terminal), then run arbor again.", ops.Tilde(a.getenv("HOME"), root), port)
}

func probeHub(ctx context.Context, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var h struct {
		Kind string `json:"kind"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&h) == nil && h.Kind == "hub"
}

func probeLegacyRoot(ctx context.Context, base string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/ops", nil)
	if err != nil {
		return "", false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var list struct {
		Root string `json:"root"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil || list.Root == "" {
		return "", false
	}
	return list.Root, true
}

func (a *app) addWorkspace(ctx context.Context, info home.ServerInfo, root string) (ops.WorkspaceAdded, error) {
	var added ops.WorkspaceAdded
	err := a.client.Call(ctx, info, http.MethodPost, "/v1/workspaces/add", map[string]string{"path": root}, &added)
	if err != nil {
		var ce *hub.CallError
		if errors.As(err, &ce) {
			return ops.WorkspaceAdded{}, ops.FromCode(ce.Code, ce.Message)
		}
		return ops.WorkspaceAdded{}, err
	}
	return added, nil
}

// workspaceRoot gives the folder to add as a workspace for abs.
func (a *app) workspaceRoot(ctx context.Context, abs string) (string, error) {
	if _, ok := below(a.cfg.root, abs); ok {
		return a.cfg.root, nil
	}
	folder := existingFolder(abs)
	wt, err := a.worktreeOf(ctx, folder)
	switch {
	case err == nil:
		return wt.Path, nil
	case errors.Is(err, ops.ErrNotFound):
		return folder, nil
	default:
		return "", err
	}
}

// existingFolder gives abs as a folder, or the nearest parent folder of a missing path.
func existingFolder(abs string) string {
	path := abs
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return path
		}
		return filepath.Dir(path)
	}
	for {
		path = filepath.Dir(path)
		if _, err := os.Stat(path); err == nil {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
	}
}

// below gives path relative to dir, when path is dir or is under it.
func below(dir, path string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// worktreeOf finds the worktree that holds abs. It scans from the folder of abs, so a path outside the root works.
func (a *app) worktreeOf(ctx context.Context, abs string) (scan.Worktree, error) {
	info, err := os.Stat(abs)
	if err != nil {
		return scan.Worktree{}, fmt.Errorf("%w: %s does not exist", ops.ErrNotFound, abs)
	}
	dir := abs
	if !info.IsDir() {
		dir = filepath.Dir(abs)
	}
	wt, err := scan.NewService(dir, a.cfg.depth, a.git).Resolve(ctx, abs)
	if errors.Is(err, scan.ErrNotFound) {
		return scan.Worktree{}, fmt.Errorf("%w: %s is not in a git worktree", ops.ErrNotFound, abs)
	}
	if err != nil {
		return scan.Worktree{}, fmt.Errorf("find the worktree of %s: %w", abs, err)
	}
	return wt, nil
}

func (a *app) openPage(ctx context.Context, url string) {
	if err := a.browse(ctx, url); err != nil {
		a.log.Warn("open browser failed", "url", url, "err", err)
	}
}

// openBrowser opens url with the default browser of the system.
func openBrowser(ctx context.Context, url string) error {
	var bin string
	switch runtime.GOOS {
	case "darwin":
		bin = "open"
	case "linux":
		bin = "xdg-open"
	default:
		return errors.New("open the browser: system " + runtime.GOOS + " is not supported")
	}
	if err := exec.CommandContext(ctx, bin, url).Run(); err != nil {
		return fmt.Errorf("run %s: %w", bin, err)
	}
	return nil
}
