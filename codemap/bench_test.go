package codemap

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/codemap/internal/corpus"
)

// BenchmarkBuildFull times a full index of a tree. The generated trees are Go. The real trees read each blob through git.
func BenchmarkBuildFull(b *testing.B) {
	for _, n := range []int{200, 1000} {
		b.Run(fmt.Sprintf("go/gen-%d", n), func(b *testing.B) {
			benchFull(b, genTree(b, b.TempDir(), n))
		})
	}
	for _, r := range corpus.Repos(filepath.Join("testdata", "bench-repos.txt"), os.Getenv) {
		b.Run("real/"+r.Name, func(b *testing.B) {
			head, err := ExecGit{}.Read(context.Background(), r.Dir, "rev-parse", "HEAD")
			if err != nil {
				b.Skip("not a git repo:", err)
			}
			benchFull(b, NewCommitTree(ExecGit{}, r.Dir, strings.TrimSpace(string(head))))
		})
	}
}

// BenchmarkOverlay times the overlay of 20 changed Go files on the index of 1,000 files.
func BenchmarkOverlay(b *testing.B) {
	b.Run("go/gen-1000-changed-20", func(b *testing.B) {
		dir := b.TempDir()
		paths, err := corpus.Write(dir, corpus.Spec{Lang: "go", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
		if err != nil {
			b.Fatal(err)
		}
		ctx := context.Background()
		bl := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}})
		base, err := bl.Full(ctx, dirTree(b, dir), fixedCommit, "root")
		if err != nil {
			b.Fatal(err)
		}
		changed := paths[:20]
		if err := corpus.Mutate(dir, changed, 9); err != nil {
			b.Fatal(err)
		}
		next := dirTree(b, dir)
		changes := make([]Change, len(changed))
		for i, p := range changed {
			changes[i] = Change{Path: p, Status: "M"}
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

// BenchmarkScanOf times a scan in diff mode of 20 changed Go files on the index of 1,000 files. The base index is warm.
func BenchmarkScanOf(b *testing.B) {
	b.Run("gen-1000/diff-20", func(b *testing.B) {
		dir := b.TempDir()
		paths, err := corpus.Write(dir, corpus.Spec{Lang: "go", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
		if err != nil {
			b.Fatal(err)
		}
		ctx := context.Background()
		bl := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}})
		base, err := bl.Full(ctx, dirTree(b, dir), fixedCommit, "root")
		if err != nil {
			b.Fatal(err)
		}
		changed := paths[:20]
		if err := corpus.Mutate(dir, changed, 9); err != nil {
			b.Fatal(err)
		}
		changes := make([]Change, len(changed))
		for i, p := range changed {
			changes[i] = Change{Path: p, Status: "M"}
		}
		head, err := bl.Overlay(ctx, base, dirTree(b, dir), changes)
		if err != nil {
			b.Fatal(err)
		}
		wi := &WorktreeIndex{Index: head, Base: base, Changes: changes}
		imp := ImpactOf(base, head, changes)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := ScanOf(wi, imp, ScanOptions{Diff: true}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkOutlineAddCosts times the outline of the root, 2 levels deep, and its costs, on the index of 1,000 Go files.
func BenchmarkOutlineAddCosts(b *testing.B) {
	b.Run("gen-1000", func(b *testing.B) {
		dir := b.TempDir()
		if _, err := corpus.Write(dir, corpus.Spec{Lang: "go", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}); err != nil {
			b.Fatal(err)
		}
		bl := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}})
		ix, err := bl.Full(context.Background(), dirTree(b, dir), fixedCommit, "root")
		if err != nil {
			b.Fatal(err)
		}
		wi := &WorktreeIndex{Index: ix, Base: ix}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			out, err := BuildOutline(ix, Focus{Kind: FocusSection, ID: "."}, 2, nil)
			if err != nil {
				b.Fatal(err)
			}
			out.AddCosts(wi, nil)
		}
	})
}

// BenchmarkStoreWorktree times Store.Worktree on a git repo of 1,000 Go files with 20 changed files that are not committed.
// Each round uses a new Store, as a new process does. The index file of the base commit is on disk.
func BenchmarkStoreWorktree(b *testing.B) {
	dir := b.TempDir()
	paths, err := corpus.Write(dir, corpus.Spec{Lang: "go", Files: 1000, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1})
	if err != nil {
		b.Fatal(err)
	}
	benchGit(b, dir, "init", "-q", "-b", "main")
	benchGit(b, dir, "add", "-A")
	benchGit(b, dir, "commit", "-q", "-m", "base")
	ctx := context.Background()
	bl := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}})
	if _, err := NewStore(ExecGit{}, bl, StoreOptions{}).Commit(ctx, dir, "HEAD"); err != nil {
		b.Fatal(err)
	}
	if err := corpus.Mutate(dir, paths[:20], 9); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		wi, err := NewStore(ExecGit{}, bl, StoreOptions{}).Worktree(ctx, Worktree{Dir: dir})
		if err != nil {
			b.Fatal(err)
		}
		if len(wi.Changes) != 20 {
			b.Fatalf("changes = %d, want 20", len(wi.Changes))
		}
	}
}

func benchGit(b *testing.B, dir string, args ...string) {
	b.Helper()
	if _, err := (ExecGit{}).Read(context.Background(), dir, append([]string{"-c", "user.name=bench", "-c", "user.email=bench@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...); err != nil {
		b.Fatal(err)
	}
}

// genTree writes a Go corpus and gives a DirTree of it.
func genTree(b *testing.B, dir string, files int) *DirTree {
	b.Helper()
	if _, err := corpus.Write(dir, corpus.Spec{Lang: "go", Files: files, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}); err != nil {
		b.Fatal(err)
	}
	return dirTree(b, dir)
}

// dirTree lists and hashes all files under dir.
func dirTree(tb testing.TB, dir string) *DirTree {
	tb.Helper()
	var list []TreeFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		list = append(list, TreeFile{Path: filepath.ToSlash(rel), Hash: BlobHash(content), Size: int64(len(content))})
		return err
	})
	if err != nil {
		tb.Fatal(err)
	}
	slices.SortFunc(list, func(x, y TreeFile) int { return strings.Compare(x.Path, y.Path) })
	dt, err := NewDirTree(dir, list)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { dt.Close() })
	return dt
}

func benchFull(b *testing.B, t Tree) {
	b.Helper()
	ctx := context.Background()
	files, err := t.Files(ctx)
	if err != nil {
		b.Fatal(err)
	}
	bl := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}})
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := bl.Full(ctx, t, fixedCommit, "root"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(files)*b.N)/b.Elapsed().Seconds(), "files/s")
}
