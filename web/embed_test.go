package web

import (
	"io/fs"
	"os"
	"testing"
)

func TestDistPresent(t *testing.T) {
	t.Parallel()
	if os.Getenv("ARBOR_REQUIRE_UI") != "1" {
		t.Skip("set ARBOR_REQUIRE_UI=1 to require the UI")
	}
	if _, err := fs.Stat(Dist, "dist/index.html"); err != nil {
		t.Fatalf("dist/index.html is missing: %v", err)
	}
}
