package tailnet

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner answers by the first arg of the CLI and counts the calls.
type fakeRunner struct {
	mu    sync.Mutex
	out   map[string]string
	err   map[string]error
	calls map[string]int
}

func (f *fakeRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[args[0]]++
	return []byte(f.out[args[0]]), f.err[args[0]]
}

func TestSelf(t *testing.T) {
	t.Parallel()
	tn, _ := newFake(t, fixture(t, "status.json"), "")
	s, err := tn.Self(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("fd7a:115c:a1e0::1")}
	if s.UserID != 1001 || s.DNSName != "mbp.example.ts.net" || len(s.Addrs) != 2 || s.Addrs[0] != want[0] || s.Addrs[1] != want[1] {
		t.Errorf("Self = %+v", s)
	}

	stopped := strings.Replace(fixture(t, "status.json"), `"Running"`, `"Stopped"`, 1)
	for name, out := range map[string]string{"stopped": stopped, "text": "The Tailscale GUI failed to start\n"} {
		tn, _ := newFake(t, out, "")
		if _, err := tn.Self(context.Background()); !errors.Is(err, ErrDown) {
			t.Errorf("%s: err = %v, want ErrDown", name, err)
		}
	}
	none := New(&fakeRunner{})
	none.exe = ""
	if _, err := none.Self(context.Background()); !errors.Is(err, ErrNoCLI) {
		t.Errorf("no CLI: err = %v", err)
	}
}

func TestOwn(t *testing.T) {
	t.Parallel()
	whois := fixture(t, "whois.json")
	tests := []struct {
		name    string
		whois   string
		err     error
		want    bool
		wantErr bool
	}{
		{"same user", whois, nil, true, false},
		{"other user", strings.Replace(whois, `"UserProfile": {"ID": 1001`, `"UserProfile": {"ID": 3003`, 1), nil, false, false},
		{"tagged", strings.Replace(whois, `"User": 1001,`, `"User": 1001, "Tags": ["tag:server"],`, 1), nil, false, false},
		{"whois fails", "", errors.New("exit status 1: peer not found"), false, true},
	}
	peer := netip.MustParseAddr("100.64.0.2")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tn, f := newFake(t, fixture(t, "status.json"), tc.whois)
			f.err["whois"] = tc.err
			got, err := tn.Own(context.Background(), peer)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("Own = %t, %v; want %t, error %t", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestOwnCache(t *testing.T) {
	t.Parallel()
	tn, f := newFake(t, fixture(t, "status.json"), fixture(t, "whois.json"))
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tn.now = func() time.Time { return now }
	peer := netip.MustParseAddr("100.64.0.2")
	for range 3 {
		if own, err := tn.Own(context.Background(), peer); !own || err != nil {
			t.Fatalf("Own = %t, %v", own, err)
		}
	}
	if f.calls["whois"] != 1 {
		t.Errorf("whois calls = %d, want 1", f.calls["whois"])
	}
	now = now.Add(cacheFor + time.Second)
	if _, err := tn.Own(context.Background(), peer); err != nil || f.calls["whois"] != 2 {
		t.Errorf("after 5 min: err %v, whois calls %d", err, f.calls["whois"])
	}

	f.err["whois"] = errors.New("exit status 1")
	other := netip.MustParseAddr("100.64.0.3")
	for range 2 {
		if own, err := tn.Own(context.Background(), other); own || err == nil {
			t.Fatalf("failed whois: %t, %v", own, err)
		}
	}
	if f.calls["whois"] != 3 {
		t.Errorf("failed whois calls = %d, want 3", f.calls["whois"])
	}
	now = now.Add(failFor + time.Second)
	if _, err := tn.Own(context.Background(), other); err == nil || f.calls["whois"] != 4 {
		t.Errorf("failure is cached too long: whois calls %d", f.calls["whois"])
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newFake(t *testing.T, status, whois string) (*Tailnet, *fakeRunner) {
	t.Helper()
	f := &fakeRunner{out: map[string]string{"status": status, "whois": whois}, err: map[string]error{}, calls: map[string]int{}}
	tn := New(f)
	tn.exe = "tailscale"
	return tn, f
}
