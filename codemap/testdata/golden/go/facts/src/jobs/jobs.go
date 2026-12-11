package jobs

import (
	"context"
	"database/sql"
	"net/http"
	"os"
)

// Store reads and writes the jobs.
type Store struct{ db *sql.DB }

// Load reads the jobs table.
func (s *Store) Load(ctx context.Context) error {
	_, err := s.db.QueryContext(ctx, "SELECT id, name FROM jobs WHERE done = 0")
	return err
}

// Save writes one file for each job.
func (s *Store) Save(names []string) error {
	for _, n := range names {
		if err := os.WriteFile(n, nil, 0o600); err != nil {
			return err
		}
		s.touch(n)
	}
	return nil
}

// Ping calls the server.
func Ping() error {
	_, err := http.Get("https://example.com/ping")
	return err
}

func (s *Store) touch(n string) {}
