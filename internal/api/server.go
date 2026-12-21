// Package api is the HTTP server. It is thin: it decodes the input, calls the op and writes JSON.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/oversire/arbor/internal/ops"
)

// Trust is the access rule of a listener.
type Trust int

// Peers identifies the peers on the tailnet.
type Peers interface {
	Own(ctx context.Context, peer netip.Addr) (bool, error)
}

// Options is the config of the server. Peers is necessary for the tailnet listeners.
type Options struct {
	Port     int
	Token    string
	UI       fs.FS
	Version  string
	Peers    Peers
	Workers  Workers
	Health   func() any
	Home     string
	Redirect func(ctx context.Context, u *url.URL, referer string) (string, bool)
}

// Workers is the supervisor as the hub server sees it. It uses only standard types.
type Workers interface {
	Lookup(path string) (string, bool)
	Roots() []string
	Acquire(ctx context.Context, root string) (http.RoundTripper, func(), error)
	OpenPage(root string) func()
}

// Server serves the ops, the event stream and the embedded UI on one or more listeners.
type Server struct {
	reg    *ops.Registry
	opts   Options
	mux    *http.ServeMux
	routes []string
	log    *slog.Logger

	mu      sync.Mutex
	port    int
	lns     []*listener              // the loopback or the token listener
	nets    map[netip.Addr]*listener // the tailnet listeners
	names   []string                 // the tailnet names of this machine, lower case
	base    context.Context          // the context of Serve. It is nil before Serve
	stopped bool
	errc    chan error
	wg      sync.WaitGroup
	active  int
	lastEnd time.Time
}

// listener is one socket and its trust. srv is nil until Serve starts it.
type listener struct {
	ln    net.Listener
	trust Trust
	srv   *http.Server
}

const (
	// Loopback lets in a request with a loopback Host.
	Loopback Trust = iota
	// Tailnet lets in a request with a tailnet Host of this machine, from a device of the same Tailscale user.
	Tailnet
	// Token lets in a request with the token in the cookie, the header or the query.
	Token
	// Socket is a Unix socket listener with no Host check and no token check.
	Socket
)

const (
	maxBody      = 8 << 20
	pingEvery    = 15 * time.Second
	stopTimeout  = 5 * time.Second
	notBuiltPage = "The UI is not built. Run npm run build in web/.\n"
)

// ErrPortInUse says that another program holds the port.
var ErrPortInUse = errors.New("the port is in use")

// New mounts one handler for each op, and the UI.
func New(reg *ops.Registry, opts Options) *Server {
	s := &Server{
		reg: reg, opts: opts, mux: http.NewServeMux(), port: opts.Port,
		nets: map[netip.Addr]*listener{}, log: slog.Default().With("source", "api"),
	}
	for _, op := range reg.All() {
		pattern := op.Method + " " + op.Path
		s.routes = append(s.routes, pattern)
		if op.Scope == ops.ScopeWorkspace && opts.Workers != nil {
			s.mux.HandleFunc(pattern, s.forward(op))
		} else {
			s.mux.HandleFunc(pattern, s.handle(op))
		}
	}
	slices.Sort(s.routes)
	if opts.Health != nil {
		s.mux.HandleFunc("GET /v1/health", s.serveHealth)
	}
	s.mux.HandleFunc("/v1/", func(w http.ResponseWriter, _ *http.Request) {
		s.fail(w, fmt.Errorf("%w: no such route", ops.ErrNotFound), nil)
	})
	s.mux.HandleFunc("/", s.serveUI)
	return s
}

// ListenUnix listens on a Unix socket with no Host check and no token check.
func (s *Server) ListenUnix(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the old socket %s: %w", path, err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	s.mu.Lock()
	s.lns = append(s.lns, &listener{ln: ln, trust: Socket})
	s.mu.Unlock()
	return nil
}

// Listen binds 127.0.0.1:Port.
func (s *Server) Listen() error {
	return s.bind("127.0.0.1", Loopback)
}

// ListenAddr binds one token listener on host:Port.
func (s *Server) ListenAddr(host string) error {
	return s.bind(host, Token)
}

// Rebind opens a tailnet listener on the port for each new address, and closes the listeners of the addresses that went away.
// names are the names of this machine that the Host check of a tailnet listener accepts.
func (s *Server) Rebind(addrs []netip.Addr, names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || len(s.lns) == 0 {
		return
	}
	s.names = s.names[:0]
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSuffix(n, ".")); n != "" {
			s.names = append(s.names, n)
		}
	}
	want := map[netip.Addr]bool{}
	for _, a := range addrs {
		a = a.Unmap()
		if !a.IsValid() || a.IsUnspecified() || want[a] {
			continue
		}
		want[a] = true
		if s.nets[a] != nil {
			continue
		}
		ln, err := net.Listen("tcp", netip.AddrPortFrom(a, uint16(s.port)).String())
		if err != nil {
			s.log.Warn("tailnet listen", "addr", a, "err", err)
			continue
		}
		l := &listener{ln: ln, trust: Tailnet}
		s.nets[a] = l
		if s.base != nil {
			s.start(l)
		}
	}
	for a, l := range s.nets {
		if !want[a] {
			l.close(s.log)
			delete(s.nets, a)
		}
	}
}

// URLs gives the URL of each listener: loopback or token first, then the tailnet. The token URL has the token.
func (s *Server) URLs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	port := strconv.Itoa(s.port)
	var urls []string
	for _, l := range s.lns {
		if l.trust == Socket {
			continue
		}
		host, _, _ := net.SplitHostPort(l.ln.Addr().String()) //nolint:errcheck // a TCP address has a port
		if a, err := netip.ParseAddr(host); err == nil && a.IsUnspecified() {
			if name, err := os.Hostname(); err == nil {
				host = name
			}
		}
		u := "http://" + net.JoinHostPort(host, port)
		if l.trust == Token {
			u += "/?token=" + url.QueryEscape(s.opts.Token)
		}
		urls = append(urls, u)
	}
	addrs := slices.Collect(maps.Keys(s.nets))
	slices.SortFunc(addrs, netip.Addr.Compare)
	for _, a := range addrs {
		host := a.String()
		if len(s.names) > 0 {
			host = s.names[0]
		}
		if u := "http://" + net.JoinHostPort(host, port); !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls
}

// Addr gives the address of the first listener, or 127.0.0.1:<port>.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lns) > 0 {
		return s.lns[0].ln.Addr().String()
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port))
}

// Serve serves each listener until ctx ends or a loopback or token listener fails. Then it stops with a limit of 5 seconds.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	if len(s.lns) == 0 {
		s.mu.Unlock()
		return errors.New("serve: call Listen first")
	}
	s.base, s.errc = ctx, make(chan error, 1)
	for _, l := range s.listeners() {
		s.start(l)
	}
	s.mu.Unlock()
	var err error
	select {
	case e := <-s.errc:
		err = fmt.Errorf("serve: %w", e)
	case <-ctx.Done():
	}
	s.mu.Lock()
	s.stopped = true
	all := s.listeners()
	s.mu.Unlock()
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	for _, l := range all {
		if e := l.srv.Shutdown(stopCtx); e != nil {
			err = errors.Join(err, fmt.Errorf("stop server: %w", e))
		}
	}
	s.wg.Wait()
	return err
}

// Handler gives the mux with the middleware of a loopback listener.
func (s *Server) Handler() http.Handler {
	return s.handler(Loopback)
}

// Routes gives the patterns of the ops, sorted.
func (s *Server) Routes() []string {
	return slices.Clone(s.routes)
}

func (s *Server) bind(host string, trust Trust) error {
	addr := net.JoinHostPort(host, strconv.Itoa(s.opts.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("%w: %s", ErrPortInUse, addr)
		}
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	s.mu.Lock()
	s.port = ln.Addr().(*net.TCPAddr).Port
	s.lns = append(s.lns, &listener{ln: ln, trust: trust})
	s.mu.Unlock()
	return nil
}

// listeners gives all listeners. The caller holds s.mu.
func (s *Server) listeners() []*listener {
	all := slices.Clone(s.lns)
	for _, l := range s.nets {
		all = append(all, l)
	}
	return all
}

// start serves one listener. The caller holds s.mu, and Serve has started.
// A tailnet listener that fails only logs: the tailnet loop opens it again.
func (s *Server) start(l *listener) {
	base := s.base
	srv := &http.Server{
		Handler:           s.handler(l.trust),
		BaseContext:       func(net.Listener) context.Context { return base },
		ReadHeaderTimeout: 10 * time.Second,
	}
	l.srv = srv
	ln, trust, errc := l.ln, l.trust, s.errc
	s.wg.Go(func() {
		err := srv.Serve(ln)
		switch {
		case errors.Is(err, http.ErrServerClosed):
		case trust == Tailnet:
			s.log.Warn("tailnet listener failed", "addr", ln.Addr().String(), "err", err)
		default:
			select {
			case errc <- err:
			default:
			}
		}
	})
}

// handler gives the middleware chain of a trust.
func (s *Server) handler(t Trust) http.Handler {
	if t == Socket {
		return s.logRequests(s.mux)
	}
	next := s.tokenCheck(s.mux)
	switch t {
	case Tailnet:
		next = s.hostCheck(s.tailnetHost, s.peerCheck(next))
	case Token:
		next = s.tokenGate(next)
	default:
		next = s.hostCheck(loopbackHost, next)
	}
	return s.logRequests(next)
}

// LastActive gives now when a request is in flight, else the end time of the last request.
func (s *Server) LastActive() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active > 0 {
		return time.Now()
	}
	return s.lastEnd
}

// serveHealth writes the health of the hub or the worker.
func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	if err := ops.Encode(&buf, s.opts.Health()); err != nil {
		s.fail(w, err, nil)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(buf.Bytes()); err != nil {
		s.log.Debug("write health", "err", err)
	}
}

func (s *Server) handle(op ops.Op) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, confirm, err := s.decode(w, r, op)
		if err != nil {
			s.fail(w, err, nil)
			return
		}
		in, err := op.Input(raw, confirm)
		if err != nil {
			s.fail(w, err, nil)
			return
		}
		ctx := ops.WithOrigin(r.Context(), "http://"+r.Host)
		if s.opts.Workers != nil {
			if root, werr := s.workspaceOf(r); werr == nil {
				ctx = ops.WithWorkspace(ctx, root)
			}
		}
		out, err := op.Run(ctx, in)
		if err != nil {
			s.fail(w, err, out)
			return
		}
		if st, ok := out.(ops.Stream); ok {
			s.stream(w, r, st)
			return
		}
		var buf bytes.Buffer
		if err := ops.Encode(&buf, out); err != nil {
			s.fail(w, err, nil)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(buf.Bytes()); err != nil {
			s.log.Debug("write response", "err", err)
		}
	}
}

// decode reads the raw values: the query of a GET, or the JSON body of a POST.
func (s *Server) decode(w http.ResponseWriter, r *http.Request, op ops.Op) (map[string]any, bool, error) {
	raw := map[string]any{}
	confirm := false
	if r.Method == http.MethodGet {
		for k, vs := range r.URL.Query() {
			if len(vs) == 1 {
				raw[k] = vs[0]
			} else {
				raw[k] = vs
			}
		}
	} else {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
			return nil, false, fmt.Errorf("%w: read JSON body: %w", ops.ErrValidation, err)
		}
		if raw == nil {
			raw = map[string]any{}
		}
		confirm, _ = raw["confirm"].(bool)
		delete(raw, "confirm")
	}
	for _, a := range op.Args {
		if strings.Contains(op.Path, "{"+a.Name+"}") {
			raw[a.Name] = r.PathValue(a.Name)
		}
		if h := r.Header.Get("If-Match"); a.Name == "if_match" && h != "" {
			raw[a.Name] = h
		}
	}
	return raw, confirm, nil
}

// fail writes the error envelope. out is the dry-run plan of a confirm_required error.
func (s *Server) fail(w http.ResponseWriter, err error, out any) {
	code := ops.Code(err)
	if code == "internal" {
		s.log.Error("op failed", "err", err)
	}
	var buf bytes.Buffer
	if encErr := ops.Encode(&buf, ops.NewFailure(err, out)); encErr != nil {
		s.log.Error("encode failure", "err", encErr)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusOf(code))
	if _, err := w.Write(buf.Bytes()); err != nil {
		s.log.Debug("write response", "err", err)
	}
}

// stream writes server-sent events until the client or the op stops.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, st ops.Stream) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		var chunk string
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			chunk = ": ping\n\n"
		case v, ok := <-st.C:
			if !ok {
				return
			}
			data, err := json.Marshal(v)
			if err != nil {
				s.log.Error("encode event", "err", err)
				return
			}
			chunk = "data: " + string(data) + "\n\n"
		}
		if _, err := io.WriteString(w, chunk); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

// serveUI serves a file of the UI. A path that is not a file gives a redirect or index.html, with the token.
func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.fail(w, fmt.Errorf("%w: method %s is not allowed", ops.ErrValidation, r.Method), nil)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if s.opts.UI == nil {
		s.notBuilt(w)
		return
	}
	if name != "" && name != "index.html" {
		if data, err := fs.ReadFile(s.opts.UI, name); err == nil {
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "max-age=31536000, immutable")
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
			return
		}
		if strings.HasPrefix(name, "assets/") {
			s.fail(w, fmt.Errorf("%w: no such file", ops.ErrNotFound), nil)
			return
		}
	}
	if s.opts.Redirect != nil {
		if target, ok := s.opts.Redirect(r.Context(), r.URL, r.Referer()); ok {
			w.Header().Set("Location", target)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusFound)
			return
		}
	}
	index, err := fs.ReadFile(s.opts.UI, "index.html")
	if err != nil {
		s.notBuilt(w)
		return
	}
	meta := `<meta name="arbor-token" content="` + html.EscapeString(s.opts.Token) + `">` +
		`<meta name="arbor-home" content="` + html.EscapeString(s.opts.Home) + `">`
	index = bytes.Replace(index, []byte("</head>"), []byte(meta+"</head>"), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write(index); err != nil {
		s.log.Debug("write index", "err", err)
	}
}

func (s *Server) notBuilt(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if _, err := io.WriteString(w, notBuiltPage); err != nil {
		s.log.Debug("write page", "err", err)
	}
}

// close stops the listener. A listener that Serve did not start only closes its socket.
func (l *listener) close(log *slog.Logger) {
	var err error
	if l.srv != nil {
		err = l.srv.Close()
	} else {
		err = l.ln.Close()
	}
	if err != nil {
		log.Debug("close listener", "addr", l.ln.Addr().String(), "err", err)
	}
}

func statusOf(code string) int {
	switch code {
	case "not_found":
		return http.StatusNotFound
	case "conflict":
		return http.StatusConflict
	case "validation":
		return http.StatusBadRequest
	case "confirm_required":
		return http.StatusPreconditionRequired
	case "forbidden":
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}
