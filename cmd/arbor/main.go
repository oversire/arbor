// Command arbor is a local code viewer for git worktrees: diffs, review notes, light edits and a code map.
package main

import (
	"fmt"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	fmt.Fprintln(os.Stderr, "arbor: no commands yet. See https://github.com/oversire/arbor")
	os.Exit(1)
}
