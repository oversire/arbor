package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/ops"
)

type fakeWorkers struct {
	mu           sync.Mutex
	roots        []string
	transports   map[string]http.RoundTripper
	acquireErr   map[string]error
	acquireCalls map[string]int
	openPages    int
}

func (f *fakeWorkers) Lookup(path string) (string, bool) {
	clean := filepath.Clean(path)
	best := ""
	for _, root := range f.roots {
		r := filepath.Clean(root)
		if clean == r || strings.HasPrefix(clean, r+string(filepath.Separator)) {
			if len(r) > len(best) {
				best = r
			}
		}
	}
	return best, best != ""
}

func (f *fakeWorkers) Roots() []string { return slices.Clone(f.roots) }

func (f *fakeWorkers) Acquire(_ context.Context, root string) (http.RoundTripper, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquireCalls[root]++
	if err := f.acquireErr[root]; err != nil {
		return nil, nil, err
	}
	rt := f.transports[root]
	if rt == nil {
		return nil, nil, errors.New("no backend")
	}
	return rt, func() {}, nil
}

func (f *fakeWorkers) OpenPage(string) func() {
	f.mu.Lock()
	f.openPages++
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.openPages--
		f.mu.Unlock()
	}
}

func (f *fakeWorkers) calls(root string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acquireCalls[root]
}

func (f *fakeWorkers) pages() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.openPages
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestForward(t *testing.T) {
	t.Parallel()
	const (
		rootA = "/tmp/a"
		rootB = "/tmp/b"
	)
	tests := []struct {
		name       string
		roots      []string
		acquireErr map[string]error
		method     string
		target     string
		body       string
		headers    map[string]string
		token      bool
		wantStatus int
		wantRoot   string
		wantPath   string
		wantQuery  string
		wantCode   string
		noForward  string
	}{
		{
			name: "header root", roots: []string{rootA, rootB}, method: http.MethodGet, target: "/v1/echo",
			headers: map[string]string{WorkspaceHeader: rootA}, wantStatus: 200, wantRoot: rootA, wantPath: "/v1/echo",
		},
		{
			name: "header path", roots: []string{rootA, rootB}, method: http.MethodGet, target: "/v1/echo",
			headers: map[string]string{WorkspaceHeader: rootA + "/src/main.go"}, wantStatus: 200, wantRoot: rootA,
		},
		{
			name: "query workspace", roots: []string{rootA, rootB}, method: http.MethodGet,
			target:     "/v1/echo?workspace=" + url.QueryEscape(rootB) + "&x=1",
			wantStatus: 200, wantRoot: rootB, wantQuery: "x=1",
		},
		{
			name: "referer", roots: []string{rootA, rootB}, method: http.MethodGet, target: "/v1/echo",
			headers:    map[string]string{"Referer": "http://127.0.0.1:7000" + rootB + "/src/file.go"},
			wantStatus: 200, wantRoot: rootB,
		},
		{
			name: "one workspace no hint", roots: []string{rootA}, method: http.MethodGet, target: "/v1/echo",
			wantStatus: 200, wantRoot: rootA,
		},
		{
			name: "two workspaces no hint", roots: []string{rootA, rootB}, method: http.MethodGet, target: "/v1/echo",
			wantStatus: 400, wantCode: "validation",
		},
		{
			name: "path in no workspace", roots: []string{rootA, rootB}, method: http.MethodGet, target: "/v1/echo",
			headers: map[string]string{WorkspaceHeader: "/nope"}, wantStatus: 404, wantCode: "not_found",
		},
		{
			name: "hub op not forwarded", roots: []string{rootA, rootB}, method: http.MethodGet, target: "/v1/ops",
			headers: map[string]string{WorkspaceHeader: rootA}, wantStatus: 200, noForward: rootA,
		},
		{
			name: "post with no token", roots: []string{rootA, rootB}, method: http.MethodPost, target: "/v1/echo/set",
			headers: map[string]string{WorkspaceHeader: rootA}, body: "{}", wantStatus: 403, wantCode: "forbidden", noForward: rootA,
		},
		{
			name: "post with token", roots: []string{rootA, rootB}, method: http.MethodPost, target: "/v1/echo/set",
			headers: map[string]string{WorkspaceHeader: rootB}, body: "{}", token: true, wantStatus: 200, wantRoot: rootB,
		},
		{
			name: "acquire error", roots: []string{rootA}, acquireErr: map[string]error{rootA: errors.New("boom")},
			method: http.MethodGet, target: "/v1/echo", wantStatus: 500, wantCode: "internal",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeWorkers(tc.roots...)
			for _, root := range tc.roots {
				backend(t, f, root)
			}
			for root, err := range tc.acquireErr {
				f.acquireErr[root] = err
			}
			s := New(forwardRegistry(), Options{Port: testPort, Token: testToken, Workers: f})
			rec := request(t, s, tc.method, tc.target, tc.body, tc.headers, tc.token)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if tc.wantCode != "" {
				var body struct {
					Error struct{ Code, Message string } `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != tc.wantCode {
					t.Errorf("error = %s", rec.Body)
				}
				if tc.wantStatus == 500 && !strings.Contains(rec.Body.String(), "arbor server log") {
					t.Errorf("internal message does not name arbor server log: %s", rec.Body)
				}
				return
			}
			if tc.noForward != "" {
				if f.calls(tc.noForward) != 0 {
					t.Errorf("the backend was called %d times", f.calls(tc.noForward))
				}
				if tc.method == http.MethodGet && tc.target == "/v1/ops" && !strings.Contains(rec.Body.String(), `"ops"`) {
					t.Errorf("hub ops body = %s", rec.Body)
				}
				return
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("body = %s: %v", rec.Body, err)
			}
			if got["root"] != tc.wantRoot {
				t.Errorf("root = %v, want %s", got["root"], tc.wantRoot)
			}
			if tc.wantPath != "" && got["path"] != tc.wantPath {
				t.Errorf("path = %v, want %s", got["path"], tc.wantPath)
			}
			if tc.wantQuery != "" && got["query"] != tc.wantQuery {
				t.Errorf("query = %v, want %s", got["query"], tc.wantQuery)
			}
		})
	}
}

func TestForwardEvents(t *testing.T) {
	t.Parallel()
	const rootA = "/tmp/a"
	f := newFakeWorkers(rootA)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		rc := http.NewResponseController(w)
		_, _ = io.WriteString(w, "data: hi\n\n")
		_ = rc.Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(backend.Close)
	u, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.transports[rootA] = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Scheme, clone.URL.Host = u.Scheme, u.Host
		return http.DefaultTransport.RoundTrip(clone)
	})
	s := New(forwardRegistry(), Options{Port: 0, Token: testToken, Workers: f})
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	reqCtx, cancelReq := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+s.Addr()+"/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(WorkspaceHeader, rootA)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rd := bufio.NewReader(resp.Body)
	line, err := rd.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "data: hi") {
		t.Fatalf("first line = %q, %v", line, err)
	}
	if got := f.pages(); got != 1 {
		t.Errorf("open pages during the stream = %d, want 1", got)
	}
	cancelReq()
	resp.Body.Close()
	deadline := time.Now().Add(3 * time.Second)
	for f.pages() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := f.pages(); got != 0 {
		t.Errorf("open pages after the stream = %d, want 0", got)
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
}

func TestOpsRootOfWorkspace(t *testing.T) {
	t.Parallel()
	const (
		rootA = "/tmp/a"
		rootB = "/tmp/b"
	)
	reg := ops.NewRegistry()
	hub := events.NewHub(time.Hour)
	for _, op := range ops.MetaOps(reg, hub, ops.About{Version: "test"}) {
		reg.Add(op)
	}
	f := newFakeWorkers(rootA, rootB)
	s := New(reg, Options{Port: testPort, Token: testToken, Workers: f})
	tests := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"header", map[string]string{WorkspaceHeader: rootA}, rootA},
		{"referer", map[string]string{"Referer": "http://127.0.0.1:7000" + rootB + "/file.go"}, rootB},
		{"no hint", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := request(t, s, http.MethodGet, "/v1/ops", "", tc.headers, false)
			if rec.Code != 200 {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			root, hasRoot := body["root"]
			if tc.want == "" {
				if hasRoot {
					t.Errorf("root = %v, want no root key", root)
				}
				return
			}
			if !hasRoot || root != tc.want {
				t.Errorf("root = %v, want %s", root, tc.want)
			}
		})
	}
}

func newFakeWorkers(roots ...string) *fakeWorkers {

	return &fakeWorkers{

		roots: roots, transports: map[string]http.RoundTripper{},

		acquireErr: map[string]error{}, acquireCalls: map[string]int{},
	}

}

// backend makes a test server for one workspace root and records it as the transport of root.

func backend(t *testing.T, f *fakeWorkers, root string) *httptest.Server {

	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		body, _ := io.ReadAll(r.Body)

		w.Header().Set("Content-Type", "application/json")

		_ = json.NewEncoder(w).Encode(map[string]any{

			"root": root, "method": r.Method, "path": r.URL.Path, "query": r.URL.RawQuery, "body": string(body),
		})

	}))

	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)

	if err != nil {

		t.Fatal(err)

	}

	f.transports[root] = roundTripFunc(func(req *http.Request) (*http.Response, error) {

		clone := req.Clone(req.Context())

		clone.URL.Scheme, clone.URL.Host = u.Scheme, u.Host

		return http.DefaultTransport.RoundTrip(clone)

	})

	return srv

}

func forwardRegistry() *ops.Registry {

	reg := ops.NewRegistry()

	hub := events.NewHub(time.Hour)

	for _, op := range ops.MetaOps(reg, hub, ops.About{Version: "test"}) {

		reg.Add(op)

	}

	reg.Add(ops.Op{Name: "echo", Summary: "Echo", Kind: ops.Read, Scope: ops.ScopeWorkspace,

		Method: http.MethodGet, Path: "/v1/echo", Run: func(context.Context, ops.Input) (any, error) { return "local", nil }})

	reg.Add(ops.Op{Name: "echo set", Summary: "Echo set", Kind: ops.Write, Scope: ops.ScopeWorkspace,

		Method: http.MethodPost, Path: "/v1/echo/set", Run: func(context.Context, ops.Input) (any, error) { return "local", nil }})

	return reg

}

func request(t *testing.T, s *Server, method, target, body string, headers map[string]string, token bool) *httptest.ResponseRecorder {

	t.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))

	req.Host = "127.0.0.1:7000"

	if method == http.MethodPost && token {

		req.Header.Set("X-Arbor-Token", testToken)

	}

	for k, v := range headers {

		req.Header.Set(k, v)

	}

	rec := httptest.NewRecorder()

	s.Handler().ServeHTTP(rec, req)

	return rec

}
