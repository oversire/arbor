package store

import (
	"context"
	"net/http"
	"os"
	"os/exec"
)

// Event is one row.
type Event struct{ Kind string }

// Appender adds one row.
type Appender interface {
	// Append adds e.
	Append(ctx context.Context, e Event) error
}

// SQLStore keeps rows in a file.
type SQLStore struct{ path string }

// NewSQLStore makes a store for the file at path.
func NewSQLStore(path string) *SQLStore {
	return &SQLStore{path: path}
}

// Append writes the row to disk.
func (s *SQLStore) Append(ctx context.Context, e Event) error {
	return os.WriteFile(s.path, []byte(e.Kind), 0o600)
}

// Serve starts the HTTP server.
func (s *SQLStore) Serve() error {
	return http.ListenAndServe(":8080", nil)
}

// Backup runs one tool for each path.
func (s *SQLStore) Backup(paths []string) error {
	for _, p := range paths {
		if err := exec.Command("tar", p).Run(); err != nil {
			return err
		}
		s.mark(p)
	}
	return nil
}

func (s *SQLStore) mark(p string) {}
