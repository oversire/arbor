package script

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/internal/corpus"
)

// BenchmarkBuildFull times a full index of a generated tree and of the real JS, TS and Python repos.
func BenchmarkBuildFull(b *testing.B) {
	for _, lang := range []string{"js", "ts", "tsx", "py"} {
		b.Run(lang+"/gen-1000", func(b *testing.B) {
			benchFull(b, genTree(b, lang, 1000))
		})
	}
	for _, r := range corpus.Repos(filepath.Join("..", "testdata", "bench-repos.txt"), os.Getenv) {
		b.Run("real/"+r.Name, func(b *testing.B) {
			head, err := codemap.ExecGit{}.Read(context.Background(), r.Dir, "rev-parse", "HEAD")
			if err != nil {
				b.Skip("not a git repo:", err)
			}
			benchFull(b, codemap.NewCommitTree(codemap.ExecGit{}, r.Dir, strings.TrimSpace(string(head))))
		})
	}
}

// BenchmarkOverlay times the overlay of 20 changed files on the index of 1,000 files.
func BenchmarkOverlay(b *testing.B) {
	for _, lang := range []string{"js", "ts", "py"} {
		b.Run(lang+"/gen-1000-changed-20", func(b *testing.B) {
			dir := b.TempDir()
			paths, err := corpus.Write(dir, corpus.Spec{Lang: lang, Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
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
}

func benchFull(b *testing.B, t codemap.Tree) {
	b.Helper()
	ctx := context.Background()
	bl := newBuilder(b, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := bl.Full(ctx, t, fixedCommit, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}
