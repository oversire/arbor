//go:build !(darwin || linux)

package hub

import "context"

// Client is the client side of a running hub.
type Client struct{}

// Run gives ErrUnsupported on this system.
func Run(context.Context, Options) error {
	return ErrUnsupported
}

// RunWorker gives ErrUnsupported on this system.
func RunWorker(context.Context, []string, WorkerOptions) error {
	return ErrUnsupported
}

// ModuleVersion gives dev on this system.
func ModuleVersion() string {
	return "dev"
}

// HasUI gives false on this system.
func HasUI() bool {
	return false
}

// NewClient gives ErrUnsupported on this system.
func NewClient(string, func(string) string) (*Client, error) {
	return nil, ErrUnsupported
}

// Find gives ErrUnsupported on this system.
func (*Client) Find(context.Context) (Info, error) {
	return Info{}, ErrUnsupported
}

// Health gives ErrUnsupported on this system.
func (*Client) Health(context.Context, Info) (Health, error) {
	return Health{}, ErrUnsupported
}

// Workspaces gives ErrUnsupported on this system.
func (*Client) Workspaces(context.Context, Info) ([]Workspace, error) {
	return nil, ErrUnsupported
}

// AddWorkspace gives ErrUnsupported on this system.
func (*Client) AddWorkspace(context.Context, Info, string) (Added, error) {
	return Added{}, ErrUnsupported
}

// Resolve gives ErrUnsupported on this system.
func (*Client) Resolve(context.Context, Info, string) (Target, error) {
	return Target{}, ErrUnsupported
}
