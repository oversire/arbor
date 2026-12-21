// Package ops is the operation registry. Each Op makes one HTTP route and one CLI command.
package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
)

// Kind tells what an op does to data. It sets the HTTP method.
type Kind int

// Scope tells which process runs an op: the hub, or the worker of a workspace.
type Scope int

// ArgType is the type of an op argument.
type ArgType int

// Arg describes one input of an op. Name is snake_case: the JSON key, the query key and the CLI flag.
type Arg struct {
	Name       string
	Type       ArgType
	Required   bool
	Positional bool
	Help       string
	Default    string
	Enum       []string
}

// Op is one operation. The HTTP route and the CLI command both come from it.
type Op struct {
	Name    string
	Summary string
	Kind    Kind
	Scope   Scope
	Method  string
	Path    string
	Args    []Arg
	Run     func(ctx context.Context, in Input) (any, error)
}

// Input holds the values of one call, checked by Op.Input.
type Input struct {
	values  map[string]any
	given   map[string]bool
	confirm bool
}

// Stream is the output of an op that sends a sequence of values. The op closes C when its context ends.
type Stream struct {
	C <-chan any
}

// Failure is the error body of the API and of `--json`.
type Failure struct {
	Error  Fault `json:"error"`
	Result any   `json:"result,omitempty"`
}

// Fault is the code and the message of a Failure.
type Fault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

const (
	ScopeWorkspace Scope = iota
	ScopeHub
)

const (
	Read Kind = iota
	Write
	Destroy
)

const (
	TypeString ArgType = iota
	TypeInt
	TypeBool
	TypeList
	TypeText
	TypeWorktree
	TypeWorktreeList
	TypePath
)

// Sentinel errors. A domain error wraps one of them: fmt.Errorf("%w: %w", ErrNotFound, err).
var (
	ErrNotFound        = errors.New("not found")
	ErrConflict        = errors.New("conflict")
	ErrValidation      = errors.New("invalid input")
	ErrConfirmRequired = errors.New("confirmation required")
	ErrForbidden       = errors.New("forbidden")
)

func (k Kind) String() string {
	switch k {
	case Read:
		return "read"
	case Write:
		return "write"
	case Destroy:
		return "destroy"
	}
	return "unknown"
}

func (s Scope) String() string {
	switch s {
	case ScopeHub:
		return "hub"
	case ScopeWorkspace:
		return "workspace"
	}
	return "unknown"
}

// MarshalJSON writes the name of the kind.
func (k Kind) MarshalJSON() ([]byte, error) {
	return json.Marshal(k.String())
}

func (t ArgType) String() string {
	switch t {
	case TypeString:
		return "string"
	case TypeInt:
		return "int"
	case TypeBool:
		return "bool"
	case TypeList:
		return "list"
	case TypeText:
		return "text"
	case TypeWorktree:
		return "worktree"
	case TypeWorktreeList:
		return "worktree_list"
	case TypePath:
		return "path"
	}
	return "unknown"
}

// IsList tells if the arg takes many values.
func (t ArgType) IsList() bool {
	return t == TypeList || t == TypeWorktreeList
}

// convert turns a raw value (string, []string, []any, bool or float64) into the typed value of the arg.
func (a Arg) convert(v any) (any, error) {
	var out any
	var err error
	switch {
	case a.Type == TypeBool:
		out, err = a.toBool(v)
	case a.Type == TypeInt:
		out, err = a.toInt(v)
	case a.Type.IsList():
		out, err = a.toList(v)
	default:
		out, err = a.toString(v)
	}
	if err != nil {
		return nil, err
	}
	return out, a.checkEnum(out)
}

func (a Arg) toString(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s must be one %s", ErrValidation, a.Name, a.Type)
	}
	return s, nil
}

func (a Arg) toBool(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		if b, err := strconv.ParseBool(x); err == nil {
			return b, nil
		}
	}
	return false, fmt.Errorf("%w: %s must be true or false", ErrValidation, a.Name)
}

func (a Arg) toInt(v any) (int, error) {
	bad := fmt.Errorf("%w: %s must be a whole number", ErrValidation, a.Name)
	switch x := v.(type) {
	case int:
		return x, nil
	case float64:
		if x != math.Trunc(x) || math.IsInf(x, 0) {
			return 0, bad
		}
		return int(x), nil
	case string:
		if n, err := strconv.Atoi(x); err == nil {
			return n, nil
		}
	}
	return 0, bad
}

func (a Arg) toList(v any) ([]string, error) {
	switch x := v.(type) {
	case string:
		return []string{x}, nil
	case []string:
		return slices.Clone(x), nil
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%w: %s must be a list of strings", ErrValidation, a.Name)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("%w: %s must be a list of strings", ErrValidation, a.Name)
}

func (a Arg) checkEnum(v any) error {
	var items []string
	switch x := v.(type) {
	case string:
		items = []string{x}
	case []string:
		items = x
	}
	if len(a.Enum) == 0 {
		return nil
	}
	for _, item := range items {
		if !slices.Contains(a.Enum, item) {
			return fmt.Errorf("%w: %s must be one of %v, not %q", ErrValidation, a.Name, a.Enum, item)
		}
	}
	return nil
}

// Input checks and converts the raw values of a call. The API, the CLI and the tests use it.
func (o Op) Input(raw map[string]any, confirm bool) (Input, error) {
	in := Input{values: make(map[string]any, len(o.Args)), given: make(map[string]bool, len(o.Args)), confirm: confirm}
	known := make(map[string]bool, len(o.Args))
	for _, a := range o.Args {
		known[a.Name] = true
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !known[k] {
			return Input{}, fmt.Errorf("%w: unknown argument %q", ErrValidation, k)
		}
	}
	for _, a := range o.Args {
		v, ok := raw[a.Name]
		switch {
		case ok:
			in.given[a.Name] = true
		case a.Required:
			return Input{}, fmt.Errorf("%w: %s is required", ErrValidation, a.Name)
		case a.Default != "":
			v = a.Default
		default:
			continue
		}
		val, err := a.convert(v)
		if err != nil {
			return Input{}, err
		}
		in.values[a.Name] = val
	}
	return in, nil
}

// String gives a string value, or "".
func (in Input) String(name string) string {
	s, _ := in.values[name].(string)
	return s
}

// Int gives an int value, or 0.
func (in Input) Int(name string) int {
	n, _ := in.values[name].(int)
	return n
}

// Bool gives a bool value, or false.
func (in Input) Bool(name string) bool {
	b, _ := in.values[name].(bool)
	return b
}

// List gives a list value, or nil.
func (in Input) List(name string) []string {
	l, _ := in.values[name].([]string)
	return l
}

// Has tells if the caller gave the value. A default value does not count.
func (in Input) Has(name string) bool {
	return in.given[name]
}

// Confirmed tells if the caller confirmed a Destroy op.
func (in Input) Confirmed() bool {
	return in.confirm
}

// Problem is an error with one full sentence for a person and an op error kind.
type Problem struct {
	kind, err error
}

// Fail makes a Problem with kind. The message is one full sentence for a person.
func Fail(kind error, format string, args ...any) error {
	return &Problem{kind: kind, err: fmt.Errorf(format, args...)}
}

// Error gives the message of err only.
func (p *Problem) Error() string {
	return p.err.Error()
}

// Unwrap gives kind and err, so errors.Is matches the op sentinel and the sentinel of err.
func (p *Problem) Unwrap() []error {
	return []error{p.kind, p.err}
}

// Code gives the API code of an error.
func Code(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrValidation):
		return "validation"
	case errors.Is(err, ErrConfirmRequired):
		return "confirm_required"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	}
	return "internal"
}

// FromCode makes an error from an API code and a message. An unknown code gives a plain error.
func FromCode(code, message string) error {
	switch code {
	case "not_found":
		return Fail(ErrNotFound, "%s", message)
	case "conflict":
		return Fail(ErrConflict, "%s", message)
	case "validation":
		return Fail(ErrValidation, "%s", message)
	case "confirm_required":
		return Fail(ErrConfirmRequired, "%s", message)
	case "forbidden":
		return Fail(ErrForbidden, "%s", message)
	}
	return errors.New(message)
}

type workspaceKey struct{}

// WithWorkspace puts the root of the workspace of a request on ctx.
func WithWorkspace(ctx context.Context, root string) context.Context {
	return context.WithValue(ctx, workspaceKey{}, root)
}

// Workspace gives the root of the workspace of a request, or "" when none is set.
func Workspace(ctx context.Context) string {
	root, _ := ctx.Value(workspaceKey{}).(string)
	return root
}

// NewFailure makes the error body. It keeps the output only for a confirm_required error (the dry-run plan).
func NewFailure(err error, out any) Failure {
	f := Failure{Error: Fault{Code: Code(err), Message: err.Error()}}
	if errors.Is(err, ErrConfirmRequired) {
		f.Result = out
	}
	return f
}

// Encode writes v as JSON: two-space indent, no HTML escape, one final newline.
func Encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	return nil
}

type originKey struct{}

// WithOrigin stores the origin of an HTTP request in ctx.
func WithOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, originKey{}, origin)
}

// Origin gives the origin of the HTTP request in ctx, or "".
func Origin(ctx context.Context) string {
	s, _ := ctx.Value(originKey{}).(string)
	return s
}
