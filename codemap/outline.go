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
}

// Outline is the call tree of a symbol, a file or a section.
type Outline struct {
	Schema       int           `json:"schema"`
	Focus        Focus         `json:"focus"`
	Title        string        `json:"title"`
	Symbol       *Symbol       `json:"symbol,omitempty"`
	SymbolChange *SymbolChange `json:"symbol_change,omitempty"`
	CalledBy     []Row         `json:"called_by,omitempty"`
	Rows         []Row         `json:"rows"`
}

const (
	FocusSymbol  = "symbol"
	FocusFile    = "file"
	FocusSection = "section"

	maxOutlineDepth = 6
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
		within := ix.within(f.ID)
		var set []Symbol
		for _, s := range ix.Symbols {
			if within[s.Section] {
				set = append(set, s)
			}
		}
		o.roots(set)
	default:
		return nil, invalidf("focus kind %q is not symbol, file or section", f.Kind)
	}
	out.Rows = orEmpty(o.rows)
	return out, nil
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
