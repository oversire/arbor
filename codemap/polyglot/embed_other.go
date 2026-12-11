//go:build !((darwin || linux) && (amd64 || arm64))

package polyglot

import (
	"embed"
	"fmt"
)

// libFS is empty: this platform has no library, and Load gives ErrUnsupported.
var libFS embed.FS //nolint:gochecknoglobals // the same name as the embed of the other platforms

// Close does nothing: no Lib loads on this platform.
func (l *Lib) Close() error {
	return nil
}

func load(path, _ string) (*Lib, error) {
	return nil, fmt.Errorf("load %s: %w", path, ErrUnsupported)
}
