package home_test

import (
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
)

func TestServerInfo(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	info := home.ServerInfo{
		PID: 1234, Port: 7691, Version: "0.3.0",
		StartedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
		URLs:      []string{"http://127.0.0.1:7691"},
		Owner:     "oversire", Token: "tok",
	}
	if err := h.WriteServerInfo(info); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(h.ServerJSON()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", st, err)
	}
	got, err := h.ReadServerInfo()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, info) {
		t.Errorf("read = %+v, want %+v", got, info)
	}
	if err := h.RemoveServerInfo(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadServerInfo(); !errors.Is(err, home.ErrNoServer) {
		t.Errorf("missing file = %v, want ErrNoServer", err)
	}
	if err := h.RemoveServerInfo(); err != nil {
		t.Errorf("second remove: %v", err)
	}
	if err := os.WriteFile(h.ServerJSON(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadServerInfo(); err == nil || errors.Is(err, home.ErrNoServer) {
		t.Errorf("bad JSON = %v", err)
	}
}

func TestServerInfoOwner(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	if got := (home.ServerInfo{Owner: "oversire"}).OwnedBy(); got != "oversire" {
		t.Errorf("owner = %q, want oversire", got)
	}
	if got := (home.ServerInfo{}).OwnedBy(); got != "arbor" {
		t.Errorf("empty owner = %q, want arbor", got)
	}
	if err := os.WriteFile(h.ServerJSON(), []byte(`{"pid":1,"port":7691}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := h.ReadServerInfo()
	if err != nil {
		t.Fatal(err)
	}
	if got := info.OwnedBy(); got != "arbor" {
		t.Errorf("a file with no owner reads as %q, want arbor", got)
	}
}

func TestLogWriterRotate(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	w, err := h.OpenServerLog(100)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := w.Close(); err != nil {
			t.Log(err)
		}
	}()
	if _, err := w.Write([]byte("first line\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("second line that makes the log pass one hundred bytes\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("third line that makes the log pass one hundred bytes\n")); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(h.ServerLogOld())
	if err != nil {
		t.Fatalf("server.log.1: %v", err)
	}
	cur, err := os.Stat(h.ServerLog())
	if err != nil {
		t.Fatal(err)
	}
	if old.Size() == 0 || cur.Size() >= 100 {
		t.Errorf("old size %d, current size %d; want old > 0 and current < 100", old.Size(), cur.Size())
	}
}
