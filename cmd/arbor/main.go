// Command arbor is a local code viewer for git worktrees: diffs, review notes, light edits and a code map.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/hub"
	"github.com/oversire/arbor/internal/proc"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// config holds the global flags. They come before the command name.
type config struct {
	root      string
	rootGiven bool
	depth     int
	hub       bool
}

// app is the thin entry point: the wired process and the fields of the local commands.
type app struct {
	p        *proc.Process
	client   *hub.Client
	cfg      config
	getenv   func(string) string
	browse   func(ctx context.Context, url string) error
	exe      string
	spawnEnv []string
	log      *slog.Logger
}

const (
	defaultDepth = 4
)

// testHookOpenArgs adds flags to open in tests of run with no args. It is empty in normal runs.
var testHookOpenArgs []string //nolint:gochecknoglobals // test hook

func main() {
	level := slog.LevelInfo
	if os.Getenv("ARBOR_LOG") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, cli.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr})
	stop()
	os.Exit(code)
}

// run parses the global flags, wires the app and runs one command.
func run(ctx context.Context, args []string, getenv func(string) string, stdio cli.IO) int {
	cfg, rest, err := parseGlobal(args)
	if err != nil {
		fmt.Fprintf(stdio.Err, "arbor: %v\n", err)
		return 1
	}
	if len(rest) == 0 {
		rest = []string{"open"}
	}
	if rest[0] == "serve" {
		cfg.hub = true
	}
	a, err := wire(cfg, getenv)
	if err == nil {
		err = a.p.Registry().Err()
	}
	if err != nil {
		fmt.Fprintf(stdio.Err, "arbor: %v\n", err)
		return 1
	}
	defer a.p.Close()
	c := cli.New(a.p.Registry(), a.local(stdio), stdio)
	rest = shortForm(c, rest, os.Stat)
	if len(testHookOpenArgs) > 0 && len(rest) > 0 && rest[0] == "open" {
		rest = append(rest, testHookOpenArgs...)
	}
	return c.Run(ctx, rest)
}

// shortForm turns `arbor PATH` into `arbor open PATH` when PATH exists or is PATH:LINE.
func shortForm(c *cli.CLI, args []string, stat func(string) (fs.FileInfo, error)) []string {
	if len(args) == 0 || c.IsCommand(args) {
		return args
	}
	if _, err := stat(args[0]); err == nil {
		return append([]string{"open"}, args...)
	}
	if m := lineRe.FindStringSubmatch(args[0]); m != nil {
		if _, err := stat(m[1]); err == nil {
			return append([]string{"open"}, args...)
		}
	}
	return args
}

// parseGlobal reads --root and --depth before the command name. Later flags belong to the op.
func parseGlobal(args []string) (config, []string, error) {
	cfg := config{}
	fs := flag.NewFlagSet("arbor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.root, "root", "", "folder to scan, default the current folder")
	fs.IntVar(&cfg.depth, "depth", defaultDepth, "scan depth")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, []string{"help"}, nil
		}
		return cfg, nil, fmt.Errorf("read flags: %w", err)
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "root" {
			cfg.rootGiven = true
		}
	})
	root, err := proc.ResolveRoot(cfg.root)
	if err != nil {
		return cfg, nil, err
	}
	cfg.root = root
	return cfg, fs.Args(), nil
}

// wire makes the process and the local fields of the app.
func wire(cfg config, getenv func(string) string) (*app, error) {
	p, err := proc.New(proc.Config{Root: cfg.root, Depth: cfg.depth, Hub: cfg.hub, Getenv: getenv, Version: version})
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		p.Close()
		return nil, fmt.Errorf("wire: %w", err)
	}
	client := hub.NewClient(p.Home())
	return &app{
		p:      p,
		client: client,
		cfg:    cfg,
		getenv: getenv,
		browse: openBrowser,
		exe:    exe,
		log:    slog.Default().With("source", "arbor"),
	}, nil
}
