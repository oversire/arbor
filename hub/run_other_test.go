//go:build !(darwin || linux)

package hub

import (
	"context"
	"errors"
	"testing"
)

func TestUnsupported(t *testing.T) {
	t.Parallel()
	if err := Run(context.Background(), Options{Worker: []string{"arbor"}}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Run = %v, want ErrUnsupported", err)
	}
	if err := RunWorker(context.Background(), nil, WorkerOptions{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("RunWorker = %v, want ErrUnsupported", err)
	}
	if _, err := NewClient("", nil); !errors.Is(err, ErrUnsupported) {
		t.Errorf("NewClient = %v, want ErrUnsupported", err)
	}
	if got := ModuleVersion(); got != "dev" {
		t.Errorf("ModuleVersion() = %q, want dev", got)
	}
	if HasUI() {
		t.Error("HasUI() = true, want false")
	}
	c := &Client{}
	if _, err := c.Find(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Find = %v, want ErrUnsupported", err)
	}
	if _, err := c.Health(context.Background(), Info{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Health = %v, want ErrUnsupported", err)
	}
	if _, err := c.Workspaces(context.Background(), Info{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Workspaces = %v, want ErrUnsupported", err)
	}
	if _, err := c.AddWorkspace(context.Background(), Info{}, "/x"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("AddWorkspace = %v, want ErrUnsupported", err)
	}
	if _, err := c.Resolve(context.Background(), Info{}, "/x"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Resolve = %v, want ErrUnsupported", err)
	}
}
