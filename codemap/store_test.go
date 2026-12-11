package codemap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreCommitWritesFile(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	s, builds := newCountingStore()
	ctx := context.Background()
	ix, err := s.Commit(ctx, dir, commit)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(commonDirOf(t, dir), "codemap", commit+".json")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("index file: %v", err)
	}
	if p, err := s.Path(ctx, dir, "HEAD"); err != nil || p != file {
		t.Errorf("Path = %s, %v; want %s", p, err, file)
	}
	if ix.Commit != commit || ix.Kind != "commit" || len(ix.Symbols) != 26 || builds.Load() != 1 {
		t.Errorf("index: commit %s kind %s symbols %d builds %d", ix.Commit, ix.Kind, len(ix.Symbols), builds.Load())
	}
	other, _ := newCountingStore()
	again, err := other.Commit(ctx, dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(encoded(t, ix), encoded(t, again)) || builds.Load() != 1 {
		t.Errorf("a second read must give the same index and build nothing")
	}
	if tmp, _ := filepath.Glob(file + ".tmp-*"); len(tmp) != 0 {
		t.Errorf("temporary files left: %v", tmp)
	}
}

func TestStoreUnknownRev(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	s, _ := newCountingStore()
	if _, err := s.Commit(context.Background(), dir, "no-such-rev"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Commit: %v", err)
	}
	if _, err := s.Path(context.Background(), dir, "no-such-rev"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Path: %v", err)
	}
	if _, err := s.Worktree(context.Background(), Worktree{Dir: dir, Base: "no-such-rev"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Worktree: %v", err)
	}
	if _, err := s.Commit(context.Background(), t.TempDir(), "HEAD"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("a folder that is no repo must give a plain error, got %v", err)
	}
}

func TestStoreSharedAcrossWorktrees(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "other", linked)
	s, builds := newCountingStore()
	ctx := context.Background()
	if _, err := s.Commit(ctx, dir, commit); err != nil {
		t.Fatal(err)
	}
	other, _ := newCountingStore()
	if _, err := other.Commit(ctx, linked, commit); err != nil {
		t.Fatal(err)
	}
	if builds.Load() != 1 {
		t.Errorf("builds = %d, want 1", builds.Load())
	}
	if files, _ := filepath.Glob(filepath.Join(commonDirOf(t, linked), "codemap", "*.json")); len(files) != 1 {
		t.Errorf("index files = %v", files)
	}
}

func TestStoreLockSerializes(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	var builds atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			b := NewBuilder(BuilderOptions{Now: func() time.Time { builds.Add(1); return fixedNow() }, Frontends: []Frontend{NewGoIndexer()}})
			_, err := NewStore(ExecGit{}, b).Commit(context.Background(), dir, commit)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if builds.Load() != 1 {
		t.Errorf("builds = %d, want 1", builds.Load())
	}
}

func TestStoreLockContext(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	folder := filepath.Join(commonDirOf(t, dir), "codemap")
	unlock, err := lockDir(context.Background(), folder)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unlock(); err != nil {
			t.Error(err)
		}
	}()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lockDir(cancelled, folder); !errors.Is(err, context.Canceled) {
		t.Errorf("lockDir: %v", err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	s, _ := newCountingStore()
	go func() {
		_, err := s.Commit(ctx, dir, commit)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Commit must wait for the lock, got %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Commit: %v", err)
	}
}

func TestStoreNewerSchemaNotOverwritten(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	file := filepath.Join(commonDirOf(t, dir), "codemap", commit+".json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	future := []byte(`{"schema":3,"future":true}`)
	if err := os.WriteFile(file, future, 0o644); err != nil {
		t.Fatal(err)
	}
	s, builds := newCountingStore()
	ix, err := s.Commit(context.Background(), dir, commit)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Schema != SchemaVersion || len(ix.Symbols) == 0 {
		t.Errorf("index: schema %d, symbols %d", ix.Schema, len(ix.Symbols))
	}
	if b, _ := os.ReadFile(file); !bytes.Equal(b, future) {
		t.Errorf("the file changed: %s", b)
	}
	if again, err := s.Commit(context.Background(), dir, commit); err != nil || again != ix || builds.Load() != 1 {
		t.Errorf("second call: same pointer %v, builds %d, err %v", again == ix, builds.Load(), err)
	}
}

func TestStoreRebuild(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	s, builds := newCountingStore()
	ctx := context.Background()
	if _, err := s.Commit(ctx, dir, commit); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rebuild(ctx, dir, commit); err != nil || builds.Load() != 2 {
		t.Errorf("Rebuild: builds %d, err %v", builds.Load(), err)
	}
	if _, err := s.Commit(ctx, dir, commit); err != nil || builds.Load() != 2 {
		t.Errorf("Commit after Rebuild: builds %d, err %v", builds.Load(), err)
	}
	file := filepath.Join(commonDirOf(t, dir), "codemap", commit+".json")
	future := []byte(`{"schema":3}`)
	if err := os.WriteFile(file, future, 0o644); err != nil {
		t.Fatal(err)
	}
	other, _ := newCountingStore()
	if ix, err := other.Rebuild(ctx, dir, commit); err != nil || ix.Schema != SchemaVersion {
		t.Fatalf("Rebuild over a newer schema: %v", err)
	}
	if b, _ := os.ReadFile(file); !bytes.Equal(b, future) {
		t.Errorf("the newer file changed: %s", b)
	}
}

func TestStoreOlderIndexerRebuilds(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	ctx := context.Background()
	first, _ := newCountingStore()
	if _, err := first.Commit(ctx, dir, commit); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(commonDirOf(t, dir), "codemap", commit+".json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cur, prev := fmt.Appendf(nil, `"version":%d`, GoIndexerVersion), fmt.Appendf(nil, `"version":%d`, GoIndexerVersion-1)
	old := bytes.Replace(b, cur, prev, 1)
	if bytes.Equal(old, b) {
		t.Fatal("no indexer version in the file")
	}
	if err := os.WriteFile(file, old, 0o644); err != nil {
		t.Fatal(err)
	}
	s, builds := newCountingStore()
	if _, err := s.Commit(ctx, dir, commit); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(file)
	if builds.Load() != 1 || !bytes.Contains(after, cur) {
		t.Errorf("builds %d, file replaced %v", builds.Load(), bytes.Contains(after, cur))
	}
}

func TestStoreOldSchemaRebuilds(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	s, builds := newCountingStore()
	ctx := context.Background()
	if _, err := s.Commit(ctx, dir, commit); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(commonDirOf(t, dir), "codemap", commit+".json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, bytes.Replace(b, []byte(`{"schema":2,`), []byte(`{"schema":1,`), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	other, otherBuilds := newCountingStore()
	if _, err := other.Commit(ctx, dir, commit); err != nil || builds.Load() != 1 || otherBuilds.Load() != 1 {
		t.Fatalf("builds %d and %d, err %v", builds.Load(), otherBuilds.Load(), err)
	}
	if b, _ := os.ReadFile(file); !bytes.HasPrefix(b, []byte(`{"schema":2,`)) {
		t.Errorf("the file is not replaced: %.40s", b)
	}
}

func TestStoreCorruptFileRebuilds(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	file := filepath.Join(commonDirOf(t, dir), "codemap", commit+".json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"schema":2,`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, builds := newCountingStore()
	if _, err := s.Commit(context.Background(), dir, commit); err != nil || builds.Load() != 1 {
		t.Fatalf("builds %d, err %v", builds.Load(), err)
	}
	if b, _ := os.ReadFile(file); !bytes.HasPrefix(b, []byte(`{"schema":2,"kind"`)) {
		t.Errorf("the file is not replaced: %.40s", b)
	}
}

func TestOverlayEqualsFull(t *testing.T) {
	t.Parallel()
	dir, a := sampleRepo(t)
	ctx := context.Background()
	s, _ := newCountingStore()
	ixA, err := s.Commit(ctx, dir, a)
	if err != nil {
		t.Fatal(err)
	}
	b := commitChange(t, dir, map[string]string{
		"events/retention.go": "return r.walk(n - 1)=>return r.walk(n-1) + 1",
		"store/extra.go":      "NEW:package store\n\n// Extra is new.\nfunc Extra() { Version() }\n",
		"README.md":           "NEW:# Sample\n",
	})
	changes := []Change{{Path: "README.md", Status: "M"}, {Path: "events/retention.go", Status: "M"}, {Path: "store/extra.go", Status: "A"}}
	tree := NewCommitTree(ExecGit{}, dir, b)
	builder := newTestBuilder()
	over, err := builder.Overlay(ctx, ixA, tree, changes)
	if err != nil {
		t.Fatal(err)
	}
	over.Commit = b
	full, err := builder.Full(ctx, tree, b, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded(t, over), encoded(t, full)) {
		t.Errorf("Overlay differs from Full:\n%s\n%s", encoded(t, over), encoded(t, full))
	}
	viaStore, err := s.Commit(ctx, dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded(t, viaStore), encoded(t, full)) {
		t.Error("Store.Commit differs from Full")
	}
	if ixA.Symbols[0].ID != ".#main" || len(ixA.Symbols) != 26 {
		t.Error("Overlay changed the base index")
	}
}

func TestStoreCommitUsesParent(t *testing.T) {
	t.Parallel()
	dir, a := sampleRepo(t)
	ctx := context.Background()
	s, _ := newCountingStore()
	ixA, err := s.Commit(ctx, dir, a)
	if err != nil {
		t.Fatal(err)
	}
	// Remove a symbol of a package that the next commit does not touch. Only an overlay keeps the gap.
	ixA = ixA.Clone()
	ixA.Symbols = filterSymbols(ixA.Symbols, "cmd#RunServe")
	ixA.Calls = filterCalls(ixA.Calls, "cmd#RunServe")
	ixA.link()
	if err := writeIndex(filepath.Join(commonDirOf(t, dir), "codemap", a+".json"), ixA); err != nil {
		t.Fatal(err)
	}
	b := commitChange(t, dir, map[string]string{"store/extra.go": "NEW:package store\n\nfunc Extra() {}\n"})
	ixB, err := s.Commit(ctx, dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ixB.Symbol("cmd#RunServe"); ok {
		t.Error("Commit did not start from the index of the parent")
	}
	if _, ok := ixB.Symbol("store#Extra"); !ok {
		t.Error("the new symbol is missing")
	}
	if ixB.Commit != b || ixB.Kind != "commit" {
		t.Errorf("commit %s kind %s", ixB.Commit, ixB.Kind)
	}
}

func TestWorktreeIndexEqualsFull(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	ctx := context.Background()
	write(t, dir, "store/staged.go", "package store\n\n// Staged is staged.\nfunc Staged() { Version() }\n")
	gitIn(t, dir, "add", "store/staged.go")
	write(t, dir, "events/retention.go", strings.Replace(read(t, dir, "events/retention.go"), "return r.walk(n - 1)", "return r.walk(n-1) + 1", 1))
	write(t, dir, "events/extra.go", "package events\n\n// Extra is untracked.\nfunc Extra() { init2() }\n\nfunc init2() {}\n")
	if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
	s, _ := newCountingStore()
	wi, err := s.Worktree(ctx, Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !wi.Dirty || wi.Index.Kind != "worktree" || wi.Index.Base != wi.Base.Commit || len(wi.Changes) != 4 {
		t.Fatalf("dirty %v kind %s base %s changes %+v", wi.Dirty, wi.Index.Kind, wi.Index.Base, wi.Changes)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "same content")
	c2 := gitIn(t, dir, "rev-parse", "HEAD")
	full, err := newTestBuilder().Full(ctx, NewCommitTree(ExecGit{}, dir, c2), c2, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	got := wi.Index.Clone()
	got.Kind, got.Base, got.Commit = "commit", "", c2
	if !bytes.Equal(encoded(t, got), encoded(t, full)) {
		t.Errorf("worktree index differs from Full:\n%s\n%s", encoded(t, got), encoded(t, full))
	}
}

func TestWorktreeChanges(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	write(t, dir, "main.go", strings.NewReplacer("import \"example.com/sample/cmd\"", "import cmd2 \"example.com/sample/cmd\"", "cmd.RunServe", "cmd2.RunServe").Replace(read(t, dir, "main.go")))
	write(t, dir, "new.txt", "a\nb\nc\n")
	if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
	s, _ := newCountingStore()
	wi, err := s.Worktree(context.Background(), Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{Path: "README.md", Status: "D", Removed: [][2]int{{1, 3}}},
		{Path: "main.go", Status: "M", Added: [][2]int{{3, 3}, {6, 6}}, Removed: [][2]int{{3, 3}, {6, 6}}},
		{Path: "new.txt", Status: "A", Added: [][2]int{{1, 3}}},
	}
	if !reflect.DeepEqual(wi.Changes, want) {
		t.Errorf("changes = %+v", wi.Changes)
	}
	if _, ok := wi.Index.Symbol(".#main"); !ok || len(wi.Index.Files) != 13 {
		t.Errorf("files %d", len(wi.Index.Files))
	}
}

func TestWorktreeCleanIsBase(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	s, _ := newCountingStore()
	wi, err := s.Worktree(context.Background(), Worktree{Dir: dir, Base: "HEAD"})
	if err != nil {
		t.Fatal(err)
	}
	if wi.Index != wi.Base || wi.Dirty || len(wi.Changes) != 0 {
		t.Errorf("clean worktree: dirty %v changes %v", wi.Dirty, wi.Changes)
	}
}

func TestWorktreeBase(t *testing.T) {
	t.Parallel()
	dir, a := sampleRepo(t)
	b := commitChange(t, dir, map[string]string{"store/extra.go": "NEW:package store\n\nfunc Extra() {}\n"})
	s, _ := newCountingStore()
	wi, err := s.Worktree(context.Background(), Worktree{Dir: dir, Base: a})
	if err != nil {
		t.Fatal(err)
	}
	if wi.Base.Commit != a || wi.Index.Commit != b || wi.Dirty || len(wi.Changes) != 1 || wi.Changes[0].Path != "store/extra.go" {
		t.Errorf("base %s commit %s dirty %v changes %+v", wi.Base.Commit, wi.Index.Commit, wi.Dirty, wi.Changes)
	}
	if _, ok := wi.Index.Symbol("store#Extra"); !ok {
		t.Error("committed change is missing in the worktree index")
	}
}

func TestWorktreeCache(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	s, _ := newCountingStore()
	ctx := context.Background()
	write(t, dir, "events/extra.go", "package events\n\nfunc Extra() {}\n")
	first, err := s.Worktree(ctx, Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Worktree(ctx, Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Error("a second call without a file change must give the cached value")
	}
	write(t, dir, "events/extra.go", "package events\n\nfunc Extra2() {}\n")
	third, err := s.Worktree(ctx, Worktree{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if third == first {
		t.Fatal("a file edit must give a new index")
	}
	if _, ok := third.Index.Symbol("events#Extra2"); !ok {
		t.Error("the new index misses the edit")
	}
	if _, ok := first.Index.Symbol("events#Extra"); !ok {
		t.Error("the old index changed")
	}
}

func TestStorePrune(t *testing.T) {
	t.Parallel()
	dir, _ := sampleRepo(t)
	folder := filepath.Join(commonDirOf(t, dir), "codemap")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-24 * time.Hour)
	for i := range 70 {
		p := filepath.Join(folder, fmt.Sprintf("f%02d.json", i))
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, start, start.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := newCountingStore()
	n, err := s.Prune(context.Background(), dir, 64)
	if err != nil || n != 6 {
		t.Fatalf("removed %d, %v", n, err)
	}
	files, _ := filepath.Glob(filepath.Join(folder, "*.json"))
	if len(files) != 64 {
		t.Errorf("files = %d", len(files))
	}
	for i := range 70 {
		_, err := os.Stat(filepath.Join(folder, fmt.Sprintf("f%02d.json", i)))
		if gone := err != nil; gone != (i < 6) {
			t.Errorf("f%02d gone = %v", i, gone)
		}
	}
	if _, err := os.Stat(filepath.Join(folder, ".lock")); err != nil {
		t.Errorf("the lock file must stay: %v", err)
	}
}

func TestStoreCacheSize(t *testing.T) {
	t.Parallel()
	s, _ := newCountingStore()
	for i := range 20 {
		s.remember(fmt.Sprint(i), cacheEntry{})
	}
	if len(s.cache) != cacheSize || len(s.order) != cacheSize {
		t.Errorf("cache %d order %d", len(s.cache), len(s.order))
	}
	if _, ok := s.cacheGet("19"); !ok {
		t.Error("the newest entry must stay")
	}
	if _, ok := s.cacheGet("0"); ok {
		t.Error("the oldest entry must go")
	}
}

func TestParseNameStatusAndHunks(t *testing.T) {
	t.Parallel()
	changes, err := parseNameStatus([]byte("M\x00a b.go\x00A\x00c.go\x00T\x00d\x00"))
	want := []Change{{Path: "a b.go", Status: "M"}, {Path: "c.go", Status: "A"}, {Path: "d", Status: "M"}}
	if err != nil || !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes = %+v, %v", changes, err)
	}
	patch := "diff --git a/a b.go b/a b.go\n--- a/a b.go\t\n+++ b/a b.go\t\n@@ -3 +3,2 @@\n-x\n+y\n+z\n@@ -9,2 +10,0 @@\n-q\n-r\n" +
		"diff --git a/c.go b/c.go\nnew file mode 100644\n@@ -0,0 +1,4 @@\n+1\n" +
		"diff --git a/d b/d\nold mode 100644\nnew mode 100755\n"
	if err := parseHunks([]byte(patch), changes); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(changes[0].Added, [][2]int{{3, 4}}) || !reflect.DeepEqual(changes[0].Removed, [][2]int{{3, 3}, {9, 10}}) {
		t.Errorf("a b.go = %+v", changes[0])
	}
	if !reflect.DeepEqual(changes[1].Added, [][2]int{{1, 4}}) || changes[1].Removed != nil || changes[2].Added != nil {
		t.Errorf("others = %+v", changes[1:])
	}
	if err := parseHunks([]byte("diff --git a/x b/x\n"), changes); !errors.Is(err, ErrInvalid) {
		t.Errorf("block count mismatch: %v", err)
	}
	if _, err := parseNameStatus([]byte("M\x00")); !errors.Is(err, ErrInvalid) {
		t.Errorf("odd output: %v", err)
	}
}

func newCountingStore() (*Store, *atomic.Int32) {
	var builds atomic.Int32
	b := NewBuilder(BuilderOptions{Now: func() time.Time { builds.Add(1); return fixedNow() }, Frontends: []Frontend{NewGoIndexer()}})
	return NewStore(ExecGit{}, b), &builds
}

func commonDirOf(t *testing.T, dir string) string {
	t.Helper()
	return gitIn(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

func encoded(t *testing.T, ix *Index) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := ix.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func read(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitChange commits edits and returns the new commit. A value "NEW:text" writes the file.
// A value "old=>new" replaces text in the file.
func commitChange(t *testing.T, dir string, edits map[string]string) string {
	t.Helper()
	for rel, v := range edits {
		if text, ok := strings.CutPrefix(v, "NEW:"); ok {
			write(t, dir, rel, text)
			continue
		}
		old, repl, _ := strings.Cut(v, "=>")
		write(t, dir, rel, strings.Replace(read(t, dir, rel), old, repl, 1))
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "change")
	return gitIn(t, dir, "rev-parse", "HEAD")
}

func filterSymbols(syms []Symbol, drop string) []Symbol {
	var out []Symbol
	for _, s := range syms {
		if s.ID != drop {
			out = append(out, s)
		}
	}
	return out
}

func filterCalls(calls []Call, drop string) []Call {
	var out []Call
	for _, c := range calls {
		if c.From != drop && c.To != drop {
			out = append(out, c)
		}
	}
	return out
}
