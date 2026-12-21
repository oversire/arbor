package ops

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/home"
)

func TestRegistryAdd(t *testing.T) {
	t.Parallel()
	base := Op{Name: "file read", Kind: Read, Method: "GET", Path: "/v1/files", Run: run}
	tests := []struct {
		name string
		op   Op
		want string
	}{
		{"duplicate name", Op{Name: "file read", Kind: Read, Method: "GET", Path: "/v1/other", Run: run}, "name is not unique"},
		{"duplicate route", Op{Name: "file view", Kind: Read, Method: "GET", Path: "/v1/files", Run: run}, "route GET /v1/files"},
		{"read with POST", Op{Name: "a b", Kind: Read, Method: "POST", Path: "/v1/a", Run: run}, "uses GET"},
		{"write with GET", Op{Name: "a b", Kind: Write, Method: "GET", Path: "/v1/a/b", Run: run}, "uses POST"},
		{"wildcard without arg", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/a/{wt}", Run: run}, "{wt}"},
		{"bad name", Op{Name: "File Read", Kind: Read, Method: "GET", Path: "/v1/x", Run: run}, "lowercase"},
		{"four words", Op{Name: "a b c d", Kind: Read, Method: "GET", Path: "/v1/x", Run: run}, "lowercase"},
		{"bad path", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/x", Run: run}, "/v1/"},
		{"reserved arg", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/x", Run: run, Args: []Arg{{Name: "confirm"}}}, "reserved"},
		{"camel arg", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/x", Run: run, Args: []Arg{{Name: "endLine"}}}, "snake_case"},
		{"same arg twice", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/x", Run: run, Args: []Arg{{Name: "x"}, {Name: "x"}}}, "not unique"},
		{"list before string", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/x", Run: run, Args: []Arg{
			{Name: "l", Type: TypeList, Positional: true}, {Name: "s", Positional: true}}}, "after a list"},
		{"positional after flag", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/x", Run: run, Args: []Arg{
			{Name: "f"}, {Name: "s", Positional: true}}}, "after a flag"},
		{"nil run", Op{Name: "a b", Kind: Read, Method: "GET", Path: "/v1/x"}, "Run is nil"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := NewRegistry()
			r.Add(base)
			if err := r.Err(); err != nil {
				t.Fatalf("base op: %v", err)
			}
			r.Add(tc.op)
			err := r.Err()
			if err == nil {
				t.Fatal("Err() is nil")
			}
			if !strings.Contains(err.Error(), tc.op.Name) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Err() = %q, want op name and %q", err, tc.want)
			}
		})
	}
}

func TestRegistryValid(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	r.Add(Op{Name: "worktree remove", Kind: Destroy, Method: "POST", Path: "/v1/worktrees/remove", Run: run,
		Args: []Arg{{Name: "worktree", Type: TypeWorktree, Required: true, Positional: true}}})
	r.Add(Op{Name: "file read", Kind: Read, Method: "GET", Path: "/v1/files/{worktree}", Run: run,
		Args: []Arg{{Name: "worktree", Required: true, Positional: true}, {Name: "ref"}}})
	if err := r.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	all := r.All()
	if len(all) != 2 || all[0].Name != "file read" {
		t.Errorf("All() is not sorted: %v", all)
	}
	if _, ok := r.Lookup("file read"); !ok {
		t.Error("Lookup fails")
	}
	if got := all[0].Usage(); got != "arbor file read WORKTREE [--ref REF]" {
		t.Errorf("Usage = %q", got)
	}
	if got := all[1].Usage(); got != "arbor worktree remove WORKTREE [--yes]" {
		t.Errorf("Usage = %q", got)
	}
}

func TestMetaOps(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	hub := events.NewHub(time.Hour)
	for _, op := range MetaOps(r, hub, About{Version: "v1", Root: "/r"}) {
		r.Add(op)
	}
	if err := r.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	listOp, _ := r.Lookup("ops")
	out, err := listOp.Run(context.Background(), Input{})
	if err != nil {
		t.Fatal(err)
	}
	list, ok := out.(OpList)
	if !ok || list.Version != "v1" || list.Root != "/r" || len(list.Ops) != 2 {
		t.Fatalf("ops output = %+v", out)
	}
	if list.Ops[0].Name != "events watch" || list.Ops[0].Usage == "" || list.Ops[1].Name != "ops" {
		t.Errorf("ops are not sorted or have no usage: %+v", list.Ops)
	}
	if !strings.Contains(list.Text(), "events watch") {
		t.Errorf("Text = %q", list.Text())
	}

	empty := NewRegistry()
	for _, op := range MetaOps(empty, hub, About{Version: "v1"}) {
		empty.Add(op)
	}
	opsOp, _ := empty.Lookup("ops")
	out, err = opsOp.Run(context.Background(), Input{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"root"`) {
		t.Errorf("ops with no root gives a root key: %s", data)
	}

	watch, _ := r.Lookup("events watch")
	ctx, cancel := context.WithCancel(context.Background())
	in, err := watch.Input(map[string]any{"worktree": "a"}, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err = watch.Run(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := out.(Stream)
	if !ok {
		t.Fatalf("events watch output = %T", out)
	}
	first := <-st.C
	if ev, ok := first.(events.Event); !ok || ev.Kind != events.KindHello {
		t.Errorf("first value = %+v, want hello", first)
	}
	cancel()
	select {
	case _, open := <-st.C:
		for open {
			_, open = <-st.C
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream does not close after cancel")
	}
}

func TestTypeScript(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	r.Add(Op{Name: "file read", Kind: Read, Method: "GET", Path: "/v1/files", Run: run, Args: []Arg{
		{Name: "worktree", Required: true, Positional: true},
		{Name: "end_line", Type: TypeInt},
		{Name: "side", Enum: []string{"old", "new"}},
		{Name: "kind", Type: TypeList},
		{Name: "all", Type: TypeBool},
	}})
	r.Add(Op{Name: "ops", Kind: Read, Method: "GET", Path: "/v1/ops", Run: run})
	got := r.TypeScript()
	for _, want := range []string{
		"'file read': { worktree: string; end_line?: number; side?: 'old' | 'new'; kind?: string[]; all?: boolean }",
		"'ops': Record<string, never>",
		"export type OpName",
		"scope: 'workspace'",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("TypeScript misses %q:\n%s", want, got)
		}
	}
}

func TestScopeInfo(t *testing.T) {
	t.Parallel()
	r := NewRegistry()
	hub := events.NewHub(time.Hour)
	for _, op := range MetaOps(r, hub, About{Version: "v1", Root: "/r"}) {
		r.Add(op)
	}
	for _, op := range EditOps(nil, nil, home.Home{}, nil) {
		r.Add(op)
	}
	for _, op := range WorkspaceOps(nil, &fakeHub{}, "", time.Now) {
		r.Add(op)
	}
	for _, op := range ServerOps(&fakeHub{}, home.Home{}, "", time.Now) {
		r.Add(op)
	}
	for _, name := range []string{"diff", "file read"} {
		r.Add(Op{Name: name, Kind: Read, Method: "GET", Path: "/v1/" + strings.ReplaceAll(name, " ", "-"), Run: run})
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	hubOps := []string{"ops", "config get", "config ls", "config set", "workspace ls", "workspace add", "workspace rm", "server status", "server stop"}
	workspaceOps := []string{"diff", "events watch", "file read"}
	for _, name := range hubOps {
		op, ok := r.Lookup(name)
		if !ok || op.Info().Scope != "hub" {
			t.Errorf("%s scope = %q, want hub", name, op.Info().Scope)
		}
	}
	for _, name := range workspaceOps {
		op, ok := r.Lookup(name)
		if !ok || op.Info().Scope != "workspace" {
			t.Errorf("%s scope = %q, want workspace", name, op.Info().Scope)
		}
	}
}

func run(context.Context, Input) (any, error) { return nil, nil }
