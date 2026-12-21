package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/git/gittest"
)

const goFile = "package a\n\nfunc One() int {\n\treturn 1\n}\n\nfunc Two() int {\n\tx := 1\n\ty := 2\n\treturn x + y\n}\n\nfunc Three() int {\n\treturn 3\n}\n"

// diffRepo has a base commit on main and a branch feat with one commit, one staged change,
// one unstaged change and one untracked file.
type diffRepo struct {
	svc    *Service
	repo   *gittest.Repo
	commit string
}

func TestDiffModes(t *testing.T) {
	t.Parallel()
	d := newDiffRepo(t)
	tests := []struct {
		name string
		q    DiffQuery
		want []string
		from string
		to   string
	}{
		{"all", DiffQuery{Mode: "all"}, []string{"a.go:modified", "b.txt:modified", "c.txt:added", "new.txt:untracked"}, d.repo.Git("rev-parse", "main"), "worktree"},
		{"default mode is all", DiffQuery{}, []string{"a.go:modified", "b.txt:modified", "c.txt:added", "new.txt:untracked"}, "", "worktree"},
		{"commits", DiffQuery{Mode: "commits"}, []string{"c.txt:added"}, d.repo.Git("rev-parse", "main"), d.commit},
		{"uncommitted", DiffQuery{Mode: "uncommitted"}, []string{"a.go:modified", "b.txt:modified", "new.txt:untracked"}, d.commit, "worktree"},
		{"commit", DiffQuery{Mode: "commit", Commit: d.commit}, []string{"c.txt:added"}, d.repo.Git("rev-parse", "main"), d.commit},
		{"path", DiffQuery{Path: "a.go"}, []string{"a.go:modified"}, "", "worktree"},
		{"path of an untracked file", DiffQuery{Path: "new.txt"}, []string{"new.txt:untracked"}, "", "worktree"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := d.diff(t, tc.q)
			if p := paths(got); !slices.Equal(p, tc.want) {
				t.Errorf("files = %v, want %v", p, tc.want)
			}
			if tc.from != "" && got.From != tc.from || got.To != tc.to {
				t.Errorf("from %s to %s, want %s to %s", got.From, got.To, tc.from, tc.to)
			}
			if got.Stats.Files != len(got.Files) || got.Head != d.repo.Git("rev-parse", "HEAD") {
				t.Errorf("stats = %+v head %s", got.Stats, got.Head)
			}
			if len(got.Commits) != 1 || got.Commits[0].SHA != d.commit || got.Commits[0].Subject != "add c" || got.Commits[0].Author != "Test" || got.Commits[0].Time.IsZero() {
				t.Errorf("commits = %+v", got.Commits)
			}
		})
	}
}

func TestDiffUntracked(t *testing.T) {
	t.Parallel()
	d := newDiffRepo(t)
	d.repo.Write("nonl.txt", "no newline")
	d.repo.Write("empty.txt", "")
	d.repo.Write("bin.dat", "a\x00b")
	got := d.diff(t, DiffQuery{Mode: "uncommitted"})
	byPath := map[string]FileDiff{}
	for _, f := range got.Files {
		byPath[f.Path] = f
	}
	n := byPath["new.txt"]
	if len(n.Hunks) != 1 || n.Additions != 2 || n.Hunks[0].NewStart != 1 || n.Hunks[0].NewLines != 2 || n.Hunks[0].Lines[1].Text != "two" || n.Hunks[0].Lines[1].New != 2 || n.Hunks[0].NoNewlineNew {
		t.Errorf("new.txt = %+v", n)
	}
	if h := byPath["nonl.txt"].Hunks; len(h) != 1 || !h[0].NoNewlineNew || h[0].Lines[0].Text != "no newline" {
		t.Errorf("nonl.txt = %+v", byPath["nonl.txt"])
	}
	if e := byPath["empty.txt"]; len(e.Hunks) != 0 || e.Status != "untracked" {
		t.Errorf("empty.txt = %+v", e)
	}
	if b := byPath["bin.dat"]; !b.Binary || len(b.Hunks) != 0 {
		t.Errorf("bin.dat = %+v", b)
	}
	if got.Stats.Additions < 3 {
		t.Errorf("stats = %+v", got.Stats)
	}
	// A ref reads no untracked files.
	atRef, err := d.svc.Diff(context.Background(), Checkout{Dir: d.repo.Dir, Ref: "HEAD"}, DiffQuery{Base: "main"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if p := paths(atRef); !slices.Equal(p, []string{"c.txt:added"}) || atRef.To != d.commit || atRef.Ref != "HEAD" {
		t.Errorf("diff at a ref = %v to %s", p, atRef.To)
	}
}

func TestDiffHunkShape(t *testing.T) {
	t.Parallel()
	d := newDiffRepo(t)
	got := d.diff(t, DiffQuery{Path: "a.go", Context: 1})
	if len(got.Files) != 1 || len(got.Files[0].Hunks) != 1 {
		t.Fatalf("diff = %+v", got.Files)
	}
	h := got.Files[0].Hunks[0]
	want := []Line{
		{Kind: "context", Old: 8, New: 8, Text: "\tx := 1"},
		{Kind: "del", Old: 9, Text: "\ty := 2"},
		{Kind: "add", New: 9, Text: "\ty := 20"},
		{Kind: "context", Old: 10, New: 10, Text: "\treturn x + y"},
	}
	if !slices.Equal(h.Lines, want) {
		t.Errorf("lines = %+v", h.Lines)
	}
	if h.OldStart != 8 || h.OldLines != 3 || h.NewStart != 8 || h.NewLines != 3 || h.Section != "func Two() int {" {
		t.Errorf("hunk = %+v", h)
	}
	if !strings.HasPrefix(h.ID, "h_") || len(h.ID) != 10 || got.Files[0].Additions != 1 || got.Files[0].Deletions != 1 {
		t.Errorf("id %q, file %+v", h.ID, got.Files[0])
	}
	// An edit in another file keeps the id.
	d.repo.Write("b.txt", "b other\n")
	again := d.diff(t, DiffQuery{Path: "a.go", Context: 1})
	if again.Files[0].Hunks[0].ID != h.ID {
		t.Errorf("id changed: %s then %s", h.ID, again.Files[0].Hunks[0].ID)
	}
	// An edit of the hunk text changes it.
	d.repo.Write("a.go", strings.Replace(goFile, "y := 2", "y := 21", 1))
	if changed := d.diff(t, DiffQuery{Path: "a.go", Context: 1}); changed.Files[0].Hunks[0].ID == h.ID {
		t.Error("id stays after a change of the text")
	}
	// A folder path and the stat mode.
	stat := d.diff(t, DiffQuery{Stat: true})
	for _, f := range stat.Files {
		if len(f.Hunks) != 0 {
			t.Errorf("stat has hunks: %+v", f)
		}
	}
	if stat.Stats.Additions == 0 || stat.Stats.Deletions == 0 {
		t.Errorf("stat counts = %+v", stat.Stats)
	}
}

func TestDiffNoNewline(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "one\ntwo")
	repo.Commit("base")
	repo.Write("a.txt", "one\ntwo\nthree\n")
	got, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{Context: 3}, "")
	if err != nil {
		t.Fatal(err)
	}
	h := got.Files[0].Hunks[0]
	if !h.NoNewlineOld || h.NoNewlineNew {
		t.Errorf("hunk = %+v", h)
	}
}

func TestDiffRename(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("old.txt", "line one\nline two\nline three\nline four\n")
	repo.Commit("base")
	if err := os.MkdirAll(filepath.Join(repo.Dir, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo.Git("mv", "old.txt", "dir/new name.txt")
	got, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Status != "renamed" || got.Files[0].OldPath != "old.txt" || got.Files[0].Path != "dir/new name.txt" || len(got.Files[0].Hunks) != 0 {
		t.Errorf("files = %+v", got.Files)
	}
}

func TestDiffBinaryAndGenerated(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write(".gitattributes", "gen.txt linguist-generated\n")
	repo.Write("bin.dat", "a\x00b")
	repo.Write("go.sum", "x\n")
	repo.Write("gen.txt", "g\n")
	repo.Write("plain.txt", "p\n")
	repo.Commit("base")
	repo.Write("bin.dat", "a\x00c\x00")
	repo.Write("go.sum", "y\n")
	repo.Write("gen.txt", "h\n")
	repo.Write("plain.txt", "q\n")
	got, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]bool{ // binary, generated
		"bin.dat": {true, false}, "gen.txt": {false, true}, "go.sum": {false, true}, "plain.txt": {false, false},
	}
	for _, f := range got.Files {
		w, ok := want[f.Path]
		if !ok {
			t.Errorf("unexpected file %s", f.Path)
			continue
		}
		if f.Binary != w[0] || f.Generated != w[1] || (f.Binary && len(f.Hunks) != 0) || (!f.Binary && len(f.Hunks) != 1) {
			t.Errorf("%s = %+v", f.Path, f)
		}
		delete(want, f.Path)
	}
	if len(want) != 0 {
		t.Errorf("missing files %v", want)
	}
}

func TestDiffModeChange(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("run.sh", "x\n")
	repo.Commit("base")
	if err := os.Chmod(filepath.Join(repo.Dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].OldMode != "100644" || got.Files[0].NewMode != "100755" || len(got.Files[0].Hunks) != 0 {
		t.Errorf("files = %+v", got.Files)
	}
}

func TestDiffWhitespace(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("ws.txt", "a b\nc\n")
	repo.Write("other.txt", "x\n")
	repo.Commit("base")
	repo.Write("ws.txt", "a  b\nc\n")
	repo.Write("other.txt", "y\n")
	ctx := context.Background()
	c := Checkout{Dir: repo.Dir}
	plain, err := svc.Diff(ctx, c, DiffQuery{}, "")
	if err != nil || len(plain.Files) != 2 || len(plain.Files[1].Hunks) != 1 {
		t.Fatalf("plain diff = %+v, %v", plain.Files, err)
	}
	got, err := svc.Diff(ctx, c, DiffQuery{IgnoreWhitespace: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "other.txt" || len(got.Files[0].Hunks) != 1 {
		t.Errorf("whitespace diff = %+v", got.Files)
	}
	only, err := svc.Diff(ctx, c, DiffQuery{IgnoreWhitespace: true, Path: "ws.txt"}, "")
	if err != nil || len(only.Files) != 0 {
		t.Errorf("whitespace only = %+v, %v", only.Files, err)
	}
}

func TestDiffTruncated(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, Limits{MaxRead: 1 << 20, MaxList: 10, MaxDiffLines: 5})
	before, after := strings.Repeat("old\n", 10), strings.Repeat("new\n", 10)
	for _, f := range []string{"f1.txt", "f2.txt", "f3.txt"} {
		repo.Write(f, before)
	}
	repo.Commit("base")
	for _, f := range []string{"f1.txt", "f2.txt", "f3.txt"} {
		repo.Write(f, after)
	}
	got, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range got.Files {
		wantCut := i > 0
		if f.Truncated != wantCut || (wantCut && len(f.Hunks) != 0) || (!wantCut && len(f.Hunks) != 1) || f.Additions != 10 || f.Deletions != 10 {
			t.Errorf("%s = truncated %v, %d hunks, +%d -%d", f.Path, f.Truncated, len(f.Hunks), f.Additions, f.Deletions)
		}
	}
	if got.Stats.Files != 3 || got.Stats.Additions != 30 {
		t.Errorf("stats = %+v", got.Stats)
	}
}

func TestDiffErrors(t *testing.T) {
	t.Parallel()
	d := newDiffRepo(t)
	ctx := context.Background()
	tests := []struct {
		name string
		c    Checkout
		q    DiffQuery
		want error
	}{
		{"unknown base", Checkout{Dir: d.repo.Dir}, DiffQuery{Base: "nope"}, git.ErrUnknownRev},
		{"commit mode with no commit", Checkout{Dir: d.repo.Dir}, DiffQuery{Mode: "commit"}, ErrBadQuery},
		{"unknown commit", Checkout{Dir: d.repo.Dir}, DiffQuery{Mode: "commit", Commit: "nope"}, git.ErrUnknownRev},
		{"unknown mode", Checkout{Dir: d.repo.Dir}, DiffQuery{Mode: "weird"}, ErrBadQuery},
		{"ref with mode commits", Checkout{Dir: d.repo.Dir, Ref: "HEAD"}, DiffQuery{Mode: "commits"}, ErrBadQuery},
		{"unknown ref", Checkout{Dir: d.repo.Dir, Ref: "nope"}, DiffQuery{}, git.ErrUnknownRev},
	}
	for _, tc := range tests {
		if tc.q.Base == "" {
			tc.q.Base = "main"
		}
		if _, err := d.svc.Diff(ctx, tc.c, tc.q, ""); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestDiffCommitsOfRef(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	repo.Commit("base")
	repo.Git("checkout", "-q", "-b", "feat")
	repo.Write("f1.txt", "1\n")
	repo.Commit("feat one")
	repo.Write("f2.txt", "2\n")
	repo.Commit("feat two")
	repo.Git("checkout", "-q", "main")
	repo.Write("m.txt", "m\n")
	repo.Commit("main one")
	tests := []struct {
		name string
		c    Checkout
		want []string
	}{
		{"ref feat", Checkout{Dir: repo.Dir, Ref: "feat"}, []string{"feat two", "feat one"}},
		{"no ref", Checkout{Dir: repo.Dir}, []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := svc.Diff(context.Background(), tc.c, DiffQuery{Base: "main"}, "")
			if err != nil {
				t.Fatal(err)
			}
			var subjects []string
			for _, cm := range got.Commits {
				subjects = append(subjects, cm.Subject)
			}
			if !slices.Equal(subjects, tc.want) {
				t.Errorf("commits = %v, want %v", subjects, tc.want)
			}
		})
	}
}

func TestDiffRootCommit(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	sha := repo.Commit("root")
	got, err := svc.Diff(context.Background(), Checkout{Dir: repo.Dir}, DiffQuery{Mode: "commit", Commit: sha}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.From != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" || got.To != sha || len(got.Files) != 1 || got.Files[0].Status != "added" {
		t.Errorf("root commit diff = %+v", got)
	}
}

func TestParsePatch(t *testing.T) {
	t.Parallel()
	in := "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@ func f() {\n a\n-b\n+c\n\\ No newline at end of file\n" +
		"diff --git a/y b/y\nnew file mode 100755\nBinary files /dev/null and b/y differ\n"
	parts := parsePatch([]byte(in))
	if len(parts) != 2 {
		t.Fatalf("parts = %d", len(parts))
	}
	h := parts[0].hunks[0]
	if parts[0].header != "a/x b/x" || h.Section != "func f() {" || h.OldLines != 2 || len(h.Lines) != 3 || !h.NoNewlineNew || h.NoNewlineOld {
		t.Errorf("first = %+v", parts[0])
	}
	if !parts[1].binary || parts[1].newMode != "100755" || len(parts[1].hunks) != 0 {
		t.Errorf("second = %+v", parts[1])
	}
	if parsePatch(nil) != nil {
		t.Error("empty patch gives parts")
	}
	if got := fmt.Sprint(parseHunkHeader("@@ -5 +7,0 @@")); !strings.Contains(got, "5") {
		t.Errorf("hunk = %s", got)
	}
}

func newDiffRepo(t *testing.T) *diffRepo {
	t.Helper()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.go", goFile)
	repo.Write("b.txt", "b\n")
	repo.Commit("base")
	repo.Git("checkout", "-q", "-b", "feat")
	repo.Write("c.txt", "c\n")
	sha := repo.Commit("add c")
	repo.Write("b.txt", "b staged\n")
	repo.Git("add", "b.txt")
	repo.Write("a.go", strings.Replace(goFile, "y := 2", "y := 20", 1))
	repo.Write("new.txt", "one\ntwo\n")
	return &diffRepo{svc: svc, repo: repo, commit: sha}
}

func (d *diffRepo) diff(t *testing.T, q DiffQuery) Diff {
	t.Helper()
	if q.Base == "" {
		q.Base = "main"
	}
	out, err := d.svc.Diff(context.Background(), Checkout{Dir: d.repo.Dir}, q, "")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func paths(d Diff) []string {
	var out []string
	for _, f := range d.Files {
		out = append(out, f.Path+":"+f.Status)
	}
	return out
}
