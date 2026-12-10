package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/home"
)

type recorder struct {
	mu  sync.Mutex
	got []events.Event
}

func (r *recorder) Publish(ev events.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, ev)
}

// writeEnv is a repo with a linked worktree and a service that can write.
type writeEnv struct {
	svc  *Service
	repo *gittest.Repo
	wt   *gittest.Repo
	pub  *recorder
	cfg  home.Config
}

func TestWriteSavesWithMatchingRevision(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	res, err := e.svc.Write(context.Background(), e.req("a.txt", Revision([]byte("one\n")), "two\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := e.read(t, e.wt.Dir, "a.txt"); got != "two\n" {
		t.Errorf("content = %q", got)
	}
	if res.Revision != Revision([]byte("two\n")) || res.Bytes != 4 || res.Path != "a.txt" || res.WrittenAt.IsZero() {
		t.Errorf("result = %+v", res)
	}
	if len(e.pub.got) != 1 || e.pub.got[0].Kind != "worktree.changed" || e.pub.got[0].Path != "a.txt" || e.pub.got[0].Worktree != "w" {
		t.Errorf("events = %+v", e.pub.got)
	}
	if _, err := e.svc.Write(context.Background(), e.req("a.txt", res.Revision, "")); err != nil {
		t.Errorf("an empty file must be allowed: %v", err)
	}
}

func TestWriteStaleRevision(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	stale := Revision([]byte("one\n"))
	e.wt.Write("a.txt", "other\n")
	_, err := e.svc.Write(context.Background(), e.req("a.txt", stale, "mine\n"))
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if got := e.read(t, e.wt.Dir, "a.txt"); got != "other\n" {
		t.Errorf("content = %q", got)
	}
	if left := tempFiles(t, e.wt.Dir); len(left) != 0 {
		t.Errorf("temp files stay: %v", left)
	}
}

func TestWriteMainCheckoutReadOnly(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	req := WriteRequest{C: Checkout{Dir: e.repo.Dir, Main: true}, Path: "a.txt", IfMatch: Revision([]byte("one\n")), Content: []byte("two\n")}
	if _, err := e.svc.Write(context.Background(), req); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("err = %v", err)
	}
	if got := e.read(t, e.repo.Dir, "a.txt"); got != "one\n" {
		t.Errorf("content = %q", got)
	}
	e.cfg.EditMain = true
	if _, err := e.svc.Write(context.Background(), req); err != nil {
		t.Errorf("with edit_main: %v", err)
	}
	req.C.Ref = "HEAD"
	if _, err := e.svc.Write(context.Background(), req); !errors.Is(err, ErrReadOnly) {
		t.Errorf("ref: %v", err)
	}
}

func TestWritePathRules(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(e.wt.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(e.wt.Dir, "inner")); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
		want error
	}{
		{"parent", "../x", ErrBadPath},
		{"absolute", "/etc/x", ErrBadPath},
		{"git config", ".git/config", ErrBadPath},
		{"git file", ".git", ErrBadPath},
		{"symlink out", "link", ErrBadPath},
		{"symlink in", "inner", ErrBadPath},
		{"folder", "sub", ErrBadPath},
		{"top", "", ErrBadPath},
		{"missing", "nope.txt", ErrNotFound},
	}
	for _, tc := range tests {
		_, err := e.svc.Write(context.Background(), e.req(tc.path, "sha256:x", "x\n"))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	if got := e.read(t, outside, "secret"); got != "s\n" {
		t.Errorf("file outside changed: %q", got)
	}
}

func TestWriteKeepsMode(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	if _, err := e.svc.Write(context.Background(), e.req("run.sh", Revision([]byte("#!/bin/sh\n")), "#!/bin/sh\necho\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(e.wt.Dir, "run.sh"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, err %v", info.Mode(), err)
	}
}

func TestWriteLeavesNoTempFile(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Write(ctx, e.req("sub/b.txt", Revision([]byte("b\n")), "c\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Write(ctx, e.req("sub/b.txt", "sha256:old", "d\n")); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if left := tempFiles(t, e.wt.Dir); len(left) != 0 {
		t.Errorf("temp files stay: %v", left)
	}
}

func TestWriteRejectsLargeOrBinary(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	rev := Revision([]byte("one\n"))
	for name, content := range map[string]string{
		"large":  strings.Repeat("x", 5<<20),
		"binary": "a\xff\xfeb",
		"nul":    "a\x00b",
	} {
		if _, err := e.svc.Write(context.Background(), e.req("a.txt", rev, content)); !errors.Is(err, ErrBadPath) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if got := e.read(t, e.wt.Dir, "a.txt"); got != "one\n" {
		t.Errorf("content = %q", got)
	}
}

func TestWriteSerializes(t *testing.T) {
	t.Parallel()
	e := newWriteEnv(t)
	rev := Revision([]byte("one\n"))
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			_, err := e.svc.Write(context.Background(), e.req("a.txt", rev, strings.Repeat("x", i+1)+"\n"))
			results <- err
		})
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrConflict) {
			t.Errorf("err = %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("%d writes won, want 1", ok)
	}
}

func newWriteEnv(t *testing.T) *writeEnv {
	t.Helper()
	repo := gittest.New(t, filepath.Join(t.TempDir(), "r"))
	repo.Write("a.txt", "one\n")
	repo.Write("run.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(repo.Dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo.Write("sub/b.txt", "b\n")
	repo.Commit("first")
	e := &writeEnv{repo: repo, wt: repo.Worktree(filepath.Join(t.TempDir(), "w"), "feat"), pub: &recorder{}}
	e.svc = NewService(gittest.Runner(t), DefaultLimits(), e.pub, func() home.Config { return e.cfg })
	return e
}

func (e *writeEnv) req(path, ifMatch, content string) WriteRequest {
	return WriteRequest{C: Checkout{Dir: e.wt.Dir}, Worktree: "w", Path: path, IfMatch: ifMatch, Content: []byte(content)}
}

func (e *writeEnv) read(t *testing.T, dir, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func tempFiles(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), tempPrefix) {
			found = append(found, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}
