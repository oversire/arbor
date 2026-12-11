package codemap

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// DiskCache keeps small files by name (<kind>/<file>) in one folder, up to a size limit.
// Prune removes the least recently used files first. A nil *DiskCache is valid: it keeps nothing.
type DiskCache struct {
	dir   string
	limit int64
	log   *slog.Logger
	mu    sync.Mutex
	puts  int
}

// cacheFile is one file of a DiskCache, for Prune.
type cacheFile struct {
	path string
	size int64
	mod  time.Time
}

// pruneEvery is the count of puts between two prunes.
const pruneEvery = 128

// NewDiskCache gives a cache in dir with a limit of limit bytes. It does not make the folder.
func NewDiskCache(dir string, limit int64) *DiskCache {
	return &DiskCache{dir: dir, limit: limit, log: slog.Default().With("source", "codemap")}
}

// Get gives the bytes of name. Any error is a miss. A hit marks the file as used now.
func (c *DiskCache) Get(ctx context.Context, name string) ([]byte, bool) {
	if c == nil || ctx.Err() != nil {
		return nil, false
	}
	path, err := c.path(name)
	if err != nil {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now) // a stale time only makes the file go sooner
	return b, true
}

// Put writes b as name (mode 0o600, folder 0o700), through a temporary file and a rename.
// Each 128 puts, it prunes the cache.
func (c *DiskCache) Put(ctx context.Context, name string, b []byte) error {
	if c == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := c.path(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("cache put %s: %w", name, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("cache put %s: %w", name, err)
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name()) // the write error is the one that matters
		return fmt.Errorf("cache put %s: %w", name, err)
	}
	c.mu.Lock()
	c.puts++
	prune := c.puts%pruneEvery == 0
	c.mu.Unlock()
	if prune {
		if _, err := c.Prune(ctx); err != nil {
			c.log.Debug("cache prune", "err", err)
		}
	}
	return nil
}

// Prune removes the files with the oldest modification time (then by name) until the total size
// is at the limit or below. It gives the count of removed files.
func (c *DiskCache) Prune(ctx context.Context) (int, error) {
	if c == nil {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	files, total, err := c.files()
	if err != nil {
		return 0, err
	}
	slices.SortFunc(files, func(a, b cacheFile) int {
		return cmp.Or(a.mod.Compare(b.mod), cmp.Compare(a.path, b.path))
	})
	removed := 0
	for _, f := range files {
		if total <= c.limit {
			break
		}
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, fmt.Errorf("cache prune: %w", err)
		}
		total -= f.size
		removed++
	}
	return removed, nil
}

// files lists the files of all kind folders and their total size. A missing cache is empty.
func (c *DiskCache) files() ([]cacheFile, int64, error) {
	kinds, err := os.ReadDir(c.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("cache prune: %w", err)
	}
	var files []cacheFile
	var total int64
	for _, k := range kinds {
		if !k.IsDir() {
			continue
		}
		des, err := os.ReadDir(filepath.Join(c.dir, k.Name()))
		if err != nil {
			continue
		}
		for _, de := range des {
			if strings.HasPrefix(de.Name(), ".tmp-") {
				continue // a Put writes it now
			}
			info, err := de.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			files = append(files, cacheFile{filepath.Join(c.dir, k.Name(), de.Name()), info.Size(), info.ModTime()})
			total += info.Size()
		}
	}
	return files, total, nil
}

// path checks name (exactly <kind>/<file>) and gives its path.
func (c *DiskCache) path(name string) (string, error) {
	kind, file, ok := strings.Cut(name, "/")
	if !ok || kind == "" || file == "" || strings.Contains(file, "/") ||
		strings.Contains(name, "..") || strings.Contains(name, `\`) || kind == "." || file == "." {
		return "", fmt.Errorf("%w: cache name %q", ErrInvalid, name)
	}
	return filepath.Join(c.dir, kind, file), nil
}
