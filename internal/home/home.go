// Package home owns the paths of Arbor. No other package builds a path in the Arbor folder.
package home

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Home is the Arbor folder: ARBOR_HOME, or ~/.config/arbor.
type Home struct {
	dir string
}

// New finds the Arbor folder. It does not make the folder.
func New(getenv func(string) string) (Home, error) {
	if dir := getenv("ARBOR_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return Home{}, fmt.Errorf("ARBOR_HOME must be an absolute path, got %q", dir)
		}
		return Home{dir: filepath.Clean(dir)}, nil
	}
	user := getenv("HOME")
	if user == "" {
		return Home{}, errors.New("cannot find the Arbor folder: set ARBOR_HOME or HOME")
	}
	return Home{dir: filepath.Join(user, ".config", "arbor")}, nil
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

// PromptTemplate gives the path of the template of the review prompt. The file may be absent.
func (h Home) PromptTemplate() string {
	return filepath.Join(h.dir, "prompt.md")
}
