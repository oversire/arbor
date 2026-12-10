package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"time"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/web"
)

const (
	probeTimeout = time.Second
	tokenBytes   = 32
)

// local gives the commands that are not ops: serve and version.
func (a *app) local(stdio cli.IO) []cli.Local {
	return []cli.Local{
		{
			Name: "serve", Summary: "Serve the web UI on 127.0.0.1", Usage: "arbor serve [--port PORT] [--open]",
			Run: func(ctx context.Context, args []string) error { return a.serve(ctx, stdio, args) },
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
	open := fset.Bool("open", false, "open the page in the browser")
	if err := fset.Parse(args); err != nil {
		return err
	}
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
	srv := api.New(a.reg, api.Options{Port: *port, Token: token, UI: ui, Version: version})
	if err := srv.Listen(); err != nil {
		return err
	}
	url := "http://" + srv.Addr()
	fmt.Fprintf(stdio.Err, "Arbor serves %s on %s\n", a.cfg.root, url)
	if *open {
		a.openPage(ctx, url)
	}
	return srv.Serve(ctx)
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
	if port == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	url := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/v1/ops"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var list struct {
		Root string `json:"root"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil {
		return false
	}
	return list.Root == a.cfg.root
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
