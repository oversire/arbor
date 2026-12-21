package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/ops"
)

const (
	testPort  = 7000
	testToken = "secret"
)

func TestErrorEnvelope(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"nf", fmt.Errorf("%w: gone", ops.ErrNotFound), 404, "not_found"},
		{"cf", ops.ErrConflict, 409, "conflict"},
		{"va", ops.ErrValidation, 400, "validation"},
		{"fo", ops.ErrForbidden, 403, "forbidden"},
		{"in", fmt.Errorf("boom"), 500, "internal"},
	}
	var list []ops.Op
	for _, tc := range tests {
		list = append(list, failingOp(tc.name, ops.Read, tc.err, nil))
	}
	list = append(list, failingOp("plan", ops.Destroy, ops.ErrConfirmRequired, map[string]int{"files": 3}))
	s := newTestServer(t, list...)
	for _, tc := range tests {
		rec := do(t, s, http.MethodGet, "/v1/"+tc.name+"/get", "")
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, tc.status)
		}
		var body struct {
			Error  struct{ Code, Message string } `json:"error"`
			Result any                            `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != tc.code || body.Error.Message == "" {
			t.Errorf("%s: body = %s", tc.name, rec.Body)
		}
		if body.Result != nil {
			t.Errorf("%s: result = %v", tc.name, body.Result)
		}
	}
	rec := do(t, s, http.MethodPost, "/v1/plan/do", `{}`)
	if rec.Code != 428 || !strings.Contains(rec.Body.String(), `"files": 3`) || !strings.Contains(rec.Body.String(), "confirm_required") {
		t.Errorf("confirm_required: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, http.MethodGet, "/v1/nope", ""); rec.Code != 404 || !strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Errorf("unknown route: %d %s", rec.Code, rec.Body)
	}
}

func TestQueryAndBodyInput(t *testing.T) {
	t.Parallel()
	args := []ops.Arg{
		{Name: "worktree", Type: ops.TypeList},
		{Name: "n", Type: ops.TypeInt},
		{Name: "all", Type: ops.TypeBool},
		{Name: "if_match", Type: ops.TypeString},
	}
	echo := func(_ context.Context, in ops.Input) (any, error) {
		return map[string]any{
			"worktree": in.List("worktree"), "n": in.Int("n"), "all": in.Bool("all"),
			"if_match": in.String("if_match"), "confirmed": in.Confirmed(),
		}, nil
	}
	s := newTestServer(t,
		ops.Op{Name: "echo get", Kind: ops.Read, Method: "GET", Path: "/v1/echo", Args: args, Run: echo},
		ops.Op{Name: "echo set", Kind: ops.Destroy, Method: "POST", Path: "/v1/echo/set", Args: args, Run: echo},
		ops.Op{Name: "echo path", Kind: ops.Read, Method: "GET", Path: "/v1/echo/{id}",
			Args: []ops.Arg{{Name: "id", Required: true}},
			Run:  func(_ context.Context, in ops.Input) (any, error) { return in.String("id"), nil }},
	)
	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		t.Helper()
		var out map[string]any
		if rec.Code != 200 {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := decode(do(t, s, http.MethodGet, "/v1/echo?worktree=a&worktree=b&n=4", ""))
	if fmt.Sprint(got["worktree"]) != "[a b]" || got["n"] != 4.0 {
		t.Errorf("GET: %v", got)
	}
	got = decode(do(t, s, http.MethodGet, "/v1/echo?worktree=a", ""))
	if fmt.Sprint(got["worktree"]) != "[a]" {
		t.Errorf("GET one: %v", got)
	}
	got = decode(do(t, s, http.MethodPost, "/v1/echo/set", `{"worktree":["x","y"],"n":2,"all":true,"confirm":true}`, "If-Match", `"rev1"`))
	if fmt.Sprint(got["worktree"]) != "[x y]" || got["n"] != 2.0 || got["all"] != true || got["confirmed"] != true || got["if_match"] != `"rev1"` {
		t.Errorf("POST: %v", got)
	}
	got = decode(do(t, s, http.MethodPost, "/v1/echo/set", ``))
	if got["confirmed"] != false {
		t.Errorf("POST with no body: %v", got)
	}
	if rec := do(t, s, http.MethodPost, "/v1/echo/set", `{"nope":1}`); rec.Code != 400 {
		t.Errorf("unknown key: status %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/v1/echo/set", `[1]`); rec.Code != 400 {
		t.Errorf("array body: status %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/v1/echo/set", `null`); rec.Code != 200 {
		t.Errorf("null body: status %d", rec.Code)
	}
	if rec := do(t, s, http.MethodGet, "/v1/echo/abc", ""); rec.Body.String() != "\"abc\"\n" {
		t.Errorf("path value: %q", rec.Body)
	}
}

func TestUIIndexToken(t *testing.T) {
	t.Parallel()
	s := newTestServer(t)
	for _, p := range []string{"/", "/x/y", "/index.html"} {
		rec := do(t, s, http.MethodGet, p, "")
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, `<meta name="arbor-token" content="secret">`) || !strings.Contains(body, `<meta name="arbor-home" content="">`) {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control = %q", p, rec.Header().Get("Cache-Control"))
		}
	}
	rec := do(t, s, http.MethodGet, "/assets/a.js", "")
	if rec.Body.String() != "console.log(1)" || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("asset: %q %v", rec.Body, rec.Header())
	}
	if rec := do(t, s, http.MethodGet, "/assets/missing.js", ""); rec.Code != 404 {
		t.Errorf("missing asset: %d", rec.Code)
	}
	if rec := do(t, s, http.MethodPost, "/x", ""); rec.Code != 400 {
		t.Errorf("POST to the UI: %d", rec.Code)
	}

	empty := New(ops.NewRegistry(), Options{Port: testPort, Token: testToken, UI: fstest.MapFS{".gitkeep": {}}})
	rec = do(t, empty, http.MethodGet, "/", "")
	if !strings.Contains(rec.Body.String(), "The UI is not built") {
		t.Errorf("empty UI: %q", rec.Body)
	}
	none := New(ops.NewRegistry(), Options{Port: testPort, Token: testToken})
	if rec := do(t, none, http.MethodGet, "/", ""); !strings.Contains(rec.Body.String(), "not built") {
		t.Errorf("nil UI: %q", rec.Body)
	}
}

func TestUIFallback(t *testing.T) {
	t.Parallel()
	var gotEsc string
	ui := fstest.MapFS{
		"index.html":  {Data: []byte("<html><head><title>x</title></head><body></body></html>")},
		"assets/a.js": {Data: []byte("console.log(1)")},
	}
	reg := ops.NewRegistry()
	s := New(reg, Options{
		Port: testPort, Token: testToken, UI: ui, Home: "/Users/me",
		Redirect: func(_ context.Context, u *url.URL, _ string) (string, bool) {
			gotEsc = u.EscapedPath()
			if u.Path == "/redirect" {
				return "/dest#L2", true
			}
			return "", false
		},
	})
	rec := do(t, s, http.MethodGet, "/Users/x/a.go", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<meta name="arbor-home" content="/Users/me">`) || !strings.Contains(rec.Body.String(), `<meta name="arbor-token" content="secret">`) {
		t.Errorf("index: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, http.MethodGet, "/assets/missing.js", ""); rec.Code != 404 || !strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Errorf("missing asset: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, s, http.MethodGet, "/redirect", "")
	if rec.Code != 302 || rec.Header().Get("Location") != "/dest#L2" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("redirect: %d %q %q", rec.Code, rec.Header().Get("Location"), rec.Header().Get("Cache-Control"))
	}
	if rec := do(t, s, http.MethodHead, "/Users/x/a.go", ""); rec.Code != 200 {
		t.Errorf("HEAD: %d", rec.Code)
	}
	if rec := do(t, s, http.MethodGet, "/v1/nope", ""); rec.Code != 404 || !strings.Contains(rec.Body.String(), `"not_found"`) {
		t.Errorf("unknown route: %d %s", rec.Code, rec.Body)
	}
	do(t, s, http.MethodGet, "/~/p/%2D/a.go", "")
	if gotEsc != "/~/p/%2D/a.go" {
		t.Errorf("escaped path = %q", gotEsc)
	}
}

func TestHandleOrigin(t *testing.T) {
	t.Parallel()
	op := ops.Op{
		Name: "origin", Kind: ops.Read, Method: http.MethodGet, Path: "/v1/origin",
		Run: func(ctx context.Context, _ ops.Input) (any, error) { return ops.Origin(ctx), nil },
	}
	s := newTestServer(t, op)
	rec := do(t, s, http.MethodGet, "/v1/origin", "")
	want := `"http://127.0.0.1:` + fmt.Sprint(testPort) + `"`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("HTTP origin: %d %s, want %s", rec.Code, rec.Body, want)
	}
	in, err := op.Input(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := op.Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("in-process origin = %v", out)
	}
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	s := newTestServer(t, failingOp("b", ops.Read, nil, 1), failingOp("a", ops.Write, nil, 1))
	got := strings.Join(s.Routes(), "|")
	if got != "GET /v1/b/get|POST /v1/a/do" {
		t.Errorf("Routes = %q", got)
	}
}

func TestListenNextPort(t *testing.T) {
	t.Parallel()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	taken := busy.Addr().(*net.TCPAddr).Port
	s := New(ops.NewRegistry(), Options{Port: taken})
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	defer s.lns[0].ln.Close()
	if s.port <= taken || s.port > taken+portTries || s.Addr() != fmt.Sprintf("127.0.0.1:%d", s.port) {
		t.Errorf("port = %d, taken = %d, addr = %s", s.port, taken, s.Addr())
	}
}

func TestSSE(t *testing.T) {
	t.Parallel()
	reg := ops.NewRegistry()
	hub := events.NewHub(time.Hour)
	for _, op := range ops.MetaOps(reg, hub, ops.About{}) {
		reg.Add(op)
	}
	s := New(reg, Options{Token: testToken})
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()

	reqCtx, cancelReq := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+s.Addr()+"/v1/events?worktree=a", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q", ct)
	}
	rd := bufio.NewReader(resp.Body)
	line, err := rd.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, `data: {"kind":"hello"`) {
		t.Fatalf("first line = %q, %v", line, err)
	}
	hub.Publish(events.Event{Kind: "x", Worktree: "a", Path: "p"})
	if _, err := rd.ReadString('\n'); err != nil { // blank line after hello
		t.Fatal(err)
	}
	line, err = rd.ReadString('\n')
	if err != nil || !strings.Contains(line, `"kind":"x"`) || !strings.Contains(line, `"path":"p"`) {
		t.Fatalf("second line = %q, %v", line, err)
	}
	cancelReq()
	if _, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Log("stream ended without an error")
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("Serve does not stop")
	}
}

func newTestServer(t *testing.T, list ...ops.Op) *Server {
	t.Helper()
	reg := ops.NewRegistry()
	for _, op := range list {
		reg.Add(op)
	}
	if err := reg.Err(); err != nil {
		t.Fatal(err)
	}
	ui := fstest.MapFS{
		"index.html":  {Data: []byte("<html><head><title>x</title></head><body></body></html>")},
		"assets/a.js": {Data: []byte("console.log(1)")},
	}
	return New(reg, Options{Port: testPort, Token: testToken, UI: ui, Version: "test"})
}

// do sends one request with the right Host. A POST gets the token.
func do(t *testing.T, s *Server, method, target, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = fmt.Sprintf("127.0.0.1:%d", testPort)
	if method == http.MethodPost {
		req.Header.Set("X-Arbor-Token", testToken)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func failingOp(name string, kind ops.Kind, err error, out any) ops.Op {
	method, path := http.MethodGet, "/v1/"+name+"/get"
	if kind != ops.Read {
		method, path = http.MethodPost, "/v1/"+name+"/do"
	}
	return ops.Op{
		Name: name, Kind: kind, Method: method, Path: path,
		Run: func(context.Context, ops.Input) (any, error) { return out, err },
	}
}
