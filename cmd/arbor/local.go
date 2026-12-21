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
	neturl "net/url"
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

const (
	hostAuto     hostMode = iota // loopback, plus the tailnet when Tailscale is up and serve_tailnet is true
	hostLoopback                 // loopback only
	hostTailnet                  // loopback plus the tailnet, which must be up
	hostToken                    // one address with token access
)

const (
	probeTimeout = time.Second
	tokenBytes   = 32
	probePorts   = 20
	tailnetEvery = time.Minute
)

// lineRe splits PATH:LINE.
var lineRe = regexp.MustCompile(`^(.+):(\d+)$`)

// local gives the commands that are not ops: serve, open, version, server restart, server log and worker.
func (a *app) local(stdio cli.IO) []cli.Local {
	return []cli.Local{
		{
			Name: "serve", Summary: "Run the hub in the foreground. arbor and arbor open start it for you",
			Usage: "arbor serve [--port PORT] [--host HOST] [--open] [--detach]",
			Run:   func(ctx context.Context, args []string) error { return a.serve(ctx, stdio, args) },
		},
		{
			Name: "open", Summary: "Print or open the page link of a file", Usage: "arbor open [PATH[:LINE]] [--diff] [--print] [--port PORT]",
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
			Run: func(ctx context.Context, args []string) error { return a.serverLog(ctx, stdio, args) },
		},
		{
			Name: "worker", Summary: "Serve one workspace on a private socket for the hub", Usage: "arbor worker --root DIR --socket PATH [--depth N]",
			Hidden: true,
			Run:    func(ctx context.Context, args []string) error { return a.worker(ctx, stdio, args) },
		},
	}
}

func (a *app) serve(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("serve", flag.ContinueOnError)
	fset.SetOutput(stdio.Err)
	port := fset.Int("port", a.config.Get().HubPort(), "port to listen on")
	host := fset.String("host", "", "127.0.0.1 for loopback only, tailnet, or an address with token access (for example 0.0.0.0). Default: 127.0.0.1 and the tailnet")
	open := fset.Bool("open", false, "open the page in the browser")
	detach := fset.Bool("detach", false, "run the hub in the background")
	detached := fset.Bool("detached", false, "")
	if err := fset.Parse(args); err != nil {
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

// serverRoot asks an Arbor on the port for its root.
func (a *app) serverRoot(ctx context.Context, port int) (string, bool) {
	if port == 0 {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	url := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/v1/ops"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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

// open prints the link of a file for the page, and opens it when a server answers.
func (a *app) open(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("open", flag.ContinueOnError)
	fset.SetOutput(stdio.Err)
	diff := fset.Bool("diff", false, "open the diff of the file")
	printOnly := fset.Bool("print", false, "print the link and do not open the browser")
	port := fset.Int("port", 0, "port of the server, default 7691 to 7711")
	var pos []string
	for {
		if err := fset.Parse(args); err != nil {
			return err
		}
		if fset.NArg() == 0 {
			break
		}
		pos = append(pos, fset.Arg(0))
		args = fset.Args()[1:]
	}
	if len(pos) > 1 {
		return errors.New("open: give one PATH")
	}
	target := "."
	if len(pos) == 1 {
		target = pos[0]
	}
	line := 0
	if m := lineRe.FindStringSubmatch(target); m != nil {
		if _, err := os.Stat(target); err != nil {
			target = m[1]
			line, _ = strconv.Atoi(m[2]) //nolint:errcheck // the pattern allows only digits
		}
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("make %s absolute: %w", target, err)
	}
	wt, err := a.worktreeOf(ctx, abs)
	if err != nil {
		return err
	}
	srvPort, root := a.findServer(ctx, *port)
	id := wt.Path
	if rel, ok := below(root, wt.Path); ok {
		id = rel
	}
	file, _ := below(wt.Path, abs)
	if file == "." {
		file = ""
	}
	kind := "code"
	if *diff {
		kind = "diff"
	}
	link := openLink(srvPort, id, file, kind, line)
	fmt.Fprintln(stdio.Out, link)
	switch {
	case root == "":
		fmt.Fprintln(stdio.Err, "No Arbor answers. Start it with arbor serve.")
	case !*printOnly:
		a.openPage(ctx, link)
	}
	return nil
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

// findServer probes one port, or the range from the default port. It gives the port and the root of the first Arbor.
func (a *app) findServer(ctx context.Context, port int) (int, string) {
	ports := []int{port}
	if port == 0 {
		ports = ports[:0]
		for p := defaultPort; p <= defaultPort+probePorts+1; p++ {
			ports = append(ports, p)
		}
	}
	for _, p := range ports {
		if root, ok := a.serverRoot(ctx, p); ok {
			return p, root
		}
	}
	return ports[0], ""
}

// openLink makes the link of state/url.ts: ?wt=..&f=..&kind=..#L<line>.
func openLink(port int, id, file, kind string, line int) string {
	q := "wt=" + neturl.QueryEscape(id)
	if file != "" {
		q += "&f=" + neturl.QueryEscape(file)
	}
	q += "&kind=" + kind
	link := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/?" + q
	if line > 0 {
		link += "#L" + strconv.Itoa(line)
	}
	return link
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
