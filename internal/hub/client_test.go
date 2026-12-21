package hub

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
)

func TestClientFind(t *testing.T) {
	t.Parallel()
	t.Run("no lock", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		c := NewClient(h)
		if _, err := c.Find(context.Background()); !errors.Is(err, ErrNoHub) {
			t.Errorf("Find = %v, want ErrNoHub", err)
		}
	})
	t.Run("held lock and server json", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		cmd, _ := startHelper(t, h, "lock")
		info := home.ServerInfo{PID: cmd.Process.Pid, Port: 7691, Token: "tok", URLs: []string{"http://127.0.0.1:7691"}}
		if err := h.WriteServerInfo(info); err != nil {
			t.Fatal(err)
		}
		c := NewClient(h)
		got, err := c.Find(context.Background())
		if err != nil || got.PID != cmd.Process.Pid || got.Port != 7691 || got.Token != "tok" {
			t.Errorf("Find = %+v, %v", got, err)
		}
	})
	t.Run("held lock no server json", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		startHelper(t, h, "lock")
		c := NewClient(h)
		c.infoWait = 50 * time.Millisecond
		c.poll = 5 * time.Millisecond
		start := time.Now()
		if _, err := c.Find(context.Background()); !errors.Is(err, ErrNoAnswer) {
			t.Errorf("Find = %v, want ErrNoAnswer", err)
		}
		if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
			t.Errorf("Find returned after %v, want the wait", elapsed)
		}
	})
}

func TestClientStatusStale(t *testing.T) {
	t.Parallel()
	h := shortHome(t)
	info := home.ServerInfo{PID: 999999, Port: 7691, Version: "0.3.0", Token: "tok"}
	if err := h.WriteServerInfo(info); err != nil {
		t.Fatal(err)
	}
	c := NewClient(h)
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Running || st.StalePID != 999999 {
		t.Errorf("Status = %+v, want not running with stale pid 999999", st)
	}
	if st.LockFile != h.ServerLock() || st.LogFile != h.ServerLog() {
		t.Errorf("paths = %q, %q", st.LockFile, st.LogFile)
	}
}

func TestClientStop(t *testing.T) {
	t.Parallel()
	t.Run("answers stop", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		signal := filepath.Join(t.TempDir(), "signal")
		free := filepath.Join(t.TempDir(), "free")
		cmd, _ := startHelper(t, h, "hub", "ARBOR_HELPER_SIGNAL="+signal, "ARBOR_HELPER_FREE="+free)
		c := NewClient(h)
		c.stopWait = 2 * time.Second
		c.poll = 5 * time.Millisecond
		stopped, err := c.Stop(context.Background())
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if stopped.PID != cmd.Process.Pid || stopped.Workers != 2 {
			t.Errorf("Stopped = %+v, want pid %d and 2 workers", stopped, cmd.Process.Pid)
		}
		locked, err := h.ServerLocked()
		if err != nil || locked {
			t.Errorf("lock after Stop: locked=%v, err=%v", locked, err)
		}
		if _, err := os.Stat(free); err != nil {
			t.Errorf("the helper did not free the lock: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		if _, err := os.Stat(signal); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Stop sent a signal to a hub that answered: %v", err)
		}
	})
	t.Run("no answer sends SIGTERM", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		cmd, _ := startHelper(t, h, "lock")
		info := home.ServerInfo{PID: cmd.Process.Pid, Port: 1, Token: "tok"}
		if err := h.WriteServerInfo(info); err != nil {
			t.Fatal(err)
		}
		c := NewClient(h)
		c.answerWait = 50 * time.Millisecond
		c.stopWait = 2 * time.Second
		c.poll = 5 * time.Millisecond
		stopped, err := c.Stop(context.Background())
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if stopped.PID != cmd.Process.Pid {
			t.Errorf("Stopped = %+v, want pid %d", stopped, cmd.Process.Pid)
		}
		locked, err := h.ServerLocked()
		if err != nil || locked {
			t.Errorf("lock after Stop: locked=%v, err=%v", locked, err)
		}
		waitCmd(t, cmd, 2*time.Second)
	})
	t.Run("pid differs gives no signal", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		cmd, _ := startHelper(t, h, "lock")
		info := home.ServerInfo{PID: cmd.Process.Pid + 100000, Port: 1, Token: "tok"}
		if err := h.WriteServerInfo(info); err != nil {
			t.Fatal(err)
		}
		c := NewClient(h)
		c.answerWait = 50 * time.Millisecond
		c.stopWait = 100 * time.Millisecond
		c.poll = 5 * time.Millisecond
		if _, err := c.Stop(context.Background()); !errors.Is(err, ErrNoAnswer) {
			t.Errorf("Stop = %v, want ErrNoAnswer", err)
		}
		if err := syscall.Kill(cmd.Process.Pid, 0); err != nil {
			t.Errorf("the helper ended after Stop: %v", err)
		}
	})
	t.Run("other owner", func(t *testing.T) {
		t.Parallel()
		h := shortHome(t)
		cmd, _ := startHelper(t, h, "lock")
		info := home.ServerInfo{PID: cmd.Process.Pid, Port: 1, Token: "tok", Owner: "oversire"}
		if err := h.WriteServerInfo(info); err != nil {
			t.Fatal(err)
		}
		c := NewClient(h)
		_, err := c.Stop(context.Background())
		if !errors.Is(err, ErrOtherOwner) {
			t.Errorf("Stop = %v, want ErrOtherOwner", err)
		}
		var other *OtherOwner
		if !errors.As(err, &other) || other.PID != cmd.Process.Pid || other.Owner != "oversire" {
			t.Errorf("Stop error = %#v, want OtherOwner of oversire", err)
		}
		if err := syscall.Kill(cmd.Process.Pid, 0); err != nil {
			t.Errorf("the helper ended after Stop: %v", err)
		}
	})
}

func waitCmd(t *testing.T, cmd *exec.Cmd, timeout time.Duration) {

	t.Helper()

	done := make(chan error, 1)

	go func() { done <- cmd.Wait() }()

	select {

	case err := <-done:

		if err != nil {

			t.Logf("helper exit: %v", err)

		}

	case <-time.After(timeout):

		t.Fatal("the helper process does not end")

	}

}

func startHelper(t *testing.T, h home.Home, mode string, extra ...string) (*exec.Cmd, string) {

	t.Helper()

	ready := filepath.Join(t.TempDir(), "ready")

	cmd := exec.Command(os.Args[0])

	cmd.Env = append(os.Environ(), "ARBOR_HUB_HELPER="+mode, "ARBOR_HOME="+h.Dir(), "ARBOR_HELPER_READY="+ready)

	cmd.Env = append(cmd.Env, extra...)

	if err := cmd.Start(); err != nil {

		t.Fatal(err)

	}

	t.Cleanup(func() {

		if cmd.Process != nil && cmd.ProcessState == nil {

			_ = cmd.Process.Kill()

		}

		if cmd.ProcessState == nil {

			_ = cmd.Wait()

		}

	})

	waitReady(t, ready)

	return cmd, ready

}
