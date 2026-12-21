package ops

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/oversire/arbor/internal/changes"
)

// ChangesOps gives the op that lists the changes of all worktrees below a folder.
func ChangesOps(cs *changes.Service) []Op {
	return []Op{
		{
			Name: "changes", Summary: "Show the changes of all worktrees in a folder", Kind: Read, Method: http.MethodGet, Path: "/v1/changes",
			Scope: ScopeWorkspace,
			Args: []Arg{
				{Name: "path", Type: TypePath, Positional: true, Help: "folder, default the root folder"},
				{Name: "part", Type: TypeList, Help: "only the worktrees in this folder below PATH. Give it again for more parts"},
				{Name: "base", Type: TypeString, Help: "checkout (the branch of the main checkout of each repo) or a ref. Default: the base of each repo"},
			},
			Run: func(ctx context.Context, in Input) (any, error) {
				res, err := cs.List(ctx, changes.Query{Folder: in.String("path"), Parts: in.List("part"), Base: in.String("base")})
				if err != nil {
					return nil, findErr(err)
				}
				return ChangesResult{Result: res}, nil
			},
		},
	}
}

// ChangesResult is the output of `changes`.
type ChangesResult struct {
	changes.Result
}

// Text prints the parts, the repos, the files, the missing parts and the total.
func (r ChangesResult) Text() string {
	var b strings.Builder
	repos := 0
	for _, p := range r.Parts {
		repos += len(p.Repos)
		fmt.Fprintf(&b, "%s  %s  %d repos  %d files  +%d -%d\n", p.ID, p.Key, len(p.Repos), p.Stats.Files, p.Stats.Additions, p.Stats.Deletions)
		for _, repo := range p.Repos {
			branch := repo.Branch
			if branch == "" && repo.Detached {
				branch = "(detached " + short(repo.Head) + ")"
			}
			line := "  " + repo.Name + "  " + branch + "  base " + repo.Base.Ref
			if repo.Error != "" {
				line += "  error: " + repo.Error
			} else {
				if repo.Ahead != 0 {
					line += fmt.Sprintf("  %d ahead", repo.Ahead)
				}
				if repo.Behind != 0 {
					line += fmt.Sprintf("  %d behind", repo.Behind)
				}
				if repo.Dirty {
					line += "  dirty"
				}
				if repo.Stats.Files != 0 {
					line += fmt.Sprintf("  %d files  +%d -%d", repo.Stats.Files, repo.Stats.Additions, repo.Stats.Deletions)
				}
			}
			b.WriteString(strings.TrimRight(line, " ") + "\n")
			if repo.Note != "" {
				b.WriteString("  " + repo.Note + "\n")
			}
			for _, f := range repo.Files {
				fmt.Fprintf(&b, "    %s %s  +%d -%d\n", changeLetter(f.Status), f.Path, f.Additions, f.Deletions)
			}
		}
	}
	for _, part := range r.Missing {
		fmt.Fprintf(&b, "missing  %s\n", part)
	}
	fmt.Fprintf(&b, "total  %d repos  %d files  +%d -%d\n", repos, r.Stats.Files, r.Stats.Additions, r.Stats.Deletions)
	return b.String()
}

func changeLetter(status string) string {
	switch status {
	case "added":
		return "A"
	case "modified":
		return "M"
	case "deleted":
		return "D"
	case "renamed":
		return "R"
	case "copied":
		return "C"
	case "type_changed":
		return "T"
	case "untracked":
		return "?"
	}
	return "?"
}
