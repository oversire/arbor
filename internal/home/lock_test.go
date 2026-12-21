//go:build darwin || linux

package home_test

import (
	"errors"
	"os"
	"testing"

	"github.com/oversire/arbor/internal/home"
)

func TestLockServer(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	l, err := h.LockServer()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.LockServer(); !errors.Is(err, home.ErrLocked) {
		t.Fatalf("second lock = %v, want ErrLocked", err)
	}
	if err := l.Unlock(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.ServerLock()); err != nil {
		t.Errorf("the lock file is gone after Unlock: %v", err)
	}
	again, err := h.LockServer()
	if err != nil {
		t.Fatalf("lock after Unlock: %v", err)
	}
	if err := again.Unlock(); err != nil {
		t.Fatal(err)
	}
}

func TestServerLocked(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	if locked, err := h.ServerLocked(); err != nil || locked {
		t.Fatalf("no file: %v, %v", locked, err)
	}
	l, err := h.LockServer()
	if err != nil {
		t.Fatal(err)
	}
	if locked, err := h.ServerLocked(); err != nil || !locked {
		t.Errorf("held lock: %v, %v", locked, err)
	}
	if err := l.Unlock(); err != nil {
		t.Fatal(err)
	}
	if locked, err := h.ServerLocked(); err != nil || locked {
		t.Errorf("dropped lock: %v, %v", locked, err)
	}
}

func TestLockPID(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	l, err := h.LockServer()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Unlock() //nolint:errcheck // the test ends
	if err := l.SetPID(42); err != nil {
		t.Fatal(err)
	}
	if pid, err := h.ServerLockPID(); err != nil || pid != 42 {
		t.Errorf("pid = %d, %v, want 42", pid, err)
	}
	if err := l.SetPID(7); err != nil {
		t.Fatal(err)
	}
	if pid, err := h.ServerLockPID(); err != nil || pid != 7 {
		t.Errorf("pid = %d, %v, want 7", pid, err)
	}
	if err := os.WriteFile(h.ServerLock(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if pid, err := h.ServerLockPID(); err != nil || pid != 0 {
		t.Errorf("empty file pid = %d, %v, want 0", pid, err)
	}
}

func testHome(t *testing.T) home.Home {
	t.Helper()
	dir := t.TempDir()
	h, err := home.New(func(string) string { return dir })
	if err != nil {
		t.Fatal(err)
	}
	return h
}
