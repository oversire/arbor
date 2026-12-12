// Package accept keeps the scan findings that a reviewer accepts. All worktrees of a repo share one list.
package accept

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/oversire/arbor/internal/git"
)

var (
	ErrNotFound   = errors.New("accept: not found")
	ErrValidation = errors.New("accept: invalid input")
)

const (
	schemaVersion = 1
	maxNote       = 2000
)

// Entry is one accepted finding. It stays accepted while the code hash of the finding is the same.
type Entry struct {
	ID       string    `json:"id"`
	Rule     string    `json:"rule"`
	Symbol   string    `json:"symbol"`
	CodeHash string    `json:"code_hash"`
	Note     string    `json:"note,omitempty"`
	Worktree string    `json:"worktree"`
	At       time.Time `json:"accepted_at"`
}

// fileList is the form of accepted.json.
type fileList struct {
	Schema   int     `json:"x-arbor-accepted"`
	Accepted []Entry `json:"accepted"`
}

// Store reads and writes <git common dir>/arbor/scan/accepted.json.
type Store struct {
	git *git.Runner
	now func() time.Time
	log *slog.Logger
}

func NewStore(g *git.Runner, now func() time.Time) *Store {
	return &Store{git: g, now: now, log: slog.Default().With("source", "accept")}
}

// List gives the accepted findings of the repo of dir. A missing file gives an empty list.
func (s *Store) List(ctx context.Context, dir string) ([]Entry, error) {
	file, err := s.path(ctx, dir)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Dir(file)); errors.Is(err, os.ErrNotExist) {
		return []Entry{}, nil
	}
	unlock, err := lockFile(ctx, file+".lock", true)
	if err != nil {
		return nil, err
	}
	list, err := load(file)
	if uerr := unlock(); err == nil && uerr != nil {
		err = fmt.Errorf("unlock %s: %w", file, uerr)
	}
	return list, err
}

// Add puts the entries in the list. An entry replaces the entry with the same ID.
func (s *Store) Add(ctx context.Context, dir string, add []Entry) ([]Entry, error) {
	at := s.now().UTC().Truncate(time.Second)
	for i := range add {
		if add[i].ID == "" {
			return nil, fmt.Errorf("%w: empty id", ErrValidation)
		}
		if utf8.RuneCountInString(add[i].Note) > maxNote {
			return nil, fmt.Errorf("%w: a note has more than %d characters", ErrValidation, maxNote)
		}
		add[i].At = at
	}
	err := s.change(ctx, dir, func(list []Entry) ([]Entry, error) {
		list = slices.DeleteFunc(list, func(e Entry) bool {
			return slices.ContainsFunc(add, func(a Entry) bool { return a.ID == e.ID })
		})
		return append(list, add...), nil
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("accept", "dir", dir, "count", len(add))
	return add, nil
}

// Remove takes the IDs out of the list and gives the removed entries. An unknown ID changes nothing.
func (s *Store) Remove(ctx context.Context, dir string, ids []string) ([]Entry, error) {
	var removed []Entry
	err := s.change(ctx, dir, func(list []Entry) ([]Entry, error) {
		for _, id := range ids {
			i := slices.IndexFunc(list, func(e Entry) bool { return e.ID == id })
			if i < 0 {
				return nil, fmt.Errorf("%w: finding %s is not accepted", ErrNotFound, id)
			}
			removed = append(removed, list[i])
			list = slices.Delete(list, i, i+1)
		}
		return list, nil
	})
	if err != nil {
		return nil, err
	}
	s.log.Info("reopen", "dir", dir, "count", len(removed))
	return removed, nil
}

// change reads, edits and writes the list under the write lock.
func (s *Store) change(ctx context.Context, dir string, edit func([]Entry) ([]Entry, error)) error {
	file, err := s.path(ctx, dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(file), err)
	}
	unlock, err := lockFile(ctx, file+".lock", false)
	if err != nil {
		return err
	}
	err = rewrite(file, edit)
	if uerr := unlock(); err == nil && uerr != nil {
		err = fmt.Errorf("unlock %s: %w", file, uerr)
	}
	return err
}

func (s *Store) path(ctx context.Context, dir string) (string, error) {
	common, err := s.git.CommonDir(ctx, dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "arbor", "scan", "accepted.json"), nil
}

// Hashes maps each accepted ID to its code hash.
func Hashes(list []Entry) map[string]string {
	out := make(map[string]string, len(list))
	for _, e := range list {
		out[e.ID] = e.CodeHash
	}
	return out
}

// rewrite applies edit to the list in file, sorts it by ID and writes it.
func rewrite(file string, edit func([]Entry) ([]Entry, error)) error {
	list, err := load(file)
	if err != nil {
		return err
	}
	if list, err = edit(list); err != nil {
		return err
	}
	slices.SortFunc(list, func(a, b Entry) int { return cmp.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(fileList{Schema: schemaVersion, Accepted: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", file, err)
	}
	return writeAtomic(file, append(data, '\n'))
}

func load(file string) ([]Entry, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return []Entry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	var fl fileList
	if err := json.Unmarshal(data, &fl); err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	if fl.Accepted == nil {
		fl.Accepted = []Entry{}
	}
	return fl.Accepted, nil
}

func writeAtomic(file string, data []byte) error {
	tmp := file + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, file); err != nil {
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}
