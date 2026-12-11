// Package home owns the paths of Arbor. No other package builds a path in the Arbor folder.
//
// The cache folder holds lib/ (the polyglot SQL library), and sql/ and dbt/ (codemap.DiskCache).
package home

import (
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
