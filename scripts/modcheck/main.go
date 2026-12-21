// Command modcheck checks a module download of Arbor: the UI is present and the version matches the tag.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/oversire/arbor/hub"
)

func main() {
	want := strings.TrimPrefix(os.Getenv("GITHUB_REF_NAME"), "v")
	if len(os.Args) > 1 {
		want = strings.TrimPrefix(os.Args[1], "v")
	}
	if !hub.HasUI() {
		fmt.Fprintln(os.Stderr, "hub.HasUI() is false: the module download has no UI")
		os.Exit(1)
	}
	if want != "" && hub.ModuleVersion() != want {
		fmt.Fprintf(os.Stderr, "hub.ModuleVersion() = %q, want %q\n", hub.ModuleVersion(), want)
		os.Exit(1)
	}
	fmt.Println("ok", hub.ModuleVersion())
}
