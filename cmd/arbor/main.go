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
	"path/filepath"
	"syscall"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/dbt"
	"github.com/oversire/arbor/codemap/htmlfront"
	"github.com/oversire/arbor/codemap/polyglot"
	"github.com/oversire/arbor/codemap/script"
	"github.com/oversire/arbor/codemap/sqlfront"
	"github.com/oversire/arbor/internal/accept"
	"github.com/oversire/arbor/internal/address"
	"github.com/oversire/arbor/internal/changes"
	"github.com/oversire/arbor/internal/clean"
	"github.com/oversire/arbor/internal/cli"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/hub"
	"github.com/oversire/arbor/internal/ops"
	"github.com/oversire/arbor/internal/review"
	"github.com/oversire/arbor/internal/scan"
	"github.com/oversire/arbor/internal/tailnet"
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

// app is the wired process: the registry and the services that the ops use.
type app struct {
	reg        *ops.Registry
	hub        *events.Hub
	home       home.Home
	workspaces *home.Workspaces
	addr       *address.Resolver
	git        *git.Runner
	scan       *scan.Service
	files      *files.Service
	lib        *polyglot.Lazy
	maps       *codemap.Store
	config     *home.ConfigCache
	client     *hub.Client
	state      *hubState
	exe        string
	spawnEnv   []string
	tailnet    tailscale
	cfg        config
	getenv     func(string) string
	browse     func(ctx context.Context, url string) error
	log        *slog.Logger
}

const (
	defaultDepth = 4
	gitLimit     = 8
	hubInterval  = 2 * time.Second
	// sqlCacheLimit is the size limit of the disk cache of the SQL analysis and the dbt macros.
	sqlCacheLimit = 200 << 20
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
		err = a.reg.Err()
	}
	if err != nil {
		fmt.Fprintf(stdio.Err, "arbor: %v\n", err)
		return 1
	}
	defer a.close()
	c := cli.New(a.reg, a.local(stdio), stdio)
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
	root, err := resolveRoot(cfg.root)
	if err != nil {
		return cfg, nil, err
	}
	cfg.root = root
	return cfg, fs.Args(), nil
}

func resolveRoot(root string) (string, error) {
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

// wire makes the services and the registry. Each later ticket adds its services and ops here.
func wire(cfg config, getenv func(string) string) (*app, error) {
	h, err := home.New(getenv)
	if err != nil {
		return nil, fmt.Errorf("wire: %w", err)
	}
	g := git.NewRunner(git.OSExec("git", nil), gitLimit)
	bus := events.NewHub(hubInterval)
	conf := h.NewConfigCache()
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("wire: %w", err)
	}
	client := hub.NewClient(h)
	a := &app{
		reg:     ops.NewRegistry(),
		hub:     bus,
		home:    h,
		git:     g,
		scan:    scan.NewService(cfg.root, cfg.depth, g),
		files:   files.NewService(g, files.DefaultLimits(), bus, conf.Get),
		lib:     polyglot.NewLazy(h.LibDir()),
		config:  conf,
		client:  client,
		state:   &hubState{client: client},
		exe:     exe,
		tailnet: tailnet.New(tailnet.Exec{}),
		cfg:     cfg,
		getenv:  getenv,
		browse:  openBrowser,
		log:     slog.Default().With("source", "arbor"),
	}
	a.workspaces = h.NewWorkspaces(time.Now)
	aboutRoot := cfg.root
	if cfg.hub {
		aboutRoot = ""
	}
	a.addr = address.NewResolver(a.git, a.workspaces, getenv("HOME"), func() string {
		return fmt.Sprintf("http://127.0.0.1:%d", a.config.Get().HubPort())
	})
	for _, op := range ops.MetaOps(a.reg, a.hub, ops.About{Version: version, Root: aboutRoot}) {
		a.reg.Add(op)
	}
	for _, op := range ops.FindOps(a.scan, a.files) {
		a.reg.Add(op)
	}
	changesSvc := changes.NewService(a.scan, a.files, a.git, cfg.depth)
	for _, op := range ops.ChangesOps(changesSvc) {
		a.reg.Add(op)
	}
	for _, op := range ops.EditOps(a.scan, a.files, a.home, a.config) {
		a.reg.Add(op)
	}
	for _, op := range ops.WorkspaceOps(a.workspaces, a.state, getenv("HOME"), time.Now) {
		a.reg.Add(op)
	}
	for _, op := range ops.ServerOps(a.state, h, getenv("HOME"), time.Now) {
		a.reg.Add(op)
	}
	for _, op := range ops.AddressOps(a.addr, getenv("HOME")) {
		a.reg.Add(op)
	}
	planner := clean.NewPlanner(a.scan, a.git, clean.NewGuard(a.git, time.Now), a.hub, time.Now)
	for _, op := range ops.CleanOps(planner) {
		a.reg.Add(op)
	}
	cache := codemap.NewDiskCache(h.CacheDir(), sqlCacheLimit)
	sql := sqlfront.New(sqlfront.Options{Lib: a.lib, Cache: cache})
	dbtOpts := dbt.Options{Cache: cache, EnvProfilesDir: getenv("DBT_PROFILES_DIR")}
	if home := getenv("HOME"); home != "" {
		dbtOpts.HomeProfilesDir = filepath.Join(home, ".dbt")
	}
	dbtFront := dbt.New(dbtOpts)
	jsCat, err := script.EmbeddedCatalog("js")
	if err != nil {
		return nil, fmt.Errorf("wire: %w", err)
	}
	js, err := script.NewJavaScript(jsCat)
	if err != nil {
		return nil, fmt.Errorf("wire: %w", err)
	}
	pyCat, err := script.EmbeddedCatalog("py")
	if err != nil {
		return nil, fmt.Errorf("wire: %w", err)
	}
	py, err := script.NewPython(pyCat)
	if err != nil {
		return nil, fmt.Errorf("wire: %w", err)
	}
	a.maps = codemap.NewStore(a.git, codemap.NewBuilder(codemap.BuilderOptions{
		Now: time.Now, Queries: sql,
		Frontends: []codemap.Frontend{codemap.NewGoIndexer(), dbtFront, sql, js, py, htmlfront.New(js)},
	}), codemap.StoreOptions{OnBuilt: a.mapBuilt})
	for _, op := range ops.MapOps(a.maps, a.scan, a.files, a.hub) {
		a.reg.Add(op)
	}
	for _, op := range ops.CostOps(a.maps, a.scan, a.files, accept.NewStore(a.git, time.Now), a.hub) {
		a.reg.Add(op)
	}
	notes := review.NewNoteStore(a.git, a.files, a.hub, ops.NewCheckoutResolver(a.scan), time.Now)
	for _, op := range ops.ReviewOps(a.scan, notes, a.home) {
		a.reg.Add(op)
	}
	a.hub.AddSource(a.scan)
	a.hub.AddSource(notes)
	a.hub.AddSource(a.files.Source(func(ctx context.Context, id string) (string, error) {
		wt, err := a.scan.Resolve(ctx, id)
		return wt.Path, err
	}))
	return a, nil
}

// mapBuilt tells the clients of a worktree that a new code map index is ready.
// The store calls it when a build ends that a stale answer served.
func (a *app) mapBuilt(ctx context.Context, dir string) {
	wt, err := a.scan.Resolve(ctx, dir)
	if err != nil {
		a.log.Debug("find the worktree of a code map build", "dir", dir, "err", err)
		return
	}
	a.hub.Publish(events.Event{Kind: "map.indexed", Worktree: wt.ID})
}

// close frees the resources of the process: the code map builds, then the SQL library.
func (a *app) close() {
	if err := a.maps.Close(); err != nil {
		a.log.Warn("stop the code map builds", "err", err)
	}
	if err := a.lib.Close(); err != nil {
		a.log.Warn("close the SQL library", "err", err)
	}
}
