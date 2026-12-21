package ops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/internal/address"
	"github.com/oversire/arbor/internal/changes"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/scan"
)

// RepoList is the output of `repo ls`.
type RepoList struct {
	Root     string      `json:"root"`
	RootKind string      `json:"root_kind"`
	Repos    []scan.Repo `json:"repos"`
}

// WorktreeList is the output of `worktree ls`.
type WorktreeList struct {
	Root      string          `json:"root"`
	RootKind  string          `json:"root_kind"`
	ScannedAt time.Time       `json:"scanned_at"`
	Repos     []scan.Repo     `json:"repos"`
	Groups    []scan.Group    `json:"groups"`
	Worktrees []scan.Worktree `json:"worktrees"`
}

// BranchList is the output of `branch ls`.
type BranchList struct {
	Branches []scan.Branch `json:"branches"`
}

// TreeResult is the output of `tree`. Worktree is "" for a folder that is not in a checkout.
type TreeResult struct {
	Worktree string `json:"worktree"`
	files.Tree
}

// FileListResult is the output of `file ls`.
type FileListResult struct {
	Worktree string `json:"worktree"`
	files.FileList
}

// FileResult is the output of `file read`.
type FileResult struct {
	Worktree string `json:"worktree"`
	files.File
}

// DiffResult is the output of `diff`.
type DiffResult struct {
	Worktree string `json:"worktree"`
	files.Diff
}

// StatusResult is the output of `status`.
type StatusResult struct {
	Worktree string `json:"worktree"`
	files.Status
}

// CommitResult is the output of `commit show`.
type CommitResult struct {
	Worktree string `json:"worktree"`
	files.CommitDetail
	Files []files.FileDiff `json:"files"`
	Stats files.DiffStats  `json:"stats"`
}

// finder runs the ops that find and read repos, worktrees and files.
type finder struct {
	sc  *scan.Service
	fs  *files.Service
	log *slog.Logger
}

// target is a worktree resolved for a read: the checkout, and the base of its repo.
type target struct {
	wt       scan.Worktree
	checkout files.Checkout
	base     string
	snap     *scan.Snapshot
}

// FindOps gives the ops that find repos, worktrees and branches, and read trees, files, diffs and status.
func FindOps(sc *scan.Service, fs *files.Service) []Op {
	f := &finder{sc: sc, fs: fs, log: slog.Default().With("source", "ops")}
	fresh := Arg{Name: "fresh", Type: TypeBool, Help: "scan again, do not use the cache"}
	ops := []Op{
		{
			Name: "repo ls", Summary: "List the repos under the root", Kind: Read, Method: http.MethodGet, Path: "/v1/repos",
			Args: []Arg{fresh},
			Run: func(ctx context.Context, in Input) (any, error) {
				snap, err := sc.Snapshot(ctx, in.Bool("fresh"))
				if err != nil {
					return nil, findErr(err)
				}
				return RepoList{Root: snap.Root, RootKind: snap.RootKind, Repos: snap.Repos}, nil
			},
		},
		{
			Name: "worktree ls", Summary: "List the worktrees and groups under the root", Kind: Read, Method: http.MethodGet, Path: "/v1/worktrees",
			Args: []Arg{fresh, {Name: "status", Type: TypeBool, Help: "add the status of each worktree"}, {Name: "repo", Type: TypeString, Help: "only the worktrees of this repo id"}},
			Run: func(ctx context.Context, in Input) (any, error) {
				snap, err := sc.Snapshot(ctx, in.Bool("fresh"))
				if err != nil {
					return nil, findErr(err)
				}
				list, err := worktreeList(snap, in.String("repo"))
				if err == nil && in.Bool("status") {
					f.addStatus(ctx, &list)
				}
				return list, err
			},
		},
		{
			Name: "branch ls", Summary: "List the branches of a repo", Kind: Read, Method: http.MethodGet, Path: "/v1/branches",
			Args: []Arg{
				{Name: "repo", Type: TypeWorktree, Positional: true, Help: "repo id or one of its worktrees, default all repos"},
				{Name: "remote", Type: TypeBool, Help: "add the remote branches"},
			},
			Run: func(ctx context.Context, in Input) (any, error) {
				branches, err := sc.Branches(ctx, in.String("repo"), in.Bool("remote"))
				if err != nil {
					return nil, findErr(err)
				}
				return BranchList{Branches: nonNil(branches)}, nil
			},
		},
	}
	return append(ops, f.readOps()...)
}

// readOps gives the ops that read the trees, the files, the diffs and the status of a worktree.
func (f *finder) readOps() []Op {
	worktree := Arg{Name: "worktree", Type: TypeWorktree, Positional: true, Required: true, Help: "worktree id or path"}
	ref := Arg{Name: "ref", Type: TypeString, Help: "read this ref, not the working tree"}
	base := Arg{Name: "base", Type: TypeString, Help: "base ref, default the base of the repo"}
	diffBase := Arg{Name: "base", Type: TypeString, Help: "base ref, or checkout: the branch of the main checkout of the repo. Default the base of the repo"}
	return []Op{
		{
			Name: "tree", Summary: "List one folder, with the change marks", Kind: Read, Method: http.MethodGet, Path: "/v1/tree",
			Args: []Arg{
				{Name: "worktree", Type: TypeWorktree, Positional: true, Help: "worktree id or path, default the root folder"},
				{Name: "path", Type: TypeString, Help: "folder below the worktree, default the top"},
				ref, base,
				{Name: "changed_only", Type: TypeBool, Help: "keep only the changed entries"},
			},
			Run: f.tree,
		},
		{
			Name: "file ls", Summary: "List the files of a worktree", Kind: Read, Method: http.MethodGet, Path: "/v1/files",
			Args: []Arg{worktree, ref},
			Run:  f.fileList,
		},
		{
			Name: "file read", Summary: "Read one file of a worktree or the root folder", Kind: Read, Method: http.MethodGet, Path: "/v1/file",
			Args: []Arg{
				{Name: "worktree", Type: TypeWorktree, Positional: true, Help: "worktree id or path, default the root folder"},
				{Name: "path", Type: TypeString, Positional: true, Required: true, Help: "file path below the worktree or the root folder"},
				ref,
			},
			Run: f.fileRead,
		},
		{
			Name: "diff", Summary: "Show the diff of a worktree against its base", Kind: Read, Method: http.MethodGet, Path: "/v1/diff",
			Args: []Arg{
				worktree,
				{Name: "path", Type: TypeString, Help: "only this file or folder"},
				diffBase,
				{Name: "mode", Type: TypeString, Default: files.ModeAll, Enum: []string{files.ModeAll, files.ModeCommits, files.ModeUncommitted, files.ModeCommit}, Help: "what to compare"},
				{Name: "commit", Type: TypeString, Help: "the commit for the mode commit"},
				{Name: "ref", Type: TypeString, Help: "compare the base with this ref, not the working tree (mode all)"},
				{Name: "context", Type: TypeInt, Default: "3", Help: "context lines around a change"},
				{Name: "ignore_whitespace", Type: TypeBool, Help: "ignore changes of white space"},
				{Name: "stat", Type: TypeBool, Help: "give the files and the counts, no hunks"},
			},
			Run: f.diff,
		},
		{
			Name: "status", Summary: "Show the branch, the counts and the base of a worktree", Kind: Read, Method: http.MethodGet, Path: "/v1/status",
			Args: []Arg{worktree, base},
			Run:  f.status,
		},
		{
			Name: "commit show", Summary: "Show one commit: the header and the changed files", Kind: Read, Scope: ScopeWorkspace,
			Method: http.MethodGet, Path: "/v1/commit",
			Args: []Arg{
				worktree,
				{Name: "rev", Type: TypeString, Positional: true, Required: true, Help: "commit, branch or tag"},
				{Name: "path", Type: TypeString, Help: "only this file or folder"},
			},
			Run: f.commitShow,
		},
	}
}

// target resolves a worktree id or path. A worktree with no folder cannot be read.
func (f *finder) target(ctx context.Context, id, ref string) (target, error) {
	wt, err := f.sc.Resolve(ctx, id)
	if err != nil {
		return target{}, findErr(err)
	}
	if wt.Gone {
		return target{}, fmt.Errorf("%w: the folder of worktree %s is gone", ErrNotFound, wt.ID)
	}
	snap, err := f.sc.Snapshot(ctx, false)
	if err != nil {
		return target{}, findErr(err)
	}
	t := target{wt: wt, checkout: files.Checkout{Dir: wt.Path, Ref: ref, Main: wt.Main}, snap: snap}
	for _, r := range snap.Repos {
		if r.ID == wt.Repo {
			t.base = r.Base
		}
	}
	return t, nil
}

func (f *finder) tree(ctx context.Context, in Input) (any, error) {
	q := files.TreeQuery{Path: in.String("path"), Base: in.String("base"), ChangedOnly: in.Bool("changed_only")}
	if !in.Has("worktree") || in.String("worktree") == "" {
		return f.plainTree(ctx, in, q)
	}
	t, err := f.target(ctx, in.String("worktree"), in.String("ref"))
	if err != nil {
		return nil, err
	}
	q.Base = cmp.Or(q.Base, t.base)
	tree, err := f.fs.Tree(ctx, t.checkout, q)
	if err != nil {
		return nil, findErr(err)
	}
	return TreeResult{Worktree: t.wt.ID, Tree: tree}, nil
}

// plainTree lists a folder of the root. A repo or a worktree entry gets its worktree id.
func (f *finder) plainTree(ctx context.Context, in Input, q files.TreeQuery) (any, error) {
	if in.String("ref") != "" || in.String("base") != "" {
		return nil, fmt.Errorf("%w: ref and base need a worktree", ErrValidation)
	}
	snap, err := f.sc.Snapshot(ctx, false)
	if err != nil {
		return nil, findErr(err)
	}
	q.Plain = true
	tree, err := f.fs.Tree(ctx, files.Checkout{Dir: snap.Root}, q)
	if err != nil {
		return nil, findErr(err)
	}
	ids := make(map[string]string, len(snap.Worktrees))
	for _, wt := range snap.Worktrees {
		ids[wt.Path] = wt.ID
	}
	for i, e := range tree.Entries {
		if e.Kind == files.KindRepo || e.Kind == files.KindWorktree {
			tree.Entries[i].Worktree = ids[filepath.Join(snap.Root, filepath.FromSlash(e.Path))]
		}
	}
	return TreeResult{Tree: tree}, nil
}

func (f *finder) fileList(ctx context.Context, in Input) (any, error) {
	t, err := f.target(ctx, in.String("worktree"), in.String("ref"))
	if err != nil {
		return nil, err
	}
	list, err := f.fs.List(ctx, t.checkout)
	if err != nil {
		return nil, findErr(err)
	}
	return FileListResult{Worktree: t.wt.ID, FileList: list}, nil
}

func (f *finder) fileRead(ctx context.Context, in Input) (any, error) {
	if !in.Has("worktree") || in.String("worktree") == "" {
		return f.plainRead(ctx, in)
	}
	t, err := f.target(ctx, in.String("worktree"), in.String("ref"))
	if err != nil {
		return nil, err
	}
	file, err := f.fs.Read(ctx, t.checkout, in.String("path"))
	if err != nil {
		return nil, findErr(err)
	}
	return FileResult{Worktree: t.wt.ID, File: file}, nil
}

// plainRead reads one file below the root folder, outside a worktree.
func (f *finder) plainRead(ctx context.Context, in Input) (any, error) {
	if in.String("ref") != "" {
		return nil, fmt.Errorf("%w: ref needs a worktree", ErrValidation)
	}
	snap, err := f.sc.Snapshot(ctx, false)
	if err != nil {
		return nil, findErr(err)
	}
	file, err := f.fs.Read(ctx, files.Checkout{Dir: snap.Root, Main: true}, in.String("path"))
	if err != nil {
		return nil, findErr(err)
	}
	return FileResult{File: file}, nil
}

func (f *finder) diff(ctx context.Context, in Input) (any, error) {
	t, err := f.target(ctx, in.String("worktree"), in.String("ref"))
	if err != nil {
		return nil, err
	}
	q := files.DiffQuery{
		Base: in.String("base"), Mode: in.String("mode"), Commit: in.String("commit"), Path: in.String("path"),
		Context: in.Int("context"), IgnoreWhitespace: in.Bool("ignore_whitespace"), Stat: in.Bool("stat"),
	}
	if q.Base == scan.BaseCheckout {
		q.Base, _ = t.snap.BaseFor(t.wt.Repo, scan.BaseCheckout)
	}
	d, err := f.fs.Diff(ctx, t.checkout, q, t.base)
	if err != nil {
		return nil, findErr(err)
	}
	return DiffResult{Worktree: t.wt.ID, Diff: d}, nil
}

func (f *finder) commitShow(ctx context.Context, in Input) (any, error) {
	t, err := f.target(ctx, in.String("worktree"), "")
	if err != nil {
		return nil, err
	}
	detail, err := f.fs.Commit(ctx, t.checkout, in.String("rev"))
	if err != nil {
		return nil, findErr(err)
	}
	q := files.DiffQuery{Mode: files.ModeCommit, Commit: detail.SHA, Path: in.String("path"), Stat: true}
	d, err := f.fs.Diff(ctx, t.checkout, q, t.base)
	if err != nil {
		return nil, findErr(err)
	}
	return CommitResult{Worktree: t.wt.ID, CommitDetail: detail, Files: nonNil(d.Files), Stats: d.Stats}, nil
}

func (f *finder) status(ctx context.Context, in Input) (any, error) {
	t, err := f.target(ctx, in.String("worktree"), "")
	if err != nil {
		return nil, err
	}
	st, err := f.fs.Status(ctx, t.checkout, in.String("base"), t.base)
	if err != nil {
		return nil, findErr(err)
	}
	return StatusResult{Worktree: t.wt.ID, Status: st}, nil
}

// addStatus fills the status of each worktree that is not gone. A worktree that fails keeps no status.
func (f *finder) addStatus(ctx context.Context, list *WorktreeList) {
	bases := make(map[string]string, len(list.Repos))
	for _, r := range list.Repos {
		bases[r.ID] = r.Base
	}
	list.Worktrees = slices.Clone(list.Worktrees) // the snapshot is shared
	var wg sync.WaitGroup
	for i := range list.Worktrees {
		wt := &list.Worktrees[i]
		if wt.Gone {
			continue
		}
		wg.Go(func() {
			st, err := f.fs.Status(ctx, files.Checkout{Dir: wt.Path, Main: wt.Main}, "", bases[wt.Repo])
			if err != nil {
				f.log.Warn("status failed", "worktree", wt.ID, "err", err)
				return
			}
			wt.Status = &st
		})
	}
	wg.Wait()
}

// worktreeList makes the output of `worktree ls`. repo "" keeps all repos.
func worktreeList(snap *scan.Snapshot, repo string) (WorktreeList, error) {
	out := WorktreeList{
		Root: snap.Root, RootKind: snap.RootKind, ScannedAt: snap.ScannedAt,
		Repos: nonNil(snap.Repos), Groups: nonNil(snap.Groups), Worktrees: nonNil(snap.Worktrees),
	}
	if repo == "" {
		return out, nil
	}
	out.Repos, out.Worktrees, out.Groups = nil, nil, nil
	for _, r := range snap.Repos {
		if r.ID == repo {
			out.Repos = append(out.Repos, r)
		}
	}
	if len(out.Repos) == 0 {
		return out, fmt.Errorf("%w: repo %q", ErrNotFound, repo)
	}
	keep := map[string]bool{}
	for _, wt := range snap.Worktrees {
		if wt.Repo == repo {
			out.Worktrees = append(out.Worktrees, wt)
			keep[wt.ID] = true
		}
	}
	for _, g := range snap.Groups {
		for _, id := range g.Worktrees {
			if keep[id] {
				out.Groups = append(out.Groups, g)
				break
			}
		}
	}
	out.Groups, out.Worktrees = nonNil(out.Groups), nonNil(out.Worktrees)
	return out, nil
}

// findErr maps the errors of the find, file and code map services to the errors of ops.
func findErr(err error) error {
	var addrErr *address.Error
	if errors.As(err, &addrErr) {
		if errors.Is(addrErr.Kind, address.ErrBadAddress) {
			return Fail(ErrValidation, "%s", addrErr.Msg)
		}
		return Fail(ErrNotFound, "%s", addrErr.Msg)
	}
	switch {
	case errors.Is(err, scan.ErrNotFound), errors.Is(err, files.ErrNotFound), errors.Is(err, git.ErrUnknownRev), errors.Is(err, codemap.ErrNotFound), errors.Is(err, changes.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, files.ErrConflict):
		return fmt.Errorf("%w: %w", ErrConflict, err)
	case errors.Is(err, files.ErrBadPath), errors.Is(err, files.ErrBadQuery), errors.Is(err, files.ErrReadOnly),
		errors.Is(err, codemap.ErrInvalid), errors.Is(err, home.ErrUnknownKey), errors.Is(err, home.ErrBadValue), errors.Is(err, changes.ErrBadQuery):
		return fmt.Errorf("%w: %w", ErrValidation, err)
	}
	return err
}

// nonNil gives an empty slice for nil, so that the JSON has [] and not null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Text prints one line for each repo.
func (l RepoList) Text() string {
	return table(len(l.Repos), func(i int) []string {
		r := l.Repos[i]
		return []string{r.ID, r.Base, fmt.Sprintf("%d worktrees", r.Worktrees)}
	})
}

// Text prints one line for each worktree.
func (l WorktreeList) Text() string {
	return table(len(l.Worktrees), func(i int) []string {
		wt := l.Worktrees[i]
		branch := wt.Branch
		if wt.Detached {
			branch = "(detached)"
		}
		var flags []string
		for _, f := range []struct {
			on   bool
			name string
		}{{wt.Locked, "locked"}, {wt.Prunable, "prunable"}, {wt.Gone, "gone"}, {!wt.Inside, "outside"}} {
			if f.on {
				flags = append(flags, f.name)
			}
		}
		row := []string{wt.ID, branch, strings.Join(flags, ",")}
		if st := wt.Status; st != nil {
			row = append(row, st.Text())
		}
		return row
	})
}

// Text prints one line for each entry: the mark, the path and the flags.
func (r TreeResult) Text() string {
	return table(len(r.Entries), func(i int) []string {
		e := r.Entries[i]
		mark, name, flags := e.Status, e.Path, []string{}
		if e.Changed > 0 {
			mark = fmt.Sprintf("~%d", e.Changed)
		}
		switch e.Kind {
		case files.KindFile:
		case files.KindSymlink:
			flags = append(flags, e.Kind)
		case files.KindDir:
			name += "/"
		default:
			name += "/"
			flags = append(flags, e.Kind)
		}
		if e.Ignored {
			flags = append(flags, "ignored")
		}
		return []string{mark, name, strings.Join(flags, ",")}
	})
}

// Text prints one path for each line.
func (r FileListResult) Text() string {
	text := strings.Join(r.Files, "\n")
	if r.Truncated {
		text += "\n(the list is cut)"
	}
	return text
}

// Text prints the content of the file. A binary or a large file gives one line about it.
func (r FileResult) Text() string {
	switch {
	case r.Binary:
		return fmt.Sprintf("(binary file, %d bytes)", r.Size)
	case r.TooLarge:
		return fmt.Sprintf("(file too large, %d bytes)", r.Size)
	}
	return r.File.Text
}

// Text prints the diff in the unified form, with a summary line first.
func (r DiffResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s..%s, %d files, +%d -%d\n", r.Mode, short(r.From), short(r.To), r.Stats.Files, r.Stats.Additions, r.Stats.Deletions)
	for _, f := range r.Files {
		fmt.Fprintf(&b, "\n%s %s +%d -%d", f.Status, f.Path, f.Additions, f.Deletions)
		if f.OldPath != "" {
			fmt.Fprintf(&b, " (from %s)", f.OldPath)
		}
		switch {
		case f.Binary:
			b.WriteString(" (binary)")
		case f.Truncated:
			b.WriteString(" (cut: too many lines)")
		case f.Generated:
			b.WriteString(" (generated)")
		}
		b.WriteString("\n")
		for _, h := range f.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@ %s\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines, h.Section)
			for _, l := range h.Lines {
				b.WriteString(map[string]string{"add": "+", "del": "-", "context": " "}[l.Kind] + l.Text + "\n")
			}
		}
	}
	return b.String()
}

// Text prints the commit in the form of git show --stat, with a line for each file.
func (r CommitResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "commit %s\n", r.SHA)
	fmt.Fprintf(&b, "Author: %s <%s>\n", r.Author, r.AuthorEmail)
	fmt.Fprintf(&b, "Date:   %s\n", r.AuthoredAt.Format(time.RFC3339))
	b.WriteString("\n    " + r.Subject + "\n")
	if r.Body != "" {
		for line := range strings.SplitSeq(r.Body, "\n") {
			b.WriteString("    " + line + "\n")
		}
	}
	b.WriteString("\n")
	for _, f := range r.Files {
		fmt.Fprintf(&b, "%s %s +%d -%d\n", statusLetterOf(f.Status), f.Path, f.Additions, f.Deletions)
	}
	fmt.Fprintf(&b, "%d files, +%d -%d\n", r.Stats.Files, r.Stats.Additions, r.Stats.Deletions)
	return b.String()
}

// statusLetterOf gives the letter of a file status.
func statusLetterOf(status string) string {
	switch status {
	case "added":
		return "A"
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
	return "M"
}

// Text prints the status in one block of lines.
func (r StatusResult) Text() string {
	return r.Status.Text() + "\nbase " + r.Base.Ref + " (" + short(r.Base.MergeBase) + ")"
}

// Text prints one line for each branch.
func (l BranchList) Text() string {
	return table(len(l.Branches), func(i int) []string {
		b := l.Branches[i]
		return []string{b.Repo, b.Name, fmt.Sprintf("+%d -%d", b.Ahead, b.Behind), b.Worktree}
	})
}

// short cuts a sha to 8 characters.
func short(sha string) string {
	return sha[:min(len(sha), 8)]
}

// table prints n rows as aligned columns.
func table(n int, row func(i int) []string) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	for i := range n {
		fmt.Fprintln(w, strings.TrimRight(strings.Join(row(i), "\t"), "\t "))
	}
	w.Flush() //nolint:errcheck // a strings.Builder never fails
	return b.String()
}
