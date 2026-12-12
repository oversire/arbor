package codemap

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Focus names what an outline is about: a symbol ID, a file path or a section ID.
type Focus struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// SymbolChange tells how a symbol changed against the base, with the number of changed lines.
type SymbolChange struct {
	Kind    string `json:"kind"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// Row is one line of the call tree. Children is the number of callees. The rows below it stop at a row that is
// outside the focus, in a cycle, or at the depth limit.
type Row struct {
	ID        string        `json:"id"`
	Depth     int           `json:"depth"`
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	File      string        `json:"file"`
	Line      int           `json:"line"`
	Purpose   string        `json:"purpose,omitempty"`
	Section   string        `json:"section"`
	Test      bool          `json:"test"`
	TestCount int           `json:"test_count"`
	Facts     []Fact        `json:"facts,omitempty"`
	Children  int           `json:"children"`
	Outside   bool          `json:"outside"`
	Cycle     bool          `json:"cycle"`
	Via       string        `json:"via,omitempty"`
	Change    *SymbolChange `json:"change,omitempty"`

	Marks        []Mark      `json:"marks,omitempty"`         // own marks, compared with the base
	Below        []KindState `json:"below,omitempty"`         // kinds that the callees reach, belowDepth levels deep
	Callers      int         `json:"callers,omitempty"`       // callers that are not tests (USED BY for a dbt model)
	ChangedBelow bool        `json:"changed_below,omitempty"` // a symbol below has a change or a changed mark
	Entry        string      `json:"entry,omitempty"`         // Entry.Badge of the first entry of the symbol
}

// KindState is a mark kind below a row: the count of its head marks and the strongest state of its marks.
// A kind with only removed marks has Count 0 and State removed.
type KindState struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
	State string `json:"state"`
}

// Outline is the call tree of a symbol, a file, a section or the entry points of a section.
type Outline struct {
	Schema       int           `json:"schema"`
	Focus        Focus         `json:"focus"`
	Title        string        `json:"title"`
	Symbol       *Symbol       `json:"symbol,omitempty"`
	SymbolChange *SymbolChange `json:"symbol_change,omitempty"`
	CalledBy     []Row         `json:"called_by,omitempty"`
	Rows         []Row         `json:"rows"`
	Root         *Row          `json:"root,omitempty"`        // only for a symbol focus: the row of the focus symbol
	EntryPaths   []EntryPath   `json:"entry_paths,omitempty"` // only for a symbol focus, after AddCosts
}

const (
	FocusSymbol  = "symbol"
	FocusFile    = "file"
	FocusSection = "section"
	FocusEntries = "entries"

	maxOutlineDepth = 6
	// belowDepth is the number of call levels below a row that Below and ChangedBelow read. It equals
	// maxOutlineDepth, so a closed row tells about all the levels that the tree can show.
	belowDepth = 6
)

// outliner holds the state of one BuildOutline call.
type outliner struct {
	ix      *Index
	changes map[string]*SymbolChange
	inSet   map[string]bool // nil for a symbol focus: no row is outside
	levels  int
	onPath  map[string]bool
	rows    []Row
}

// BuildOutline makes the call tree of the focus, depth levels deep (1 to 6). imp can be nil. It fills Change.
// A symbol focus lists the callers and the callee tree. A file or section focus lists the entry functions of the set:
// the functions that no other function of the set calls. A callee outside the set is one row with no rows below.
// An entries focus lists the trees of the entry points of a section (Index.Entries). With no entry point, it lists the
// entry functions as a section focus does.
// An unknown focus gives ErrNotFound. A bad depth or focus kind gives ErrInvalid.
func BuildOutline(ix *Index, f Focus, depth int, imp *Impact) (*Outline, error) {
	if depth < 1 || depth > maxOutlineDepth {
		return nil, invalidf("depth %d is not between 1 and %d", depth, maxOutlineDepth)
	}
	o := &outliner{ix: ix, changes: map[string]*SymbolChange{}, levels: depth, onPath: map[string]bool{}}
	if imp != nil {
		for _, s := range imp.Symbols {
			o.changes[s.ID] = &SymbolChange{Kind: s.Change, Added: s.Added, Removed: s.Removed}
		}
	}
	out := &Outline{Schema: SchemaVersion, Focus: f}
	switch f.Kind {
	case FocusSymbol:
		s, ok := ix.Symbol(f.ID)
		if !ok {
			return nil, notFoundf("symbol %q", f.ID)
		}
		out.Title, out.Symbol, out.SymbolChange = symbolName(s), &s, o.changes[s.ID]
		root := o.row(s.ID, 0, "")
		out.Root = &root
		out.CalledBy = o.calledBy(s.ID)
		o.onPath[s.ID] = true
		for _, c := range ix.Callees(s.ID) {
			o.walk(c.To, 0, c.Via)
		}
	case FocusFile:
		if _, ok := slices.BinarySearchFunc(ix.Files, f.ID, func(a File, p string) int { return strings.Compare(a.Path, p) }); !ok {
			return nil, notFoundf("file %q", f.ID)
		}
		out.Title = "Entry functions in this file"
		o.roots(ix.SymbolsIn(f.ID))
	case FocusSection:
		sec, ok := ix.Section(f.ID)
		if !ok {
			return nil, notFoundf("section %q", f.ID)
		}
		out.Title = "Entry functions of " + sec.Name
		o.roots(ix.symbolsWithin(f.ID))
	case FocusEntries:
		title, err := o.entriesOf(f.ID)
		if err != nil {
			return nil, err
		}
		out.Title = title
	default:
		return nil, invalidf("focus kind %q is not symbol, file, section or entries", f.Kind)
	}
	out.Rows = orEmpty(o.rows)
	return out, nil
}

// symbolsWithin gives the symbols of a section and of the sections below it.
func (ix *Index) symbolsWithin(id string) []Symbol {
	within := ix.within(id)
	var set []Symbol
	for _, s := range ix.Symbols {
		if within[s.Section] {
			set = append(set, s)
		}
	}
	return set
}

// entriesOf walks the entry points of a section and gives the title. With no entry point, it walks the entry
// functions of the section.
func (o *outliner) entriesOf(id string) (string, error) {
	sec, ok := o.ix.Section(id)
	if !ok {
		return "", notFoundf("section %q", id)
	}
	set := o.ix.symbolsWithin(id)
	switch {
	case !o.entries(set):
		o.roots(set)
		return "Entry functions of " + sec.Name, nil
	case id == ".":
		return "All entry points", nil
	default:
		return "Entry points of " + sec.Name, nil
	}
}

// entries walks the symbols of the set that an entry names, in the order of Index.Entries. Tests and types are no
// roots. Each symbol is a root one time. inSet stays nil, so a tree goes across sections. It tells whether a root was found.
func (o *outliner) entries(set []Symbol) bool {
	in := make(map[string]bool, len(set))
	for _, s := range set {
		if !s.inTest() && s.Kind != "type" {
			in[s.ID] = true
		}
	}
	done := map[string]bool{}
	for _, e := range o.ix.Entries {
		if in[e.Symbol] && !done[e.Symbol] {
			done[e.Symbol] = true
			o.walk(e.Symbol, 0, "")
		}
	}
	return len(done) > 0
}

// roots walks the entry functions of a set of symbols. When the set has code that is not test code, test code is
// not an entry and a call from test code does not count. A set of only test code keeps its tests as entries.
func (o *outliner) roots(set []Symbol) {
	onlyTests := !slices.ContainsFunc(set, func(s Symbol) bool { return !s.inTest() })
	o.inSet = make(map[string]bool, len(set))
	for _, s := range set {
		if onlyTests || !s.inTest() {
			o.inSet[s.ID] = true
		}
	}
	var entries []Symbol
	for _, s := range set {
		if s.Kind != "type" && o.inSet[s.ID] && !o.calledInSet(s.ID) {
			entries = append(entries, s)
		}
	}
	slices.SortFunc(entries, func(a, b Symbol) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Lines[0], b.Lines[0]), strings.Compare(a.ID, b.ID))
	})
	for _, s := range entries {
		o.walk(s.ID, 0, "")
	}
}

// calledInSet tells whether another symbol of the set calls id.
func (o *outliner) calledInSet(id string) bool {
	for _, c := range o.ix.Callers(id) {
		if c.From != id && o.inSet[c.From] {
			return true
		}
	}
	return false
}

// calledBy lists the direct callers. Tests come last.
func (o *outliner) calledBy(id string) []Row {
	var rows []Row
	for _, c := range o.ix.Callers(id) {
		rows = append(rows, o.row(c.From, 0, c.Via))
	}
	slices.SortStableFunc(rows, func(a, b Row) int {
		switch {
		case a.Test == b.Test:
			return 0
		case a.Test:
			return 1
		}
		return -1
	})
	return rows
}

// walk adds the row of id and, below it, the rows of its callees. The rows are in pre-order.
func (o *outliner) walk(id string, depth int, via string) {
	row := o.row(id, depth, via)
	row.Outside = o.inSet != nil && !o.inSet[id]
	row.Cycle = o.onPath[id]
	o.rows = append(o.rows, row)
	if row.Outside || row.Cycle || depth+1 >= o.levels {
		return
	}
	o.onPath[id] = true
	for _, c := range o.ix.Callees(id) {
		o.walk(c.To, depth+1, c.Via)
	}
	delete(o.onPath, id)
}

func (o *outliner) row(id string, depth int, via string) Row {
	s, _ := o.ix.Symbol(id) // a call always names a known symbol (Validate)
	return Row{
		ID: id, Depth: depth, Name: symbolName(s), Kind: s.Kind, File: s.File, Line: s.Lines[0], Purpose: s.Purpose,
		Section: s.Section, Test: s.Test, TestCount: s.TestCount, Facts: slices.Clone(s.Facts),
		Children: len(o.ix.callees[id]), Via: via, Change: o.changes[id],
	}
}

// symbolName is Recv.Name for a method, else Name.
func symbolName(s Symbol) string {
	if s.Recv != "" {
		return s.Recv + "." + s.Name
	}
	return s.Name
}

// within gives the ID of a section and the IDs of all sections below it.
func (ix *Index) within(id string) map[string]bool {
	parent := make(map[string]string, len(ix.Sections))
	for _, s := range ix.Sections {
		parent[s.ID] = s.Parent
	}
	in := map[string]bool{}
	for _, s := range ix.Sections {
		for p, hops := s.ID, 0; p != "" && hops <= len(parent); p, hops = parent[p], hops+1 {
			if p == id {
				in[s.ID] = true
				break
			}
		}
	}
	return in
}

func notFoundf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrNotFound, fmt.Sprintf(format, a...))
}

// AddCosts fills the cost fields of each row of Rows, CalledBy and Root: the own marks against the base, the kinds
// below, the count of callers, ChangedBelow and the entry badge. For a symbol focus, it also sets EntryPaths with the
// entry label of each path. imp can be nil.
func (o *Outline) AddCosts(wi *WorktreeIndex, imp *Impact) {
	head := wi.Index
	w := &costWalker{
		m:       &marker{head: head, base: cmp.Or(wi.Base, head), imp: imp, reach: map[string][]string{}},
		head:    head,
		changed: map[string]bool{},
		own:     map[string][]Mark{},
		below:   map[string]belowSet{},
		entries: map[string]Entry{},
	}
	if imp != nil {
		for _, s := range imp.Symbols {
			w.changed[s.ID] = true
		}
	}
	for _, e := range head.Entries {
		if _, ok := w.entries[e.Symbol]; !ok {
			w.entries[e.Symbol] = e
		}
	}
	for i := range o.Rows {
		w.fill(&o.Rows[i])
	}
	for i := range o.CalledBy {
		w.fill(&o.CalledBy[i])
	}
	if o.Root != nil {
		w.fill(o.Root)
	}
	if o.Focus.Kind != FocusSymbol {
		return
	}
	o.EntryPaths = EntryPaths(head, o.Focus.ID, entryPathMax, entryPathDepth)
	for i, p := range o.EntryPaths {
		if e, ok := w.entries[p.IDs[0]]; ok {
			o.EntryPaths[i].Entry = head.EntryLabel(e)
		}
	}
}

// costWalker holds the state of one AddCosts call. own and below keep the results by symbol ID, so a symbol that
// shows in many rows is walked one time.
type costWalker struct {
	m       *marker
	head    *Index
	changed map[string]bool
	own     map[string][]Mark
	below   map[string]belowSet
	entries map[string]Entry
}

// belowSet is the result of the walk below one symbol.
type belowSet struct {
	kinds   []KindState
	changed bool
}

func (w *costWalker) fill(r *Row) {
	r.Marks = w.ownMarks(r.ID)
	b := w.belowOf(r.ID)
	r.Below, r.ChangedBelow = b.kinds, b.changed
	from := map[string]bool{}
	for _, c := range w.head.Callers(r.ID) {
		if s, ok := w.head.Symbol(c.From); ok && c.From != r.ID && !s.inTest() {
			from[c.From] = true
		}
	}
	r.Callers = len(from)
	if e, ok := w.entries[r.ID]; ok {
		r.Entry = e.Badge()
	}
}

// ownMarks gives the marks of a symbol in head against base. A test or a type has none.
func (w *costWalker) ownMarks(id string) []Mark {
	if marks, ok := w.own[id]; ok {
		return marks
	}
	marks, _, _ := w.m.marksOf(id, func(s Symbol) bool { return s.Kind != "type" && !s.inTest() })
	if len(marks) == 0 {
		marks = nil
	}
	w.own[id] = marks
	return marks
}

// belowOf gives the mark kinds of the symbols below id, and whether one of them changed.
func (w *costWalker) belowOf(id string) belowSet {
	if b, ok := w.below[id]; ok {
		return b
	}
	var b belowSet
	t := kindTally{}
	for _, x := range w.reachedFrom(id) {
		b.changed = b.changed || w.changed[x]
		for _, mk := range w.ownMarks(x) {
			t.add(mk)
			b.changed = b.changed || mk.State != StateSame
		}
	}
	b.kinds = t.kinds()
	w.below[id] = b
	return b
}

// reachedFrom walks breadth first from the callees of id, belowDepth levels deep, on all call edges. Test symbols
// do not count.
func (w *costWalker) reachedFrom(id string) []string {
	var reached []string
	seen := map[string]bool{id: true}
	level := []string{id}
	for d := 0; d < belowDepth && len(level) > 0; d++ {
		var next []string
		for _, x := range level {
			for _, c := range w.head.Callees(x) {
				if seen[c.To] {
					continue
				}
				seen[c.To] = true
				if s, ok := w.head.Symbol(c.To); ok && !s.inTest() {
					next = append(next, c.To)
				}
			}
		}
		reached = append(reached, next...)
		level = next
	}
	return reached
}

// kindTally counts the marks of each kind. A removed mark keeps its state but does not count.
type kindTally map[string]*kindCount

type kindCount struct {
	count  int
	states []string
}

func (t kindTally) add(mk Mark) {
	a := t[mk.Kind]
	if a == nil {
		a = &kindCount{}
		t[mk.Kind] = a
	}
	if mk.State != StateRemoved {
		a.count++
	}
	a.states = append(a.states, mk.State)
}

// kinds gives the known kinds in catalog order, then the other kinds by name.
func (t kindTally) kinds() []KindState {
	kinds := markKinds()
	var other []string
	for k := range t {
		if !slices.Contains(kinds, k) {
			other = append(other, k)
		}
	}
	slices.Sort(other)
	var out []KindState
	for _, k := range append(kinds, other...) {
		if a := t[k]; a != nil {
			out = append(out, KindState{Kind: k, Count: a.count, State: strongestState(a.states)})
		}
	}
	return out
}

// strongestState gives the strongest state: new, then changed, then removed, then same.
func strongestState(states []string) string {
	rank := map[string]int{StateNew: 3, StateChanged: 2, StateRemoved: 1}
	best := StateSame
	for _, s := range states {
		if rank[s] > rank[best] {
			best = s
		}
	}
	return best
}
