package ops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/review"
	"github.com/oversire/arbor/internal/scan"
)

// NoteListResult is the output of `note ls`.
type NoteListResult struct{ review.Book }

// NoteResult is the output of `note add` and `note edit`.
type NoteResult struct {
	Revision string      `json:"revision"`
	Note     review.Note `json:"note"`
}

// NoteRemoved is the output of `note rm`.
type NoteRemoved struct {
	Revision string `json:"revision"`
	Removed  string `json:"removed"`
}

// NoteClosed is the output of `note close`. Round is the new round.
type NoteClosed struct {
	Revision string `json:"revision"`
	Round    int    `json:"round"`
	Archived int    `json:"archived"`
}

// reviewer runs the review ops.
type reviewer struct {
	sc    *scan.Service
	notes *review.NoteStore
	home  home.Home
}

// located is a worktree resolved for the notes: its checkout and the name of its repo.
type located struct {
	co   review.Checkout
	wt   scan.Worktree
	repo string
}

// ReviewOps gives the ops of the review notes and the prompt.
func ReviewOps(sc *scan.Service, notes *review.NoteStore, h home.Home) []Op {
	r := &reviewer{sc: sc, notes: notes, home: h}
	worktree := Arg{Name: "worktree", Type: TypeWorktree, Positional: true, Required: true, Help: "worktree id or path"}
	id := Arg{Name: "id", Type: TypeString, Positional: true, Required: true, Help: "note id"}
	ifMatch := Arg{Name: "if_match", Type: TypeString, Help: "the revision that you read, a different one gives a conflict"}
	kinds := make([]string, 0, len(review.Kinds()))
	for _, k := range review.Kinds() {
		kinds = append(kinds, string(k))
	}
	kind := Arg{Name: "kind", Type: TypeString, Enum: kinds, Help: "how much the note matters"}
	text := Arg{Name: "text", Type: TypeText, Help: "the note, or - to read stdin"}
	newText, newKind := text, kind
	newText.Required, newKind.Default = true, "should"
	return []Op{
		{
			Name: "note ls", Summary: "List the review notes of a worktree", Kind: Read, Method: http.MethodGet, Path: "/v1/notes",
			Args: []Arg{worktree, {Name: "archived", Type: TypeBool, Help: "add the closed rounds"}},
			Run:  r.list,
		},
		{
			Name: "note add", Summary: "Add a review note", Kind: Write, Method: http.MethodPost, Path: "/v1/notes/add",
			Args: []Arg{
				worktree, newText, newKind,
				{Name: "target", Type: TypeString, Enum: []string{"line", "file", "symbol", "change"}, Help: "what the note is about, default line with a path and a line, file with a path only, else change"},
				{Name: "path", Type: TypeString, Help: "file path below the worktree"},
				{Name: "line", Type: TypeInt, Help: "first line"},
				{Name: "end_line", Type: TypeInt, Help: "last line, default the first line"},
				{Name: "side", Type: TypeString, Enum: []string{"new", "old"}, Default: "new", Help: "new is the file on disk, old is the file at the merge base"},
				{Name: "symbol", Type: TypeString, Help: "symbol id of a function"},
				ifMatch,
			},
			Run: r.add,
		},
		{
			Name: "note edit", Summary: "Change the kind or the text of a note", Kind: Write, Method: http.MethodPost, Path: "/v1/notes/edit",
			Args: []Arg{worktree, id, text, kind, ifMatch},
			Run:  r.edit,
		},
		{
			Name: "note rm", Summary: "Remove a note", Kind: Write, Method: http.MethodPost, Path: "/v1/notes/rm",
			Args: []Arg{worktree, id, ifMatch},
			Run:  r.remove,
		},
		{
			Name: "note close", Summary: "Close the review round and archive its notes", Kind: Write, Method: http.MethodPost, Path: "/v1/notes/close",
			Args: []Arg{worktree, ifMatch},
			Run:  r.closeRound,
		},
		{
			Name: "prompt", Summary: "Make the prompt for an agent from the notes", Kind: Read, Method: http.MethodGet, Path: "/v1/prompt",
			Args: []Arg{
				worktree,
				{Name: "scope", Type: TypeString, Enum: []string{"worktree", "group"}, Default: "worktree", Help: "one worktree, or all worktrees of its group"},
				{Name: "kind", Type: TypeList, Enum: kinds, Help: "only notes of this kind"},
			},
			Run: r.prompt,
		},
	}
}

// NewCheckoutResolver maps a worktree id to its checkout. The note store uses it for its events source.
func NewCheckoutResolver(sc *scan.Service) func(ctx context.Context, id string) (review.Checkout, error) {
	return func(ctx context.Context, id string) (review.Checkout, error) {
		wt, err := sc.Resolve(ctx, id)
		if err != nil {
			return review.Checkout{}, findErr(err)
		}
		snap, err := sc.Snapshot(ctx, false)
		if err != nil {
			return review.Checkout{}, findErr(err)
		}
		return locate(snap, wt).co, nil
	}
}

// locate makes the checkout of a worktree. The base and the repo name come from its repo.
func locate(snap *scan.Snapshot, wt scan.Worktree) located {
	l := located{wt: wt, co: review.Checkout{ID: wt.ID, Path: wt.Path, Branch: wt.Branch, Main: wt.Main}}
	for _, repo := range snap.Repos {
		if repo.ID == wt.Repo {
			l.co.Base, l.repo = repo.Base, repo.Name
		}
	}
	return l
}

// find resolves a worktree id or path. A worktree with no folder has no notes to read.
func (r *reviewer) find(ctx context.Context, id string) (located, error) {
	wt, err := r.sc.Resolve(ctx, id)
	if err != nil {
		return located{}, findErr(err)
	}
	if wt.Gone {
		return located{}, fmt.Errorf("%w: the folder of worktree %s is gone", ErrNotFound, wt.ID)
	}
	snap, err := r.sc.Snapshot(ctx, false)
	if err != nil {
		return located{}, findErr(err)
	}
	return locate(snap, wt), nil
}

func (r *reviewer) list(ctx context.Context, in Input) (any, error) {
	l, err := r.find(ctx, in.String("worktree"))
	if err != nil {
		return nil, err
	}
	b, err := r.notes.List(ctx, l.co, in.Bool("archived"))
	if err != nil {
		return nil, reviewErr(err)
	}
	return NoteListResult{b}, nil
}

func (r *reviewer) add(ctx context.Context, in Input) (any, error) {
	l, err := r.find(ctx, in.String("worktree"))
	if err != nil {
		return nil, err
	}
	n := review.NewNote{
		Kind: review.Kind(in.String("kind")), Text: in.String("text"), Target: review.Target(in.String("target")),
		Path: in.String("path"), Line: in.Int("line"), EndLine: in.Int("end_line"), Side: in.String("side"), Symbol: in.String("symbol"),
	}
	note, rev, err := r.notes.Add(ctx, l.co, n, in.String("if_match"))
	if err != nil {
		return nil, reviewErr(err)
	}
	return NoteResult{Revision: rev, Note: note}, nil
}

func (r *reviewer) edit(ctx context.Context, in Input) (any, error) {
	l, err := r.find(ctx, in.String("worktree"))
	if err != nil {
		return nil, err
	}
	var ch review.Change
	if in.Has("kind") {
		k := review.Kind(in.String("kind"))
		ch.Kind = &k
	}
	if in.Has("text") {
		t := in.String("text")
		ch.Text = &t
	}
	note, rev, err := r.notes.Edit(ctx, l.co, in.String("id"), ch, in.String("if_match"))
	if err != nil {
		return nil, reviewErr(err)
	}
	return NoteResult{Revision: rev, Note: note}, nil
}

func (r *reviewer) remove(ctx context.Context, in Input) (any, error) {
	l, err := r.find(ctx, in.String("worktree"))
	if err != nil {
		return nil, err
	}
	rev, err := r.notes.Remove(ctx, l.co, in.String("id"), in.String("if_match"))
	if err != nil {
		return nil, reviewErr(err)
	}
	return NoteRemoved{Revision: rev, Removed: in.String("id")}, nil
}

func (r *reviewer) closeRound(ctx context.Context, in Input) (any, error) {
	l, err := r.find(ctx, in.String("worktree"))
	if err != nil {
		return nil, err
	}
	b, archived, err := r.notes.Close(ctx, l.co, in.String("if_match"))
	if err != nil {
		return nil, reviewErr(err)
	}
	return NoteClosed{Revision: b.Revision, Round: b.Round, Archived: archived}, nil
}

func (r *reviewer) prompt(ctx context.Context, in Input) (any, error) {
	cur, err := r.find(ctx, in.String("worktree"))
	if err != nil {
		return nil, err
	}
	req := review.PromptRequest{
		Scope: in.String("scope"), Checkouts: []review.Checkout{cur.co}, Repos: []string{cur.repo}, TemplatePath: r.home.PromptTemplate(),
	}
	for _, k := range in.List("kind") {
		req.Kinds = append(req.Kinds, review.Kind(k))
	}
	if req.Scope == review.ScopeGroup {
		if req, err = r.addGroup(ctx, req, cur); err != nil {
			return nil, err
		}
	}
	p, err := r.notes.Prompt(ctx, req)
	if err != nil {
		return nil, reviewErr(err)
	}
	return p, nil
}

// addGroup adds the other worktrees of the group, if they are not gone. The asked worktree stays first.
func (r *reviewer) addGroup(ctx context.Context, req review.PromptRequest, cur located) (review.PromptRequest, error) {
	if cur.wt.Group == "" {
		return req, fmt.Errorf("%w: the worktree is in no group", ErrValidation)
	}
	_, wts, err := r.sc.Group(ctx, cur.wt.Group)
	if err != nil {
		return req, findErr(err)
	}
	snap, err := r.sc.Snapshot(ctx, false)
	if err != nil {
		return req, findErr(err)
	}
	for _, wt := range wts {
		if wt.Gone || wt.ID == cur.wt.ID {
			continue
		}
		l := locate(snap, wt)
		req.Checkouts = append(req.Checkouts, l.co)
		req.Repos = append(req.Repos, l.repo)
	}
	return req, nil
}

// reviewErr maps the errors of the review service to the errors of ops.
func reviewErr(err error) error {
	switch {
	case errors.Is(err, review.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, review.ErrConflict):
		return fmt.Errorf("%w: %w", ErrConflict, err)
	case errors.Is(err, review.ErrValidation):
		return fmt.Errorf("%w: %w", ErrValidation, err)
	}
	return findErr(err)
}

// Text prints a header and one line for each note.
func (r NoteListResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s revision %s, round %d, %d notes\n", r.Worktree, r.Revision, r.Round, len(r.Notes))
	b.WriteString(table(len(r.Notes), func(i int) []string { return noteRow(r.Notes[i]) }))
	for _, round := range r.Rounds {
		fmt.Fprintf(&b, "\nround %d, closed %s\n", round.Round, round.ClosedAt.Format("2006-01-02 15:04"))
		b.WriteString(table(len(round.Notes), func(i int) []string { return noteRow(round.Notes[i]) }))
	}
	return b.String()
}

// Text prints one line about the note.
func (r NoteResult) Text() string {
	return strings.Join(noteRow(r.Note), " ") + "\nrevision " + r.Revision
}

// Text prints the id of the note that is gone.
func (r NoteRemoved) Text() string {
	return "removed " + r.Removed + "\nrevision " + r.Revision
}

// Text prints the new round and the count of archived notes.
func (r NoteClosed) Text() string {
	return fmt.Sprintf("archived %d notes, now round %d\nrevision %s", r.Archived, r.Round, r.Revision)
}

// noteRow gives the columns of a note: id, kind, place and the first line of the text.
func noteRow(n review.Note) []string {
	place := n.Path
	switch {
	case n.Outdated:
		place += ":" + fmt.Sprint(n.Line) + " (outdated)"
	case n.CurrentLine > 0:
		place += ":" + fmt.Sprint(n.CurrentLine)
	case n.Line > 0:
		place += ":" + fmt.Sprint(n.Line)
	case n.Path == "":
		place = "(whole change)"
	}
	if n.Symbol != "" {
		place += " " + n.Symbol
	}
	first, _, _ := strings.Cut(strings.TrimSpace(n.Text), "\n")
	return []string{n.ID, string(n.Kind), place, first}
}
