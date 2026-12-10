// Package events is the change hub. Sources poll and services publish. Clients get hints, not data.
package events

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// Event is a change hint. The client then reads the data again.
type Event struct {
	Kind     string    `json:"kind"`
	Worktree string    `json:"worktree,omitempty"`
	Path     string    `json:"path,omitempty"`
	Time     time.Time `json:"time"`
}

// Source gives a short text that changes when its data changes. worktree "" means the root level.
type Source interface {
	Kind() string
	Signature(ctx context.Context, worktree string) (string, error)
}

// Hub sends events to subscribers. A slow subscriber never blocks it.
type Hub struct {
	interval time.Duration
	mu       sync.Mutex
	sources  []Source
	subs     map[*sub]struct{}
	log      *slog.Logger
}

// sub is one subscriber. Only the hub, under its lock, sends to ch and closes it.
type sub struct {
	ch        chan Event
	worktrees map[string]struct{}
	dropped   bool
}

// sigKey names one signature: a source and a worktree.
type sigKey struct {
	source   int
	worktree string
}

const (
	KindHello  = "hello"
	KindResync = "resync"

	bufferSize = 64
)

func NewHub(interval time.Duration) *Hub {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &Hub{interval: interval, subs: map[*sub]struct{}{}, log: slog.Default().With("source", "events")}
}

// AddSource adds a polling source. Call it before the first Subscribe.
func (h *Hub) AddSource(s Source) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sources = append(h.sources, s)
}

// Publish sends ev to the subscribers of ev.Worktree, or to all when it is "". It never blocks.
func (h *Hub) Publish(ev Event) {
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if ev.Worktree == "" || s.watches(ev.Worktree) {
			s.send(ev)
		}
	}
}

// Subscribe sends hello first, then the events of the worktrees and of the root level.
// The channel closes when ctx ends.
func (h *Hub) Subscribe(ctx context.Context, worktrees []string) <-chan Event {
	s := &sub{ch: make(chan Event, bufferSize), worktrees: map[string]struct{}{}}
	for _, w := range worktrees {
		s.worktrees[w] = struct{}{}
	}
	s.ch <- Event{Kind: KindHello, Time: time.Now().UTC()}
	h.mu.Lock()
	sources := slices.Clone(h.sources)
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	sigs := map[sigKey]string{}
	h.poll(ctx, s, sources, sigs, false)
	go h.run(ctx, s, sources, sigs)
	return s.ch
}

func (h *Hub) run(ctx context.Context, s *sub, sources []Source, sigs map[sigKey]string) {
	defer func() {
		h.mu.Lock()
		delete(h.subs, s)
		close(s.ch)
		h.mu.Unlock()
	}()
	tick := time.NewTicker(h.interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.poll(ctx, s, sources, sigs, true)
			h.mu.Lock()
			s.flush()
			h.mu.Unlock()
		}
	}
}

// poll reads each signature. With announce set, it sends an event for each one that changed.
func (h *Hub) poll(ctx context.Context, s *sub, sources []Source, sigs map[sigKey]string, announce bool) {
	scopes := []string{""}
	for w := range s.worktrees {
		scopes = append(scopes, w)
	}
	slices.Sort(scopes)
	for i, src := range sources {
		for _, wt := range scopes {
			sig, err := src.Signature(ctx, wt)
			if err != nil {
				if ctx.Err() == nil {
					h.log.Warn("signature failed", "kind", src.Kind(), "worktree", wt, "err", err)
				}
				continue
			}
			key := sigKey{source: i, worktree: wt}
			old, seen := sigs[key]
			sigs[key] = sig
			if announce && seen && old != sig {
				h.mu.Lock()
				s.send(Event{Kind: src.Kind(), Worktree: wt, Time: time.Now().UTC()})
				h.mu.Unlock()
			}
		}
	}
}

func (s *sub) watches(worktree string) bool {
	_, ok := s.worktrees[worktree]
	return ok
}

// send adds ev to the buffer. A full buffer drops ev and marks the subscriber for a resync event.
func (s *sub) send(ev Event) {
	s.flush()
	select {
	case s.ch <- ev:
	default:
		s.dropped = true
	}
}

// flush sends the resync event after a drop, when the buffer has space.
func (s *sub) flush() {
	if !s.dropped {
		return
	}
	select {
	case s.ch <- Event{Kind: KindResync, Time: time.Now().UTC()}:
		s.dropped = false
	default:
	}
}
