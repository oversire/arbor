package codemap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiskCache(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	c := NewDiskCache(dir, 1000)

	if err := c.Put(ctx, "sql/a.json", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if b, ok := c.Get(ctx, "sql/a.json"); !ok || string(b) != "hello" {
		t.Fatalf("Get = %q, %v", b, ok)
	}
	if _, ok := c.Get(ctx, "sql/missing.json"); ok {
		t.Fatal("a missing name is a hit")
	}
	for _, name := range []string{"../x", "/x", "x", "a/b/c", `a\b`, "a/..", "/", "a/"} {
		if err := c.Put(ctx, name, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("Put(%q) = %v, want ErrInvalid", name, err)
		}
		if _, ok := c.Get(ctx, name); ok {
			t.Errorf("Get(%q) is a hit", name)
		}
	}

	prune := NewDiskCache(t.TempDir(), 1000)
	old := time.Now().Add(-time.Hour)
	for i, name := range []string{"sql/1", "sql/2", "dbt/3", "sql/4", "dbt/5"} {
		if err := prune.Put(ctx, name, []byte(strings.Repeat("x", 300))); err != nil {
			t.Fatal(err)
		}
		mod := old.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(filepath.Join(prune.dir, name), mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := prune.Get(ctx, "sql/1"); !ok {
		t.Fatal("sql/1 is a miss")
	}
	n, err := prune.Prune(ctx)
	if err != nil || n != 2 {
		t.Fatalf("Prune = %d, %v, want 2", n, err)
	}
	for name, want := range map[string]bool{"sql/1": true, "sql/2": false, "dbt/3": false, "sql/4": true, "dbt/5": true} {
		_, err := os.Stat(filepath.Join(prune.dir, name))
		if got := err == nil; got != want {
			t.Errorf("%s stays = %v, want %v", name, got, want)
		}
	}

	var none *DiskCache
	if _, ok := none.Get(ctx, "sql/a.json"); ok {
		t.Fatal("a nil cache gives a hit")
	}
	if err := none.Put(ctx, "sql/a.json", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if n, err := none.Prune(ctx); n != 0 || err != nil {
		t.Fatalf("nil Prune = %d, %v", n, err)
	}
}
