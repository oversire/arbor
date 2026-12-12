package ops

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/scan"
)

// publisher sends change hints to the clients. *events.Hub is one.
type publisher interface{ Publish(events.Event) }

// MapIndexResult is the output of `map index`. Path is "" for an index of a changed worktree: it has no file.
type MapIndexResult struct {
	Worktree string `json:"worktree"`
	Kind     string `json:"kind"`
	Commit   string `json:"commit"`
	Base     string `json:"base"`
	Path     string `json:"path"`
	Built    bool   `json:"built"`
	Files    int    `json:"files"`
	Symbols  int    `json:"symbols"`
	Calls    int    `json:"calls"`
	Errors   int    `json:"errors"`
	TookMS   int64  `json:"took_ms"`
}

// MapShowResult is the output of `map show`. Stale is true when the last index serves while a new build runs.
// A map.indexed event follows when the build ends. The read ops below have the same Stale field.
type MapShowResult struct {
	*codemap.Show
	Stale bool `json:"stale,omitempty"`
}

// MapOutlineResult is the output of `map outline`.
type MapOutlineResult struct {
	Worktree string `json:"worktree"`
	*codemap.Outline
	Stale bool `json:"stale,omitempty"`
}

// MapMarksResult is the output of `map marks`.
type MapMarksResult struct {
	*codemap.Marks
	Stale bool `json:"stale,omitempty"`
}

// MapImpactResult is the output of `map impact`.
type MapImpactResult struct {
	Worktree string `json:"worktree"`
	*codemap.Impact
	Stale bool `json:"stale,omitempty"`
}

// mapper runs the code map ops.
type mapper struct {
	maps *codemap.Store
	f    *finder
	pub  publisher
}

// MapOps gives the ops of the code map. A read op builds the index when its file is missing.
func MapOps(maps *codemap.Store, sc *scan.Service, fs *files.Service, pub publisher) []Op {
	m := &mapper{maps: maps, f: &finder{sc: sc, fs: fs, log: slog.Default().With("source", "ops")}, pub: pub}
	worktree := Arg{Name: "worktree", Type: TypeWorktree, Positional: true, Required: true, Help: "worktree id or path"}
	base := Arg{Name: "base", Type: TypeString, Help: "base ref, default the base of the repo"}
	return []Op{
		{
			Name: "map index", Summary: "Build the code map index of a worktree or a commit", Kind: Write, Method: http.MethodPost, Path: "/v1/map/index",
			Args: []Arg{
				worktree, base,
				{Name: "commit", Type: TypeString, Help: "index this commit and write its file, not the worktree"},
				{Name: "force", Type: TypeBool, Help: "build the index file again, also when it exists"},
			},
			Run: m.index,
		},
		{
			Name: "map show", Summary: "Show the sections of a worktree with the change counts", Kind: Read, Method: http.MethodGet, Path: "/v1/map",
			Args: []Arg{worktree, base, {Name: "file", Type: TypeString, Help: "add the symbols of this file"}},
			Run:  m.show,
		},
		{
			Name: "map outline", Summary: "Show the call tree of a symbol, a file, a section or the entry points, with the cost of each call", Kind: Read, Method: http.MethodGet, Path: "/v1/map/outline",
			Args: []Arg{
				worktree, base,
				{Name: "symbol", Type: TypeString, Help: "symbol id, for example events#Retention.Run"},
				{Name: "file", Type: TypeString, Help: "file path: the entry functions of the file"},
				{Name: "section", Type: TypeString, Help: "section id: the entry functions of the section"},
				{Name: "entries", Type: TypeString, Help: "section id: the entry points (routes, main, pages, exposures) in it; . is all"},
				{Name: "depth", Type: TypeInt, Default: "2", Help: "levels of the tree, 1 to 6"},
			},
			Run: m.outline,
		},
		{
			Name: "map impact", Summary: "Show the symbols, files and sections that the changes touch", Kind: Read, Method: http.MethodGet, Path: "/v1/map/impact",
			Args: []Arg{worktree, base},
			Run:  m.impact,
		},
		{
			Name: "map marks", Summary: "Show the marks of costly code: I/O, loops, waits, concurrency and CPU", Kind: Read, Method: http.MethodGet, Path: "/v1/map/marks",
			Args: []Arg{
				worktree, base,
				{Name: "section", Type: TypeString, Help: "section id, default the root"},
				{Name: "file", Type: TypeString, Help: "file path: the marks of its functions"},
			},
			Run: m.marks,
		},
	}
}

// view resolves the worktree and its base, and gives the worktree index.
// With stale set, it can give the last index while a new build runs. Else it waits for the build.
func (m *mapper) view(ctx context.Context, in Input, stale bool) (scan.Worktree, *codemap.WorktreeIndex, error) {
	wt, _, wi, err := m.viewBase(ctx, in, stale)
	return wt, wi, err
}

// viewBase is view, and it also gives the resolved base.
func (m *mapper) viewBase(ctx context.Context, in Input, stale bool) (scan.Worktree, files.Base, *codemap.WorktreeIndex, error) {
	t, err := m.f.target(ctx, in.String("worktree"), "")
	if err != nil {
		return scan.Worktree{}, files.Base{}, nil, err
	}
	b, err := m.f.fs.Base(ctx, t.checkout, in.String("base"), t.base)
	if err != nil {
		return scan.Worktree{}, files.Base{}, nil, findErr(err)
	}
	wi, err := m.maps.Worktree(ctx, codemap.Worktree{Dir: t.wt.Path, Base: b.MergeBase, Stale: stale})
	if err != nil {
		return scan.Worktree{}, files.Base{}, nil, findErr(err)
	}
	return t.wt, b, wi, nil
}

// impactOf computes the impact of a worktree index.
func impactOf(wi *codemap.WorktreeIndex) *codemap.Impact {
	imp := codemap.ImpactOf(wi.Base, wi.Index, wi.Changes)
	imp.Dirty = wi.Dirty
	return imp
}

func (m *mapper) index(ctx context.Context, in Input) (any, error) {
	start := time.Now()
	force := in.Bool("force")
	var wt scan.Worktree
	var ix *codemap.Index
	var err error
	if rev := in.String("commit"); rev != "" {
		var t target
		if t, err = m.f.target(ctx, in.String("worktree"), ""); err != nil {
			return nil, err
		}
		wt = t.wt
		if force {
			ix, err = m.maps.Rebuild(ctx, wt.Path, rev)
		} else {
			ix, err = m.maps.Commit(ctx, wt.Path, rev)
		}
	} else {
		var wi *codemap.WorktreeIndex
		if wt, wi, err = m.view(ctx, in, false); err == nil {
			ix = wi.Index
			if force {
				_, err = m.maps.Rebuild(ctx, wt.Path, wi.Base.Commit)
			}
		}
	}
	if err != nil {
		return nil, findErr(err)
	}
	res := MapIndexResult{
		Worktree: wt.ID, Kind: ix.Kind, Commit: ix.Commit, Base: ix.Base, Built: force || ix.CreatedAt.After(start),
		Files: len(ix.Files), Symbols: len(ix.Symbols), Calls: len(ix.Calls), Errors: len(ix.Errors),
	}
	if ix.Kind == "commit" {
		if res.Path, err = m.maps.Path(ctx, wt.Path, ix.Commit); err != nil {
			return nil, findErr(err)
		}
	}
	res.TookMS = time.Since(start).Milliseconds()
	if res.Built {
		m.pub.Publish(events.Event{Kind: "map.indexed", Worktree: wt.ID})
	}
	return res, nil
}

func (m *mapper) show(ctx context.Context, in Input) (any, error) {
	wt, wi, err := m.view(ctx, in, true)
	if err != nil {
		return nil, err
	}
	show, err := codemap.ShowOf(wi, impactOf(wi), in.String("file"))
	if err != nil {
		return nil, findErr(err)
	}
	show.Worktree = wt.ID
	return MapShowResult{Show: show, Stale: wi.Stale}, nil
}

func (m *mapper) outline(ctx context.Context, in Input) (any, error) {
	var focus codemap.Focus
	for _, kind := range []string{codemap.FocusSymbol, codemap.FocusFile, codemap.FocusSection, codemap.FocusEntries} {
		if id := in.String(kind); id != "" {
			if focus.Kind != "" {
				return nil, fmt.Errorf("%w: give only one of symbol, file, section and entries", ErrValidation)
			}
			focus = codemap.Focus{Kind: kind, ID: id}
		}
	}
	if focus.Kind == "" {
		return nil, fmt.Errorf("%w: give one of symbol, file, section and entries", ErrValidation)
	}
	wt, wi, err := m.view(ctx, in, true)
	if err != nil {
		return nil, err
	}
	imp := impactOf(wi)
	out, err := codemap.BuildOutline(wi.Index, focus, in.Int("depth"), imp)
	if err != nil {
		return nil, findErr(err)
	}
	out.AddCosts(wi, imp)
	return MapOutlineResult{Worktree: wt.ID, Outline: out, Stale: wi.Stale}, nil
}

func (m *mapper) impact(ctx context.Context, in Input) (any, error) {
	wt, wi, err := m.view(ctx, in, true)
	if err != nil {
		return nil, err
	}
	return MapImpactResult{Worktree: wt.ID, Impact: impactOf(wi), Stale: wi.Stale}, nil
}

func (m *mapper) marks(ctx context.Context, in Input) (any, error) {
	focus := codemap.Focus{Kind: codemap.FocusSection, ID: "."}
	section, file := in.String("section"), in.String("file")
	switch {
	case section != "" && file != "":
		return nil, fmt.Errorf("%w: give only one of section and file", ErrValidation)
	case file != "":
		focus = codemap.Focus{Kind: codemap.FocusFile, ID: file}
	case section != "":
		focus.ID = section
	}
	wt, wi, err := m.view(ctx, in, true)
	if err != nil {
		return nil, err
	}
	out, err := codemap.MarksOf(wi, impactOf(wi), focus)
	if err != nil {
		return nil, findErr(err)
	}
	out.Worktree = wt.ID
	return MapMarksResult{Marks: out, Stale: wi.Stale}, nil
}

// Text prints one line about the index.
func (r MapIndexResult) Text() string {
	state := "found"
	if r.Built {
		state = "built"
	}
	line := fmt.Sprintf("%s %s %s: %s, %d files, %d symbols, %d calls, %d errors, %d ms", r.Worktree, r.Kind, short(r.Commit), state, r.Files, r.Symbols, r.Calls, r.Errors, r.TookMS)
	if r.Path != "" {
		line += "\n" + r.Path
	}
	return line
}

// Text prints the header, a table of the sections and the symbols of the file.
func (r MapShowResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s %s (base %s)%s, %s lens\n", r.Worktree, r.Kind, short(r.Commit), short(r.Base), map[bool]string{true: ", dirty"}[r.Dirty], r.Lens)
	b.WriteString(table(len(r.Sections), func(i int) []string {
		s := r.Sections[i]
		return []string{s.ID, fmt.Sprintf("%d files", s.Files), fmt.Sprintf("%d lines", s.Lines), fmt.Sprintf("%d symbols", s.Symbols), fmt.Sprintf("~%d", s.Changed)}
	}))
	if len(r.Symbols) > 0 {
		b.WriteString("\n")
		b.WriteString(table(len(r.Symbols), func(i int) []string {
			s := r.Symbols[i]
			return []string{fmt.Sprintf("%d-%d", s.Lines[0], s.Lines[1]), s.Kind, s.Signature}
		}))
	}
	return b.String()
}

// Text prints the title, the callers, the root, the tree and the entry paths, one row on each line.
func (r MapOutlineResult) Text() string {
	var b strings.Builder
	b.WriteString(r.Title + "\n")
	if r.Symbol != nil {
		fmt.Fprintf(&b, "%s:%d %s\n", r.Symbol.File, r.Symbol.Lines[0], r.Symbol.Signature)
	}
	if len(r.CalledBy) > 0 {
		b.WriteString("called by:\n")
		for _, row := range r.CalledBy {
			b.WriteString("  " + rowText(row) + "\n")
		}
	}
	if r.Root != nil {
		b.WriteString("tree:\n  " + rowText(*r.Root) + "\n")
	}
	if len(r.Rows) > 0 {
		b.WriteString("calls:\n")
	}
	for _, row := range r.Rows {
		b.WriteString(strings.Repeat("  ", row.Depth+1) + rowText(row) + "\n")
	}
	if len(r.EntryPaths) > 0 {
		b.WriteString("reached from:\n")
		for _, p := range r.EntryPaths {
			fmt.Fprintf(&b, "  %s: %s\n", cmp.Or(p.Entry, p.IDs[0]), strings.Join(p.IDs, " > "))
		}
	}
	return b.String()
}

func rowText(r codemap.Row) string {
	text := fmt.Sprintf("%s  %s:%d", r.Name, r.File, r.Line)
	for _, f := range []struct {
		on   bool
		text string
	}{
		{r.Outside, "outside"}, {r.Cycle, "cycle"}, {r.Via == "interface" || r.Via == "impl", r.Via},
		{r.Children > 0, fmt.Sprintf("%d callees", r.Children)}, {r.TestCount > 0, fmt.Sprintf("%d tests", r.TestCount)},
	} {
		if f.on {
			text += " [" + f.text + "]"
		}
	}
	if c := r.Change; c != nil {
		text += fmt.Sprintf(" %s +%d -%d", c.Kind, c.Added, c.Removed)
	}
	if r.Entry != "" {
		text += " [" + r.Entry + "]"
	}
	if marks := markItems(r.Marks); len(marks) > 0 {
		text += " [marks " + strings.Join(marks, " ") + "]"
	}
	if len(r.Below) > 0 {
		below := make([]string, len(r.Below))
		for i, k := range r.Below {
			below[i] = fmt.Sprintf("%s %d", strings.ToUpper(k.Kind), k.Count)
		}
		text += " [below " + strings.Join(below, ",") + "]"
	}
	if r.Callers > 0 {
		text += fmt.Sprintf(" [used by %d]", r.Callers)
	}
	return text
}

// markItems gives one item for each kind and state of the marks: the sign of the state, then the kind in upper case.
func markItems(marks []codemap.Mark) []string {
	sign := map[string]string{codemap.StateNew: "+", codemap.StateChanged: "~", codemap.StateRemoved: "-"}
	var out []string
	for _, mk := range marks {
		if item := sign[mk.State] + strings.ToUpper(mk.Kind); !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

// Text prints a summary line and one line for each changed symbol, with its first entry path.
func (r MapImpactResult) Text() string {
	var b strings.Builder
	s := r.Summary
	fmt.Fprintf(&b, "%d symbols, %d files, %d sections, %d untested (base %s)\n", s.Symbols, s.Files, s.Sections, s.Untested, short(r.Base))
	b.WriteString(table(len(r.Symbols), func(i int) []string {
		sym := r.Symbols[i]
		row := []string{sym.Change, sym.Name, fmt.Sprintf("%s:%d", sym.File, sym.Line), fmt.Sprintf("+%d -%d", sym.Added, sym.Removed), fmt.Sprintf("%d tests", sym.TestCount)}
		if sym.Untested {
			row[4] = "untested"
		}
		if len(sym.EntryPaths) > 0 {
			row = append(row, strings.Join(sym.EntryPaths[0].IDs, " > "))
		}
		return row
	}))
	return b.String()
}

// Text prints a header, the kind counts, and tables of the cells, the resources and the functions.
func (r MapMarksResult) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s (base %s)%s, %s %s\n", r.Worktree, short(r.Commit), short(r.Base), map[bool]string{true: ", dirty"}[r.Dirty], r.Focus.Kind, r.Focus.ID)
	counts := make([]string, len(r.Kinds))
	for i, k := range r.Kinds {
		counts[i] = fmt.Sprintf("%s %d (+%d ~%d -%d)", k.Kind, k.Count, k.New, k.Changed, k.Removed)
	}
	b.WriteString(strings.Join(counts, ", ") + "\n")
	if len(r.Cells) > 0 {
		b.WriteString("\n" + table(len(r.Cells), func(i int) []string {
			c := r.Cells[i]
			return []string{c.Kind, c.ID, fmt.Sprintf("~%d", c.Changed), markCounts(c.Marks)}
		}))
	}
	if len(r.Resources) > 0 {
		b.WriteString("\n" + table(len(r.Resources)+1, func(i int) []string {
			if i == 0 {
				return []string{"KIND", "NAME", "OPS", "FILES", "STATE"}
			}
			res := r.Resources[i-1]
			name := res.Name
			if res.Dir != "" {
				name += " (" + res.Dir + ")"
			}
			return []string{res.Kind, name, strings.Join(res.Ops, ""), fmt.Sprint(len(res.Files)), res.State}
		}))
	}
	for _, s := range r.Symbols {
		fmt.Fprintf(&b, "\n%s:%d %s\n", s.Name, s.Line, s.Change)
		b.WriteString(table(len(s.Marks), func(i int) []string {
			mk := s.Marks[i]
			return []string{"  " + mk.Kind, mk.Value, mk.Detail, fmt.Sprintf("line %d", mk.Line), mk.State}
		}))
	}
	return b.String()
}

func markCounts(counts []codemap.MarkCount) string {
	parts := make([]string, len(counts))
	for i, c := range counts {
		parts[i] = fmt.Sprintf("%s %d", c.Kind, c.Count)
	}
	return strings.Join(parts, ", ")
}
