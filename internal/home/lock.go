//go:build darwin || linux

package home

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const lockPoll = 20 * time.Millisecond

// Lock is one flock on a file in the Arbor folder. The system drops it when the process ends.
type Lock struct {
	f    *os.File
	path string
}

// ErrLocked says that another process holds the lock.
var ErrLocked = errors.New("the lock is held by another process")

// LockServer takes the exclusive lock of server.lock.
func (h Home) LockServer() (*Lock, error) {
	if err := h.Ensure(); err != nil {
		return nil, err
	}
	path := h.ServerLock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		closeErr := f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(fmt.Errorf("%w: %s", ErrLocked, path), closeErr)
		}
		return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), closeErr)
	}
	return &Lock{f: f, path: path}, nil
}

// ServerLocked tells if another holder has server.lock. A missing file gives false.
func (h Home) ServerLocked() (bool, error) {
	path := h.ServerLock()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock %s: %w", path, err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, fmt.Errorf("lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		return false, fmt.Errorf("unlock %s: %w", path, err)
	}
	return false, nil
}

// ServerLockPID gives the pid that the holder wrote into server.lock. An empty or missing file gives 0.
func (h Home) ServerLockPID() (int, error) {
	data, err := os.ReadFile(h.ServerLock())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", h.ServerLock(), err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, nil
	}
	return pid, nil
}

// SetPID writes the pid as text into the lock file.
func (l *Lock) SetPID(pid int) error {
	if err := l.f.Truncate(0); err != nil {
		return fmt.Errorf("write %s: %w", l.path, err)
	}
	if _, err := l.f.Seek(0, 0); err != nil {
		return fmt.Errorf("write %s: %w", l.path, err)
	}
	if _, err := l.f.WriteString(strconv.Itoa(pid)); err != nil {
		return fmt.Errorf("write %s: %w", l.path, err)
	}
	return nil
}

// Unlock drops the lock and closes the file. The file stays: a removed file lets two processes lock two inodes.
func (l *Lock) Unlock() error {
	return errors.Join(syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN), l.f.Close())
}

// lockWait takes a blocking lock on path with a poll of 20 ms, until ctx ends.
func (h Home) lockWait(ctx context.Context, path string) (*Lock, error) {
	if err := h.Ensure(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &Lock{f: f, path: path}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			closeErr := f.Close()
			return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), closeErr)
		}
		select {
		case <-ctx.Done():
			closeErr := f.Close()
			return nil, errors.Join(fmt.Errorf("lock %s: %w", path, ctx.Err()), closeErr)
		case <-time.After(lockPoll):
		}
	}
}
