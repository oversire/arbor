// Package home owns the paths of Arbor. No other package builds a path in the Arbor folder.
//
// The folder holds config.json, the hub files (server.lock, server.json, server.log, workspaces.json,
// workspaces.json.lock, run/), the notes and accept stores, and prompt.md.
// The cache folder holds lib/ (the polyglot SQL library), and sql/ and dbt/ (codemap.DiskCache).
package home

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Home is the Arbor folder (ARBOR_HOME, or ~/.config/arbor) and the cache folder.
type Home struct {
	dir, cache string
}

// New finds the Arbor folder and the cache folder. It does not make them.
// The cache is $ARBOR_HOME/cache, else $XDG_CACHE_HOME/arbor (an absolute path),
// else ~/Library/Caches/arbor on macOS and ~/.cache/arbor on other systems.
func New(getenv func(string) string) (Home, error) {
	if dir := getenv("ARBOR_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return Home{}, fmt.Errorf("ARBOR_HOME must be an absolute path, got %q", dir)
		}
		dir = filepath.Clean(dir)
		return Home{dir: dir, cache: filepath.Join(dir, "cache")}, nil
	}
	user := getenv("HOME")
	if user == "" {
		return Home{}, errors.New("cannot find the Arbor folder: set ARBOR_HOME or HOME")
	}
	h := Home{dir: filepath.Join(user, ".config", "arbor")}
	switch xdg := getenv("XDG_CACHE_HOME"); {
	case filepath.IsAbs(xdg):
		h.cache = filepath.Join(xdg, "arbor")
	case runtime.GOOS == "darwin":
		h.cache = filepath.Join(user, "Library", "Caches", "arbor")
	default:
		h.cache = filepath.Join(user, ".cache", "arbor")
	}
	return h, nil
}

func (h Home) Dir() string {
	return h.dir
}

// Ensure makes the folder.
func (h Home) Ensure() error {
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", h.dir, err)
	}
	return nil
}

// CacheDir gives the cache folder. It does not make it.
func (h Home) CacheDir() string {
	return h.cache
}

// LibDir gives the folder of the extracted polyglot library.
func (h Home) LibDir() string {
	return filepath.Join(h.cache, "lib")
}

// PromptTemplate gives the path of the template of the review prompt. The file may be absent.
func (h Home) PromptTemplate() string {
	return filepath.Join(h.dir, "prompt.md")
}

// ServerLock gives the path of server.lock.
func (h Home) ServerLock() string {
	return filepath.Join(h.dir, "server.lock")
}

// ServerJSON gives the path of server.json.
func (h Home) ServerJSON() string {
	return filepath.Join(h.dir, "server.json")
}

// ServerLog gives the path of server.log.
func (h Home) ServerLog() string {
	return filepath.Join(h.dir, "server.log")
}

// WorkspacesFile gives the path of workspaces.json.
func (h Home) WorkspacesFile() string {
	return filepath.Join(h.dir, "workspaces.json")
}

// RunDir gives the folder of the worker sockets. It does not make it.
func (h Home) RunDir() string {
	return filepath.Join(h.dir, "run")
}

// ErrSocketPath says that a socket path is too long for the system.
var ErrSocketPath = errors.New("the socket path is too long")

// maxSocketLen is the limit of sun_path on macOS (104 bytes with the final zero).
const maxSocketLen = 103

// Socket gives the socket path of the worker of root. The path has a limit of 103 bytes.
func (h Home) Socket(root string) (string, error) {
	path := filepath.Join(h.RunDir(), WorkspaceID(root)+".sock")
	if len(path) > maxSocketLen {
		return "", fmt.Errorf("%w: %s has %d bytes; set a shorter ARBOR_HOME", ErrSocketPath, path, len(path))
	}
	return path, nil
}

// WorkspaceID gives 16 hex characters of the SHA-256 of the cleaned root.
func WorkspaceID(root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return hex.EncodeToString(sum[:8])
}
