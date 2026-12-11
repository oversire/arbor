package codemap

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/oversire/arbor/codemap/internal/golden"
)

func TestFrontendGolden(t *testing.T) {
	t.Parallel()
	golden.Run(t, filepath.Join("testdata", "golden", "go"), *update, func(t *testing.T, src string) []byte {
		t.Helper()
		ix, err := newTestBuilder().Full(context.Background(), dirTree(t, src), fixedCommit, "golden")
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := ix.Encode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	})
}

func TestIsTestPath(t *testing.T) {
	t.Parallel()
	tests := map[string]bool{
		"a_test.go": true, "src/a.test.ts": true, "src/a.spec.js": true, "src/__tests__/a.js": true,
		"test_a.py": true, "a_test.py": true, "tests/a.py": true, "tests/assert_x.sql": true,
		"tests/a.go": false, "a.go": false, "src/test.ts": false, "latest.py": false, "models/a.sql": false,
	}
	for p, want := range tests {
		if got := IsTestPath(p); got != want {
			t.Errorf("IsTestPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestUnitKey(t *testing.T) {
	t.Parallel()
	a, b := TreeFile{Path: "a.fk", Hash: "1"}, TreeFile{Path: "b.fk", Hash: "2"}
	key := UnitKey(a, b)
	if UnitKey(a, b) != key || len(key) != 64 {
		t.Errorf("key %q is not stable", key)
	}
	changed := TreeFile{Path: "a.fk", Hash: "3"}
	if UnitKey(changed, b) == key || UnitKey(b, a) == key {
		t.Error("a changed hash or order must give a different key")
	}
}
