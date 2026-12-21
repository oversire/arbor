package home

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ServerInfo is the content of server.json.
type ServerInfo struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	URLs      []string  `json:"urls"`
	Host      string    `json:"host,omitempty"`
	Owner     string    `json:"owner,omitempty"`
	Token     string    `json:"token"`
}

// OwnedBy gives the owner of the hub, or arbor when the file has no owner.
func (i ServerInfo) OwnedBy() string {
	if i.Owner == "" {
		return "arbor"
	}
	return i.Owner
}

// LogWriter appends to server.log and rotates it when it passes the limit.
type LogWriter struct {
	home  Home
	limit int64
	mu    sync.Mutex
	f     *os.File
	size  int64
}

// ErrNoServer says that server.json does not exist.
var ErrNoServer = errors.New("no server.json")

// WriteServerInfo writes server.json with mode 0600 through a temp file and a rename.
func (h Home) WriteServerInfo(info ServerInfo) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("encode server.json: %w", err)
	}
	if err := h.writeFile(h.ServerJSON(), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write server.json: %w", err)
	}
	return nil
}

// ReadServerInfo reads server.json.
func (h Home) ReadServerInfo() (ServerInfo, error) {
	data, err := os.ReadFile(h.ServerJSON())
	if errors.Is(err, os.ErrNotExist) {
		return ServerInfo{}, ErrNoServer
	}
	if err != nil {
		return ServerInfo{}, fmt.Errorf("read server.json: %w", err)
	}
	var info ServerInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return ServerInfo{}, fmt.Errorf("read %s: %w", h.ServerJSON(), err)
	}
	return info, nil
}

// RemoveServerInfo removes server.json. A missing file is not an error.
func (h Home) RemoveServerInfo() error {
	if err := os.Remove(h.ServerJSON()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove server.json: %w", err)
	}
	return nil
}

// OpenServerLog opens server.log to append, with mode 0600. A limit of 0 turns off the rotation.
func (h Home) OpenServerLog(limit int64) (*LogWriter, error) {
	if err := h.Ensure(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(h.ServerLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", h.ServerLog(), err)
	}
	size := int64(0)
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	return &LogWriter{home: h, limit: limit, f: f, size: size}, nil
}

// Write appends p. When the size passes the limit, it moves server.log to server.log.1 first.
func (w *LogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.limit > 0 && w.size > 0 && w.size+int64(len(p)) > w.limit {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("write %s: %w", w.home.ServerLog(), err)
	}
	return n, nil
}

// Close closes the log file.
func (w *LogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	if err != nil {
		return fmt.Errorf("close %s: %w", w.home.ServerLog(), err)
	}
	return nil
}

// rotate moves server.log to server.log.1 and opens a new server.log.
func (w *LogWriter) rotate() error {
	if err := w.f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", w.home.ServerLog(), err)
	}
	if err := os.Rename(w.home.ServerLog(), w.home.ServerLogOld()); err != nil {
		return fmt.Errorf("rotate %s: %w", w.home.ServerLog(), err)
	}
	f, err := os.OpenFile(w.home.ServerLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", w.home.ServerLog(), err)
	}
	w.f = f
	w.size = 0
	return nil
}

// ServerLogOld gives the path of server.log.1.
func (h Home) ServerLogOld() string {
	return filepath.Join(h.dir, "server.log.1")
}
