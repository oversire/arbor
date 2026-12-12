package htmlfront_test

import (
	"context"
	"testing"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/internal/corpus"
)

// BenchmarkBuildFull times a full index of 500 generated pages.
func BenchmarkBuildFull(b *testing.B) {
	b.Run("html/gen-500", func(b *testing.B) {
		t := genTree(b, 500)
		ctx := context.Background()
		bl := newBuilder(b, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := bl.Full(ctx, t, fixedCommit, "bench"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkOverlay times the overlay of 20 changed pages on the index of 500 pages.
func BenchmarkOverlay(b *testing.B) {
	b.Run("html/gen-500-changed-20", func(b *testing.B) {
		dir := b.TempDir()
		paths, err := corpus.Write(dir, corpus.Spec{Lang: "html", Files: 500, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
		if err != nil {
			b.Fatal(err)
		}
		ctx := context.Background()
		bl := newBuilder(b, 0)
		base := full(b, bl, dirTree(b, dir))
		changed := paths[:20]
		if err := corpus.Mutate(dir, changed, 9); err != nil {
			b.Fatal(err)
		}
		next := dirTree(b, dir)
		changes := make([]codemap.Change, len(changed))
		for i, p := range changed {
			changes[i] = codemap.Change{Path: p, Status: "M"}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := bl.Overlay(ctx, base, next, changes); err != nil {
				b.Fatal(err)
			}
		}
	})
}
