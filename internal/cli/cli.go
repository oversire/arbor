// Package cli is the command tree. Each op is a command: the CLI runs it in process, with no server.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/oversire/arbor/internal/ops"
)

// IO is the standard streams of the process.
type IO struct {
	In       io.Reader
	Out, Err io.Writer
}

// Local is a command that is not an op, for example `serve`.
type Local struct {
	Name, Summary, Usage, Long string
	Args, Options              []Flag
	Hidden                     bool
	Run                        func(ctx context.Context, args []string) error
}

// Flag is one row of the Arguments or Options of a local command.
type Flag struct {
	Name, Help string
}

// CLI runs the commands.
type CLI struct {
	reg   *ops.Registry
	local []Local
	io    IO
	log   *slog.Logger
}

// call is the parse state of one op command line.
type call struct {
	op     ops.Op
	fs     *flag.FlagSet
	raw    map[string]any
	pos    []ops.Arg
	asJSON bool
	yes    bool
}

// texter is the output type that has its own text form.
type texter interface{ Text() string }

// exiter is the output type that sets its own exit code, as `scan --fail-on` does.
type exiter interface{ ExitCode() int }

const maxNameWords = 3

// ErrUsage says that a local command has bad arguments.
var ErrUsage = errors.New("bad usage")

func New(reg *ops.Registry, local []Local, stdio IO) *CLI {
	return &CLI{reg: reg, local: local, io: stdio, log: slog.Default().With("source", "cli")}
}

// Run runs one command and gives the exit code: 0 done, 1 error, 2 needs a confirm, 3 not found, 4 conflict,
// 5 findings at or above `--fail-on`.
func (c *CLI) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		c.list(c.Commands(), c.io.Err)
		return 1
	}
	if slices.Contains([]string{"help", "--help", "-h"}, args[0]) {
		c.help(args[1:])
		return 0
	}
	n := c.match(args)
	if n == 0 {
		return c.noMatch(args)
	}
	name := strings.Join(args[:n], " ")
	if op, ok := c.reg.Lookup(name); ok {
		return c.runOp(ctx, op, args[n:])
	}
	for _, l := range c.local {
		if l.Name == name {
			return c.runLocal(ctx, l, args[n:])
		}
	}
	return 1
}

// IsCommand tells if args starts with a command name or a help flag.
func (c *CLI) IsCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if slices.Contains([]string{"help", "--help", "-h"}, args[0]) {
		return true
	}
	return c.match(args) > 0
}

// Commands gives the op names and the local names, sorted.
func (c *CLI) Commands() []string {
	var names []string
	for _, op := range c.reg.All() {
		names = append(names, op.Name)
	}
	for _, l := range c.local {
		if l.Hidden {
			continue
		}
		names = append(names, l.Name)
	}
	slices.Sort(names)
	return names
}

// match gives the number of words of the longest command name at the start of args, or 0.
func (c *CLI) match(args []string) int {
	for n := min(maxNameWords, len(args)); n >= 1; n-- {
		name := strings.Join(args[:n], " ")
		if _, ok := c.reg.Lookup(name); ok {
			return n
		}
		if slices.ContainsFunc(c.local, func(l Local) bool { return l.Name == name }) {
			return n
		}
	}
	return 0
}

func (c *CLI) noMatch(args []string) int {
	for n := min(maxNameWords, len(args)); n >= 1; n-- {
		prefix := strings.Join(args[:n], " ") + " "
		var group []string
		for _, name := range c.Commands() {
			if strings.HasPrefix(name, prefix) {
				group = append(group, name)
			}
		}
		if len(group) > 0 {
			fmt.Fprintf(c.io.Err, "arbor %s: choose a command\n", strings.TrimSpace(prefix))
			c.list(group, c.io.Err)
			return 1
		}
	}
	fmt.Fprintf(c.io.Err, "arbor: unknown command %q. Run `arbor help`.\n", strings.Join(args, " "))
	return 1
}

func (c *CLI) summary(name string) string {
	if op, ok := c.reg.Lookup(name); ok {
		return op.Summary
	}
	for _, l := range c.local {
		if l.Name == name {
			return l.Summary
		}
	}
	return ""
}

func (c *CLI) list(names []string, w io.Writer) {
	for _, name := range names {
		fmt.Fprintf(w, "  %-22s %s\n", name, c.summary(name))
	}
}

func (c *CLI) help(args []string) {
	if n := c.match(args); n > 0 {
		name := strings.Join(args[:n], " ")
		if op, ok := c.reg.Lookup(name); ok {
			c.opHelp(op)
			return
		}
		for _, l := range c.local {
			if l.Name == name {
				c.localHelp(l)
				return
			}
		}
	}
	fmt.Fprintln(c.io.Out, "Usage: arbor [--root DIR] [--depth N] <command> [args]")
	fmt.Fprintln(c.io.Out, "       arbor [PATH[:LINE]]      open PATH in the hub, the same as arbor open")
	fmt.Fprintln(c.io.Out, "\nCommands:")
	c.list(c.Commands(), c.io.Out)
	fmt.Fprintln(c.io.Out, "\nRun `arbor <command> --help` for the arguments of a command.")
}

func (c *CLI) localHelp(l Local) {
	long := l.Long
	if long == "" {
		long = l.Summary
	}
	fmt.Fprintf(c.io.Out, "Usage: %s\n\n%s\n", l.Usage, long)
	c.flagHelp("Arguments", l.Args)
	c.flagHelp("Options", l.Options)
}

func (c *CLI) flagHelp(title string, flags []Flag) {
	if len(flags) == 0 {
		return
	}
	fmt.Fprintf(c.io.Out, "\n%s:\n", title)
	for _, f := range flags {
		lines := strings.Split(f.Help, "\n")
		fmt.Fprintf(c.io.Out, "  %-22s %s\n", f.Name, lines[0])
		for _, line := range lines[1:] {
			fmt.Fprintf(c.io.Out, "%s%s\n", strings.Repeat(" ", 25), line)
		}
	}
}

func (c *CLI) opHelp(op ops.Op) {
	fmt.Fprintf(c.io.Out, "Usage: %s\n\n%s\n", op.Usage(), op.Summary)
	if len(op.Args) > 0 {
		fmt.Fprintln(c.io.Out, "\nArguments:")
	}
	for _, a := range op.Args {
		name := "--" + a.Flag()
		if a.Positional {
			name = strings.ToUpper(a.Name)
		}
		help := a.Help
		if a.Default != "" {
			help += " (default " + a.Default + ")"
		}
		if len(a.Enum) > 0 {
			help += " (one of " + strings.Join(a.Enum, ", ") + ")"
		}
		fmt.Fprintf(c.io.Out, "  %-22s %s\n", name, strings.TrimSpace(help))
	}
	fmt.Fprintf(c.io.Out, "\nOptions:\n  %-22s %s\n", "--json", "print JSON, the same as the API")
	if op.Kind == ops.Destroy {
		fmt.Fprintf(c.io.Out, "  %-22s %s\n", "--yes", "confirm the change")
	}
}

func (c *CLI) runLocal(ctx context.Context, l Local, args []string) int {
	err := l.Run(ctx, args)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		c.localHelp(l)
		return 0
	case errors.Is(err, ErrUsage):
		c.log.Debug("command failed", "command", l.Name, "err", err)
		fmt.Fprintf(c.io.Err, "arbor: %v\nUsage: %s\n", err, l.Usage)
		return 1
	default:
		c.log.Debug("command failed", "command", l.Name, "err", err)
		fmt.Fprintf(c.io.Err, "%s", errText(err))
		return exitCode(err)
	}
}

// errText gives the error line. An *ops.Problem prints its bare sentence with no prefix.
func errText(err error) string {
	if p, ok := err.(*ops.Problem); ok {
		return p.Error() + "\n"
	}
	return fmt.Sprintf("arbor: %v\n", err)
}

func (c *CLI) runOp(ctx context.Context, op ops.Op, args []string) int {
	k := newCall(op)
	if err := k.parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			c.opHelp(op)
			return 0
		}
		fmt.Fprintf(c.io.Err, "arbor: %v\nUsage: %s\n", err, op.Usage())
		return 1
	}
	if err := k.resolve(c.io.In); err != nil {
		fmt.Fprintf(c.io.Err, "arbor: %v\n", err)
		return 1
	}
	in, err := op.Input(k.raw, k.yes)
	if err != nil {
		if k.asJSON {
			return c.fail(k, err, nil)
		}
		fmt.Fprintf(c.io.Err, "arbor: %v\nUsage: %s\n", err, op.Usage())
		return 1
	}
	out, err := op.Run(ctx, in)
	if err != nil {
		return c.fail(k, err, out)
	}
	if st, ok := out.(ops.Stream); ok {
		return c.stream(ctx, st)
	}
	if err := c.show(out, k.asJSON); err != nil {
		fmt.Fprintf(c.io.Err, "arbor: %v\n", err)
		return 1
	}
	if e, ok := out.(exiter); ok {
		return e.ExitCode()
	}
	return 0
}

func (c *CLI) fail(k *call, err error, out any) int {
	c.log.Debug("op failed", "op", k.op.Name, "err", err)
	if k.asJSON {
		if encErr := ops.Encode(c.io.Out, ops.NewFailure(err, out)); encErr != nil {
			fmt.Fprintf(c.io.Err, "arbor: %v\n", encErr)
		}
		return exitCode(err)
	}
	if errors.Is(err, ops.ErrConfirmRequired) && out != nil {
		if showErr := c.show(out, false); showErr != nil {
			fmt.Fprintf(c.io.Err, "arbor: %v\n", showErr)
		}
	}
	fmt.Fprintf(c.io.Err, "%s", errText(err))
	if errors.Is(err, ops.ErrConfirmRequired) {
		fmt.Fprintln(c.io.Err, "Add --yes to confirm.")
	}
	return exitCode(err)
}

func (c *CLI) show(out any, asJSON bool) error {
	if t, ok := out.(texter); ok && !asJSON {
		text := t.Text()
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		if _, err := io.WriteString(c.io.Out, text); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
		return nil
	}
	return ops.Encode(c.io.Out, out)
}

// stream writes one JSON line for each value, until ctx ends.
func (c *CLI) stream(ctx context.Context, st ops.Stream) int {
	for {
		select {
		case <-ctx.Done():
			return 0
		case v, ok := <-st.C:
			if !ok {
				return 0
			}
			data, err := json.Marshal(v)
			if err != nil {
				fmt.Fprintf(c.io.Err, "arbor: %v\n", err)
				return 1
			}
			fmt.Fprintf(c.io.Out, "%s\n", data)
		}
	}
}

func exitCode(err error) int {
	switch ops.Code(err) {
	case "confirm_required":
		return 2
	case "not_found":
		return 3
	case "conflict":
		return 4
	}
	return 1
}

// newCall makes the flag set of an op: one flag for each arg, plus --json and, for Destroy, --yes.
func newCall(op ops.Op) *call {
	k := &call{op: op, raw: map[string]any{}, fs: flag.NewFlagSet(op.Name, flag.ContinueOnError)}
	k.fs.SetOutput(io.Discard)
	k.fs.Usage = func() {}
	for _, a := range op.Args {
		if a.Positional {
			k.pos = append(k.pos, a)
		}
		switch {
		case a.Type == ops.TypeBool:
			k.fs.BoolFunc(a.Flag(), a.Help, func(v string) error {
				b, err := strconv.ParseBool(v)
				k.raw[a.Name] = b
				return err
			})
		case a.Type.IsList():
			k.fs.Func(a.Flag(), a.Help, func(v string) error { k.add(a, v); return nil })
		default:
			k.fs.Func(a.Flag(), a.Help, func(v string) error { k.raw[a.Name] = v; return nil })
		}
	}
	k.fs.BoolVar(&k.asJSON, "json", false, "print JSON")
	if op.Kind == ops.Destroy {
		k.fs.BoolVar(&k.yes, "yes", false, "confirm the change")
	}
	return k
}

// parse reads flags and positional words in any order. Words after `--` are positional.
func (k *call) parse(args []string) error {
	var tail []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, tail = args[:i], args[i+1:]
	}
	var words []string
	for {
		if err := k.fs.Parse(args); err != nil {
			return err
		}
		args = k.fs.Args()
		if len(args) == 0 {
			break
		}
		words = append(words, args[0])
		args = args[1:]
	}
	words = append(words, tail...)
	return k.assign(words)
}

// assign gives the positional words to the positional args. An optional arg stays empty while
// the words that remain are needed by a required arg after it.
func (k *call) assign(words []string) error {
	at := 0
	for i, a := range k.pos {
		if at >= len(words) {
			return nil
		}
		if a.Type.IsList() {
			for _, word := range words[at:] {
				k.add(a, word)
			}
			return nil
		}
		need := 0
		for _, next := range k.pos[i+1:] {
			if next.Required {
				need++
			}
		}
		if !a.Required && len(words)-at <= need {
			continue
		}
		k.raw[a.Name] = words[at]
		at++
	}
	if at < len(words) {
		return fmt.Errorf("unexpected argument %q", words[at])
	}
	return nil
}

func (k *call) add(a ops.Arg, v string) {
	list, _ := k.raw[a.Name].([]string)
	k.raw[a.Name] = append(list, v)
}

// resolve reads stdin for a text value "-", makes worktree paths absolute and makes path arguments absolute.
func (k *call) resolve(stdin io.Reader) error {
	for _, a := range k.op.Args {
		switch {
		case a.Type == ops.TypeText && k.raw[a.Name] == "-":
			if stdin == nil {
				return fmt.Errorf("%s: no stdin to read", a.Name)
			}
			data, err := io.ReadAll(stdin)
			if err != nil {
				return fmt.Errorf("read stdin for %s: %w", a.Name, err)
			}
			k.raw[a.Name] = string(data)
		case a.Type == ops.TypePath:
			if s, ok := k.raw[a.Name].(string); ok {
				if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "/") {
					abs, err := filepath.Abs(s)
					if err != nil {
						return fmt.Errorf("make %s absolute: %w", s, err)
					}
					k.raw[a.Name] = abs
				}
			}
		case a.Type == ops.TypeWorktree:
			if s, ok := k.raw[a.Name].(string); ok {
				abs, err := absWorktree(s)
				if err != nil {
					return err
				}
				k.raw[a.Name] = abs
			}
		case a.Type == ops.TypeWorktreeList:
			list, _ := k.raw[a.Name].([]string)
			for i, s := range list {
				abs, err := absWorktree(s)
				if err != nil {
					return err
				}
				list[i] = abs
			}
		}
	}
	return nil
}

// absWorktree makes a path absolute when it starts with ".", "./", "../" or "/". Else it is a worktree id.
func absWorktree(s string) (string, error) {
	if s != "." && s != ".." && !strings.HasPrefix(s, "./") && !strings.HasPrefix(s, "../") && !strings.HasPrefix(s, "/") {
		return s, nil
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return "", fmt.Errorf("make %s absolute: %w", s, err)
	}
	return abs, nil
}
