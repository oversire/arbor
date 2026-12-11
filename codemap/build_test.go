package codemap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap/internal/corpus"
)

const fixedCommit = "9f2c41e0c3d8a7b6f5e4d3c2b1a0998877665544"

func TestBuildGolden(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	var compact bytes.Buffer
	if err := ix.Encode(&compact); err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "fixtures", "index", "sample.json")
	if *update {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, compact.Bytes(), "", "  "); err != nil {
			t.Fatal(err)
		}
		pretty.WriteByte('\n')
		if err := os.WriteFile(golden, pretty.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(asAny(t, want), asAny(t, compact.Bytes())) {
		t.Errorf("index differs from %s; run with -update and check the diff", golden)
	}
}

func TestCommitTreeMatchesDirTree(t *testing.T) {
	t.Parallel()
	dir, commit := sampleRepo(t)
	ctx := context.Background()
	fromCommit, err := newTestBuilder().Full(ctx, NewCommitTree(ExecGit{}, dir, commit), fixedCommit, "sample")
	if err != nil {
		t.Fatal(err)
	}
	var files []TreeFile
	for _, f := range fromCommit.Files {
		files = append(files, TreeFile{Path: f.Path, Hash: f.Hash, Size: int64(f.Bytes)})
	}
	dt, err := NewDirTree(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	fromDir, err := newTestBuilder().Full(ctx, dt, fixedCommit, "sample")
	if err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	if err := fromCommit.Encode(&a); err != nil {
		t.Fatal(err)
	}
	if err := fromDir.Encode(&b); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() {
		t.Error("CommitTree and DirTree give different indexes")
	}
	if !reflect.DeepEqual(fromCommit, sampleIndex(t)) {
		t.Error("the index of the commit differs from the index of testdata/sample")
	}
}

func TestTestsReach(t *testing.T) {
	t.Parallel()
	ix := sampleIndex(t)
	tests := []struct {
		id    string
		count int
		tests []string
	}{
		{"events#Retention.Run", 2, []string{"events#TestRetentionDeletesOld", "events#TestRetentionKeepsNew"}},
		{"events#NewRetention", 3, []string{"events#TestRetentionDeletesOld", "events#TestRetentionKeepsNew", "events#_test:TestExported"}},
		{"store#SQLStore.Append", 2, []string{"events#TestRetentionDeletesOld", "events#TestRetentionKeepsNew"}},
		{"cmd#RunServe", 0, nil},
		{"events#TestRetentionKeepsNew", 0, nil},
	}
	for _, tc := range tests {
		s, ok := ix.Symbol(tc.id)
		if !ok {
			t.Fatalf("no symbol %s", tc.id)
		}
		if s.TestCount != tc.count || !reflect.DeepEqual(s.Tests, tc.tests) {
			t.Errorf("%s: test_count %d tests %v, want %d %v", tc.id, s.TestCount, s.Tests, tc.count, tc.tests)
		}
	}
}

func TestAddNearKeepsNearest(t *testing.T) {
	t.Parallel()
	var list []testDepth
	for i := range 30 {
		list = addNear(list, testDepth{test: i, depth: 5})
	}
	list = addNear(list, testDepth{test: 40, depth: 1})
	if len(list) != maxTests || list[0] != (testDepth{40, 1}) || list[1] != (testDepth{0, 5}) || list[maxTests-1] != (testDepth{test: 18, depth: 5}) {
		t.Errorf("list = %v", list)
	}
}

func TestFullWithoutGo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("one\ntwo"), 0o644); err != nil {
		t.Fatal(err)
	}
	dt, err := NewDirTree(dir, []TreeFile{{Path: "a.md", Hash: BlobHash([]byte("one\ntwo")), Size: 7}})
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	ix, err := newTestBuilder().Full(context.Background(), dt, fixedCommit, "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(ix.Indexers) != 0 || ix.Lens != "folder" || ix.Files[0].Lines != 2 || ix.Sections[0].Name != "root" {
		t.Errorf("index = %+v", ix)
	}
}

func TestBuildDeterministic(t *testing.T) {
	t.Parallel()
	gen := t.TempDir()
	if _, err := corpus.Write(gen, corpus.Spec{Lang: "go", Files: 200, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}); err != nil {
		t.Fatal(err)
	}
	for name, tree := range map[string]Tree{"sample": sampleDirTree(t), "corpus": dirTree(t, gen)} {
		var out []string
		for _, workers := range []int{1, 8} {
			b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}, Workers: workers})
			ix, err := b.Full(context.Background(), tree, fixedCommit, "root")
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, encode(t, ix))
		}
		if out[0] != out[1] {
			t.Errorf("%s: Workers 1 and Workers 8 give different bytes", name)
		}
	}
}

func TestFrontendClaimOrder(t *testing.T) {
	t.Parallel()
	first := &fakeFront{lang: "fake", exts: []string{".fk"}}
	second := &fakeFront{lang: "fake2", exts: []string{".fk", ".fk2"}}
	b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{first, second}})
	dt, _ := tempTree(t, map[string]string{"a.fk": "a", "b.fk": "b", "c.fk2": "c"})
	ix, err := b.Full(context.Background(), dt, fixedCommit, "root")
	if err != nil {
		t.Fatal(err)
	}
	if got := symbolFiles(ix); !reflect.DeepEqual(got, map[string]string{"a.fk": "fake", "b.fk": "fake", "c.fk2": "fake2"}) {
		t.Errorf("claims = %v", got)
	}
	if want := []IndexerInfo{{Lang: "fake", Version: 1}, {Lang: "fake2", Version: 1}}; !reflect.DeepEqual(ix.Indexers, want) {
		t.Errorf("indexers = %v", ix.Indexers)
	}
}

func TestNewBuilderDuplicateLang(t *testing.T) {
	t.Parallel()
	first := &fakeFront{lang: "fake", exts: []string{".fk"}}
	second := &fakeFront{lang: "fake", exts: []string{".fk2"}}
	b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{first, second}})
	dt, _ := tempTree(t, map[string]string{"a.fk": "a", "b.fk2": "b"})
	ix, err := b.Full(context.Background(), dt, fixedCommit, "root")
	if err != nil {
		t.Fatal(err)
	}
	if second.indexed() != 0 || len(ix.Symbols) != 1 {
		t.Errorf("second front end indexed %d units, symbols %d", second.indexed(), len(ix.Symbols))
	}
}

func TestOverlayPerFileUnits(t *testing.T) {
	t.Parallel()
	base := map[string]string{"a.fk": "a", "b.fk": "b", "c.fk": "c", "fake.cfg": "1", "README.md": "x"}
	tests := []struct {
		name    string
		changes map[string]string // "" deletes the file
		indexed int
		full    int // the units of the Full build after the change
	}{
		{"one changed file", map[string]string{"a.fk": "a2"}, 1, 3},
		{"deleted file", map[string]string{"b.fk": ""}, 0, 2},
		{"changed Global file", map[string]string{"fake.cfg": "2"}, 3, 3},
		{"other file", map[string]string{"README.md": "y"}, 0, 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeFront{lang: "fake", exts: []string{".fk"}, global: "fake.cfg"}
			b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{f}})
			ix := fullOf(t, b, base)
			before := f.indexed()
			got, want := overlayAndFull(t, b, ix, base, tc.changes)
			if n := f.indexed() - before - tc.full; n != tc.indexed {
				t.Errorf("overlay indexed %d units, want %d", n, tc.indexed)
			}
			if got != want {
				t.Errorf("Overlay differs from Full:\n%s\n%s", got, want)
			}
		})
	}
}

func TestOverlayAddedFileKeyedUnits(t *testing.T) {
	t.Parallel()
	t.Run("one front end", func(t *testing.T) {
		t.Parallel()
		f := &fakeFront{lang: "fake", exts: []string{".fk"}, keyed: true}
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{f}})
		base := map[string]string{"a.fk": "call c.fk", "b.fk": "b"}
		got, want := overlayAndFull(t, b, fullOf(t, b, base), base, map[string]string{"c.fk": "c"})
		if got != want || !strings.Contains(got, `"to":"c.fk#main"`) {
			t.Errorf("Overlay differs from Full:\n%s\n%s", got, want)
		}
	})
	t.Run("edge to another front end", func(t *testing.T) {
		t.Parallel()
		first := &fakeFront{lang: "fake", exts: []string{".fk"}, keyed: true}
		second := &fakeFront{lang: "fake2", exts: []string{".fk2"}, keyed: true}
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{first, second}})
		base := map[string]string{"a.fk": "call c.fk2", "b.fk2": "b"}
		got, want := overlayAndFull(t, b, fullOf(t, b, base), base, map[string]string{"c.fk2": "c"})
		if got != want || !strings.Contains(got, `"to":"c.fk2#main"`) {
			t.Errorf("Overlay differs from Full:\n%s\n%s", got, want)
		}
	})
}

func TestOverlayErrorsSorted(t *testing.T) {
	t.Parallel()
	base := map[string]string{
		"go.mod":    "module example.com/e\n",
		"b/b.go":    "package b\n\nfunc B( {\n",
		"c/c.go":    "package c\n\nfunc C() {}\n",
		"README.md": "x\n",
	}
	b := newTestBuilder()
	got, want := overlayAndFull(t, b, fullOf(t, b, base), base, map[string]string{"a/a.go": "package a\n\nfunc A( {\n"})
	if got != want {
		t.Errorf("Overlay differs from Full:\n%s\n%s", got, want)
	}
}

func TestPartCache(t *testing.T) {
	t.Parallel()
	files := map[string]string{"a.fk": "a", "b.fk": "b", "c.fk": "loop c.fk#gone"}
	newFake := func() *fakeFront { return &fakeFront{lang: "fake", exts: []string{".fk"}, keyed: true} }
	t.Run("second Full", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{f}})
		first := encode(t, fullOf(t, b, files))
		if f.calls() != 3 {
			t.Fatalf("first Full made %d calls", f.calls())
		}
		again := fullOf(t, b, files)
		if f.calls() != 3 || encode(t, again) != first {
			t.Errorf("second Full made %d calls, same bytes %v", f.calls()-3, encode(t, again) == first)
		}
		again.Symbols[0].Facts = append(again.Symbols[0].Facts, Fact{Kind: "cpu", Value: "x"})
		if encode(t, fullOf(t, b, files)) != first {
			t.Error("a change of the index changes the cache")
		}
		changed := map[string]string{"a.fk": "a2", "b.fk": "b", "c.fk": files["c.fk"]}
		fullOf(t, b, changed)
		if f.calls() != 4 {
			t.Errorf("one changed file made %d calls, want 1", f.calls()-3)
		}
	})
	t.Run("off", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{f}, PartCache: -1})
		fullOf(t, b, files)
		fullOf(t, b, files)
		if f.calls() != 6 {
			t.Errorf("calls = %d, want 6", f.calls())
		}
	})
	t.Run("limit", func(t *testing.T) {
		t.Parallel()
		f := newFake()
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{f}, PartCache: 2, Workers: 1})
		fullOf(t, b, files)
		fullOf(t, b, files)
		if f.calls() != 4 {
			t.Errorf("calls = %d, want 4: the oldest unit is gone", f.calls())
		}
	})
	t.Run("no key", func(t *testing.T) {
		t.Parallel()
		b := newTestBuilder()
		if _, err := b.Full(context.Background(), sampleDirTree(t), fixedCommit, "sample"); err != nil {
			t.Fatal(err)
		}
		if b.parts.order.Len() != 0 {
			t.Errorf("the cache holds %d Go Parts", b.parts.order.Len())
		}
	})
}

func TestBuilderFresh(t *testing.T) {
	t.Parallel()
	b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{&fakeFront{lang: "fake", exts: []string{".fk"}, version: 2}}})
	fk := []File{{Path: "a.fk"}}
	tests := []struct {
		name  string
		files []File
		infos []IndexerInfo
		fresh bool
	}{
		{"current version", fk, []IndexerInfo{{Lang: "fake", Version: 2}}, true},
		{"older version", fk, []IndexerInfo{{Lang: "fake", Version: 1}}, false},
		{"newer version", fk, []IndexerInfo{{Lang: "fake", Version: 3}}, true},
		{"no IndexerInfo", fk, nil, false},
		{"unknown lang only", []File{{Path: "a.zz"}}, []IndexerInfo{{Lang: "zz", Version: 1}}, true},
		{"no files of a front end", []File{{Path: "README.md"}}, nil, true},
	}
	for _, tc := range tests {
		if got := b.Fresh(&Index{Files: tc.files, Indexers: tc.infos}); got != tc.fresh {
			t.Errorf("%s: Fresh = %v, want %v", tc.name, got, tc.fresh)
		}
	}
}

func TestFreshUsesOwns(t *testing.T) {
	t.Parallel()
	b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{&fakeFront{lang: "fake", owns: true}}})
	if b.Fresh(&Index{Files: []File{{Path: "README.md"}}}) {
		t.Error("an index with no IndexerInfo of an owning front end must be stale")
	}
}

func TestFreshCatalogVersion(t *testing.T) {
	t.Parallel()
	f := catalogFront{fakeFront: &fakeFront{lang: "fake", exts: []string{".fk"}}, catalog: 2}
	b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{f}})
	fk := []File{{Path: "a.fk"}}
	if b.Fresh(&Index{Files: fk, Indexers: []IndexerInfo{{Lang: "fake", Version: 1, Catalog: 1}}}) {
		t.Error("catalog 1 must be stale")
	}
	if !b.Fresh(&Index{Files: fk, Indexers: []IndexerInfo{{Lang: "fake", Version: 1, Catalog: 2}}}) {
		t.Error("catalog 2 must be fresh")
	}
	ix := fullOf(t, b, map[string]string{"a.fk": "a"})
	if len(ix.Indexers) != 1 || ix.Indexers[0].Catalog != 2 {
		t.Errorf("indexers = %v", ix.Indexers)
	}
}

func TestBuilderAttachesQueryFacts(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"go.mod": "module example.com/t\n",
		"a/a.go": "package a\n\nfunc F(db interface{ Exec(string) }) {\n\tfor range 3 {\n\t\tdb.Exec(\"DELETE FROM b\")\n\t}\n\tdb.Exec(\"DELETE FROM a\")\n}\n\nfunc G(db interface{ Exec(string) }) {\n\tdb.Exec(\"DELETE FROM c\")\n}\n",
	}
	build := func(t *testing.T, workers int, q QueryAnalyzer) *Index {
		t.Helper()
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}, Workers: workers, Queries: q})
		return fullOf(t, b, files)
	}
	one := build(t, 1, fakeAnalyzer{"fake/1"})
	f, _ := one.Symbol("a#F")
	if got := factTexts(f.Facts); !slices.Equal(got, []string{"db DELETE b DELETE FROM b loop", "scan DELETE FROM b loop", "db DELETE a DELETE FROM a", "scan DELETE FROM a"}) {
		t.Errorf("facts of F = %q", got)
	}
	if g, _ := one.Symbol("a#G"); !slices.Equal(factTexts(g.Facts), []string{"db DELETE c DELETE FROM c", "scan DELETE FROM c"}) {
		t.Errorf("facts of G = %q", factTexts(g.Facts))
	}
	if len(one.Tables) != 3 || one.Indexers[0].Analyzer != "fake/1" {
		t.Errorf("tables = %+v, indexers = %+v", one.Tables, one.Indexers)
	}
	if encode(t, build(t, 8, fakeAnalyzer{"fake/1"})) != encode(t, one) {
		t.Error("8 workers give other bytes than 1 worker")
	}
	none := build(t, 4, nil)
	if none.Indexers[0].Analyzer != "" || len(none.Tables) != 0 || strings.Contains(encode(t, none), `"kind":"scan"`) {
		t.Errorf("a nil analyzer gives query data: %+v", none.Indexers)
	}

	t.Run("Part LRU", func(t *testing.T) {
		t.Parallel()
		front := &fakeFront{lang: "fake", exts: []string{".fk"}, keyed: true, queries: true}
		b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{front}, Queries: fakeAnalyzer{"fake/1"}})
		fk := map[string]string{"a.fk": "query x\nquery y", "b.fk": "b"}
		first := encode(t, fullOf(t, b, fk))
		if again := encode(t, fullOf(t, b, fk)); again != first || front.calls() != 2 {
			t.Errorf("second Full: %d calls, same bytes %v", front.calls(), again == first)
		}
		if !strings.Contains(first, `"value":"y"`) {
			t.Errorf("no query fact: %s", first)
		}
		for _, e := range b.parts.items {
			for _, s := range e.Value.(*cachedPart).part.Symbols {
				if len(s.Facts) > 0 {
					t.Errorf("the cached Part of %s has facts %+v", s.ID, s.Facts)
				}
			}
		}
	})
}

func TestBuilderAnalyzerOverlay(t *testing.T) {
	t.Parallel()
	base := map[string]string{"a.fk": "query x\ncall b.fk", "b.fk": "query y", "c.fk": "c", "a/a.go": "package a\n"}
	tests := map[string]map[string]string{
		"edit":   {"a.fk": "query z\nquery x"},
		"add":    {"d.fk": "query w"},
		"delete": {"b.fk": ""},
	}
	for name, changes := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			front := &fakeFront{lang: "fake", exts: []string{".fk"}, keyed: true, queries: true}
			b := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer(), front}, Queries: fakeAnalyzer{"fake/1"}})
			got, want := overlayAndFull(t, b, fullOf(t, b, base), base, changes)
			if got != want {
				t.Errorf("Overlay differs from Full:\n%s\n%s", got, want)
			}
		})
	}
}

func TestBuilderFreshAnalyzer(t *testing.T) {
	t.Parallel()
	front := &fakeFront{lang: "fake", exts: []string{".fk"}, queries: true}
	plain := &fakeFront{lang: "plain", exts: []string{".pk"}}
	files := []File{{Path: "a.fk"}, {Path: "a.pk"}}
	at := func(analyzer string) *Index {
		return &Index{Files: files, Indexers: []IndexerInfo{{Lang: "fake", Version: 1, Analyzer: analyzer}, {Lang: "plain", Version: 1}}}
	}
	with := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{front, plain}, Queries: fakeAnalyzer{"polyglot/x"}})
	without := NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{front, plain}})
	if with.Fresh(at("none")) {
		t.Error("an index of the fallback must be stale when the library is there")
	}
	if !with.Fresh(at("polyglot/x")) {
		t.Error("the same analyzer must be fresh")
	}
	if !without.Fresh(at("none")) || !without.Fresh(at("polyglot/x")) {
		t.Error("a builder with no analyzer must find both fresh")
	}
}

func TestMemoTreeOutside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dt, err := NewDirTree(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	ctx := context.Background()
	var tree Tree = &memoTree{Tree: dt, keep: map[string]bool{}, memo: map[string][]byte{}}
	o, ok := tree.(Outside)
	if !ok {
		t.Fatal("memoTree is not an Outside")
	}
	if b, err := o.ReadOutside(ctx, "x.txt"); err != nil || string(b) != "x" {
		t.Errorf("ReadOutside = %q, %v", b, err)
	}
	if files, err := o.ListOutside(ctx, "."); err != nil || len(files) != 1 {
		t.Errorf("ListOutside = %+v, %v", files, err)
	}
	plain := &memoTree{Tree: plainTree{dt}, keep: map[string]bool{}, memo: map[string][]byte{}}
	if _, err := plain.ReadOutside(ctx, "x.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ReadOutside with no Outside = %v, want ErrNotFound", err)
	}
	if files, err := plain.ListOutside(ctx, "."); err != nil || len(files) != 0 {
		t.Errorf("ListOutside with no Outside = %+v, %v", files, err)
	}
}

// plainTree hides the Outside methods of a tree.
type plainTree struct{ t Tree }

func (p plainTree) Files(ctx context.Context) ([]TreeFile, error)      { return p.t.Files(ctx) }
func (p plainTree) Read(ctx context.Context, n string) ([]byte, error) { return p.t.Read(ctx, n) }

// TestCoreLinksNoParser checks that the core package links no parser library. The OverSire daemon imports only the core.
func TestCoreLinksNoParser(t *testing.T) {
	t.Parallel()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for dep := range strings.FieldsSeq(string(out)) {
		if strings.HasPrefix(dep, "github.com/odvcencio/gotreesitter") {
			t.Errorf("the core links %s", dep)
		}
	}
}

func fixedNow() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) }

func newTestBuilder() *Builder {
	return NewBuilder(BuilderOptions{Now: fixedNow, Frontends: []Frontend{NewGoIndexer()}})
}

// gitIn runs git in dir with a fixed identity and returns the trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-C", dir}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// copyTree copies src to dst. skip names files (slash paths) that stay out.
func copyTree(t *testing.T, src, dst string, skip ...string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		for _, s := range skip {
			if rel == s {
				return nil
			}
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// sampleRepo makes a git repo from testdata/sample with one commit. skip names files that stay out.
func sampleRepo(t *testing.T, skip ...string) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	copyTree(t, filepath.Join("testdata", "sample"), dir, skip...)
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "sample")
	return dir, gitIn(t, dir, "rev-parse", "HEAD")
}

// sampleDirTree reads testdata/sample in place.
func sampleDirTree(t *testing.T) *DirTree {
	t.Helper()
	root := filepath.Join("testdata", "sample")
	var files []TreeFile
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		files = append(files, TreeFile{Path: filepath.ToSlash(rel), Hash: BlobHash(b), Size: int64(len(b))})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	dt, err := NewDirTree(root, files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dt.Close() })
	return dt
}

func sampleIndex(t *testing.T) *Index {
	t.Helper()
	ix, err := newTestBuilder().Full(context.Background(), sampleDirTree(t), fixedCommit, "sample")
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

// fakeFront claims the files with its extensions, one unit for each file. A unit gives the symbol <file>#main
// with an entry and a table. A line "call <file>" adds a call to <file>#main, a line "loop <id>" adds a loop fact,
// a line "query <text>" adds a query, and a line "error" adds an index error. A change of the Global file makes all
// units stale. queries is the value of MakesQueries.
type fakeFront struct {
	lang    string
	exts    []string
	global  string
	keyed   bool
	owns    bool
	queries bool
	version int

	mu    sync.Mutex
	nCall int
	nUnit int
}

// catalogFront is a fakeFront with a cost catalog.
type catalogFront struct {
	*fakeFront
	catalog int
}

func (f *fakeFront) Lang() string { return f.lang }

func (f *fakeFront) Version() int { return max(f.version, 1) }

func (f *fakeFront) Owns(files []TreeFile) bool {
	return f.owns || slices.ContainsFunc(files, func(tf TreeFile) bool { return f.claims(tf.Path) })
}

func (f *fakeFront) Units(_ context.Context, _ Tree, files []TreeFile) ([]Unit, error) {
	var globals []TreeFile
	for _, tf := range files {
		if f.Global(tf.Path) {
			globals = append(globals, tf)
		}
	}
	var out []Unit
	for _, tf := range files {
		if !f.claims(tf.Path) {
			continue
		}
		u := Unit{ID: tf.Path, Files: []string{tf.Path}}
		if f.keyed {
			u.Key = UnitKey(append([]TreeFile{tf}, globals...)...)
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b Unit) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (f *fakeFront) Global(p string) bool { return f.global != "" && p == f.global }

func (f *fakeFront) MakesQueries() bool { return f.queries }

func (f *fakeFront) Index(ctx context.Context, t Tree, _ []TreeFile, units []string) (*Part, error) {
	f.mu.Lock()
	f.nCall++
	f.nUnit += len(units)
	f.mu.Unlock()
	part := &Part{}
	for _, id := range units {
		b, err := t.Read(ctx, id)
		if err != nil {
			return nil, err
		}
		sym := Symbol{ID: id + "#main", Kind: "main", Name: f.lang, File: id, Lines: [2]int{1, 1}, Hash: BlobHash(b)}
		for n, line := range strings.Split(string(b), "\n") {
			verb, arg, _ := strings.Cut(line, " ")
			switch verb {
			case "query":
				part.Queries = append(part.Queries, Query{Symbol: sym.ID, File: id, Line: n + 1, Text: arg})
			case "call":
				part.Calls = append(part.Calls, Call{From: sym.ID, To: arg + "#main", Line: 1, Count: 1, Via: "static"})
			case "loop":
				sym.Facts = append(sym.Facts, Fact{Kind: "loop", Value: arg, Line: 1, Src: "static", Flags: []string{"x"}})
			case "error":
				part.Errors = append(part.Errors, IndexError{File: id, Line: 1, Message: "bad"})
			}
		}
		part.Symbols = append(part.Symbols, sym)
		part.Entries = append(part.Entries, Entry{Symbol: sym.ID, Kind: "main", File: id, Line: 1})
		part.Tables = append(part.Tables, Table{Name: id, Kind: "table", File: id, Line: 1, Columns: []string{"id"}})
	}
	return part, nil
}

func (f *fakeFront) claims(p string) bool {
	return slices.Contains(f.exts, path.Ext(p))
}

func (f *fakeFront) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nCall
}

func (f *fakeFront) indexed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nUnit
}

func (f catalogFront) CatalogVersion() int { return f.catalog }

func encode(t *testing.T, ix *Index) string {
	t.Helper()
	var b bytes.Buffer
	if err := ix.Encode(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func fullOf(t *testing.T, b *Builder, files map[string]string) *Index {
	t.Helper()
	dt, _ := tempTree(t, files)
	ix, err := b.Full(context.Background(), dt, fixedCommit, "root")
	if err != nil {
		t.Fatal(err)
	}
	return ix
}

// overlayAndFull applies the changes ("" deletes a file) to files and gives the bytes of Overlay on base and of Full.
func overlayAndFull(t *testing.T, b *Builder, base *Index, files, changes map[string]string) (overlay, full string) {
	t.Helper()
	next := maps.Clone(files)
	var list []Change
	for p, c := range changes {
		status := "M"
		switch _, had := files[p]; {
		case c == "":
			status = "D"
			delete(next, p)
		case !had:
			status = "A"
			next[p] = c
		default:
			next[p] = c
		}
		list = append(list, Change{Path: p, Status: status})
	}
	dt, _ := tempTree(t, next)
	ix, err := b.Overlay(context.Background(), base, dt, list)
	if err != nil {
		t.Fatal(err)
	}
	return encode(t, ix), encode(t, fullOf(t, b, next))
}

// symbolFiles maps the file of each symbol to the name of the symbol, which a fakeFront sets to its lang.
func symbolFiles(ix *Index) map[string]string {
	out := map[string]string{}
	for _, s := range ix.Symbols {
		out[s.File] = s.Name
	}
	return out
}

// fakeAnalyzer gives one scan fact and one table for each query, with the text as the value and the name.
type fakeAnalyzer struct{ name string }

func (a fakeAnalyzer) Analyzer() string { return a.name }

func (a fakeAnalyzer) Analyze(ctx context.Context, q Query) ([]Fact, []Table, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	f := Fact{Kind: "scan", Value: q.Text, Line: q.Line, Src: "static", InLoop: q.InLoop, Cols: []string{q.Text + ".id"}}
	return []Fact{f}, []Table{{Name: q.Text, Kind: "table", File: q.File, Line: q.Line, Symbol: q.Symbol}}, nil
}
