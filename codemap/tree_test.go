package codemap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestBlobHashMatchesGit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	for name, content := range map[string]string{"empty": "", "text": "hello\nworld\n", "binary": "a\x00b\xff\n"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, want := BlobHash([]byte(content)), gitIn(t, dir, "hash-object", name); got != want {
			t.Errorf("%s: BlobHash = %s, git = %s", name, got, want)
		}
	}
}

func TestCommitTree(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	ct := NewCommitTree(ExecGit{}, dir, commit)
	ctx := context.Background()
	files, err := ct.Files(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 13 {
		t.Errorf("files = %d, want 13", len(files))
	}
	b, err := ct.Read(ctx, "main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == "main.go" && (f.Hash != BlobHash(b) || f.Size != int64(len(b))) {
			t.Errorf("main.go: %+v does not match the content", f)
		}
	}
	if _, err := ct.Read(ctx, "nope.go"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown path: %v", err)
	}
	if _, err := NewCommitTree(ExecGit{}, dir, "deadbeef").Files(ctx); err == nil {
		t.Error("unknown commit must fail")
	}
}

func TestDirTreeStaysInRoot(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "secret"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(parent, "secret"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	dt, err := NewDirTree(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	ctx := context.Background()
	if b, err := dt.Read(ctx, "ok"); err != nil || string(b) != "y" {
		t.Errorf("ok = %q, %v", b, err)
	}
	if _, err := dt.Read(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	for _, p := range []string{"../secret", "link"} {
		if b, err := dt.Read(ctx, p); err == nil {
			t.Errorf("%s left the root: %q", p, b)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := dt.Read(cancelled, "ok"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestTreeOutside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "pkgs/\n")
	write("a.txt", "a\n")
	write("pkgs/util/b.sql", "select 1\n")
	write("pkgs/util/macros/c.sql", "select 2\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "one")
	commit := gitIn(t, dir, "rev-parse", "HEAD")
	dt, err := NewDirTree(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	ctx := context.Background()
	for name, o := range map[string]Outside{"dir": dt, "commit": NewCommitTree(ExecGit{}, dir, commit)} {
		b, err := o.ReadOutside(ctx, "pkgs/util/b.sql")
		if err != nil || string(b) != "select 1\n" {
			t.Errorf("%s: ReadOutside = %q, %v", name, b, err)
		}
		for _, p := range []string{"../x", "pkgs/../../x", "missing.sql"} {
			if _, err := o.ReadOutside(ctx, p); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s: ReadOutside(%s) = %v, want ErrNotFound", name, p, err)
			}
		}
		files, err := o.ListOutside(ctx, "pkgs")
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, f := range files {
			paths = append(paths, f.Path)
		}
		if !slices.Equal(paths, []string{"pkgs/util/b.sql", "pkgs/util/macros/c.sql"}) || files[0].Hash == "" || files[0].Size != 9 {
			t.Errorf("%s: ListOutside = %+v", name, files)
		}
		for _, d := range []string{"none", "../x"} {
			if files, err := o.ListOutside(ctx, d); err != nil || len(files) != 0 {
				t.Errorf("%s: ListOutside(%s) = %+v, %v", name, d, files, err)
			}
		}
	}
	before, err := dt.ListOutside(ctx, "pkgs/util/b.sql")
	if err != nil || len(before) != 1 {
		t.Fatalf("list one file = %+v, %v", before, err)
	}
	write("pkgs/util/b.sql", "select 10\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "pkgs", "util", "b.sql"), later, later); err != nil {
		t.Fatal(err)
	}
	after, err := dt.ListOutside(ctx, "pkgs/util/b.sql")
	if err != nil || len(after) != 1 || after[0].Hash == before[0].Hash {
		t.Errorf("stamp did not change: %+v, %+v", before, after)
	}
}
