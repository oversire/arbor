// Package tailnet reads the Tailscale state of this machine and identifies the peers, through the tailscale CLI.
package tailnet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Runner runs one child process and gives its stdout.
type Runner interface {
	Run(ctx context.Context, exe string, args ...string) ([]byte, error)
}

// Self is this node of the tailnet. DNSName has no trailing dot.
type Self struct {
	UserID  int64
	DNSName string
	Addrs   []netip.Addr
}

// Tailnet runs the tailscale CLI. It keeps each whois answer for some minutes.
type Tailnet struct {
	run   Runner
	exe   string // empty when the CLI is not on the machine
	now   func() time.Time
	mu    sync.Mutex
	whois map[netip.Addr]answer
}

// Exec runs the process with os/exec.
type Exec struct{}

// answer is one cached result of Own.
type answer struct {
	own  bool
	err  error
	till time.Time
}

const (
	// macCLI is the CLI in the Tailscale app on macOS. The app does not put `tailscale` on the PATH.
	macCLI   = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
	cacheFor = 5 * time.Minute
	failFor  = 10 * time.Second
	timeout  = 5 * time.Second
	running  = "Running"
)

// ErrNoCLI and ErrDown are the errors of Self when Tailscale cannot serve.
var (
	ErrNoCLI = errors.New("the tailscale CLI is not on this machine")
	ErrDown  = errors.New("tailscale is not running")
)

// New finds the CLI on the PATH, then in the macOS app.
func New(run Runner) *Tailnet {
	t := &Tailnet{run: run, now: time.Now, whois: map[netip.Addr]answer{}}
	if exe, err := exec.LookPath("tailscale"); err == nil {
		t.exe = exe
	} else if _, err := os.Stat(macCLI); err == nil {
		t.exe = macCLI
	}
	return t
}

// Self runs `tailscale status --json`. It gives ErrDown when the backend is not Running.
func (t *Tailnet) Self(ctx context.Context) (Self, error) {
	var st struct {
		BackendState string
		Self         *struct {
			UserID       int64
			DNSName      string
			TailscaleIPs []string
		}
	}
	if err := t.call(ctx, &st, "status", "--json"); err != nil {
		return Self{}, err
	}
	if st.BackendState != running || st.Self == nil {
		return Self{}, fmt.Errorf("%w: state %q", ErrDown, st.BackendState)
	}
	s := Self{UserID: st.Self.UserID, DNSName: strings.TrimSuffix(st.Self.DNSName, ".")}
	for _, ip := range st.Self.TailscaleIPs {
		if a, err := netip.ParseAddr(ip); err == nil {
			s.Addrs = append(s.Addrs, a)
		}
	}
	return s, nil
}

// Own tells if the peer is a device of the same user as this machine, with no tags.
// It keeps an answer for 5 minutes and a failure for 10 seconds.
func (t *Tailnet) Own(ctx context.Context, peer netip.Addr) (bool, error) {
	peer = peer.Unmap()
	t.mu.Lock()
	a, ok := t.whois[peer]
	t.mu.Unlock()
	if ok && t.now().Before(a.till) {
		return a.own, a.err
	}
	own, err := t.lookup(ctx, peer)
	a = answer{own: own, err: err, till: t.now().Add(cacheFor)}
	if err != nil {
		a.till = t.now().Add(failFor)
	}
	t.mu.Lock()
	t.whois[peer] = a
	t.mu.Unlock()
	return own, err
}

func (t *Tailnet) lookup(ctx context.Context, peer netip.Addr) (bool, error) {
	self, err := t.Self(ctx)
	if err != nil {
		return false, err
	}
	var who struct {
		Node        struct{ Tags []string }
		UserProfile struct{ ID int64 }
	}
	if err := t.call(ctx, &who, "whois", "--json", peer.String()); err != nil {
		return false, err
	}
	return who.UserProfile.ID == self.UserID && len(who.Node.Tags) == 0, nil
}

// call runs the CLI and decodes its JSON. The macOS app CLI can print text and exit 0 while the app starts.
func (t *Tailnet) call(ctx context.Context, v any, args ...string) error {
	if t.exe == "" {
		return ErrNoCLI
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := t.run.Run(ctx, t.exe, args...)
	if err != nil {
		return fmt.Errorf("tailscale %s: %w", args[0], err)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(out), []byte("{")) {
		line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf("%w: tailscale %s: %q", ErrDown, args[0], line)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("tailscale %s: %w", args[0], err)
	}
	return nil
}

// Run runs exe and gives its stdout. The error has the first line of stderr.
func (Exec) Run(ctx context.Context, exe string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return out, fmt.Errorf("%w: %s", err, line)
	}
	return out, nil
}
