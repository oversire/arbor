package codemap

import (
	"cmp"
	"slices"
	"strings"
)

// EntryPath is a chain of callers that ends at a changed symbol. IDs start at the entry.
// Complete is true when the first ID has no caller that is not a test.
type EntryPath struct {
	IDs      []string `json:"ids"`
	Complete bool     `json:"complete"`
	Entry    string   `json:"entry,omitempty"` // EntryLabel of the first entry of IDs[0]; only Outline.AddCosts sets it
}

// ImpactSymbol is a symbol that a change adds, modifies or removes. A removed symbol has the data of the base index.
type ImpactSymbol struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Kind       string      `json:"kind"`
	File       string      `json:"file"`
	Line       int         `json:"line"`
	Section    string      `json:"section"`
	Change     string      `json:"change"`
	Added      int         `json:"added"`
	Removed    int         `json:"removed"`
	TestCount  int         `json:"test_count"`
	Untested   bool        `json:"untested"`
	EntryPaths []EntryPath `json:"entry_paths,omitempty"`
}

// ImpactFile is a changed file. Symbols counts its entries in Impact.Symbols.
type ImpactFile struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Section string `json:"section"`
	Symbols int    `json:"symbols"`
}

// ImpactSection counts the changed symbols and the changed files of one section. Descendants are not included.
type ImpactSection struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Symbols int    `json:"symbols"`
	Files   int    `json:"files"`
}

type ImpactSummary struct {
	Symbols  int `json:"symbols"`
	Files    int `json:"files"`
	Sections int `json:"sections"`
	Untested int `json:"untested"`
}

// Impact is the effect of a change: the changed symbols, files and sections.
type Impact struct {
	Schema   int             `json:"schema"`
	Commit   string          `json:"commit"`
	Base     string          `json:"base"`
	Dirty    bool            `json:"dirty"`
	Summary  ImpactSummary   `json:"summary"`
	Symbols  []ImpactSymbol  `json:"symbols"`
	Files    []ImpactFile    `json:"files"`
	Sections []ImpactSection `json:"sections"`
}

const (
	entryPathMax   = 3
	entryPathDepth = 8
)

// ImpactOf compares the symbols of the changed files in head with those in base. The caller sets Dirty.
// A symbol that is not in base is added. A symbol with a new hash is modified. A symbol that is not in head is removed.
// A symbol that moves to another file of its package keeps its ID and hash, so it is not a change.
// Changes holds the line ranges against base (Store.Worktree gives both). The input is not changed.
func ImpactOf(base, head *Index, changes []Change) *Impact {
	imp := &Impact{
		Schema: SchemaVersion, Commit: head.Commit, Base: base.Commit,
		Symbols: []ImpactSymbol{}, Files: []ImpactFile{}, Sections: []ImpactSection{},
	}
	byPath := make(map[string]Change, len(changes))
	for _, c := range changes {
		byPath[c.Path] = c
	}
	for _, c := range changes {
		imp.Files = append(imp.Files, ImpactFile{Path: c.Path, Status: c.Status, Section: fileSection(head, base, c.Path)})
		imp.compare(base, head, c, byPath)
	}
	slices.SortFunc(imp.Symbols, func(a, b ImpactSymbol) int {
		return cmp.Or(strings.Compare(a.Section, b.Section), strings.Compare(a.ID, b.ID))
	})
	slices.SortFunc(imp.Files, func(a, b ImpactFile) int { return strings.Compare(a.Path, b.Path) })
	imp.count(head, base)
	return imp
}

// compare adds the symbols of one changed file. A file with no symbols in the two indexes adds nothing.
func (imp *Impact) compare(base, head *Index, c Change, byPath map[string]Change) {
	for _, s := range head.SymbolsIn(c.Path) {
		b, had := base.Symbol(s.ID)
		if had && b.Hash == s.Hash {
			continue
		}
		is := impactSymbol(s, "added")
		is.Added = overlap(c.Added, s.Lines)
		if had {
			is.Change = "modified"
			is.Removed = overlap(byPath[b.File].Removed, b.Lines)
		}
		if s.Kind != "type" && s.Kind != "alias" && !s.Test {
			is.EntryPaths = EntryPaths(head, s.ID, entryPathMax, entryPathDepth)
		}
		is.Untested = s.TestCount == 0 && !s.Test && !s.Abstract && !slices.Contains([]string{"type", "module", "alias"}, s.Kind)
		imp.Symbols = append(imp.Symbols, is)
	}
	for _, b := range base.SymbolsIn(c.Path) {
		if _, ok := head.Symbol(b.ID); ok {
			continue
		}
		is := impactSymbol(b, "removed")
		is.Removed = overlap(c.Removed, b.Lines)
		imp.Symbols = append(imp.Symbols, is)
	}
}

// count fills the summary, the per-file symbol counts and the per-section counts.
func (imp *Impact) count(head, base *Index) {
	perFile := map[string]int{}
	perSection := map[string]*ImpactSection{}
	section := func(id string) *ImpactSection {
		if s, ok := perSection[id]; ok {
			return s
		}
		name := id
		if sec, ok := head.Section(id); ok {
			name = sec.Name
		} else if sec, ok := base.Section(id); ok {
			name = sec.Name
		}
		s := &ImpactSection{ID: id, Name: name}
		perSection[id] = s
		return s
	}
	for _, s := range imp.Symbols {
		perFile[s.File]++
		section(s.Section).Symbols++
		if s.Untested {
			imp.Summary.Untested++
		}
	}
	for i, f := range imp.Files {
		imp.Files[i].Symbols = perFile[f.Path]
		section(f.Section).Files++
	}
	for _, s := range perSection {
		imp.Sections = append(imp.Sections, *s)
	}
	slices.SortFunc(imp.Sections, func(a, b ImpactSection) int { return strings.Compare(a.ID, b.ID) })
	imp.Summary.Symbols, imp.Summary.Files, imp.Summary.Sections = len(imp.Symbols), len(imp.Files), len(imp.Sections)
}

// changedCounts gives the changed count of each section of ix with its descendants: the changed symbols and the
// changed files that have no symbol in head and in base.
func (imp *Impact) changedCounts(ix, head, base *Index) map[string]int {
	out := map[string]int{}
	count := func(section string) {
		for hops := 0; section != "" && hops <= len(ix.Sections); hops++ {
			s, ok := ix.Section(section)
			if !ok {
				return
			}
			out[section]++
			section = s.Parent
		}
	}
	for _, s := range imp.Symbols {
		count(s.Section)
	}
	for _, f := range imp.Files {
		if ownCount(head, base, f.Path) {
			count(f.Section)
		}
	}
	return out
}

// EntryPaths finds up to limit chains of callers from an entry down to the symbol, each with at most depth IDs.
// Callers in test files do not count. An entry is a symbol with no caller. A chain that ends at a cycle or at the depth limit
// has Complete false. The search is breadth first, so the chains are the shortest ones. The order is fixed.
func EntryPaths(ix *Index, id string, limit, depth int) []EntryPath {
	callers := func(x string) []string {
		var ids []string
		for _, c := range ix.Callers(x) {
			if s, ok := ix.Symbol(c.From); ok && !s.inTest() {
				ids = append(ids, c.From)
			}
		}
		return ids
	}
	queue := [][]string{{id}}
	seen := map[string]bool{id: true}
	var found []EntryPath
	for len(queue) > 0 && len(found) < limit {
		p := queue[0]
		queue = queue[1:]
		all := callers(p[0])
		var next []string
		for _, c := range all {
			if !seen[c] {
				next = append(next, c)
			}
		}
		switch {
		case len(all) == 0:
			found = append(found, EntryPath{IDs: p, Complete: true})
		case len(p) == depth || len(next) == 0:
			found = append(found, EntryPath{IDs: p, Complete: false})
		default:
			for _, c := range next {
				seen[c] = true
				queue = append(queue, append([]string{c}, p...))
			}
		}
	}
	return found
}

// ShowSection is a section with the number of changes in it. Changed counts the changed symbols and the changed
// files with no symbols, in the section and in its descendants.
type ShowSection struct {
	Section
	Changed int `json:"changed"`
}

// Show is the overview of a worktree: its sections with the change counts, and the symbols of one file.
// The op that makes it sets Worktree.
type Show struct {
	Schema   int           `json:"schema"`
	Worktree string        `json:"worktree"`
	Kind     string        `json:"kind"`
	Commit   string        `json:"commit"`
	Base     string        `json:"base"`
	Dirty    bool          `json:"dirty"`
	Lens     string        `json:"lens"`
	Indexers []IndexerInfo `json:"indexers"`
	Sections []ShowSection `json:"sections"`
	Symbols  []Symbol      `json:"symbols,omitempty"`
}

// ShowOf makes the overview of a worktree index. imp holds its changes. file is "" or a path: then Symbols holds the
// symbols of that file. An unknown file gives ErrNotFound. Base is the commit that the changes start from.
func ShowOf(wi *WorktreeIndex, imp *Impact, file string) (*Show, error) {
	ix := wi.Index
	out := &Show{
		Schema: SchemaVersion, Kind: ix.Kind, Commit: ix.Commit, Base: wi.Base.Commit, Dirty: wi.Dirty, Lens: ix.Lens,
		Indexers: orEmpty(ix.Indexers), Sections: make([]ShowSection, len(ix.Sections)),
	}
	if file != "" {
		if fileSection(ix, ix, file) == "" {
			return nil, notFoundf("file %q", file)
		}
		out.Symbols = ix.SymbolsIn(file)
	}
	changed := imp.changedCounts(ix, wi.Index, wi.Base)
	for i, s := range ix.Sections {
		out.Sections[i] = ShowSection{Section: s, Changed: changed[s.ID]}
	}
	return out, nil
}

func impactSymbol(s Symbol, change string) ImpactSymbol {
	return ImpactSymbol{
		ID: s.ID, Name: symbolName(s), Kind: s.Kind, File: s.File, Line: s.Lines[0], Section: s.Section,
		Change: change, TestCount: s.TestCount,
	}
}

// fileSection gives the section of a file in head, else in base.
func fileSection(head, base *Index, path string) string {
	for _, ix := range []*Index{head, base} {
		if i, ok := slices.BinarySearchFunc(ix.Files, path, func(f File, p string) int { return strings.Compare(f.Path, p) }); ok {
			return ix.Files[i].Section
		}
	}
	return ""
}

// ownCount tells whether a changed file counts by itself: head and base have no symbol in it.
// A file with symbols counts through its changed symbols.
func ownCount(head, base *Index, p string) bool {
	return len(head.byFile[p]) == 0 && len(base.byFile[p]) == 0
}

// overlap counts the lines of the ranges that are inside lines (both ends included).
func overlap(ranges [][2]int, lines [2]int) int {
	n := 0
	for _, r := range ranges {
		if lo, hi := max(r[0], lines[0]), min(r[1], lines[1]); hi >= lo {
			n += hi - lo + 1
		}
	}
	return n
}
