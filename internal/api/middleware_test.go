package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/ops"
)

func TestHostCheck(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, failingOp("ok", ops.Read, nil, map[string]int{"a": 1}))
	tests := []struct {
		host string
		want int
	}{
		{fmt.Sprintf("127.0.0.1:%d", testPort), 200},
		{fmt.Sprintf("localhost:%d", testPort), 200},
		{fmt.Sprintf("evil.test:%d", testPort), 403},
		{"127.0.0.1:1", 403},
		{"127.0.0.1", 403},
	}
	for _, tc := range tests {
		req := httptest.NewRequest(http.MethodGet, "/v1/ok/get", nil)
		req.Host = tc.host
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("host %q: status %d, want %d", tc.host, rec.Code, tc.want)
		}
		if tc.want == 403 && !strings.Contains(rec.Body.String(), `"forbidden"`) {
			t.Errorf("host %q: body %s", tc.host, rec.Body)
		}
	}
}

func TestTokenCheck(t *testing.T) {
	t.Parallel()
	called := 0
	post := ops.Op{Name: "do it", Kind: ops.Write, Method: http.MethodPost, Path: "/v1/do",
		Run: func(context.Context, ops.Input) (any, error) { called++; return "ok", nil }}
	s := newTestServer(t, post, failingOp("ok", ops.Read, nil, 1))
	send := func(method, target, token string) int {
		req := httptest.NewRequest(method, target, nil)
		req.Host = fmt.Sprintf("127.0.0.1:%d", testPort)
		if token != "" {
			req.Header.Set("X-Arbor-Token", token)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if got := send(http.MethodPost, "/v1/do", ""); got != 403 {
		t.Errorf("no token: %d", got)
	}
	if got := send(http.MethodPost, "/v1/do", "wrong"); got != 403 {
		t.Errorf("wrong token: %d", got)
	}
	if called != 0 {
		t.Error("op ran without a token")
	}
	if got := send(http.MethodPost, "/v1/do", testToken); got != 200 || called != 1 {
		t.Errorf("right token: %d, called %d", got, called)
	}
	if got := send(http.MethodGet, "/v1/ok/get", ""); got != 200 {
		t.Errorf("GET with no token: %d", got)
	}
	empty := New(ops.NewRegistry(), Options{Port: testPort})
	req := httptest.NewRequest(http.MethodPost, "/v1/x", nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", testPort)
	rec := httptest.NewRecorder()
	empty.Handler().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("server with no token: %d", rec.Code)
	}
}

// fakePeers answers Own from a map. A missing peer gives an error.
type fakePeers map[netip.Addr]bool

func (f fakePeers) Own(_ context.Context, peer netip.Addr) (bool, error) {
	own, ok := f[peer]
	if !ok {
		return false, errors.New("peer not found")
	}
	return own, nil
}

var testPeers = fakePeers{netip.MustParseAddr("100.64.0.2"): true, netip.MustParseAddr("100.64.0.3"): false}

func TestTailnetTrust(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, ops.Op{Name: "do it", Kind: ops.Write, Method: http.MethodPost, Path: "/v1/do",
		Run: func(context.Context, ops.Input) (any, error) { return "ok", nil }})
	s.opts.Peers = testPeers
	s.names = []string{"mbp.example.ts.net", "mbp"}
	h := s.handler(Tailnet)
	tests := []struct {
		name, method, host, remote, token string
		want                              int
	}{
		{"own peer, MagicDNS name", http.MethodGet, "mbp.example.ts.net:7000", "100.64.0.2:5000", "", 200},
		{"own peer, first label", http.MethodGet, "MBP:7000", "100.64.0.2:5000", "", 200},
		{"own peer, trailing dot", http.MethodGet, "mbp.example.ts.net.:7000", "100.64.0.2:5000", "", 200},
		{"other user", http.MethodGet, "mbp:7000", "100.64.0.3:5000", "", 403},
		{"unknown peer", http.MethodGet, "mbp:7000", "100.64.0.4:5000", "", 403},
		{"bad host", http.MethodGet, "evil.test:7000", "100.64.0.2:5000", "", 403},
		{"loopback host", http.MethodGet, "127.0.0.1:7000", "100.64.0.2:5000", "", 403},
		{"wrong port", http.MethodGet, "mbp:7001", "100.64.0.2:5000", "", 403},
		{"POST with no token", http.MethodPost, "mbp:7000", "100.64.0.2:5000", "", 403},
		{"POST with the token", http.MethodPost, "mbp:7000", "100.64.0.2:5000", testToken, 200},
	}
	for _, tc := range tests {
		target := "/"
		if tc.method == http.MethodPost {
			target = "/v1/do"
		}
		req := httptest.NewRequest(tc.method, target, nil)
		req.Host, req.RemoteAddr = tc.host, tc.remote
		if tc.token != "" {
			req.Header.Set("X-Arbor-Token", tc.token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body)
		}
		if tc.want == 200 && tc.method == http.MethodGet && !strings.Contains(rec.Body.String(), `<meta name="arbor-token" content="secret">`) {
			t.Errorf("%s: no token meta: %s", tc.name, rec.Body)
		}
	}
}

func TestTokenTrust(t *testing.T) {
	t.Parallel()
	called := 0
	s := newTestServer(t, ops.Op{Name: "do it", Kind: ops.Write, Method: http.MethodPost, Path: "/v1/do",
		Run: func(context.Context, ops.Input) (any, error) { called++; return "ok", nil }})
	h := s.handler(Token)
	send := func(method, target, host, remote string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Host, req.RemoteAddr = host, remote
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	const lan, remote = "192.168.1.5:7000", "192.168.1.9:5000"

	rec := send(http.MethodGet, "/", lan, remote)
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "Open the link that arbor serve printed.") {
		t.Errorf("no token: %d %s", rec.Code, rec.Body)
	}
	if rec := send(http.MethodGet, "/?token=wrong", lan, remote); rec.Code != 401 {
		t.Errorf("wrong query token: %d", rec.Code)
	}

	rec = send(http.MethodGet, "/x?wt=a&token="+testToken, lan, remote)
	cookies := rec.Result().Cookies()
	if rec.Code != 302 || rec.Header().Get("Location") != "/x?wt=a" || len(cookies) != 1 {
		t.Fatalf("query token: %d, Location %q, cookies %v", rec.Code, rec.Header().Get("Location"), cookies)
	}
	c := cookies[0]
	if c.Name != "arbor_token" || c.Value != testToken || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" {
		t.Errorf("cookie = %+v", c)
	}

	if rec := send(http.MethodGet, "//evil.test/x?token="+testToken, lan, remote); rec.Header().Get("Location") != "/evil.test/x" {
		t.Errorf("query token with a // path: Location %q", rec.Header().Get("Location"))
	}

	rec = send(http.MethodGet, "/", lan, remote, "Cookie", c.String())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<meta name="arbor-token"`) {
		t.Errorf("cookie: %d %s", rec.Code, rec.Body)
	}
	if rec := send(http.MethodGet, "/", lan, remote, "Cookie", "arbor_token=wrong"); rec.Code != 401 {
		t.Errorf("wrong cookie: %d", rec.Code)
	}
	if rec := send(http.MethodGet, "/", lan, remote, "X-Arbor-Token", testToken); rec.Code != 200 {
		t.Errorf("header token: %d", rec.Code)
	}
	if rec := send(http.MethodPost, "/v1/do", lan, remote, "Cookie", c.String()); rec.Code != 403 || called != 0 {
		t.Errorf("POST with the cookie only: %d, called %d", rec.Code, called)
	}
	if rec := send(http.MethodPost, "/v1/do", lan, remote, "Cookie", c.String(), "X-Arbor-Token", testToken); rec.Code != 200 || called != 1 {
		t.Errorf("POST with the header: %d, called %d", rec.Code, called)
	}

	for _, tc := range []struct {
		host, remote string
		want         int
	}{
		{"127.0.0.1:7000", "127.0.0.1:5000", 200},
		{"localhost:7000", "[::1]:5000", 200},
		{"[::1]:7000", "[::1]:5000", 200},
		{"evil.test:7000", "127.0.0.1:5000", 401},
		{"127.0.0.1:7000", remote, 401},
	} {
		if rec := send(http.MethodGet, "/", tc.host, tc.remote); rec.Code != tc.want {
			t.Errorf("host %s from %s: %d, want %d", tc.host, tc.remote, rec.Code, tc.want)
		}
	}
}

func TestRebind(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	s.opts.Peers = fakePeers{netip.MustParseAddr("127.0.0.1"): true}
	if s.Rebind([]netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil); len(s.nets) != 0 {
		t.Fatal("Rebind before Listen opened a listener")
	}
	// The main listener uses a free port. The tailnet listener uses a second free port on 127.0.0.1.
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.port = free.Addr().(*net.TCPAddr).Port
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	s.lns = []*listener{{ln: first, trust: Loopback}}
	lo := netip.MustParseAddr("127.0.0.1")
	base := fmt.Sprintf("http://127.0.0.1:%d/", s.port)
	get := func() (int, error) {
		resp, err := http.Get(base)
		if err != nil {
			return 0, err
		}
		resp.Body.Close()
		return resp.StatusCode, nil
	}

	s.Rebind([]netip.Addr{lo}, []string{"mbp.example.ts.net.", "mbp"})
	urls := s.URLs()
	if len(urls) != 2 || urls[1] != fmt.Sprintf("http://mbp.example.ts.net:%d", s.port) {
		t.Errorf("URLs = %v", urls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	if code, err := get(); err != nil || code != 200 {
		t.Errorf("listener from before Serve: %d, %v", code, err)
	}
	s.Rebind(nil, nil)
	if _, err := get(); err == nil {
		t.Error("closed listener still answers")
	}
	if len(s.URLs()) != 1 {
		t.Errorf("URLs after close = %v", s.URLs())
	}
	s.Rebind([]netip.Addr{lo}, nil)
	if code, err := get(); err != nil || code != 200 {
		t.Errorf("listener from after Serve: %d, %v", code, err)
	}
	if urls := s.URLs(); urls[len(urls)-1] != strings.TrimSuffix(base, "/") {
		t.Errorf("URLs with no names = %v", urls)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Serve does not stop")
	}
	if _, err := get(); err == nil {
		t.Error("tailnet listener answers after the stop")
	}
}

func TestLastActive(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	slow := ops.Op{Name: "slow", Kind: ops.Read, Method: http.MethodGet, Path: "/v1/slow",
		Run: func(context.Context, ops.Input) (any, error) {
			close(started)
			<-release
			return "ok", nil
		}}
	s := newTestServer(t, slow)
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodGet, "/v1/slow", nil)
		req.Host = fmt.Sprintf("127.0.0.1:%d", testPort)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
	}()
	<-started
	during := time.Now()
	got := s.LastActive()
	if got.Before(during.Add(-10*time.Millisecond)) || time.Since(got) > time.Second {
		t.Errorf("LastActive during the request = %v, want now (%v)", got, during)
	}
	close(release)
	<-done
	end := time.Now()
	after := s.LastActive()
	if after.Before(during) || after.After(end.Add(10*time.Millisecond)) {
		t.Errorf("LastActive after the request = %v, want the end time %v", after, end)
	}
	time.Sleep(20 * time.Millisecond)
	if again := s.LastActive(); !again.Equal(after) {
		t.Errorf("LastActive changed after the request: %v, want %v", again, after)
	}
}

func TestTokenListenerURL(t *testing.T) {
	t.Parallel()
	s := New(ops.NewRegistry(), Options{Token: "a b"})
	if err := s.ListenAddr("127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	defer s.lns[0].ln.Close()
	want := fmt.Sprintf("http://127.0.0.1:%d/?token=a+b", s.port)
	if urls := s.URLs(); len(urls) != 1 || urls[0] != want {
		t.Errorf("URLs = %v, want [%s]", urls, want)
	}
}
