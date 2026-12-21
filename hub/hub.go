// Package hub runs the shared Arbor hub inside another program, and finds a hub that runs.
// On a system other than darwin and linux, each function gives ErrUnsupported.
package hub

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"time"
)

// Options is the config of an embedded hub.
type Options struct {
	Home    string              // ARBOR_HOME. Empty: ARBOR_HOME of the environment, else ~/.config/arbor
	Port    int                 // 0: the config key port (7691)
	Host    string              // as arbor serve --host. Empty: loopback, plus the tailnet when Tailscale is up
	Owner   string              // the owner in server.json. Empty: "arbor"
	Version string              // empty: ModuleVersion()
	Worker  []string            // the argv of a worker before its flags, for example [exe, "arbor", "worker"]. Required
	Env     []string            // more environment for each worker
	Depth   int                 // scan depth of each worker. 0: 4
	Logger  *slog.Logger        // nil: slog.Default()
	UI      fs.FS               // nil: the embedded UI of this module
	Getenv  func(string) string // nil: os.Getenv (HOME, XDG_CACHE_HOME, DBT_PROFILES_DIR)
}

// WorkerOptions is the config of a worker.
type WorkerOptions struct {
	Stdin  io.Reader           // nil: os.Stdin. The worker stops at end of file
	Logger *slog.Logger        // nil: slog.Default()
	Getenv func(string) string // nil: os.Getenv
}

// Info is the server record of a hub that runs.
type Info struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	URLs      []string  `json:"urls"`
	Owner     string    `json:"owner"`
	Host      string    `json:"host,omitempty"`
	token     string
}

// Health is the body of GET /v1/health.
type Health struct {
	Kind      string    `json:"kind"` // hub or worker
	Version   string    `json:"version"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// Workspace is one entry of the workspace list.
type Workspace struct {
	Root       string    `json:"root"`
	Repos      int       `json:"repos"`
	Worktrees  int       `json:"worktrees"`
	Worker     string    `json:"worker"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
}

// Added is the answer of AddWorkspace.
type Added struct {
	Root    string   `json:"root"`
	Added   bool     `json:"added"`
	Inside  string   `json:"inside,omitempty"`
	TakenIn []string `json:"taken_in"`
}

// Target is the JSON of the resolve op, less the fields that only the UI reads.
type Target struct {
	Workspace string   `json:"workspace,omitempty"`
	Worktree  string   `json:"worktree,omitempty"`
	Folder    string   `json:"folder,omitempty"`
	View      string   `json:"view"`
	Rev       string   `json:"rev,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Base      string   `json:"base,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	File      string   `json:"file,omitempty"`
	Line      int      `json:"line,omitempty"`
	EndLine   int      `json:"end_line,omitempty"`
	Side      string   `json:"side,omitempty"`
	Parts     []string `json:"parts,omitempty"`
	Redirect  string   `json:"redirect,omitempty"`
	URL       string   `json:"url"`
}

// CallError is an error answer of the hub.
type CallError struct {
	Status  int
	Code    string
	Message string
}

// Sentinel errors of the package.
var (
	ErrHubRunning  = errors.New("another process runs the hub")
	ErrNoHub       = errors.New("no hub runs")
	ErrNoAnswer    = errors.New("the hub does not answer")
	ErrPortInUse   = errors.New("the port of the hub is in use")
	ErrNoWorker    = errors.New("the hub needs the argv of a worker")
	ErrUnsupported = errors.New("the Arbor hub runs only on macOS and Linux")
)

// Error gives the message of the error answer.
func (e *CallError) Error() string {
	return e.Message
}

// Loopback gives the first URL with the host 127.0.0.1. It gives "" when there is none.
func (i Info) Loopback() string {
	for _, raw := range i.URLs {
		u, err := url.Parse(raw)
		if err == nil && u.Hostname() == "127.0.0.1" {
			return raw
		}
	}
	return ""
}

// Tailnet gives the first URL that is not loopback, when Host is empty or tailnet.
func (i Info) Tailnet() string {
	if i.Host != "" && i.Host != "tailnet" {
		return ""
	}
	for _, raw := range i.URLs {
		u, err := url.Parse(raw)
		if err != nil || isLoopback(u) {
			continue
		}
		return raw
	}
	return ""
}

// Address gives the path, the query and the hash of URL, with no origin.
func (t Target) Address() string {
	u, err := url.Parse(t.URL)
	if err != nil {
		return ""
	}
	path := u.EscapedPath()
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		path += "#" + u.EscapedFragment()
	}
	return path
}

func isLoopback(u *url.URL) bool {
	host := u.Hostname()
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
