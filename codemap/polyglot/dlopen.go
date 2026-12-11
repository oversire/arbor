//go:build (darwin || linux) && (amd64 || arm64)

package polyglot

import (
	"fmt"

	"github.com/ebitengine/purego"
)

// Close unloads the library.
func (l *Lib) Close() error {
	if err := purego.Dlclose(l.handle); err != nil {
		return fmt.Errorf("close polyglot: %w", err)
	}
	return nil
}

// load opens the library at path, binds the four symbols and checks the version.
func load(path, want string) (*Lib, error) {
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", path, err)
	}
	l := &Lib{handle: h}
	var version func() *byte
	for _, b := range []struct {
		fn   any
		name string
	}{
		{&l.parse, "polyglot_parse"},
		{&l.analyze, "polyglot_analyze_query"},
		{&l.free, "polyglot_free_string"},
		{&version, "polyglot_version"},
	} {
		addr, err := purego.Dlsym(h, b.name)
		if err != nil {
			_ = purego.Dlclose(h) // the bind error is the one to report
			return nil, fmt.Errorf("load %s: symbol %s: %w", path, b.name, err)
		}
		purego.RegisterFunc(b.fn, addr)
	}
	// polyglot_version gives a static string. Do not free it.
	l.version = string(cbytes(version()))
	if l.version != want {
		_ = purego.Dlclose(h) // the version error is the one to report
		return nil, fmt.Errorf("load %s: %w: library is %s, want %s", path, ErrVersion, l.version, want)
	}
	return l, nil
}
