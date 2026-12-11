package spike

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Lib is one loaded polyglot FFI library. The calls need no cgo.
type Lib struct {
	handle   uintptr
	Version  string
	LoadTime time.Duration

	parse   func(sql, dialect *byte) cResult
	analyze func(sql, opts *byte) cResult
	free    func(*byte)
}

// cResult has the layout of polyglot_result_t: data, error, status.
type cResult struct {
	data   *byte
	err    *byte
	status int32
}

// ErrPolyglot is the error of a failed library call. The status is in the message.
var ErrPolyglot = errors.New("polyglot")

// LoadLib opens the library at path and binds the four symbols. It checks the version.
func LoadLib(path, wantVersion string) (*Lib, error) {
	t0 := time.Now()
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	l := &Lib{handle: h}
	var version func() *byte
	for _, b := range []struct {
		fn   any
		name string
	}{
		{&l.parse, "polyglot_parse"}, {&l.analyze, "polyglot_analyze_query"},
		{&l.free, "polyglot_free_string"}, {&version, "polyglot_version"},
	} {
		addr, err := purego.Dlsym(h, b.name)
		if err != nil {
			return nil, fmt.Errorf("symbol %s: %w", b.name, err)
		}
		purego.RegisterFunc(b.fn, addr)
	}
	l.Version = goString(version())
	l.LoadTime = time.Since(t0)
	if wantVersion != "" && l.Version != wantVersion {
		return nil, fmt.Errorf("%w: library is %s, want %s", ErrPolyglot, l.Version, wantVersion)
	}
	return l, nil
}

func cstr(s string) []byte { return append([]byte(s), 0) }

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

func goString(p *byte) string { return string(cbytes(p)) }

// call runs a two-string function and gives a copy of the data.
func (l *Lib) call(fn func(a, b *byte) cResult, a, b string) ([]byte, error) {
	ca, cb := cstr(a), cstr(b)
	r := fn(&ca[0], &cb[0])
	runtime.KeepAlive(ca)
	runtime.KeepAlive(cb)
	defer l.free(r.err)
	defer l.free(r.data)
	if r.status != 0 {
		return nil, fmt.Errorf("%w: status %d: %s", ErrPolyglot, r.status, goString(r.err))
	}
	return append([]byte(nil), cbytes(r.data)...), nil
}

// Parse gives the JSON AST of all statements of sql.
func (l *Lib) Parse(sql, dialect string) ([]byte, error) { return l.call(l.parse, sql, dialect) }

// Analyze gives the analyze_query result of one query.
func (l *Lib) Analyze(sql, dialect string) (*Analysis, error) {
	raw, err := l.AnalyzeRaw(sql, dialect)
	if err != nil {
		return nil, err
	}
	var a Analysis
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("decode analysis: %w", err)
	}
	return &a, nil
}

// AnalyzeRaw gives the JSON of analyze_query.
func (l *Lib) AnalyzeRaw(sql, dialect string) ([]byte, error) {
	opts, err := json.Marshal(map[string]string{"dialect": dialect})
	if err != nil {
		return nil, fmt.Errorf("options: %w", err)
	}
	return l.call(l.analyze, sql, string(opts))
}

// Close unloads the library.
func (l *Lib) Close() error {
	if err := purego.Dlclose(l.handle); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// Analysis is the part of the analyze_query result that the spike reads.
type Analysis struct {
	Shape           string       `json:"shape"`
	CTEs            []string     `json:"ctes"`
	Projections     []Projection `json:"projections"`
	Relations       []Relation   `json:"relations"`
	BaseTables      []Relation   `json:"baseTables"`
	StarProjections []struct {
		Table *string `json:"table"`
	} `json:"starProjections"`
	SetOperations []struct {
		Kind     string `json:"kind"`
		All      bool   `json:"all"`
		Distinct bool   `json:"distinct"`
	} `json:"setOperations"`
	ColumnUses []ColumnUse `json:"columnUses"`
}

// Projection is one output column.
type Projection struct {
	IsStar            bool `json:"isStar"`
	TransformKind     string
	TransformFunction *struct {
		Name string `json:"name"`
	} `json:"transformFunction"`
	Upstream []ColumnRef `json:"upstream"`
}

// Relation is one table, CTE or derived table that the query reads.
type Relation struct {
	Name  string  `json:"name"`
	Alias *string `json:"alias"`
	Kind  string  `json:"kind"`
	Table *string `json:"table"`
}

// ColumnRef is one column that a clause or projection reads.
type ColumnRef struct {
	Table         *string  `json:"table"`
	Column        string   `json:"column"`
	PathFunctions []string `json:"pathFunctions"`
	PathWindow    bool     `json:"pathWindow"`
}

// ColumnUse is one clause that reads columns.
type ColumnUse struct {
	Context       string `json:"context"`
	ScopePath     string `json:"scopePath"`
	ExpressionSQL string `json:"expressionSql"`
	References    []ColumnRef
}
