package events

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakeSource struct {
	sig atomic.Value
	err atomic.Bool
}

func (f *fakeSource) Kind() string { return "fake.changed" }

func (f *fakeSource) Signature(context.Context, string) (string, error) {
	if f.err.Load() {
		return "", errors.New("boom")
	}
	return f.sig.Load().(string), nil
}

func TestHubPoll(t *testing.T) {
	t.Parallel()
	h := NewHub(5 * time.Millisecond)
	src := newFakeSource("a")
	h.AddSource(src)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := h.Subscribe(ctx, nil)
	if ev, _ := next(t, ch); ev.Kind != KindHello {
		t.Fatalf("first event = %+v", ev)
	}
	none(t, ch, 30*time.Millisecond)

	src.err.Store(true)
	src.sig.Store("b")
	none(t, ch, 30*time.Millisecond)

	src.err.Store(false)
	if ev, _ := next(t, ch); ev.Kind != "fake.changed" {
		t.Fatalf("event = %+v", ev)
	}
	none(t, ch, 30*time.Millisecond)
}

func TestHubPublish(t *testing.T) {
	t.Parallel()
	h := NewHub(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := h.Subscribe(ctx, []string{"a"})
	b := h.Subscribe(ctx, []string{"b"})
	next(t, a)
	next(t, b)

	h.Publish(Event{Kind: "x", Worktree: "a"})
	if ev, _ := next(t, a); ev.Kind != "x" || ev.Time.IsZero() {
		t.Errorf("a got %+v", ev)
	}
	none(t, b, 20*time.Millisecond)

	h.Publish(Event{Kind: "y"})
	if ev, _ := next(t, a); ev.Kind != "y" {
		t.Errorf("a got %+v", ev)
	}
	if ev, _ := next(t, b); ev.Kind != "y" {
		t.Errorf("b got %+v", ev)
	}
}

func TestHubStop(t *testing.T) {
	t.Parallel()
	h := NewHub(5 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	ch := h.Subscribe(ctx, nil)
	next(t, ch)
	cancel()
	for {
		if _, ok := next(t, ch); !ok {
			break
		}
	}
	h.Publish(Event{Kind: "late"})
}

func TestHubSlowSubscriber(t *testing.T) {
	t.Parallel()
	h := NewHub(5 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := h.Subscribe(ctx, nil)
	for range 100 {
		h.Publish(Event{Kind: "x"})
	}
	var kinds []string
	deadline := time.After(2 * time.Second)
	for len(kinds) == 0 || kinds[len(kinds)-1] != KindResync {
		select {
		case ev := <-ch:
			kinds = append(kinds, ev.Kind)
		case <-deadline:
			t.Fatalf("no resync, got %d events", len(kinds))
		}
	}
	if len(kinds) > bufferSize+1 {
		t.Errorf("got %d events, buffer is %d", len(kinds), bufferSize)
	}
}

func newFakeSource(sig string) *fakeSource {
	f := &fakeSource{}
	f.sig.Store(sig)
	return f
}

func next(t *testing.T, ch <-chan Event) (Event, bool) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		return ev, ok
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
		return Event{}, false
	}
}

func none(t *testing.T, ch <-chan Event, wait time.Duration) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected event %+v", ev)
	case <-time.After(wait):
	}
}
