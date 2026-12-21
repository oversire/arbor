package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/ops"
)

func TestNewSameOps(t *testing.T) {
	t.Parallel()
	arborHome := t.TempDir()
	getenv := func(k string) string {
		if k == "ARBOR_HOME" {
			return arborHome
		}
		return ""
	}
	p, err := New(Config{Root: "/tmp/arbor-ops", Depth: defaultDepth, Getenv: getenv})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	op, ok := p.Registry().Lookup("ops")
	if !ok {
		t.Fatal("the ops op is missing")
	}
	in, err := op.Input(map[string]any{}, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := op.Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := ops.Encode(&buf, out); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "ops.json"))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(want) {
		t.Errorf("ops JSON differs from the golden file:\ngot:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestHubRunningError(t *testing.T) {
	t.Parallel()
	err := ops.Fail(ops.ErrConflict, "%w", &HubRunning{Info: home.ServerInfo{
		PID: 48211, Port: 7691, URLs: []string{"http://127.0.0.1:7691"},
	}})
	want := "A hub already runs: pid 48211 on http://127.0.0.1:7691. Use arbor open, or arbor server restart."
	if err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, home.ErrLocked) {
		t.Errorf("errors.Is(err, home.ErrLocked) = false")
	}
	if code := ops.Code(err); code != "conflict" {
		t.Errorf("ops.Code(err) = %q, want conflict", code)
	}
}

func TestModeAndNames(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]hostMode{"": hostAuto, "127.0.0.1": hostLoopback, "localhost": hostLoopback, "::1": hostLoopback, "tailnet": hostTailnet, "0.0.0.0": hostToken, "192.168.1.5": hostToken} {
		if got := modeOf(host); got != want {
			t.Errorf("modeOf(%q) = %d, want %d", host, got, want)
		}
	}
	if got := tailnetNames("mbp.example.ts.net"); !slices.Equal(got, []string{"mbp.example.ts.net", "mbp"}) {
		t.Errorf("tailnetNames = %v", got)
	}
	if tailnetNames("") != nil {
		t.Error("tailnetNames of an empty name is not nil")
	}
}

func TestMapBuiltPublishes(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	arborHome := t.TempDir()
	getenv := func(k string) string {
		if k == "ARBOR_HOME" {
			return arborHome
		}
		return ""
	}
	p, err := New(Config{Root: root, Depth: defaultDepth, Getenv: getenv})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	repo := gittest.New(t, filepath.Join(root, "repo"))
	repo.Write("a.go", "package a\n")
	repo.Commit("first")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wt, err := p.scan.Resolve(ctx, repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	ch := p.bus.Subscribe(ctx, []string{wt.ID})
	if ev := <-ch; ev.Kind != events.KindHello {
		t.Fatalf("first event = %+v", ev)
	}
	p.mapBuilt(ctx, t.TempDir())
	p.mapBuilt(ctx, repo.Dir)
	select {
	case ev := <-ch:
		if ev.Kind != "map.indexed" || ev.Worktree != wt.ID {
			t.Errorf("event = %+v, want map.indexed of %s", ev, wt.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	select {
	case ev := <-ch:
		t.Errorf("an unknown folder must publish nothing, got %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}
}
