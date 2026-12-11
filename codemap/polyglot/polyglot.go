// Package polyglot is the FFI of the polyglot SQL library through purego. It gives raw JSON. It needs no cgo.
//
// Each build embeds the gzip of the library of its platform (lib/<goos>_<goarch>). Load writes it to a
// folder one time and opens it. scripts/polyglot.sh builds the library. A build without it compiles, and
// Load gives ErrNotEmbedded.
package polyglot

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Lib is one loaded library.
type Lib struct {
	handle  uintptr
	version string
	parse   func(a, b *byte) cResult
	analyze func(a, b *byte) cResult
	free    func(*byte)
}

// cResult has the layout of polyglot_result_t: data, error, status.
type cResult struct {
	data   *byte
	err    *byte
	status int32
}

// Lazy loads the library at the first use and keeps it.
type Lazy struct {
	dir   string
	mu    sync.Mutex
	lib   *Lib
	err   error
	tried bool
}

// LibVersion is the crate version (codemap/polyglot/lite/Cargo.toml) that this package needs.
const LibVersion = "0.14.5+lite.1"

var (
	// ErrNotEmbedded means that this build has no library for the platform.
	ErrNotEmbedded = errors.New("polyglot: no library in this build")
	// ErrUnsupported means that the platform is not darwin or linux on amd64 or arm64.
	ErrUnsupported = errors.New("polyglot: unsupported platform")
	// ErrChecksum means that the extracted library does not have the embedded sha256.
	ErrChecksum = errors.New("polyglot: checksum mismatch")
	// ErrVersion means that the library is not LibVersion.
	ErrVersion = errors.New("polyglot: version mismatch")
	// ErrParse means that the library cannot parse the SQL (status 1).
	ErrParse = errors.New("polyglot: parse error")
	// ErrCall means that a call failed with a status that is not 0 or 1.
	ErrCall = errors.New("polyglot: call failed")
)

// Load extracts the embedded library to dir, one time for each version, and opens it.
func Load(ctx context.Context, dir string) (*Lib, error) {
	return loadFS(ctx, libFS, dir)
}

// Embedded tells whether this build has the library for the platform. It does no I/O outside the binary.
func Embedded() bool {
	base, ok := platformDir()
	if !ok {
		return false
	}
	for _, name := range []string{"polyglot.gz", "polyglot.sha256"} {
		if _, err := fs.Stat(libFS, base+"/"+name); err != nil {
			return false
		}
	}
	return true
}

// NewLazy gives a Lazy that extracts the library to dir.
func NewLazy(dir string) *Lazy {
	return &Lazy{dir: dir}
}

// Lib loads the library at the first call. Later calls give the same Lib or the same error.
// A ctx error is not kept, so a later call tries again.
func (z *Lazy) Lib(ctx context.Context) (*Lib, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.tried {
		return z.lib, z.err
	}
	lib, err := Load(ctx, z.dir)
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return nil, err
	}
	z.lib, z.err, z.tried = lib, err, true
	return lib, err
}

// State gives the version of the loaded library ("" when none) and whether a load was tried. It does no I/O.
func (z *Lazy) State() (version string, tried bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.lib != nil {
		version = z.lib.version
	}
	return version, z.tried
}

// Close closes a loaded library. It is safe on a Lazy that never loaded.
func (z *Lazy) Close() error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.lib == nil {
		return nil
	}
	err := z.lib.Close()
	z.lib = nil
	return err
}

// Version gives the version of the library.
func (l *Lib) Version() string {
	return l.version
}

// Parse gives the JSON AST of sql: an array with one object for each statement.
func (l *Lib) Parse(ctx context.Context, sql, dialect string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return l.call(l.parse, sql, dialect)
}

// Analyze gives the JSON analysis of one query in dialect.
func (l *Lib) Analyze(ctx context.Context, sql, dialect string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opts, err := json.Marshal(map[string]string{"dialect": dialect})
	if err != nil {
		return nil, fmt.Errorf("analyze options: %w", err)
	}
	return l.call(l.analyze, sql, string(opts))
}

// Close unloads the library.
func (l *Lib) Close() error {
	if err := purego.Dlclose(l.handle); err != nil {
		return fmt.Errorf("close polyglot: %w", err)
	}
	return nil
}

// call runs a function with two string arguments. It gives a copy of the data and frees the C strings.
func (l *Lib) call(fn func(a, b *byte) cResult, a, b string) ([]byte, error) {
	ca, cb := cstr(a), cstr(b)
	r := fn(&ca[0], &cb[0])
	runtime.KeepAlive(ca)
	runtime.KeepAlive(cb)
	defer l.free(r.err)
	defer l.free(r.data)
	switch r.status {
	case 0:
		return bytes.Clone(cbytes(r.data)), nil
	case 1:
		return nil, fmt.Errorf("%w: %s", ErrParse, cbytes(r.err))
	default:
		return nil, fmt.Errorf("%w: status %d: %s", ErrCall, r.status, cbytes(r.err))
	}
}

// loadFS is Load with the embedded files of fsys.
func loadFS(ctx context.Context, fsys fs.FS, dir string) (*Lib, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	base, ok := platformDir()
	if !ok {
		return nil, fmt.Errorf("%w: %s/%s", ErrUnsupported, runtime.GOOS, runtime.GOARCH)
	}
	gz, err := fs.ReadFile(fsys, base+"/polyglot.gz")
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotEmbedded, base)
	}
	rawSum, err := fs.ReadFile(fsys, base+"/polyglot.sha256")
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotEmbedded, base)
	}
	sum := strings.TrimSpace(string(rawSum))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := libPath(dir, sum)
	if got, err := fileSum(path); err != nil || got != sum {
		if path, err = extract(gz, sum, dir); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return load(path, LibVersion)
}

// extract writes the gunzipped library to dir under its final name, through a temporary file and a rename.
// Thus two processes can extract at the same time.
func extract(gz []byte, sum, dir string) (string, error) {
	path := libPath(dir, sum)
	if len(sum) < 12 {
		return "", fmt.Errorf("load %s: %w: bad embedded sum %q", path, ErrChecksum, sum)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".polyglot-*.tmp")
	if err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()           // the write failed already; the first error counts
			_ = os.Remove(tmp.Name()) // a leftover temporary file is harmless
		}
	}()
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), zr); err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return "", fmt.Errorf("load %s: %w: got %s, want %s", path, ErrChecksum, got, sum)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	if err := os.Chmod(tmp.Name(), 0o500); err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("load %s: %w", path, err)
	}
	done = true
	return path, nil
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

// platformDir gives the embed folder of this platform, and false on a platform with no library.
func platformDir() (string, bool) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64":
		return "lib/" + runtime.GOOS + "_" + runtime.GOARCH, true
	}
	return "", false
}

// libPath gives the file name of the extracted library: the version and the first 12 hex of the sum.
func libPath(dir, sum string) string {
	ext := "so"
	if runtime.GOOS == "darwin" {
		ext = "dylib"
	}
	short := sum
	if len(short) > 12 {
		short = short[:12]
	}
	return filepath.Join(dir, "polyglot-"+LibVersion+"-"+short+"."+ext)
}

// fileSum gives the hex sha256 of the file at path.
func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cstr(s string) []byte { return append([]byte(s), 0) }

// cbytes gives the bytes of a NUL-terminated C string, without a copy.
func cbytes(p *byte) []byte {
	if p == nil {
		return nil
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return unsafe.Slice(p, n)
}
