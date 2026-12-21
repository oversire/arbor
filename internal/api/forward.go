package api

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/oversire/arbor/internal/ops"
)

// WorkspaceHeader selects the workspace of a request to the hub.
const WorkspaceHeader = "X-Arbor-Workspace"

// forward sends a workspace op to the worker of the workspace of the request.
func (s *Server) forward(op ops.Op) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		root, err := s.workspaceOf(r)
		if err != nil {
			s.fail(w, err, nil)
			return
		}
		rt, release, err := s.opts.Workers.Acquire(r.Context(), root)
		if err != nil {
			s.fail(w, fmt.Errorf("the worker of %s does not start: %w; see arbor server log", root, err), nil)
			return
		}
		defer release()
		if r.Method == http.MethodGet && r.URL.Path == "/v1/events" {
			closePage := s.opts.Workers.OpenPage(root)
			defer closePage()
		}
		if q := r.URL.Query(); q.Has("workspace") {
			q.Del("workspace")
			r.URL.RawQuery = q.Encode()
		}
		proxy := &httputil.ReverseProxy{
			FlushInterval: -1,
			Transport:     rt,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme = "http"
				pr.Out.URL.Host = "worker"
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				s.fail(w, fmt.Errorf("the worker of %s failed: %w; see arbor server log", root, err), nil)
			},
		}
		proxy.ServeHTTP(w, r)
	}
}

// workspaceOf gives the root of the workspace of the request. It tries the header, the query,
// the path of the Referer and then the only workspace of the list.
func (s *Server) workspaceOf(r *http.Request) (string, error) {
	workers := s.opts.Workers
	if workers == nil {
		return "", fmt.Errorf("%w: no workspace list", ops.ErrValidation)
	}
	hint := false
	if v := strings.TrimSpace(r.Header.Get(WorkspaceHeader)); v != "" {
		hint = true
		if root, ok := workers.Lookup(v); ok {
			return root, nil
		}
	}
	if v := r.URL.Query().Get("workspace"); v != "" {
		hint = true
		if root, ok := workers.Lookup(v); ok {
			return root, nil
		}
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		if u, err := url.Parse(ref); err == nil && strings.HasPrefix(u.Path, "/") {
			hint = true
			if root, ok := workers.Lookup(u.Path); ok {
				return root, nil
			}
		}
	}
	if hint {
		return "", fmt.Errorf("%w: the path is in no workspace", ops.ErrNotFound)
	}
	roots := workers.Roots()
	switch len(roots) {
	case 0:
		return "", fmt.Errorf("%w: no workspace matches", ops.ErrNotFound)
	case 1:
		return roots[0], nil
	}
	return "", fmt.Errorf("%w: choose a workspace with %s", ops.ErrValidation, WorkspaceHeader)
}
