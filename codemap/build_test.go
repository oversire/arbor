package codemap

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
