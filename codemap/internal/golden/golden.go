// Package golden runs the golden cases of the code map front ends. It does not import codemap, so the tests of
// codemap and of its sub-packages can use it.
package golden

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Run builds each case folder root/<case>/: the input files are in src/ and the expected output is in want.json.
// build gives the compact JSON of the index. With update, Run first writes want.json with two-space indents.
// A root with no case folder fails the test.
func Run(t *testing.T, root string, update bool, build func(t *testing.T, src string) []byte) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	cases := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cases++
		dir := filepath.Join(root, e.Name())
		t.Run(e.Name(), func(t *testing.T) {
			got := build(t, filepath.Join(dir, "src"))
			want := filepath.Join(dir, "want.json")
			if update {
				var pretty bytes.Buffer
				if err := json.Indent(&pretty, got, "", "  "); err != nil {
					t.Fatal(err)
				}
				pretty.WriteByte('\n')
				if err := os.WriteFile(want, pretty.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(want)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decode(t, b), decode(t, got)) {
				t.Errorf("output differs from %s; run with -update and check the diff", want)
			}
		})
	}
	if cases == 0 {
		t.Fatalf("no case folder in %s", root)
	}
}

func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
