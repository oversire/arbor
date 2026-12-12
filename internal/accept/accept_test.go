package accept

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/git/gittest"
)

var at = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func TestAcceptStoreSharedAcrossWorktrees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, wt, s := newEnv(t)
	added, err := s.Add(ctx, repo.Dir, []Entry{{ID: "a1", Rule: "sql-in-loop", Symbol: "x#F", CodeHash: "h1", Note: "small table", Worktree: "solo"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || !added[0].At.Equal(at) {
		t.Fatalf("added = %+v", added)
	}
	list, err := s.List(ctx, wt.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0] != added[0] {
		t.Errorf("list in worktree = %+v, want %+v", list, added)
	}
	if _, err := os.Stat(filepath.Join(repo.Dir, ".git", "arbor", "scan", "accepted.json")); err != nil {
		t.Errorf("file: %v", err)
	}
	if got := Hashes(list); got["a1"] != "h1" || len(got) != 1 {
		t.Errorf("hashes = %v", got)
	}
}

func TestAcceptAddReplaces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _, s := newEnv(t)
	for _, e := range []Entry{{ID: "b", CodeHash: "h1"}, {ID: "a", CodeHash: "h2"}, {ID: "b", CodeHash: "h3", Note: "new"}} {
		if _, err := s.Add(ctx, repo.Dir, []Entry{e}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.List(ctx, repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "a" || list[1].ID != "b" || list[1].CodeHash != "h3" || list[1].Note != "new" {
		t.Errorf("list = %+v", list)
	}
	long := make([]rune, maxNote+1)
	for i := range long {
		long[i] = 'x'
	}
	for _, bad := range []Entry{{ID: ""}, {ID: "c", Note: string(long)}} {
		if _, err := s.Add(ctx, repo.Dir, []Entry{bad}); !errors.Is(err, ErrValidation) {
			t.Errorf("add %q: err = %v, want ErrValidation", bad.ID, err)
		}
	}
}

func TestAcceptRemoveUnknown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _, s := newEnv(t)
	if _, err := s.Add(ctx, repo.Dir, []Entry{{ID: "a"}, {ID: "b"}}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repo.Dir, ".git", "arbor", "scan", "accepted.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remove(ctx, repo.Dir, []string{"a", "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("the file changed:\n%s\n%s", before, after)
	}
	removed, err := s.Remove(ctx, repo.Dir, []string{"a"})
	if err != nil || len(removed) != 1 || removed[0].ID != "a" {
		t.Errorf("removed = %+v, %v", removed, err)
	}
}

func TestAcceptMissingFile(t *testing.T) {
	t.Parallel()
	repo, _, s := newEnv(t)
	list, err := s.List(context.Background(), repo.Dir)
	if err != nil || list == nil || len(list) != 0 {
		t.Errorf("list = %#v, %v", list, err)
	}
}

func newEnv(t *testing.T) (repo, wt *gittest.Repo, s *Store) {
	t.Helper()
	repo = gittest.New(t, filepath.Join(t.TempDir(), "solo"))
	repo.Write("a.txt", "a\n")
	repo.Commit("first")
	wt = repo.Worktree(".wt/g1", "g1")
	return repo, wt, NewStore(gittest.Runner(t), func() time.Time { return at })
}
