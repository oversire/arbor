package api

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oversire/arbor/internal/ops"
)

// statusWriter keeps the status for the log. Unwrap lets http.ResponseController reach the real writer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// hostCheck lets a request through only when its Host is the listen address. This stops DNS rebinding.
func (s *Server) hostCheck(next http.Handler) http.Handler {
	port := strconv.Itoa(s.port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, p, err := net.SplitHostPort(r.Host)
		if err != nil || p != port || (host != "127.0.0.1" && !strings.EqualFold(host, "localhost")) {
			s.fail(w, fmt.Errorf("%w: host %q is not allowed", ops.ErrForbidden, r.Host), nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// tokenCheck needs the X-Arbor-Token header on each request that is not GET or HEAD.
func (s *Server) tokenCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			got := []byte(r.Header.Get("X-Arbor-Token"))
			if s.opts.Token == "" || subtle.ConstantTimeCompare(got, []byte(s.opts.Token)) != 1 {
				s.fail(w, fmt.Errorf("%w: the X-Arbor-Token header is missing or wrong", ops.ErrForbidden), nil)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "took", time.Since(start))
	})
}
