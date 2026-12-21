package home

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// ServerInfo is the content of server.json.
type ServerInfo struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	URLs      []string  `json:"urls"`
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
