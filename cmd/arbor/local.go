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

// local gives the commands that are not ops: serve and version.
func (a *app) local(stdio cli.IO) []cli.Local {
	return []cli.Local{
		{
			Name: "serve", Summary: "Serve the web UI on 127.0.0.1 and the tailnet", Usage: "arbor serve [--port PORT] [--host HOST] [--open]",
			Run: func(ctx context.Context, args []string) error { return a.serve(ctx, stdio, args) },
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
	}
}

func (a *app) serve(ctx context.Context, stdio cli.IO, args []string) error {
	fset := flag.NewFlagSet("serve", flag.ContinueOnError)
	fset.SetOutput(stdio.Err)
	port := fset.Int("port", a.cfg.port, "port to listen on")
	host := fset.String("host", "", "127.0.0.1 for loopback only, tailnet, or an address with token access (for example 0.0.0.0). Default: 127.0.0.1 and the tailnet")
	open := fset.Bool("open", false, "open the page in the browser")
	if err := fset.Parse(args); err != nil {
		return err
	}
	mode := modeOf(*host)
	if a.probe(ctx, *port) {
		url := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
		fmt.Fprintf(stdio.Err, "Arbor already serves %s on %s\n", a.cfg.root, url)
		if *open {
			a.openPage(ctx, url)
		}
		return nil
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	ui, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return fmt.Errorf("open the embedded UI: %w", err)
	}
	srv := api.New(a.reg, api.Options{
		Port: *port, Token: token, UI: ui, Version: version, Peers: a.tailnet,
		Home: a.getenv("HOME"), Redirect: a.addr.Redirect,
	})
	if err := a.listen(ctx, srv, mode, *host); err != nil {
		return err
	}
	urls := srv.URLs()
	a.printURLs(stdio.Err, nil, urls)
	if *open {
		a.openPage(ctx, urls[0])
	}
	if mode == hostLoopback || mode == hostToken {
		return srv.Serve(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { a.tailnetLoop(ctx, srv, mode == hostTailnet, stdio.Err) })
	err = srv.Serve(ctx)
	cancel()
	wg.Wait()
	return err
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

// tailnetLoop reads the tailnet each minute. It opens and closes the tailnet listeners and prints the changed URLs.
func (a *app) tailnetLoop(ctx context.Context, srv *api.Server, forced bool, out io.Writer) {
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
		a.printURLs(out, before, srv.URLs())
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

// printURLs prints a line for each new URL and for each URL that went away.
func (a *app) printURLs(out io.Writer, before, after []string) {
	for _, u := range after {
		if !slices.Contains(before, u) {
			fmt.Fprintf(out, "Arbor serves %s on %s\n", a.cfg.root, u)
		}
	}
	for _, u := range before {
		if !slices.Contains(after, u) {
			fmt.Fprintf(out, "Arbor closes the listener on %s\n", u)
		}
	}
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

// probe tells if an Arbor for the same root already answers on the port.
func (a *app) probe(ctx context.Context, port int) bool {
	root, ok := a.serverRoot(ctx, port)
	return ok && root == a.cfg.root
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
