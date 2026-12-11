//go:build !((darwin || linux) && (amd64 || arm64))

package polyglot

import "embed"

// libFS is empty: this platform has no library, and Load gives ErrUnsupported.
var libFS embed.FS //nolint:gochecknoglobals // the same name as the embed of the other platforms
