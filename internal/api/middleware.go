package api

import (
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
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

// tokenCookie keeps the token in the browser for a token listener.
const tokenCookie = "arbor_token"

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// hostCheck lets a request through only when its Host is a name of the listener, with the port. This stops DNS rebinding.
func (s *Server) hostCheck(allow func(host string) bool, next http.Handler) http.Handler {
	port := strconv.Itoa(s.port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, p, err := net.SplitHostPort(r.Host)
		if err != nil || p != port || !allow(host) {
			s.fail(w, fmt.Errorf("%w: host %q is not allowed", ops.ErrForbidden, r.Host), nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// tailnetHost tells if host is a tailnet address with a listener, the MagicDNS name or its first label.
func (s *Server) tailnetHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, err := netip.ParseAddr(host); err == nil {
		return s.nets[a.Unmap()] != nil
	}
	return slices.Contains(s.names, host)
}

// peerCheck lets a request through only from a device of the same Tailscale user, with no tags.
func (s *Server) peerCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		own := false
		if err == nil && s.opts.Peers != nil {
			own, err = s.opts.Peers.Own(r.Context(), ap.Addr())
		}
		if !own {
			s.log.Debug("tailnet peer refused", "remote", r.RemoteAddr, "err", err)
			s.fail(w, fmt.Errorf("%w: only the devices of the same Tailscale user get access", ops.ErrForbidden), nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// tokenGate needs the token one time, on a listener that is not loopback or tailnet.
// A good ?token= sets the cookie and sends the client to the same URL with no token.
// A request from loopback with a loopback Host needs no token.
func (s *Server) tokenGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if t := q.Get("token"); t != "" && s.goodToken(t) {
			http.SetCookie(w, &http.Cookie{Name: tokenCookie, Value: s.opts.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			q.Del("token")
			// A path with a leading "//" is a host to the browser. Keep the redirect on this host.
			u := url.URL{Path: "/" + strings.TrimLeft(r.URL.Path, "/"), RawQuery: q.Encode()}
			http.Redirect(w, r, u.RequestURI(), http.StatusFound)
			return
		}
		c, err := r.Cookie(tokenCookie)
		if (err == nil && s.goodToken(c.Value)) || s.goodToken(r.Header.Get("X-Arbor-Token")) || s.fromLoopback(r) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		if _, err := io.WriteString(w, "Open the link that arbor serve printed.\n"); err != nil {
			s.log.Debug("write response", "err", err)
		}
	})
}

// fromLoopback tells if the remote is loopback and the Host is a loopback name with the port.
func (s *Server) fromLoopback(r *http.Request) bool {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	host, p, herr := net.SplitHostPort(r.Host)
	return err == nil && herr == nil && ap.Addr().Unmap().IsLoopback() &&
		p == strconv.Itoa(s.port) && (loopbackHost(host) || host == "::1")
}

// tokenCheck needs the X-Arbor-Token header on each request that is not GET or HEAD.
func (s *Server) tokenCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.goodToken(r.Header.Get("X-Arbor-Token")) {
			s.fail(w, fmt.Errorf("%w: the X-Arbor-Token header is missing or wrong", ops.ErrForbidden), nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) goodToken(t string) bool {
	return s.opts.Token != "" && subtle.ConstantTimeCompare([]byte(t), []byte(s.opts.Token)) == 1
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		s.mu.Lock()
		s.active++
		s.mu.Unlock()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			end := time.Now()
			s.mu.Lock()
			s.active--
			s.lastEnd = end
			s.mu.Unlock()
		}()
		next.ServeHTTP(sw, r)
		s.log.Debug("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "took", time.Since(start))
	})
}

func loopbackHost(host string) bool {
	return host == "127.0.0.1" || strings.EqualFold(host, "localhost")
}
