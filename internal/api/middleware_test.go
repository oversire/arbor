package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
