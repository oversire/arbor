package polyglot

import "embed"

// libFS holds lib/linux_arm64/polyglot.gz and polyglot.sha256 when scripts/polyglot.sh made them.
// The all: prefix also matches .keep, so a build with no library compiles.
//
//go:embed all:lib/linux_arm64
var libFS embed.FS
