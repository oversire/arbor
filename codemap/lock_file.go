//go:build !darwin && !linux

package codemap

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const staleLock = 10 * time.Minute

// lockDir takes the exclusive lock of dir with a lock file made with O_EXCL. It waits until it has the lock or ctx ends.
// A lock file older than 10 minutes is stale and goes away.
// This keeps codemap buildable where syscall.Flock is missing, for example Windows.
func lockDir(ctx context.Context, dir string) (unlock func() error, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	p := filepath.Join(dir, ".lock")
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, werr := fmt.Fprintf(f, "%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
			cerr := f.Close()
			if err := errors.Join(werr, cerr); err != nil {
				_ = os.Remove(p) // the write error is the one that matters
				return nil, fmt.Errorf("lock %s: %w", p, err)
			}
			return func() error { return os.Remove(p) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("lock %s: %w", p, err)
		}
		if info, serr := os.Stat(p); serr == nil && time.Since(info.ModTime()) > staleLock {
			_ = os.Remove(p) // stale lock: another process may have removed it
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("lock %s: %w", p, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
