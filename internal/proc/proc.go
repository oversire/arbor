// Package proc owns the wiring of an Arbor process: the services, the registry,
// the hub and the worker serve flows.
package proc

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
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

// Config holds the global flags of a process. Hub is true for a hub, which has no root of its own.
type Config struct {
	Root    string
	Depth   int
	Hub     bool
	Getenv  func(string) string
	Version string
}

// Tailnet is the Tailscale state that serve reads. *tailnet.Tailnet implements it.
type Tailnet interface {
	Self(ctx context.Context) (tailnet.Self, error)
	Own(ctx context.Context, peer netip.Addr) (bool, error)
}

// Process is the wired Arbor process: the registry and the services that the ops use.
type Process struct {
	reg        *ops.Registry
	bus        *events.Hub
	home       home.Home
	git        *git.Runner
	scan       *scan.Service
	files      *files.Service
	lib        *polyglot.Lazy
	maps       *codemap.Store
	config     *home.ConfigCache
	workspaces *home.Workspaces
	addr       *address.Resolver
	state      *hubState
	client     *hub.Client
	tailnet    Tailnet
	cfg        Config
	version    string
	getenv     func(string) string
	log        *slog.Logger
}

const (
	defaultDepth  = 4
	gitLimit      = 8
	hubInterval   = 2 * time.Second
	sqlCacheLimit = 200 << 20
)

// New wires the services and the registry of a process.
//
//nolint:gocyclo,funlen // the wiring adds each op group once.
func New(cfg Config) (*Process, error) {
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	version := cfg.Version
	if version == "" {
		version = ModuleVersion()
	}
	h, err := home.New(getenv)
	if err != nil {
		return nil, fmt.Errorf("proc: %w", err)
	}
	g := git.NewRunner(git.OSExec("git", nil), gitLimit)
	bus := events.NewHub(hubInterval)
	conf := h.NewConfigCache()
	client := hub.NewClient(h)
	p := &Process{
		reg:     ops.NewRegistry(),
		bus:     bus,
		home:    h,
		git:     g,
		scan:    scan.NewService(cfg.Root, cfg.Depth, g),
		files:   files.NewService(g, files.DefaultLimits(), bus, conf.Get),
		lib:     polyglot.NewLazy(h.LibDir()),
		config:  conf,
		client:  client,
		state:   &hubState{client: client},
		cfg:     cfg,
		version: version,
		getenv:  getenv,
		log:     slog.Default().With("source", "arbor"),
	}
	p.workspaces = h.NewWorkspaces(time.Now)
	p.tailnet = tailnet.New(tailnet.Exec{})
	aboutRoot := cfg.Root
	if cfg.Hub {
		aboutRoot = ""
	}
	p.addr = address.NewResolver(p.git, p.workspaces, getenv("HOME"), func() string {
		return fmt.Sprintf("http://127.0.0.1:%d", p.config.Get().HubPort())
	})
	for _, op := range ops.MetaOps(p.reg, p.bus, ops.About{Version: p.version, Root: aboutRoot}) {
		p.reg.Add(op)
	}
	for _, op := range ops.FindOps(p.scan, p.files) {
		p.reg.Add(op)
	}
	changesSvc := changes.NewService(p.scan, p.files, p.git, cfg.Depth)
	for _, op := range ops.ChangesOps(changesSvc) {
		p.reg.Add(op)
	}
	for _, op := range ops.EditOps(p.scan, p.files, p.home, p.config) {
		p.reg.Add(op)
	}
	for _, op := range ops.WorkspaceOps(p.workspaces, p.state, getenv("HOME"), time.Now) {
		p.reg.Add(op)
	}
	for _, op := range ops.ServerOps(p.state, h, getenv("HOME"), time.Now) {
		p.reg.Add(op)
	}
	for _, op := range ops.AddressOps(p.addr, getenv("HOME")) {
		p.reg.Add(op)
	}
	planner := clean.NewPlanner(p.scan, p.git, clean.NewGuard(p.git, time.Now), p.bus, time.Now)
	for _, op := range ops.CleanOps(planner) {
		p.reg.Add(op)
	}
	cache := codemap.NewDiskCache(h.CacheDir(), sqlCacheLimit)
	sql := sqlfront.New(sqlfront.Options{Lib: p.lib, Cache: cache})
	dbtOpts := dbt.Options{Cache: cache, EnvProfilesDir: getenv("DBT_PROFILES_DIR")}
	if userHome := getenv("HOME"); userHome != "" {
		dbtOpts.HomeProfilesDir = filepath.Join(userHome, ".dbt")
	}
	dbtFront := dbt.New(dbtOpts)
	jsCat, err := script.EmbeddedCatalog("js")
	if err != nil {
		return nil, fmt.Errorf("proc: %w", err)
	}
	js, err := script.NewJavaScript(jsCat)
	if err != nil {
		return nil, fmt.Errorf("proc: %w", err)
	}
	pyCat, err := script.EmbeddedCatalog("py")
	if err != nil {
		return nil, fmt.Errorf("proc: %w", err)
	}
	py, err := script.NewPython(pyCat)
	if err != nil {
		return nil, fmt.Errorf("proc: %w", err)
	}
	p.maps = codemap.NewStore(p.git, codemap.NewBuilder(codemap.BuilderOptions{
		Now: time.Now, Queries: sql,
		Frontends: []codemap.Frontend{codemap.NewGoIndexer(), dbtFront, sql, js, py, htmlfront.New(js)},
	}), codemap.StoreOptions{OnBuilt: p.mapBuilt})
	for _, op := range ops.MapOps(p.maps, p.scan, p.files, p.bus) {
		p.reg.Add(op)
	}
	for _, op := range ops.CostOps(p.maps, p.scan, p.files, accept.NewStore(p.git, time.Now), p.bus) {
		p.reg.Add(op)
	}
	notes := review.NewNoteStore(p.git, p.files, p.bus, ops.NewCheckoutResolver(p.scan), time.Now)
	for _, op := range ops.ReviewOps(p.scan, notes, p.home) {
		p.reg.Add(op)
	}
	p.bus.AddSource(p.scan)
	p.bus.AddSource(notes)
	p.bus.AddSource(p.files.Source(func(ctx context.Context, id string) (string, error) {
		wt, err := p.scan.Resolve(ctx, id)
		return wt.Path, err
	}))
	return p, nil
}

// ModuleVersion gives the version of the Arbor module in the build info, with no v.
// It gives dev when Arbor is the main module, when the version is (devel), or when there is no build info.
func ModuleVersion() string {
	const module = "github.com/oversire/arbor"
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Path == module {
		return "dev"
	}
	for _, dep := range info.Deps {
		if dep.Path != module {
			continue
		}
		v := strings.TrimPrefix(dep.Version, "v")
		if v == "" || v == "(devel)" {
			return "dev"
		}
		return v
	}
	return "dev"
}

// Bus gives the event hub.
func (p *Process) Bus() *events.Hub {
	return p.bus
}

// Close frees the resources of the process: the code map builds, then the SQL library.
func (p *Process) Close() {
	if err := p.maps.Close(); err != nil {
		p.log.Warn("stop the code map builds", "err", err)
	}
	if err := p.lib.Close(); err != nil {
		p.log.Warn("close the SQL library", "err", err)
	}
}

// Config gives the cached config.json.
func (p *Process) Config() *home.ConfigCache {
	return p.config
}

// Depth gives the scan depth of the process.
func (p *Process) Depth() int {
	return p.cfg.Depth
}

// Git gives the git runner.
func (p *Process) Git() *git.Runner {
	return p.git
}

// Home gives the Arbor folder.
func (p *Process) Home() home.Home {
	return p.home
}

// Registry gives the op registry.
func (p *Process) Registry() *ops.Registry {
	return p.reg
}

// Resolver gives the address resolver.
func (p *Process) Resolver() *address.Resolver {
	return p.addr
}

// Scan gives the scan service.
func (p *Process) Scan() *scan.Service {
	return p.scan
}

// SetTailnet sets the Tailscale state that serve reads.
func (p *Process) SetTailnet(t Tailnet) {
	p.tailnet = t
}

// Workspaces gives the workspace list.
func (p *Process) Workspaces() *home.Workspaces {
	return p.workspaces
}

// mapBuilt tells the clients of a worktree that a new code map index is ready.
// The store calls it when a build ends that a stale answer served.
func (p *Process) mapBuilt(ctx context.Context, dir string) {
	wt, err := p.scan.Resolve(ctx, dir)
	if err != nil {
		p.log.Debug("find the worktree of a code map build", "dir", dir, "err", err)
		return
	}
	p.bus.Publish(events.Event{Kind: "map.indexed", Worktree: wt.ID})
}
