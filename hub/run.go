//go:build darwin || linux

package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"

	"github.com/oversire/arbor/internal/api"
	"github.com/oversire/arbor/internal/home"
	ihub "github.com/oversire/arbor/internal/hub"
	"github.com/oversire/arbor/internal/proc"
)

// Client is the client side of a running hub.
type Client struct {
	c    *ihub.Client
	home home.Home
}

// Run runs the hub of arbor serve in this process until ctx ends.
//
//nolint:gocyclo // the error mapping has one branch for each error kind.
func Run(ctx context.Context, o Options) error {
	if len(o.Worker) == 0 {
		return ErrNoWorker
	}
	base := o.Getenv
	if base == nil {
		base = os.Getenv
	}
	getenv := func(k string) string {
		if k == "ARBOR_HOME" && o.Home != "" {
			return o.Home
		}
		return base(k)
	}
	h, err := home.New(getenv)
	if err != nil {
		return err
	}
	arborHome := h.Dir()
	depth := o.Depth
	if depth <= 0 {
		depth = 4
	}
	version := o.Version
	if version == "" {
		version = ModuleVersion()
	}
	owner := o.Owner
	if owner == "" {
		owner = "arbor"
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.Default()
	}
	env := append(slices.Clone(o.Env), "ARBOR_HOME="+arborHome)
	p, err := proc.New(proc.Config{Hub: true, Depth: depth, Getenv: getenv, Version: version})
	if err != nil {
		return err
	}
	defer p.Close()
	port := o.Port
	if port == 0 {
		port = p.Config().Get().HubPort()
	}
	err = p.Serve(ctx, proc.ServeOptions{
		Port: port, Host: o.Host, Owner: owner, Version: version,
		Worker: o.Worker, Env: env, UI: o.UI, Log: logger,
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, proc.ErrNoWorker):
		return ErrNoWorker
	case errors.Is(err, home.ErrLocked):
		var hr *proc.HubRunning
		if errors.As(err, &hr) {
			return fmt.Errorf("%w: %w", ErrHubRunning, hr)
		}
		return fmt.Errorf("%w: %s", ErrHubRunning, err.Error())
	case errors.Is(err, api.ErrPortInUse):
		return fmt.Errorf("%w: %w", ErrPortInUse, err)
	default:
		return err
	}
}

// RunWorker runs a worker of the hub. The arguments follow the command words of the host program.
func RunWorker(ctx context.Context, args []string, o WorkerOptions) error {
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.Default()
	}
	stdin := o.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	return proc.Worker(ctx, args, getenv, stdin, logger)
}

// ModuleVersion gives the version of the Arbor module in the build info, with no v.
// It gives dev when Arbor is the main module, when the version is (devel), or when there is no build info.
func ModuleVersion() string {
	return proc.ModuleVersion()
}

// HasUI tells if the embedded UI has dist/index.html.
func HasUI() bool {
	return proc.HasUI()
}

// NewClient makes the client of the hub of an Arbor folder.
func NewClient(arborHome string, getenv func(string) string) (*Client, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if arborHome != "" {
		base := getenv
		getenv = func(k string) string {
			if k == "ARBOR_HOME" {
				return arborHome
			}
			return base(k)
		}
	}
	h, err := home.New(getenv)
	if err != nil {
		return nil, err
	}
	return &Client{c: ihub.NewClient(h), home: h}, nil
}

// Find gives the server record of the running hub.
func (c *Client) Find(ctx context.Context) (Info, error) {
	si, err := c.c.Find(ctx)
	if err != nil {
		if errors.Is(err, ihub.ErrNoHub) {
			return Info{}, ErrNoHub
		}
		if errors.Is(err, ihub.ErrNoAnswer) {
			return Info{}, fmt.Errorf("%w: %w", ErrNoAnswer, err)
		}
		return Info{}, err
	}
	return infoFrom(si), nil
}

// Health gives GET /v1/health of the hub with a limit of 1 second.
func (c *Client) Health(ctx context.Context, i Info) (Health, error) {
	h, err := c.c.Health(ctx, c.serverInfo(i))
	if err != nil {
		return Health{}, mapCallErr(err)
	}
	return Health{Kind: h.Kind, Version: h.Version, PID: h.PID, StartedAt: h.StartedAt}, nil
}

// Workspaces gives GET /v1/workspaces of the hub.
func (c *Client) Workspaces(ctx context.Context, i Info) ([]Workspace, error) {
	var out struct {
		Workspaces []Workspace `json:"workspaces"`
	}
	if err := c.c.Call(ctx, c.serverInfo(i), http.MethodGet, "/v1/workspaces", nil, &out); err != nil {
		return nil, mapCallErr(err)
	}
	if out.Workspaces == nil {
		out.Workspaces = []Workspace{}
	}
	return out.Workspaces, nil
}

// AddWorkspace adds an absolute folder path as a workspace of the hub.
func (c *Client) AddWorkspace(ctx context.Context, i Info, path string) (Added, error) {
	var out Added
	in := map[string]string{"path": path}
	if err := c.c.Call(ctx, c.serverInfo(i), http.MethodPost, "/v1/workspaces/add", in, &out); err != nil {
		return Added{}, mapCallErr(err)
	}
	if out.TakenIn == nil {
		out.TakenIn = []string{}
	}
	return out, nil
}

// Resolve turns a local path or an address into a target.
func (c *Client) Resolve(ctx context.Context, i Info, target string) (Target, error) {
	var out Target
	q := url.Values{"target": {target}}
	if err := c.c.Call(ctx, c.serverInfo(i), http.MethodGet, "/v1/resolve", q, &out); err != nil {
		return Target{}, mapCallErr(err)
	}
	return out, nil
}

func (c *Client) serverInfo(i Info) home.ServerInfo {
	return home.ServerInfo{
		PID: i.PID, Port: i.Port, Version: i.Version, StartedAt: i.StartedAt,
		URLs: i.URLs, Host: i.Host, Owner: i.Owner, Token: i.token,
	}
}

func infoFrom(si home.ServerInfo) Info {
	return Info{
		PID: si.PID, Port: si.Port, Version: si.Version, StartedAt: si.StartedAt,
		URLs: si.URLs, Owner: si.OwnedBy(), Host: si.Host, token: si.Token,
	}
}

func mapCallErr(err error) error {
	var ce *ihub.CallError
	if errors.As(err, &ce) {
		return &CallError{Status: ce.Status, Code: ce.Code, Message: ce.Message}
	}
	if errors.Is(err, ihub.ErrNoAnswer) {
		return fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if errors.Is(err, ihub.ErrNoHub) {
		return ErrNoHub
	}
	return err
}
