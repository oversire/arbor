package review

import (
	"bytes"
	"context"
	_ "embed" // the default template
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/template"
)

// PromptNote is one note in the template data. Code is one line. An outdated note keeps its stored lines.
type PromptNote struct {
	Kind     string
	Text     string
	Code     string
	Symbol   string
	Line     int
	EndLine  int
	Outdated bool
}

// PromptFile holds the notes of one file. Path is "" for the notes of the whole change.
type PromptFile struct {
	Label string
	Path  string
	Notes []PromptNote
}

// PromptWorktree holds the notes of one worktree.
type PromptWorktree struct {
	ID     string
	Repo   string
	Path   string
	Label  string
	Branch string
	Base   string
	Files  []PromptFile
}

// PromptData is the data of the template. The keys are a contract: users edit prompt.md.
type PromptData struct {
	Scope     string
	Branch    string
	Worktrees []PromptWorktree
}

// PromptRequest asks for a prompt. Repos has the repo name of each checkout. Kinds is a filter, empty means all.
type PromptRequest struct {
	Scope        string
	Checkouts    []Checkout
	Repos        []string
	Kinds        []Kind
	TemplatePath string
}

// Prompt is the text for an agent.
type Prompt struct {
	Scope     string   `json:"scope"`
	Worktrees []string `json:"worktrees"`
	Count     int      `json:"notes"`
	Body      string   `json:"text"`
}

// ScopeGroup is the scope of a prompt for all worktrees of a group.
const ScopeGroup = "group"

//go:embed prompt.md
var defaultPrompt string

// Text gives the prompt text, for the CLI.
func (p Prompt) Text() string { return p.Body }

// Prompt reads the notes of the checkouts and renders them with the template.
// It reads the template file on each call, so an edit works with no restart.
func (s *NoteStore) Prompt(ctx context.Context, req PromptRequest) (Prompt, error) {
	if len(req.Checkouts) == 0 || len(req.Repos) != len(req.Checkouts) {
		return Prompt{}, fmt.Errorf("%w: a prompt needs a repo name for each worktree", ErrValidation)
	}
	data := PromptData{Scope: req.Scope, Branch: req.Checkouts[0].Branch}
	out := Prompt{Scope: req.Scope, Worktrees: []string{}}
	for i, c := range req.Checkouts {
		b, err := s.List(ctx, c, false)
		if err != nil {
			return Prompt{}, err
		}
		notes := slices.DeleteFunc(b.Notes, func(n Note) bool {
			return len(req.Kinds) > 0 && !slices.Contains(req.Kinds, n.Kind)
		})
		if len(notes) == 0 {
			continue
		}
		out.Count += len(notes)
		out.Worktrees = append(out.Worktrees, c.ID)
		data.Worktrees = append(data.Worktrees, newPromptWorktree(c, req.Repos[i], req.Scope == ScopeGroup, notes))
	}
	tpl, err := s.template(req.TemplatePath)
	if err != nil {
		return Prompt{}, err
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		return Prompt{}, fmt.Errorf("%w: template %s: %w", ErrValidation, templateName(req.TemplatePath), err)
	}
	out.Body = buf.String()
	return out, nil
}

// template parses the template file, or the default when the file is not there.
func (s *NoteStore) template(path string) (*template.Template, error) {
	text, name := defaultPrompt, "the default template"
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			text, name = string(data), path
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
	}
	tpl, err := template.New("prompt").Parse(text)
	if err != nil {
		return nil, fmt.Errorf("%w: template %s: %w", ErrValidation, name, err)
	}
	return tpl, nil
}

// newPromptWorktree groups notes by file. The notes sort by path, line and kind.
func newPromptWorktree(c Checkout, repo string, group bool, notes []Note) PromptWorktree {
	w := PromptWorktree{ID: c.ID, Repo: repo, Path: c.Path, Label: repo, Branch: c.Branch, Base: c.Base}
	if c.Branch != "" {
		w.Label = repo + " @ " + c.Branch
	}
	pn := make([]PromptNote, len(notes))
	order := make([]int, len(notes))
	for i, n := range notes {
		order[i] = i
		pn[i] = promptNote(n)
	}
	slices.SortStableFunc(order, func(a, b int) int {
		x, y := notes[a], notes[b]
		return cmpAll(strings.Compare(x.Path, y.Path), pn[a].Line-pn[b].Line, x.Kind.rank()-y.Kind.rank())
	})
	for _, i := range order {
		path := notes[i].Path
		if len(w.Files) == 0 || w.Files[len(w.Files)-1].Path != path {
			w.Files = append(w.Files, PromptFile{Path: path, Label: fileLabel(repo, path, group)})
		}
		f := &w.Files[len(w.Files)-1]
		f.Notes = append(f.Notes, pn[i])
	}
	return w
}

func promptNote(n Note) PromptNote {
	p := PromptNote{Kind: string(n.Kind), Text: strings.ReplaceAll(strings.TrimSpace(n.Text), "\n", "\n  "), Symbol: n.Symbol, Outdated: n.Outdated, Line: n.CurrentLine, EndLine: n.CurrentEndLine}
	if n.Outdated {
		p.Line, p.EndLine = n.Line, n.EndLine
	}
	fields := strings.Split(n.Code, "\n")
	for i, l := range fields {
		fields[i] = strings.TrimSpace(l)
	}
	p.Code = strings.TrimSpace(strings.Join(fields, " "))
	return p
}

func fileLabel(repo, path string, group bool) string {
	switch {
	case path == "" && group:
		return "The whole change (" + repo + ")"
	case path == "":
		return "The whole change"
	case group:
		return repo + "/" + path
	}
	return path
}

func templateName(path string) string {
	if path == "" {
		return "the default template"
	}
	return path
}

// cmpAll gives the first result that is not 0.
func cmpAll(results ...int) int {
	for _, r := range results {
		if r != 0 {
			return r
		}
	}
	return 0
}
