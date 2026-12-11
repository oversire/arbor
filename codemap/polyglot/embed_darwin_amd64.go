package polyglot

import "embed"

// libFS holds lib/darwin_amd64/polyglot.gz and polyglot.sha256 when scripts/polyglot.sh made them.
// The all: prefix also matches .keep, so a build with no library compiles.
//
//go:embed all:lib/darwin_amd64
var libFS embed.FS
