package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/ops"
)

type texty struct{ N int }

func (t texty) Text() string { return fmt.Sprintf("n is %d", t.N) }

type exity struct{ Failed bool }

func (e exity) Text() string { return "found" }

func (e exity) ExitCode() int { return 5 }

func TestCLIRun(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		args     []string
		stdin    string
		code     int
		out      []string
		errOut   []string
		notInOut []string
	}{
		{name: "longest prefix", args: []string{"file", "read", "wt", "a.go"}, out: []string{`"path": "a.go"`, `"worktree": "wt"`}},
		{name: "shorter name", args: []string{"file"}, out: []string{`"file"`}},
		{name: "flags mixed", args: []string{"file", "read", "--end-line", "7", "wt", "--ref=a", "a.go"}, out: []string{`"end_line": 7`, `"ref": "a"`, `"path": "a.go"`}},
		{name: "optional positional skipped", args: []string{"root", "read", "a.go"}, out: []string{`"path": "a.go"`, `"worktree": ""`}},
		{name: "optional positional with arg", args: []string{"root", "read", "wt", "a.go"}, out: []string{`"worktree": "wt"`, `"path": "a.go"`}},
		{name: "optional positional flags mixed", args: []string{"root", "read", "--ref", "a", "a.go"}, out: []string{`"ref": "a"`, `"path": "a.go"`, `"worktree": ""`}},
		{name: "flag as positional", args: []string{"file", "read", "--path", "p.go", "wt"}, out: []string{`"path": "p.go"`}},
		{name: "after dashes", args: []string{"file", "read", "wt", "--", "--odd"}, out: []string{`"path": "--odd"`}},
		{name: "list positional", args: []string{"file", "many", "a", "b", "c"}, out: []string{`"a"`, `"c"`}},
		{name: "worktree dot", args: []string{"file", "read", ".", "p"}, out: []string{strings.ReplaceAll(cwd, `\`, `\\`)}},
		{name: "worktree id", args: []string{"file", "read", ".wt/x/cli", "p"}, out: []string{`".wt/x/cli"`}},
		{name: "worktree relative", args: []string{"file", "read", "../x", "p"}, out: []string{filepath.Dir(cwd)}},
		{name: "text stdin", args: []string{"note", "text", "--text", "-"}, stdin: "from stdin\n", out: []string{"from stdin"}},
		{name: "text value", args: []string{"note", "text", "--text", "hello"}, out: []string{`"text": "hello"`}},
		{name: "text method", args: []string{"note", "show"}, out: []string{"n is 3"}},
		{name: "text json", args: []string{"note", "show", "--json"}, out: []string{`"N": 3`}},
		{name: "missing arg", args: []string{"file", "read", "wt"}, code: 1, errOut: []string{"path is required", "Usage: arbor file read"}},
		{name: "bad enum", args: []string{"file", "read", "wt", "p", "--ref", "z"}, code: 1, errOut: []string{"must be one of"}},
		{name: "unknown flag", args: []string{"file", "read", "--nope", "x"}, code: 1, errOut: []string{"not defined"}},
		{name: "extra word", args: []string{"thing", "remove", "a", "b"}, code: 1, errOut: []string{"unexpected argument"}},
		{name: "needs confirm", args: []string{"thing", "remove", "a"}, code: 2, out: []string{"remove a"}, errOut: []string{"confirmation required", "--yes"}},
		{name: "confirmed", args: []string{"thing", "remove", "a", "--yes"}, out: []string{`"done": "a"`}},
		{name: "not found", args: []string{"fail", "missing"}, code: 3, errOut: []string{"it failed"}},
		{name: "conflict", args: []string{"fail", "clash"}, code: 4, errOut: []string{"conflict"}},
		{name: "validation", args: []string{"fail", "bad"}, code: 1},
		{name: "internal", args: []string{"fail", "boom"}, code: 1, errOut: []string{"arbor: it failed: boom"}},
		{name: "json error", args: []string{"fail", "missing", "--json"}, code: 3, out: []string{`"code": "not_found"`}},
		{name: "json confirm", args: []string{"thing", "remove", "a", "--json"}, code: 2, out: []string{`"confirm_required"`, `"plan": "remove a"`}},
		{name: "stream", args: []string{"tick"}, out: []string{"{\"n\":1}\n{\"n\":2}\n"}},
		{name: "group", args: []string{"note"}, code: 1, errOut: []string{"note show", "note text"}, notInOut: []string{"file read"}},
		{name: "unknown", args: []string{"nope"}, code: 1, errOut: []string{"unknown command"}},
		{name: "no args", args: nil, code: 1, errOut: []string{"file read"}},
		{name: "help", args: []string{"help"}, out: []string{"file read", "Read a file"}},
		{name: "help flag", args: []string{"--help"}, out: []string{"Commands:"}},
		{name: "op help", args: []string{"file", "read", "--help"}, out: []string{"Usage: arbor file read WORKTREE PATH", "--end-line", "one of a, b", "the worktree"}},
		{name: "exit from result", args: []string{"scan"}, code: 5, out: []string{"found"}},
		{name: "exit from result json", args: []string{"scan", "--json"}, code: 5, out: []string{`"Failed": true`}},
		{name: "help op", args: []string{"help", "thing", "remove"}, out: []string{"--yes"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			c := New(testRegistry(t), nil, IO{In: strings.NewReader(tc.stdin), Out: &out, Err: &errOut})
			if got := c.Run(context.Background(), tc.args); got != tc.code {
				t.Errorf("exit = %d, want %d\nout: %s\nerr: %s", got, tc.code, &out, &errOut)
			}
			for _, want := range tc.out {
				if !strings.Contains(out.String(), want) {
					t.Errorf("stdout misses %q:\n%s", want, &out)
				}
			}
			for _, want := range tc.errOut {
				if !strings.Contains(errOut.String(), want) {
					t.Errorf("stderr misses %q:\n%s", want, &errOut)
				}
			}
			for _, bad := range tc.notInOut {
				if strings.Contains(errOut.String(), bad) {
					t.Errorf("stderr has %q:\n%s", bad, &errOut)
				}
			}
		})
	}
}

func TestCLIJSONSameAsEncode(t *testing.T) {
	var out bytes.Buffer
	c := New(testRegistry(t), nil, IO{Out: &out, Err: &bytes.Buffer{}})
	if code := c.Run(context.Background(), []string{"file", "read", "wt", "a.go", "--json"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var want bytes.Buffer
	if err := ops.Encode(&want, map[string]any{
		"worktree": "wt", "path": "a.go", "end_line": 0, "ref": "", "paths": []string(nil), "text": "",
	}); err != nil {
		t.Fatal(err)
	}
	if out.String() != want.String() {
		t.Errorf("--json = %q, want %q", out.String(), want.String())
	}
}

func TestCLILocal(t *testing.T) {
	var out, errOut bytes.Buffer
	var got []string
	local := []Local{
		{Name: "serve", Summary: "Serve it", Usage: "arbor serve [--port N]", Run: func(_ context.Context, args []string) error {
			got = args
			return nil
		}},
		{Name: "fail", Run: func(context.Context, []string) error { return errors.New("no luck") }},
		{Name: "helpme", Run: func(context.Context, []string) error { return flag.ErrHelp }},
	}
	c := New(testRegistry(t), local, IO{Out: &out, Err: &errOut})
	ctx := context.Background()
	if code := c.Run(ctx, []string{"serve", "--port", "1"}); code != 0 || strings.Join(got, " ") != "--port 1" {
		t.Errorf("serve: code %d, args %v", code, got)
	}
	if code := c.Run(ctx, []string{"fail"}); code != 1 || !strings.Contains(errOut.String(), "arbor: no luck") {
		t.Errorf("fail: code %d, err %q", code, &errOut)
	}
	if code := c.Run(ctx, []string{"helpme"}); code != 0 {
		t.Errorf("helpme: code %d", code)
	}
	c.Run(ctx, []string{"help", "serve"})
	if !strings.Contains(out.String(), "Usage: arbor serve [--port N]") {
		t.Errorf("help serve: %q", &out)
	}
	cmds := strings.Join(c.Commands(), ",")
	if !strings.Contains(cmds, "serve") || !strings.HasPrefix(cmds, "fail,fail bad") {
		t.Errorf("Commands = %q", cmds)
	}
}

func TestLocalHelp(t *testing.T) {
	t.Parallel()
	helpLocal := func(name, usage, long string, args, options []Flag) Local {
		return Local{
			Name: name, Summary: "Short summary", Usage: usage, Long: long, Args: args, Options: options,
			Run: func(context.Context, []string) error { return flag.ErrHelp },
		}
	}
	tests := []struct {
		name  string
		local Local
		want  string
	}{
		{
			name:  "args and options",
			local: helpLocal("long", "arbor long [--x]", "Long text", []Flag{{Name: "A", Help: "first\nsecond"}}, []Flag{{Name: "--x", Help: "the x"}}),
			want: "Usage: arbor long [--x]\n\nLong text\n\nArguments:\n" +
				"  A                      first\n" +
				"                         second\n\nOptions:\n" +
				"  --x                    the x\n",
		},
		{
			name:  "args only",
			local: helpLocal("args", "arbor args [--a]", "", []Flag{{Name: "--a", Help: "an arg"}}, nil),
			want: "Usage: arbor args [--a]\n\nShort summary\n\nArguments:\n" +
				"  --a                    an arg\n",
		},
		{
			name:  "no args",
			local: helpLocal("plain", "arbor plain", "Plain text", nil, nil),
			want:  "Usage: arbor plain\n\nPlain text\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, args := range [][]string{{"help", tc.local.Name}, {tc.local.Name, "--help"}} {
				var out, errOut bytes.Buffer
				c := New(testRegistry(t), []Local{tc.local}, IO{Out: &out, Err: &errOut})
				if code := c.Run(context.Background(), args); code != 0 {
					t.Fatalf("%v: exit %d, err %q", args, code, &errOut)
				}
				if out.String() != tc.want {
					t.Errorf("%v:\ngot:\n%s\nwant:\n%s", args, &out, tc.want)
				}
			}
		})
	}
}

func TestHelpList(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	locals := []Local{
		{Name: "worker", Summary: "Hidden", Hidden: true},
		{Name: "server log", Summary: "Print the log of the hub"},
	}
	c := New(testRegistry(t), locals, IO{Out: &out, Err: &errOut})
	if code := c.Run(context.Background(), []string{"--help"}); code != 0 {
		t.Fatalf("exit %d, err %q", code, &errOut)
	}
	wantHeader := "Usage: arbor [--root DIR] [--depth N] <command> [args]\n" +
		"       arbor [PATH[:LINE]]      open PATH in the hub, the same as arbor open\n\nCommands:\n"
	if !strings.HasPrefix(out.String(), wantHeader) {
		t.Errorf("help header:\n%s\nwant prefix:\n%s", &out, wantHeader)
	}
	if !strings.Contains(out.String(), "  server stop ") {
		t.Errorf("help misses server stop:\n%s", &out)
	}
	if strings.Contains(out.String(), "\n  worker ") {
		t.Errorf("help lists worker:\n%s", &out)
	}
}

func TestLocalUsageError(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	locals := []Local{{
		Name: "bad", Usage: "arbor bad [--x]",
		Run: func(context.Context, []string) error { return fmt.Errorf("%w: --x is required", ErrUsage) },
	}}
	c := New(testRegistry(t), locals, IO{Out: &out, Err: &errOut})
	if code := c.Run(context.Background(), []string{"bad"}); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	want := "arbor: bad usage: --x is required\nUsage: arbor bad [--x]\n"
	if errOut.String() != want || out.Len() != 0 {
		t.Errorf("out %q, err %q, want %q", &out, &errOut, want)
	}
}

func TestIsCommand(t *testing.T) {
	t.Parallel()
	locals := []Local{{Name: "worker", Hidden: true}}
	c := New(testRegistry(t), locals, IO{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}})
	tests := []struct {
		args []string
		want bool
	}{
		{[]string{"scan"}, true},
		{[]string{"server", "stop"}, true},
		{[]string{"help"}, true},
		{[]string{"-h"}, true},
		{[]string{"README.md"}, false},
		{[]string{"worker"}, true},
		{[]string{"nope", "more"}, false},
		{nil, false},
	}
	for _, tc := range tests {
		if got := c.IsCommand(tc.args); got != tc.want {
			t.Errorf("IsCommand(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestCLIPathArg(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, arg, want string
	}{
		{"relative", "carromator", filepath.Join(cwd, "carromator")},
		{"absolute", "/abs", "/abs"},
		{"URL", "http://127.0.0.1:7691/~/x", "http://127.0.0.1:7691/~/x"},
		{"line suffix", "a.go:12", filepath.Join(cwd, "a.go:12")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			c := New(testRegistry(t), nil, IO{Out: &out, Err: &bytes.Buffer{}})
			if code := c.Run(context.Background(), []string{"path", "echo", tc.arg, "--json"}); code != 0 {
				t.Fatalf("exit %d", code)
			}
			var got struct{ Path string }
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Path != tc.want {
				t.Errorf("path = %q, want %q", got.Path, tc.want)
			}
		})
	}
}

func TestCLIProblem(t *testing.T) {
	local := func() []Local {
		return []Local{{Name: "problem local", Run: func(context.Context, []string) error {
			return ops.Fail(ops.ErrNotFound, "x is not a workspace.")
		}}}
	}
	tests := []struct {
		name   string
		args   []string
		code   int
		out    string
		errOut string
		notErr string
	}{
		{"op", []string{"problem", "op"}, 3, "", "x is not a workspace.\n", "arbor:"},
		{"local", []string{"problem", "local"}, 3, "", "x is not a workspace.\n", "arbor:"},
		{"plain", []string{"fail", "boom"}, 1, "", "arbor: it failed: boom", ""},
		{"json", []string{"problem", "op", "--json"}, 3, `"code": "not_found"`, "", "arbor:"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			c := New(testRegistry(t), local(), IO{Out: &out, Err: &errOut})
			if code := c.Run(context.Background(), tc.args); code != tc.code {
				t.Errorf("exit = %d, want %d\nout: %s\nerr: %s", code, tc.code, &out, &errOut)
			}
			if tc.out != "" && !strings.Contains(out.String(), tc.out) {
				t.Errorf("stdout misses %q: %s", tc.out, &out)
			}
			if tc.errOut != "" && !strings.Contains(errOut.String(), tc.errOut) {
				t.Errorf("stderr misses %q: %s", tc.errOut, &errOut)
			}
			if tc.notErr != "" && strings.Contains(errOut.String()+out.String(), tc.notErr) {
				t.Errorf("output has %q: out %s err %s", tc.notErr, &out, &errOut)
			}
		})
	}
	// The JSON envelope keeps the bare message too.
	var out, errOut bytes.Buffer
	c := New(testRegistry(t), local(), IO{Out: &out, Err: &errOut})
	c.Run(context.Background(), []string{"problem", "op", "--json"})
	if !strings.Contains(out.String(), `"message": "x is not a workspace."`) {
		t.Errorf("json = %s", &out)
	}
}

func TestCLIStreamStopsOnCancel(t *testing.T) {
	reg := ops.NewRegistry()
	reg.Add(ops.Op{Name: "wait", Kind: ops.Read, Method: "GET", Path: "/v1/wait", Run: func(context.Context, ops.Input) (any, error) {
		return ops.Stream{C: make(chan any)}, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := New(reg, nil, IO{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}})
	if code := c.Run(ctx, []string{"wait"}); code != 0 {
		t.Errorf("exit %d", code)
	}
}

func testRegistry(t *testing.T) *ops.Registry {
	t.Helper()
	reg := ops.NewRegistry()
	echo := func(_ context.Context, in ops.Input) (any, error) {
		return map[string]any{
			"worktree": in.String("worktree"), "path": in.String("path"), "end_line": in.Int("end_line"),
			"ref": in.String("ref"), "paths": in.List("paths"), "text": in.String("text"),
		}, nil
	}
	reg.Add(ops.Op{Name: "file", Summary: "File group op", Kind: ops.Read, Method: "GET", Path: "/v1/file",
		Run: func(context.Context, ops.Input) (any, error) { return "file", nil }})
	reg.Add(ops.Op{Name: "file read", Summary: "Read a file", Kind: ops.Read, Method: "GET", Path: "/v1/files", Run: echo, Args: []ops.Arg{
		{Name: "worktree", Type: ops.TypeWorktree, Required: true, Positional: true, Help: "the worktree"},
		{Name: "path", Required: true, Positional: true},
		{Name: "end_line", Type: ops.TypeInt},
		{Name: "ref", Enum: []string{"a", "b"}},
	}})
	reg.Add(ops.Op{Name: "file many", Kind: ops.Read, Method: "GET", Path: "/v1/many", Run: echo, Args: []ops.Arg{
		{Name: "paths", Type: ops.TypeList, Positional: true},
	}})
	reg.Add(ops.Op{Name: "root read", Kind: ops.Read, Method: "GET", Path: "/v1/root/read", Run: echo, Args: []ops.Arg{
		{Name: "worktree", Type: ops.TypeWorktree, Positional: true},
		{Name: "path", Required: true, Positional: true},
		{Name: "ref"},
	}})
	reg.Add(ops.Op{Name: "note text", Kind: ops.Write, Method: "POST", Path: "/v1/notes/text", Run: echo, Args: []ops.Arg{
		{Name: "text", Type: ops.TypeText, Required: true},
	}})
	reg.Add(ops.Op{Name: "note show", Summary: "Show a note", Kind: ops.Read, Method: "GET", Path: "/v1/notes", Run: func(context.Context, ops.Input) (any, error) {
		return texty{N: 3}, nil
	}})
	reg.Add(ops.Op{Name: "thing remove", Kind: ops.Destroy, Method: "POST", Path: "/v1/things/remove", Args: []ops.Arg{
		{Name: "id", Required: true, Positional: true},
	}, Run: func(_ context.Context, in ops.Input) (any, error) {
		if !in.Confirmed() {
			return map[string]string{"plan": "remove " + in.String("id")}, ops.ErrConfirmRequired
		}
		return map[string]string{"done": in.String("id")}, nil
	}})
	for name, err := range map[string]error{"missing": ops.ErrNotFound, "clash": ops.ErrConflict, "bad": ops.ErrValidation, "boom": errors.New("boom")} {
		reg.Add(ops.Op{Name: "fail " + name, Kind: ops.Read, Method: "GET", Path: "/v1/fail/" + name,
			Run: func(context.Context, ops.Input) (any, error) { return nil, fmt.Errorf("it failed: %w", err) }})
	}
	reg.Add(ops.Op{Name: "scan", Kind: ops.Read, Method: "GET", Path: "/v1/scan", Run: func(context.Context, ops.Input) (any, error) {
		return exity{Failed: true}, nil
	}})
	reg.Add(ops.Op{Name: "server stop", Summary: "Stop the hub and its workers", Kind: ops.Write, Method: "POST", Path: "/v1/server/stop",
		Run: func(context.Context, ops.Input) (any, error) { return nil, nil }})
	reg.Add(ops.Op{Name: "path echo", Kind: ops.Read, Method: "GET", Path: "/v1/path", Args: []ops.Arg{
		{Name: "path", Type: ops.TypePath, Required: true, Positional: true},
	}, Run: func(_ context.Context, in ops.Input) (any, error) {
		return map[string]string{"path": in.String("path")}, nil
	}})
	reg.Add(ops.Op{Name: "problem op", Kind: ops.Read, Method: "GET", Path: "/v1/problem",
		Run: func(context.Context, ops.Input) (any, error) {
			return nil, ops.Fail(ops.ErrNotFound, "x is not a workspace.")
		}})
	reg.Add(ops.Op{Name: "tick", Kind: ops.Read, Method: "GET", Path: "/v1/tick", Run: func(context.Context, ops.Input) (any, error) {
		ch := make(chan any, 2)
		ch <- map[string]int{"n": 1}
		ch <- map[string]int{"n": 2}
		close(ch)
		return ops.Stream{C: ch}, nil
	}})
	if err := reg.Err(); err != nil {
		t.Fatal(err)
	}
	return reg
}
