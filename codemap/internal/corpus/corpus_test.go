package corpus

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
)

var langs = []string{"go", "js", "ts", "tsx", "py", "sql", "dbt", "html"}

func TestCorpusRepos(t *testing.T) {
	t.Parallel()
	root, local := t.TempDir(), t.TempDir()
	for _, d := range []string{"express", "flask"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	list := filepath.Join(t.TempDir(), "repos.txt")
	body := "# name url commit\nexpress https://example.com/express.git abc\nflask https://example.com/flask.git def\nmissing https://example.com/m.git 123\nshort line\n"
	if err := os.WriteFile(list, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"ARBOR_BENCH_REPOS": root, "ARBOR_BENCH_LOCAL": local + "::" + filepath.Join(local, "nope")}
	got := Repos(list, func(k string) string { return env[k] })
	want := []Repo{{"express", filepath.Join(root, "express")}, {"flask", filepath.Join(root, "flask")}, {filepath.Base(local), local}}
	if !slices.Equal(got, want) {
		t.Errorf("repos = %v, want %v", got, want)
	}
	if got := Repos(list, func(string) string { return "" }); len(got) != 0 {
		t.Errorf("no variables: repos = %v", got)
	}
}

func TestCorpusDeterministic(t *testing.T) {
	t.Parallel()
	for _, lang := range langs {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			s := Spec{Lang: lang, Files: 25, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 7}
			a, b := t.TempDir(), t.TempDir()
			pa, err := Write(a, s)
			if err != nil {
				t.Fatal(err)
			}
			pb, err := Write(b, s)
			if err != nil {
				t.Fatal(err)
			}
			want := s.Files
			if lang == "dbt" {
				want++ // models/sources.yml
			}
			if len(pa) != want || strings.Join(pa, ",") != strings.Join(pb, ",") {
				t.Fatalf("paths differ or are not %d: %d %d", s.Files, len(pa), len(pb))
			}
			sa, sb := snapshot(t, a), snapshot(t, b)
			if len(sa) < len(pa) {
				t.Fatalf("files = %d", len(sa))
			}
			for p, body := range sa {
				if sb[p] != body {
					t.Errorf("%s differs between two runs", p)
				}
			}
		})
	}
}

func TestCorpusNoFormatErrors(t *testing.T) {
	t.Parallel()
	for _, lang := range langs {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if _, err := Write(dir, Spec{Lang: lang, Files: 30, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 3}); err != nil {
				t.Fatal(err)
			}
			for p, body := range snapshot(t, dir) {
				if strings.Contains(body, "%!") {
					t.Errorf("%s has a format error", p)
				}
			}
		})
	}
}

func TestCorpusSeedChangesBytes(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	s := Spec{Lang: "go", Files: 12, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 1}
	if _, err := Write(a, s); err != nil {
		t.Fatal(err)
	}
	s.Seed = 2
	if _, err := Write(b, s); err != nil {
		t.Fatal(err)
	}
	same := true
	for p, body := range snapshot(t, a) {
		same = same && snapshot(t, b)[p] == body
	}
	if same {
		t.Error("two seeds gave the same bytes")
	}
}

func TestCorpusUnknownLang(t *testing.T) {
	t.Parallel()
	if _, err := Write(t.TempDir(), Spec{Lang: "cobol", Files: 1}); !errors.Is(err, ErrLang) {
		t.Errorf("err = %v, want ErrLang", err)
	}
}

func TestCorpusGoBuilds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := Spec{Lang: "go", Files: 50, FuncsPerFile: 4, CallsPerFunc: 3, Seed: 42}
	paths, err := Write(dir, s)
	if err != nil {
		t.Fatal(err)
	}
	files := make([]codemap.TreeFile, 0, len(paths)+1)
	sites := 0
	site := regexp.MustCompile(`(?m)^\tF\d{4}_\d+\(\)$`)
	for _, p := range append(paths, "go.mod") {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		sites += len(site.FindAll(b, -1))
		files = append(files, codemap.TreeFile{Path: p, Hash: codemap.BlobHash(b), Size: int64(len(b))})
	}
	dt, err := codemap.NewDirTree(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	defer dt.Close()
	b := codemap.NewBuilder(codemap.BuilderOptions{Now: func() time.Time { return time.Unix(0, 0) }, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}})
	ix, err := b.Full(context.Background(), dt, strings.Repeat("a", 40), "corpus")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, c := range ix.Calls {
		calls += c.Count
	}
	if len(ix.Symbols) != s.Files*s.FuncsPerFile || len(ix.Errors) != 0 || calls != sites {
		t.Errorf("symbols = %d (want %d), errors = %d, calls = %d (want %d)", len(ix.Symbols), s.Files*s.FuncsPerFile, len(ix.Errors), calls, sites)
	}
}

func TestMutateChangesOnlyGiven(t *testing.T) {
	t.Parallel()
	for _, lang := range langs {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			paths, err := Write(dir, Spec{Lang: lang, Files: 15, FuncsPerFile: 3, CallsPerFunc: 2, Seed: 3})
			if err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, dir)
			given := []string{paths[2], paths[9]}
			if err := Mutate(dir, given, 5); err != nil {
				t.Fatal(err)
			}
			for p, body := range snapshot(t, dir) {
				rel := strings.TrimPrefix(p, "/")
				changed := body != before[p]
				if want := rel == given[0] || rel == given[1]; changed != want {
					t.Errorf("%s changed = %v, want %v", rel, changed, want)
				}
			}
		})
	}
}

func TestCorpusDbtMacros(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	paths, err := Write(dir, Spec{Lang: "dbt", Files: 8, FuncsPerFile: 2, CallsPerFunc: 1, Macros: 4, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	var macros []string
	for _, p := range paths {
		if strings.HasPrefix(p, "dbt_packages/") {
			t.Errorf("the list has a package path: %s", p)
		}
		if strings.HasPrefix(p, "macros/") {
			macros = append(macros, p)
		}
	}
	if !slices.Equal(macros, []string{"macros/cm_0000.sql", "macros/cm_0001.sql"}) || !slices.Contains(paths, "models/sources.yml") {
		t.Errorf("paths = %q", paths)
	}
	pkg, err := filepath.Glob(filepath.Join(dir, "dbt_packages", "util", "macros", "*.sql"))
	if err != nil || len(pkg) != 2 {
		t.Fatalf("package macros = %q, %v", pkg, err)
	}
	body, err := os.ReadFile(pkg[0])
	if err != nil || !strings.Contains(string(body), "adapter.dispatch(") {
		t.Errorf("package macro = %q, %v", body, err)
	}
	snap := snapshot(t, dir)
	var calls string
	for p, b := range snap {
		if strings.HasPrefix(p, "/models/m") {
			calls += b
		}
	}
	if !strings.Contains(calls, "{{ cm_0001('a.name') }}") || !strings.Contains(calls, "{{ util.pm_0000('a.amount') }}") {
		t.Error("no model calls a project macro and a package macro")
	}
	if _, ok := snap["/dbt_packages/util/dbt_project.yml"]; !ok {
		t.Error("no dbt_project.yml in the package")
	}
}

func TestMutateMissingFile(t *testing.T) {
	t.Parallel()
	if err := Mutate(t.TempDir(), []string{"nope.go"}, 1); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want not exist", err)
	}
}

// snapshot reads all files under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[strings.TrimPrefix(p, dir)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
