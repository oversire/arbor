package review

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git/gittest"
)

type recorder struct {
	mu   sync.Mutex
	list []events.Event
}

func (r *recorder) Publish(ev events.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, ev)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.list)
}

// env is a repo with a main checkout and a linked worktree "g1".
type env struct {
	store    *NoteStore
	pub      *recorder
	main, wt Checkout
	mainRepo *gittest.Repo
	wtRepo   *gittest.Repo
	root     string
}

const sample = "one\ntwo\nthree\nfour\nfive\n"

var fixedNow = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

func TestNoteFile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	other := e.mainRepo.Worktree(filepath.Join(e.root, ".wt", "g2", "solo"), "g2")
	otherCo := Checkout{ID: ".wt/g2/solo", Path: other.Dir, Branch: "g2", Base: "main"}

	for _, c := range []Checkout{e.main, e.wt, otherCo} {
		if _, _, err := e.store.Add(ctx, c, lineNote("check this", 2), ""); err != nil {
			t.Fatalf("add on %s: %v", c.ID, err)
		}
	}
	notes := filepath.Join(e.mainRepo.Dir, ".git", "arbor", "notes")
	for _, name := range []string{"main.json", "wt-solo.json", "wt-solo1.json"} {
		if _, err := os.Stat(filepath.Join(notes, name)); err != nil {
			entries, _ := os.ReadDir(notes)
			t.Errorf("missing %s: %v (have %v)", name, err, entries)
		}
	}
	for _, r := range []*gittest.Repo{e.mainRepo, e.wtRepo, other} {
		if out := r.Git("status", "--porcelain"); out != "" {
			t.Errorf("git status of %s = %q, want empty", r.Dir, out)
		}
	}
	data, err := os.ReadFile(filepath.Join(notes, "main.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"x-arbor-notes": 1`, `"worktree_path"`, `"revision": "1"`, `"round": 1`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("main.json lacks %s:\n%s", want, data)
		}
	}
}

func TestNoteRevision(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		ifMatch func(read string) string
		wantErr error
		notes   int
	}{
		{"empty writes", func(string) string { return "" }, nil, 2},
		{"read revision writes", func(r string) string { return r }, nil, 2},
		{"old revision conflicts", func(string) string { return "0" }, ErrConflict, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := context.Background()
			_, rev, err := e.store.Add(ctx, e.wt, lineNote("first", 1), "")
			if err != nil {
				t.Fatal(err)
			}
			if rev != "1" {
				t.Fatalf("revision = %q, want 1", rev)
			}
			_, rev2, err := e.store.Add(ctx, e.wt, lineNote("second", 2), tc.ifMatch(rev))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			b, err := e.store.List(ctx, e.wt, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(b.Notes) != tc.notes {
				t.Errorf("notes = %d, want %d", len(b.Notes), tc.notes)
			}
			if tc.wantErr == nil && (rev2 != "2" || b.Revision != "2") {
				t.Errorf("revision = %q and %q, want 2", rev2, b.Revision)
			}
			if tc.wantErr != nil && b.Revision != "1" {
				t.Errorf("a conflict changed the revision to %q", b.Revision)
			}
		})
	}
}

func TestNoteLock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	stores := []*NoteStore{e.store, e.newStore(t, &recorder{})}
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for _, s := range stores {
		for i := range 50 {
			wg.Go(func() {
				_, _, err := s.Add(ctx, e.wt, lineNote(fmt.Sprintf("note %d", i), 1+i%5), "")
				errs <- err
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	b, err := e.store.List(ctx, e.wt, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Notes) != 100 || b.Revision != "100" {
		t.Errorf("notes = %d, revision = %q, want 100 and 100", len(b.Notes), b.Revision)
	}
}

func TestNoteValidation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	long := strings.Repeat("x", maxTextRunes+1)
	tests := []struct {
		name string
		n    NewNote
		want error
	}{
		{"bad kind", NewNote{Kind: "huge", Text: "t", Path: "a.txt", Line: 1}, ErrValidation},
		{"empty text", NewNote{Kind: Must, Text: "  ", Path: "a.txt", Line: 1}, ErrValidation},
		{"long text", NewNote{Kind: Must, Text: long, Path: "a.txt", Line: 1}, ErrValidation},
		{"line 0", NewNote{Kind: Must, Text: "t", Target: OnLine, Path: "a.txt"}, ErrValidation},
		{"end before line", NewNote{Kind: Must, Text: "t", Path: "a.txt", Line: 3, EndLine: 2}, ErrValidation},
		{"past the end", NewNote{Kind: Must, Text: "t", Path: "a.txt", Line: 6}, ErrValidation},
		{"range past the end", NewNote{Kind: Must, Text: "t", Path: "a.txt", Line: 4, EndLine: 9}, ErrValidation},
		{"parent path", NewNote{Kind: Must, Text: "t", Path: "../x", Line: 1}, files.ErrBadPath},
		{"line target with no path", NewNote{Kind: Must, Text: "t", Target: OnLine, Line: 1}, ErrValidation},
		{"symbol target with no symbol", NewNote{Kind: Must, Text: "t", Target: OnSymbol}, ErrValidation},
		{"bad side", NewNote{Kind: Must, Text: "t", Path: "a.txt", Line: 1, Side: "left"}, ErrValidation},
		{"bad target", NewNote{Kind: Must, Text: "t", Target: "area"}, ErrValidation},
		{"missing file", NewNote{Kind: Must, Text: "t", Path: "nope.txt", Line: 1}, files.ErrNotFound},
		{"missing file note", NewNote{Kind: Must, Text: "t", Path: "nope.txt"}, files.ErrNotFound},
		{"ok line", NewNote{Kind: Must, Text: "t", Path: "a.txt", Line: 2, EndLine: 4}, nil},
		{"ok file", NewNote{Kind: Nit, Text: "t", Path: "sub/b.txt"}, nil},
		{"ok change", NewNote{Kind: Question, Text: "t"}, nil},
		{"ok symbol", NewNote{Kind: Should, Text: "t", Target: OnSymbol, Symbol: "a#Run"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := e.store.Add(ctx, e.wt, tc.n, "")
			if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestNoteAddFields(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	head := e.wtRepo.Git("rev-parse", "HEAD")
	n, _, err := e.store.Add(ctx, e.wt, NewNote{Kind: Must, Text: "t", Path: "./a.txt", Line: 2, EndLine: 3}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(n.ID, "n_") || len(n.ID) != 10 || n.Target != OnLine || n.Side != SideNew || n.Path != "a.txt" ||
		n.Code != "two\nthree" || n.Hash != blockHash([]string{"two", "three"}) || n.Commit != head || !n.CreatedAt.Equal(fixedNow) {
		t.Errorf("note = %+v", n)
	}
	old, _, err := e.store.Add(ctx, e.wt, NewNote{Kind: Nit, Text: "t", Path: "a.txt", Line: 1, Side: SideOld}, "")
	if err != nil || old.Side != SideOld || old.Code != "one" {
		t.Errorf("old note = %+v, %v", old, err)
	}
	change, _, err := e.store.Add(ctx, e.wt, NewNote{Kind: Nit, Text: "t", Path: "a.txt", Line: 5, Target: OnChange}, "")
	if err != nil || change.Path != "" || change.Line != 0 || change.Side != "" {
		t.Errorf("change note = %+v, %v", change, err)
	}
	if e.pub.count() != 3 {
		t.Errorf("events = %d, want 3", e.pub.count())
	}
}

func TestNoteEditRemove(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	n, rev, err := e.store.Add(ctx, e.wt, lineNote("first", 1), "")
	if err != nil {
		t.Fatal(err)
	}
	text, kind := "second", Must
	edited, rev2, err := e.store.Edit(ctx, e.wt, n.ID, Change{Text: &text, Kind: &kind}, rev)
	if err != nil || edited.Text != "second" || edited.Kind != Must || rev2 != "2" {
		t.Fatalf("edit = %+v, %q, %v", edited, rev2, err)
	}
	empty, bad := "", Kind("huge")
	for _, ch := range []Change{{}, {Text: &empty}, {Kind: &bad}} {
		if _, _, err := e.store.Edit(ctx, e.wt, n.ID, ch, ""); !errors.Is(err, ErrValidation) {
			t.Errorf("edit %+v: err = %v", ch, err)
		}
	}
	if _, _, err := e.store.Edit(ctx, e.wt, "n_none", Change{Text: &text}, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("edit unknown: err = %v", err)
	}
	if _, err := e.store.Remove(ctx, e.wt, n.ID, rev); !errors.Is(err, ErrConflict) {
		t.Errorf("remove with an old revision: err = %v", err)
	}
	if _, err := e.store.Remove(ctx, e.wt, "n_none", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("remove unknown: err = %v", err)
	}
	if rev3, err := e.store.Remove(ctx, e.wt, n.ID, rev2); err != nil || rev3 != "3" {
		t.Errorf("remove = %q, %v", rev3, err)
	}
	if b, _ := e.store.List(ctx, e.wt, false); len(b.Notes) != 0 {
		t.Errorf("notes = %d, want 0", len(b.Notes))
	}
}

func TestReanchor(t *testing.T) {
	t.Parallel()
	lineAt := func(line, k int, lines []string) Note {
		block := lines[line-1 : line-1+k]
		return Note{Anchor: Anchor{Target: OnLine, Line: line, EndLine: line + k - 1, Code: strings.Join(block, "\n"), Hash: blockHash(block)}}
	}
	base := []string{"one", "two", "three", "four", "five"}
	tests := []struct {
		name     string
		note     Note
		lines    []string
		wantLine int
		wantEnd  int
		outdated bool
	}{
		{"no change", lineAt(3, 1, base), base, 3, 3, false},
		{"lines added above", lineAt(3, 1, base), append([]string{"a", "b", "c"}, base...), 6, 6, false},
		{"trailing spaces", lineAt(3, 1, base), []string{"one", "two", "three   ", "four", "five"}, 3, 3, false},
		{"changed text", lineAt(3, 1, base), []string{"one", "two", "THREE", "four", "five"}, 0, 0, true},
		{"block of 3 moves", lineAt(2, 3, base), append([]string{"x"}, base...), 3, 5, false},
		{"nearest of two, later one", lineAt(5, 1, []string{"x", "a", "a", "a", "x"}), []string{"x", "a", "a", "a", "a", "a", "a", "x"}, 8, 8, false},
		{"tie takes the lower", lineAt(5, 1, []string{"a", "a", "a", "a", "x"}), []string{"x", "a", "a", "a", "a", "a", "a", "a", "x"}, 1, 1, false},
		{"empty file", lineAt(3, 1, base), nil, 0, 0, true},
		{"file note keeps no line", Note{Anchor: Anchor{Target: OnFile, Path: "a.txt"}}, nil, 0, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := reanchor(tc.note, tc.lines)
			if got.CurrentLine != tc.wantLine || got.CurrentEndLine != tc.wantEnd || got.Outdated != tc.outdated {
				t.Errorf("got line %d-%d outdated %v, want %d-%d outdated %v", got.CurrentLine, got.CurrentEndLine, got.Outdated, tc.wantLine, tc.wantEnd, tc.outdated)
			}
			if got.Line != tc.note.Line || got.Hash != tc.note.Hash {
				t.Error("reanchor changed the stored anchor")
			}
		})
	}
}

func TestListReanchorOnDisk(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.store.Add(ctx, e.wt, lineNote("look", 3), ""); err != nil {
		t.Fatal(err)
	}
	e.wtRepo.Write("a.txt", "new1\nnew2\n"+sample)
	b, err := e.store.List(ctx, e.wt, false)
	if err != nil {
		t.Fatal(err)
	}
	n := b.Notes[0]
	if n.CurrentLine != 5 || n.CurrentEndLine != 5 || n.Outdated || n.Line != 3 || b.Revision != "1" {
		t.Errorf("note = %+v, revision %q", n, b.Revision)
	}
	e.wtRepo.Write("a.txt", "nothing here\n")
	b, err = e.store.List(ctx, e.wt, false)
	if err != nil || !b.Notes[0].Outdated || b.Notes[0].CurrentLine != 0 {
		t.Errorf("outdated: %+v, %v", b.Notes[0], err)
	}
	e.wtRepo.Remove("a.txt")
	if b, err = e.store.List(ctx, e.wt, false); err != nil || !b.Notes[0].Outdated {
		t.Errorf("deleted file: %+v, %v", b.Notes[0], err)
	}
}

func TestCloseRound(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.store.Close(ctx, e.wt, ""); !errors.Is(err, ErrValidation) {
		t.Errorf("close with no notes: err = %v", err)
	}
	for _, line := range []int{1, 2} {
		if _, _, err := e.store.Add(ctx, e.wt, lineNote("n", line), ""); err != nil {
			t.Fatal(err)
		}
	}
	b, archived, err := e.store.Close(ctx, e.wt, "")
	if err != nil || archived != 2 || b.Round != 2 || len(b.Notes) != 0 {
		t.Fatalf("close = %+v, %d, %v", b, archived, err)
	}
	b, err = e.store.List(ctx, e.wt, false)
	if err != nil || len(b.Notes) != 0 || len(b.Rounds) != 0 || b.Round != 2 {
		t.Errorf("list = %+v, %v", b, err)
	}
	b, err = e.store.List(ctx, e.wt, true)
	if err != nil || len(b.Rounds) != 1 || b.Rounds[0].Round != 1 || len(b.Rounds[0].Notes) != 2 || !b.Rounds[0].ClosedAt.Equal(fixedNow) {
		t.Errorf("archived list = %+v, %v", b, err)
	}
}

func TestWorktreeReplaced(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.store.Add(ctx, e.wt, lineNote("old", 1), ""); err != nil {
		t.Fatal(err)
	}
	// The same admin name, a new folder.
	moved := e.wt
	moved.Path = e.wt.Path + "-moved"
	file, err := e.store.path(ctx, e.wt)
	if err != nil {
		t.Fatal(err)
	}
	book, err := e.store.load(file)
	if err != nil {
		t.Fatal(err)
	}
	book.WorktreePath = moved.Path
	data := fmt.Sprintf(`{"x-arbor-notes":1,"worktree_path":%q,"revision":"7","round":3,"notes":[{"id":"n_old","kind":"nit","text":"gone","target":"file","path":"a.txt"}]}`, book.WorktreePath)
	if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := e.store.List(ctx, e.wt, true)
	if err != nil || len(b.Notes) != 0 || len(b.Rounds) != 1 || b.Rounds[0].Notes[0].ID != "n_old" || b.Round != 4 || b.Revision != "7" {
		t.Fatalf("list = %+v, %v", b, err)
	}
	if _, rev, err := e.store.Add(ctx, e.wt, lineNote("new", 2), "7"); err != nil || rev != "8" {
		t.Fatalf("add = %q, %v", rev, err)
	}
	b, err = e.store.List(ctx, e.wt, true)
	if err != nil || len(b.Notes) != 1 || len(b.Rounds) != 1 || b.WorktreePath != e.wt.Path {
		t.Errorf("after add = %+v, %v", b, err)
	}
}

func TestNotesSignature(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	sig := func(id string) string {
		t.Helper()
		s, err := e.store.Signature(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if sig("") != "" || sig(e.wt.ID) != "" {
		t.Error("the signature without a file must be empty")
	}
	if e.store.Kind() != "notes.changed" {
		t.Errorf("kind = %q", e.store.Kind())
	}
	if _, _, err := e.newStore(t, &recorder{}).Add(ctx, e.wt, lineNote("from a second process", 1), ""); err != nil {
		t.Fatal(err)
	}
	first := sig(e.wt.ID)
	if first == "" || sig(e.main.ID) != "" {
		t.Errorf("signatures = %q and %q", first, sig(e.main.ID))
	}
	if _, _, err := e.newStore(t, &recorder{}).Add(ctx, e.wt, lineNote("another", 2), ""); err != nil {
		t.Fatal(err)
	}
	if second := sig(e.wt.ID); second == first {
		t.Error("an add of a second store did not change the signature")
	}
	if _, err := e.store.Signature(ctx, "unknown"); err == nil {
		t.Error("an unknown worktree must fail")
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{pub: &recorder{}, root: root}
	e.mainRepo = gittest.New(t, filepath.Join(root, "solo"))
	e.mainRepo.Write("a.txt", sample)
	e.mainRepo.Write("sub/b.txt", "b1\nb2\n")
	e.mainRepo.Commit("first")
	e.wtRepo = e.mainRepo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	e.wtRepo.Write("c.txt", "c1\n")
	e.wtRepo.Commit("add c")
	e.main = Checkout{ID: "solo", Path: e.mainRepo.Dir, Branch: "main", Base: "main", Main: true}
	e.wt = Checkout{ID: ".wt/g1/solo", Path: e.wtRepo.Dir, Branch: "g1", Base: "main"}
	e.store = e.newStore(t, e.pub)
	return e
}

func (e *env) newStore(t *testing.T, pub publisher) *NoteStore {
	t.Helper()
	g := gittest.Runner(t)
	resolve := func(_ context.Context, id string) (Checkout, error) {
		for _, c := range []Checkout{e.main, e.wt} {
			if c.ID == id {
				return c, nil
			}
		}
		return Checkout{}, ErrNotFound
	}
	return NewNoteStore(g, files.NewService(g, files.DefaultLimits(), nil, nil), pub, resolve, func() time.Time { return fixedNow })
}

func lineNote(text string, line int) NewNote {
	return NewNote{Kind: Should, Text: text, Path: "a.txt", Line: line}
}
