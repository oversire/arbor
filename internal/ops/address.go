package ops

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/oversire/arbor/internal/address"
)

// AddressOps gives the resolve op.
func AddressOps(r *address.Resolver, home string) []Op {
	return []Op{
		{
			Name:    "resolve",
			Summary: "Tell the workspace, worktree, file and line of an address or a path",
			Kind:    Read,
			Scope:   ScopeHub,
			Method:  http.MethodGet,
			Path:    "/v1/resolve",
			Args: []Arg{{
				Name: "target", Type: TypePath, Positional: true, Required: true,
				Help: "an address, a /~/ path, or a local path with :LINE",
			}},
			Run: func(ctx context.Context, in Input) (any, error) {
				t, err := r.Resolve(ctx, in.String("target"), Origin(ctx))
				if err != nil {
					return nil, findErr(err)
				}
				return ResolveResult{Target: t, home: home}, nil
			},
		},
	}
}

// ResolveResult is the output of `resolve`.
type ResolveResult struct {
	address.Target
	home string
}

// Text prints the target as the block of the CLI page.
func (r ResolveResult) Text() string {
	var b strings.Builder
	line := func(label, value, note string) {
		if value == "" {
			return
		}
		fmt.Fprintf(&b, "%-11s%s", label, value)
		if note != "" {
			pad := 17 - utf8.RuneCountInString(value)
			if pad > 0 {
				b.WriteString(strings.Repeat(" ", pad))
			}
			b.WriteString("(" + note + ")")
		}
		b.WriteString("\n")
	}
	line("workspace", Tilde(r.home, r.Workspace), "")
	wtPath := ""
	if r.Worktree != "" {
		if filepath.IsAbs(r.Worktree) {
			wtPath = r.Worktree
		} else if r.Workspace != "" {
			wtPath = filepath.Join(r.Workspace, filepath.FromSlash(r.Worktree))
		}
	}
	line("worktree", r.Worktree, wtPath)
	line("view", string(r.View), "")
	line("rev", r.Rev, r.revNote())
	line("folder", r.Folder, "")
	line("file", r.File, "")
	line("base", r.Base, "")
	line("mode", r.Mode, "")
	line("parts", strings.Join(r.Parts, ", "), "")
	line("line", r.lineText(), "")
	return b.String()
}

func (r ResolveResult) revNote() string {
	if r.Commit == "" {
		return ""
	}
	short := r.Commit
	if len(short) > 12 {
		short = short[:12] + "…"
	}
	if r.Subject == "" {
		return short
	}
	return short + ", " + strconv.Quote(r.Subject)
}

func (r ResolveResult) lineText() string {
	if r.Line <= 0 {
		return ""
	}
	s := strconv.Itoa(r.Line)
	if r.EndLine > 0 {
		s += "-" + strconv.Itoa(r.EndLine)
	}
	if r.Side == address.SideOld {
		s += ", old side"
	}
	return s
}
