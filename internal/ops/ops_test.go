package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestOpInput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     map[string]any
		confirm bool
		wantErr bool
		check   func(t *testing.T, in Input)
	}{
		{name: "missing required", raw: map[string]any{}, wantErr: true},
		{name: "string int", raw: map[string]any{"worktree": "w", "end_line": "12"}, check: func(t *testing.T, in Input) {
			t.Helper()
			if in.Int("end_line") != 12 {
				t.Errorf("end_line = %d", in.Int("end_line"))
			}
		}},
		{name: "json number", raw: map[string]any{"worktree": "w", "end_line": 12.0}, check: func(t *testing.T, in Input) {
			t.Helper()
			if in.Int("end_line") != 12 {
				t.Errorf("end_line = %d", in.Int("end_line"))
			}
		}},
		{name: "bad int", raw: map[string]any{"worktree": "w", "end_line": "x"}, wantErr: true},
		{name: "fraction", raw: map[string]any{"worktree": "w", "end_line": 1.5}, wantErr: true},
		{name: "enum miss", raw: map[string]any{"worktree": "w", "side": "left"}, wantErr: true},
		{name: "enum hit", raw: map[string]any{"worktree": "w", "side": "old"}},
		{name: "unknown key", raw: map[string]any{"worktree": "w", "nope": "x"}, wantErr: true},
		{name: "list for scalar", raw: map[string]any{"worktree": []string{"a", "b"}}, wantErr: true},
		{name: "string list", raw: map[string]any{"worktree": "w", "kind": []string{"a", "b"}}, check: func(t *testing.T, in Input) {
			t.Helper()
			if got := strings.Join(in.List("kind"), ","); got != "a,b" {
				t.Errorf("kind = %q", got)
			}
		}},
		{name: "json list", raw: map[string]any{"worktree": "w", "kind": []any{"a"}}, check: func(t *testing.T, in Input) {
			t.Helper()
			if got := in.List("kind"); len(got) != 1 || got[0] != "a" {
				t.Errorf("kind = %v", got)
			}
		}},
		{name: "single value for list", raw: map[string]any{"worktree": "w", "kind": "a"}, check: func(t *testing.T, in Input) {
			t.Helper()
			if got := in.List("kind"); len(got) != 1 {
				t.Errorf("kind = %v", got)
			}
		}},
		{name: "default", raw: map[string]any{"worktree": "w"}, check: func(t *testing.T, in Input) {
			t.Helper()
			if in.Int("limit") != 50 || in.Has("limit") {
				t.Errorf("limit = %d, has = %v", in.Int("limit"), in.Has("limit"))
			}
			if !in.Has("worktree") || in.Has("end_line") {
				t.Error("Has is wrong")
			}
			if in.Bool("all") || in.String("side") != "" {
				t.Error("zero values are wrong")
			}
		}},
		{name: "bool string", raw: map[string]any{"worktree": "w", "all": "true"}, check: func(t *testing.T, in Input) {
			t.Helper()
			if !in.Bool("all") {
				t.Error("all is false")
			}
		}},
		{name: "confirm", raw: map[string]any{"worktree": "w"}, confirm: true, check: func(t *testing.T, in Input) {
			t.Helper()
			if !in.Confirmed() {
				t.Error("not confirmed")
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in, err := testOp().Input(tc.raw, tc.confirm)
			if tc.wantErr {
				if !errors.Is(err, ErrValidation) {
					t.Fatalf("err = %v, want ErrValidation", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Input: %v", err)
			}
			if tc.check != nil {
				tc.check(t, in)
			}
		})
	}
}

func TestCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err  error
		want string
	}{
		{ErrNotFound, "not_found"},
		{ErrConflict, "conflict"},
		{ErrValidation, "validation"},
		{ErrConfirmRequired, "confirm_required"},
		{ErrForbidden, "forbidden"},
		{errors.New("boom"), "internal"},
	}
	for _, tc := range tests {
		wrapped := fmt.Errorf("outer: %w", fmt.Errorf("%w: inner", tc.err))
		if got := Code(wrapped); got != tc.want {
			t.Errorf("Code(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestFromCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		code string
		want error
	}{
		{"not_found", ErrNotFound},
		{"conflict", ErrConflict},
		{"validation", ErrValidation},
		{"confirm_required", ErrConfirmRequired},
		{"forbidden", ErrForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			err := FromCode(tc.code, "the message")
			if !errors.Is(err, tc.want) || Code(err) != tc.code || err.Error() != "the message" {
				t.Errorf("FromCode(%q) = %v, code %q", tc.code, err, Code(err))
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		t.Parallel()
		err := FromCode("weird", "the message")
		if Code(err) != "internal" || err.Error() != "the message" {
			t.Errorf("FromCode(weird) = %v, code %q", err, Code(err))
		}
	})
}

func TestNewFailure(t *testing.T) {
	t.Parallel()
	plan := map[string]int{"n": 1}
	if f := NewFailure(fmt.Errorf("%w: x", ErrConfirmRequired), plan); f.Result == nil {
		t.Error("confirm_required drops the result")
	}
	if f := NewFailure(ErrNotFound, plan); f.Result != nil || f.Error.Code != "not_found" {
		t.Errorf("failure = %+v", f)
	}
}

func TestEncode(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	if err := Encode(&buf, map[string]string{"a": "<b>"}); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": \"<b>\"\n}\n"
	if buf.String() != want {
		t.Errorf("Encode = %q, want %q", buf.String(), want)
	}
}

func TestKindAndTypeNames(t *testing.T) {
	t.Parallel()
	b, err := Destroy.MarshalJSON()
	if err != nil || string(b) != `"destroy"` {
		t.Errorf("MarshalJSON = %s, %v", b, err)
	}
	if TypeWorktreeList.String() != "worktree_list" || !TypeWorktreeList.IsList() {
		t.Error("TypeWorktreeList is wrong")
	}
	if TypePath.String() != "path" || TypePath.IsList() {
		t.Error("TypePath is wrong")
	}
	if ScopeHub.String() != "hub" || ScopeWorkspace.String() != "workspace" {
		t.Errorf("scopes = %q, %q", ScopeHub, ScopeWorkspace)
	}
}

func TestProblem(t *testing.T) {
	t.Parallel()
	err := Fail(ErrNotFound, "x")
	if !errors.Is(err, ErrNotFound) || err.Error() != "x" || Code(err) != "not_found" {
		t.Errorf("Fail = %v, code %q", err, Code(err))
	}
	inner := errors.New("boom")
	wrapped := Fail(ErrNotFound, "%w", inner)
	if !errors.Is(wrapped, inner) || wrapped.Error() != "boom" {
		t.Errorf("wrapped = %v", wrapped)
	}
}

func testOp() Op {
	return Op{
		Name: "file read", Kind: Read, Method: "GET", Path: "/v1/files",
		Args: []Arg{
			{Name: "worktree", Type: TypeWorktree, Required: true, Positional: true},
			{Name: "end_line", Type: TypeInt},
			{Name: "limit", Type: TypeInt, Default: "50"},
			{Name: "side", Type: TypeString, Enum: []string{"old", "new"}},
			{Name: "kind", Type: TypeList},
			{Name: "all", Type: TypeBool},
		},
		Run: func(context.Context, Input) (any, error) { return nil, nil },
	}
}
