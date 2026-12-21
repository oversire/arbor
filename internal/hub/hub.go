// Package hub runs the hub process and the workers of the workspaces.
package hub

import (
	"errors"
	"fmt"
	"time"
)

// WorkerState is the state of the worker of a workspace.
type WorkerState string

// WorkerInfo describes the worker of one workspace.
type WorkerInfo struct {
	Root       string      `json:"root"`
	Worker     WorkerState `json:"worker"`
	PID        int         `json:"pid,omitempty"`
	Pages      int         `json:"pages"`
	LastUsedAt time.Time   `json:"last_used_at,omitzero"`
}

// Status is the state of the hub and of the workers.
type Status struct {
	Running    bool         `json:"running"`
	PID        int          `json:"pid,omitempty"`
	Owner      string       `json:"owner,omitempty"`
	StalePID   int          `json:"stale_pid,omitempty"`
	Version    string       `json:"version,omitempty"`
	StartedAt  time.Time    `json:"started_at,omitzero"`
	Port       int          `json:"port,omitempty"`
	URLs       []string     `json:"urls,omitempty"`
	LockFile   string       `json:"lock_file"`
	LogFile    string       `json:"log_file"`
	Workspaces []WorkerInfo `json:"workspaces"`
}

// Stopped is the answer of a stop.
type Stopped struct {
	PID     int `json:"pid"`
	Workers int `json:"workers"`
}

// Health is the body of GET /v1/health of the hub and of a worker.
type Health struct {
	Kind      string      `json:"kind"`
	Version   string      `json:"version"`
	PID       int         `json:"pid"`
	StartedAt time.Time   `json:"started_at"`
	Root      string      `json:"root,omitempty"`
	State     WorkerState `json:"state,omitempty"`
	Repos     int         `json:"repos,omitempty"`
	Worktrees int         `json:"worktrees,omitempty"`
}

// OtherOwner is the error for a hub that belongs to another program.
type OtherOwner struct {
	PID   int
	Owner string
}

// The workers of a workspace are in one of these states.
const (
	StateStopped  WorkerState = "stopped"
	StateStarting WorkerState = "starting"
	StateRunning  WorkerState = "running"
	StateIndexing WorkerState = "indexing"
	StateCrashed  WorkerState = "crashed"
)

// ErrOtherOwner says that the hub belongs to another program.
var ErrOtherOwner = errors.New("the hub belongs to another program")

// Is matches ErrOtherOwner.
func (e *OtherOwner) Is(target error) bool {
	return target == ErrOtherOwner
}

// Error gives the sentence of the owner error.
func (e *OtherOwner) Error() string {
	return fmt.Sprintf("the hub (pid %d) belongs to %s", e.PID, e.Owner)
}
