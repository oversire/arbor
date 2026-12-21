package proc

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/oversire/arbor/internal/api"
	ihub "github.com/oversire/arbor/internal/hub"
)

// Worker serves one workspace on a Unix socket for the hub.
func Worker(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, log *slog.Logger) error {
	fset := flag.NewFlagSet("worker", flag.ContinueOnError)
	fset.SetOutput(io.Discard)
	root := fset.String("root", "", "folder to serve")
	socket := fset.String("socket", "", "Unix socket to listen on")
	depth := fset.Int("depth", defaultDepth, "scan depth")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if *socket == "" {
		return errors.New("worker: --socket is required")
	}
	dir, err := ResolveRoot(*root)
	if err != nil {
		return err
	}
	p, err := New(Config{Root: dir, Depth: *depth, Getenv: getenv})
	if err != nil {
		return err
	}
	if err := p.reg.Err(); err != nil {
		p.Close()
		return err
	}
	if log != nil {
		p.log = log
	}
	defer p.Close()
	startedAt := time.Now()
	health := func() any {
		h := ihub.Health{Kind: "worker", Version: p.version, PID: os.Getpid(), StartedAt: startedAt, Root: dir, State: ihub.StateIndexing}
		if snap := p.scan.Last(); snap != nil {
			h.State = ihub.StateRunning
			h.Repos = len(snap.Repos)
			h.Worktrees = len(snap.Worktrees)
		}
		return h
	}
	srv := api.New(p.reg, api.Options{Version: p.version, Health: health})
	if err := srv.ListenUnix(*socket); err != nil {
		return err
	}
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if stdin == nil {
		stdin = os.Stdin
	}
	go func() {
		_, _ = io.Copy(io.Discard, stdin) //nolint:errcheck // end of file stops the worker
		cancel()
	}()
	go func() {
		if _, err := p.scan.Snapshot(serveCtx, true); err != nil {
			p.log.Debug("first scan of the worker", "err", err)
		}
	}()
	return srv.Serve(serveCtx)
}

// ResolveRoot gives the absolute path of root, with symlinks resolved.
func ResolveRoot(root string) (string, error) {
	if root == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("find the current folder: %w", err)
		}
		root = cwd
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("make %s absolute: %w", root, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve root %s: %w", abs, err)
	}
	return resolved, nil
}
