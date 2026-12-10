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
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/oversire/arbor/internal/ops"
)

// Options is the config of the server.
type Options struct {
	Port    int
	Token   string
	UI      fs.FS
	Version string
}

// Server serves the ops, the event stream and the embedded UI.
type Server struct {
	reg    *ops.Registry
	opts   Options
	mux    *http.ServeMux
	ln     net.Listener
	port   int
	routes []string
	log    *slog.Logger
}

const (
	maxBody      = 8 << 20
	portTries    = 20
	pingEvery    = 15 * time.Second
	stopTimeout  = 5 * time.Second
	notBuiltPage = "The UI is not built. Run npm run build in web/.\n"
)

// New mounts one handler for each op, and the UI.
func New(reg *ops.Registry, opts Options) *Server {
	s := &Server{reg: reg, opts: opts, mux: http.NewServeMux(), port: opts.Port, log: slog.Default().With("source", "api")}
	for _, op := range reg.All() {
		pattern := op.Method + " " + op.Path
		s.routes = append(s.routes, pattern)
		s.mux.HandleFunc(pattern, s.handle(op))
	}
	slices.Sort(s.routes)
	s.mux.HandleFunc("/v1/", func(w http.ResponseWriter, _ *http.Request) {
		s.fail(w, fmt.Errorf("%w: no such route", ops.ErrNotFound), nil)
	})
	s.mux.HandleFunc("/", s.serveUI)
	return s
}

// Listen binds 127.0.0.1:Port. When the port is in use, it tries the next ports.
func (s *Server) Listen() error {
	var lastErr error
	for p := s.opts.Port; p <= s.opts.Port+portTries; p++ {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			s.ln = ln
			s.port = ln.Addr().(*net.TCPAddr).Port
			return nil
		}
		lastErr = err
		if !errors.Is(err, syscall.EADDRINUSE) || s.opts.Port == 0 {
			break
		}
	}
	return fmt.Errorf("listen from port %d: %w", s.opts.Port, lastErr)
}

// Addr gives 127.0.0.1:<port>.
func (s *Server) Addr() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port))
}

// Serve serves until ctx ends. Then it stops with a limit of 5 seconds.
func (s *Server) Serve(ctx context.Context) error {
	if s.ln == nil {
		return errors.New("serve: call Listen first")
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(s.ln) }()
	select {
	case err := <-done:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if err := srv.Shutdown(stopCtx); err != nil {
		return fmt.Errorf("stop server: %w", err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// Handler gives the mux with the middleware.
func (s *Server) Handler() http.Handler {
	return s.logRequests(s.hostCheck(s.tokenCheck(s.mux)))
}

// Routes gives the patterns of the ops, sorted.
func (s *Server) Routes() []string {
	return slices.Clone(s.routes)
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
		out, err := op.Run(r.Context(), in)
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

// serveUI serves a file of the UI. A path that is not a file gives index.html, with the token.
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
	index, err := fs.ReadFile(s.opts.UI, "index.html")
	if err != nil {
		s.notBuilt(w)
		return
	}
	meta := `<meta name="arbor-token" content="` + html.EscapeString(s.opts.Token) + `">`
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
