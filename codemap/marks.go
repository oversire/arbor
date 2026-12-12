package codemap

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"
)

// Mark is one cost mark of a function. Kind is the mark kind and Fact the kind of the fact that gives it.
// Base holds the detail in the base for a changed mark. Reach lists the I/O kinds that a LOOP mark reaches.
type Mark struct {
	Kind   string   `json:"kind"`
	Fact   string   `json:"fact"`
	Value  string   `json:"value"`
	Detail string   `json:"detail,omitempty"`
	Base   string   `json:"base,omitempty"`
	Op     string   `json:"op,omitempty"`
	Line   int      `json:"line"`
	State  string   `json:"state"`
	Reach  []string `json:"reach,omitempty"`
}

// MarkCount counts the marks of one kind. Count is the number of marks in head.
type MarkCount struct {
	Kind    string `json:"kind"`
	Count   int    `json:"count"`
	New     int    `json:"new"`
	Changed int    `json:"changed"`
	Removed int    `json:"removed"`
	State   string `json:"state"`
}

// MarkCell is one cell of the treemap of a section: a child section or an own file of the section.
type MarkCell struct {
	ID      string      `json:"id"`
	Kind    string      `json:"kind"`
	Name    string      `json:"name"`
	Lines   int         `json:"lines"`
	Changed int         `json:"changed"`
	Marks   []MarkCount `json:"marks"`
}

// Resource is a thing that the code touches: a table, a file call, a server, a client, a program, or a label.
// Key is unique in the document. Dir is the folder of the files of the functions of a sql resource.
type Resource struct {
	Key   string   `json:"key"`
	Kind  string   `json:"kind"`
	Name  string   `json:"name"`
	Dir   string   `json:"dir,omitempty"`
	Ops   []string `json:"ops"`
	Count int      `json:"count"`
	State string   `json:"state"`
	Files []string `json:"files"`
	Cells []string `json:"cells"`
}

// FlowNode is a section or a function of the flow map.
type FlowNode struct {
	ID    string      `json:"id"`
	Kind  string      `json:"kind"`
	Name  string      `json:"name"`
	File  string      `json:"file,omitempty"`
	Line  int         `json:"line,omitempty"`
	State string      `json:"state"`
	Marks []MarkCount `json:"marks"`
}

// FlowEdge goes from a resource to a node for kind in, else from a node to a resource.
type FlowEdge struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Ops   []string `json:"ops"`
	State string   `json:"state"`
}

// SymbolMarks holds the marks of one function of a file. Change is added, modified or removed.
type SymbolMarks struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Change string `json:"change,omitempty"`
	Marks  []Mark `json:"marks"`
}

// Marks are the cost marks of a section or a file, compared with the base. The op that makes it sets Worktree.
type Marks struct {
	Schema    int           `json:"schema"`
	Worktree  string        `json:"worktree"`
	Commit    string        `json:"commit"`
	Base      string        `json:"base"`
	Dirty     bool          `json:"dirty"`
	Focus     Focus         `json:"focus"`
	Kinds     []MarkCount   `json:"kinds"`
	Cells     []MarkCell    `json:"cells"`
	Resources []Resource    `json:"resources"`
	Nodes     []FlowNode    `json:"nodes"`
	Edges     []FlowEdge    `json:"edges"`
	Symbols   []SymbolMarks `json:"symbols"`
}

// marker holds the state of one MarksOf call.
type marker struct {
	head, base *Index
	imp        *Impact
	reach      map[string][]string
	focus      Focus
	root       bool
	parent     map[string]string
	changes    map[string]string // symbol id to added, modified or removed
	changed    map[string]int    // section id to the changed count with its descendants
	syms       []symMarks
}

// symMarks holds the marks of one function. sym comes from head, or from base for a removed function.
type symMarks struct {
	sym   Symbol
	marks []Mark
	cell  string
	node  string
}

// resourceSet collects the marks of one resource.
type resourceSet struct {
	res   Resource
	marks []Mark
	files map[string]bool
	cells map[string]bool
}

const (
	MarkSQL  = "sql"
	MarkFile = "file"
	MarkIn   = "in"
	MarkOut  = "out"
	MarkExe  = "exe"
	MarkLoop = "loop"
	MarkWait = "wait"
	MarkConc = "conc"
	MarkCPU  = "cpu"
	MarkJoin = "join"
	MarkScan = "scan"
	MarkStar = "star"
	MarkSort = "sort"
	MarkMat  = "mat"

	StateNew     = "new"
	StateChanged = "changed"
	StateRemoved = "removed"
	StateSame    = "same"

	// loopReach is the number of call levels that a LOOP search reads: the callee and 3 edges below it.
	loopReach = 4
)

// MarkKindOf gives the mark kind of a fact, or "". net comes from Go indexer 1 only and gives out.
// A Jinja for (jinja) gives loop. incr gives "": it is a fact only.
func MarkKindOf(f Fact) string {
	switch f.Kind {
	case "db":
		return MarkSQL
	case "disk":
		return MarkFile
	case "in":
		return MarkIn
	case "out", "net":
		return MarkOut
	case "proc":
		return MarkExe
	case "jinja":
		return MarkLoop
	case MarkLoop, MarkWait, MarkConc, MarkCPU, MarkJoin, MarkScan, MarkStar, MarkSort, MarkMat:
		return f.Kind
	}
	return ""
}

// FactOp gives the operation letter of a fact: C, R, U, D, S (schema), W (write), X (run), or "".
// The Op of the fact wins when it is set.
func FactOp(f Fact) string {
	if f.Op != "" {
		return f.Op
	}
	switch f.Kind {
	case "db":
		verb, _, _ := strings.Cut(f.Value, " ")
		return sqlOp(verb)
	case "disk":
		switch f.Value[strings.LastIndex(f.Value, ".")+1:] {
		case "ReadFile", "ReadDir", "Open", "Stat", "Lstat", "Walk", "WalkDir", "Glob":
			return "R"
		case "Remove", "RemoveAll":
			return "D"
		}
		return "W"
	case "in":
		return "S"
	case "out", "net":
		return "C"
	case "proc":
		return "X"
	}
	return ""
}

// MarksOf computes the marks of a section or a file of a worktree index and compares them with the base.
// Test code does not count. imp holds the changes. An unknown section or file gives ErrNotFound.
// A focus kind that is not section or file gives ErrInvalid.
func MarksOf(wi *WorktreeIndex, imp *Impact, f Focus) (*Marks, error) {
	m := &marker{
		head: wi.Index, base: wi.Base, imp: imp, reach: map[string][]string{}, focus: f,
		parent: map[string]string{}, changes: map[string]string{},
	}
	if m.imp == nil {
		m.imp = &Impact{}
	}
	for _, ix := range []*Index{m.base, m.head} {
		for _, s := range ix.Sections {
			m.parent[s.ID] = s.Parent
		}
	}
	for _, s := range m.imp.Symbols {
		m.changes[s.ID] = s.Change
	}
	m.changed = m.imp.changedCounts(m.base, m.head, m.base)
	maps.Copy(m.changed, m.imp.changedCounts(m.head, m.head, m.base))
	switch f.Kind {
	case FocusSection:
		sec, ok := m.section(f.ID)
		if !ok {
			return nil, notFoundf("section %q", f.ID)
		}
		m.root = sec.Parent == ""
		m.collect(func(s Symbol) bool { return m.cellOf(s) != "" })
	case FocusFile:
		if fileSection(m.head, m.base, f.ID) == "" {
			return nil, notFoundf("file %q", f.ID)
		}
		m.collect(func(s Symbol) bool { return s.File == f.ID })
	default:
		return nil, invalidf("focus kind %q is not section or file", f.Kind)
	}
	var all []Mark
	for _, sm := range m.syms {
		all = append(all, sm.marks...)
	}
	out := &Marks{
		Schema: SchemaVersion, Commit: m.head.Commit, Base: m.base.Commit, Dirty: wi.Dirty, Focus: f,
		Kinds: countMarks(all, true), Cells: m.cells(), Resources: []Resource{}, Edges: []FlowEdge{},
		Nodes: m.nodes(), Symbols: m.symbols(),
	}
	out.Resources, out.Edges = m.resources()
	return out, nil
}

func (m *marker) section(id string) (Section, bool) {
	if s, ok := m.head.Section(id); ok {
		return s, true
	}
	return m.base.Section(id)
}

// cellOf gives the cell of a symbol for a section focus: its file when it is in the section itself, else the child
// section on the path to its section. A symbol outside the section gives "".
func (m *marker) cellOf(s Symbol) string {
	if s.Section == m.focus.ID {
		return s.File
	}
	for id, hops := s.Section, 0; id != "" && hops <= len(m.parent); id, hops = m.parent[id], hops+1 {
		if m.parent[id] == m.focus.ID {
			return id
		}
	}
	return ""
}

// collect computes the marks of the functions in the focus, in head and in base, and compares them.
func (m *marker) collect(in func(Symbol) bool) {
	keep := func(s Symbol) bool { return s.Kind != "type" && !s.inTest() && in(s) }
	ids := map[string]bool{}
	for _, ix := range []*Index{m.head, m.base} {
		for _, s := range ix.Symbols {
			if keep(s) {
				ids[s.ID] = true
			}
		}
	}
	for _, id := range sortedKeys(ids) {
		if marks, sym, _ := m.marksOf(id, keep); len(marks) > 0 {
			m.syms = append(m.syms, m.place(sym, marks))
		}
	}
}

// marksOf gives the marks of id in head compared with base. sym is the head symbol, or the base symbol for a
// removed one. A symbol that keep refuses has no marks on its side.
func (m *marker) marksOf(id string, keep func(Symbol) bool) (marks []Mark, sym Symbol, inHead bool) {
	var head, base []Mark
	hs, inHead := m.head.Symbol(id)
	inHead = inHead && keep(hs)
	if inHead {
		head = m.symbolMarks(m.head, hs)
	}
	bs, inBase := m.base.Symbol(id)
	if inBase && keep(bs) {
		base = m.symbolMarks(m.base, bs)
	}
	if inHead {
		bs = hs
	}
	return diffMarks(head, base), bs, inHead
}

// place gives the cell and the flow node of the marks of a function. At the root, the node is a child section,
// or the root for its own files. Else the node is the function.
func (m *marker) place(s Symbol, marks []Mark) symMarks {
	sm := symMarks{sym: s, marks: marks, node: s.ID}
	if m.focus.Kind != FocusSection {
		return sm
	}
	sm.cell = m.cellOf(s)
	switch {
	case !m.root:
	case s.Section == m.focus.ID:
		sm.node = m.focus.ID
	default:
		sm.node = sm.cell
	}
	return sm
}

// symbolMarks gives the marks of the facts of one function. A loop fact gives a LOOP mark only when its callee
// reaches I/O. A jinja fact gives a LOOP mark with no reach. An I/O fact in a loop body gives one more LOOP mark.
func (m *marker) symbolMarks(ix *Index, s Symbol) []Mark {
	var out []Mark
	for _, f := range s.Facts {
		kind := MarkKindOf(f)
		switch kind {
		case "":
		case MarkLoop:
			if f.Kind != "loop" {
				out = append(out, Mark{Kind: MarkLoop, Fact: f.Kind, Value: f.Value, Detail: f.Detail, Line: f.Line})
			} else if r := m.reaches(ix, f.Value); len(r) > 0 {
				out = append(out, Mark{Kind: MarkLoop, Fact: f.Kind, Value: f.Value, Line: f.Line, Reach: r})
			}
		default:
			out = append(out, Mark{Kind: kind, Fact: f.Kind, Value: f.Value, Detail: f.Detail, Op: FactOp(f), Line: f.Line})
			if f.InLoop && isIOKind(kind) {
				out = append(out, Mark{Kind: MarkLoop, Fact: f.Kind, Value: f.Value, Detail: f.Detail, Line: f.Line, Reach: []string{kind}})
			}
		}
	}
	return out
}

// reaches gives the I/O mark kinds of id and of its callees, loopReach levels deep. impl edges do not count.
func (m *marker) reaches(ix *Index, id string) []string {
	key := "b\x00" + id
	if ix == m.head {
		key = "h\x00" + id
	}
	if r, ok := m.reach[key]; ok {
		return r
	}
	found := map[string]bool{}
	for _, h := range ix.reachIO(id, loopReach) {
		found[h.Kind] = true
	}
	var out []string
	for _, k := range markKinds() {
		if found[k] {
			out = append(out, k)
		}
	}
	m.reach[key] = out
	return out
}

// reachHit is a symbol with a fact of one I/O mark kind. Path holds the IDs from the start of the walk to Symbol.
type reachHit struct {
	Symbol, Kind string
	Path         []string
}

// reachIO walks from id down the calls, depth levels deep (id is the first level). impl edges do not count.
// It gives one hit for each symbol and I/O kind, with the shortest path. The order is the level, then the symbol ID,
// then the order of markKinds.
func (ix *Index) reachIO(id string, depth int) []reachHit {
	var out []reachHit
	parent := map[string]string{id: ""}
	level := []string{id}
	for d := 0; d < depth && len(level) > 0; d++ {
		slices.Sort(level)
		var next []string
		for _, x := range level {
			s, _ := ix.Symbol(x)
			found := map[string]bool{}
			for _, f := range s.Facts {
				if k := MarkKindOf(f); isIOKind(k) {
					found[k] = true
				}
			}
			for _, k := range markKinds() {
				if found[k] {
					out = append(out, reachHit{Symbol: x, Kind: k, Path: pathTo(parent, x)})
				}
			}
			for _, c := range ix.Callees(x) {
				if _, seen := parent[c.To]; c.Via != "impl" && !seen {
					parent[c.To] = x
					next = append(next, c.To)
				}
			}
		}
		level = next
	}
	return out
}

// pathTo gives the IDs from the start of a walk down to id. parent maps each ID to the ID before it.
func pathTo(parent map[string]string, id string) []string {
	var out []string
	for x := id; x != ""; x = parent[x] {
		out = append(out, x)
	}
	slices.Reverse(out)
	return out
}

// cells gives one cell for each child section and each own file of a section focus.
func (m *marker) cells() []MarkCell {
	out := []MarkCell{}
	if m.focus.Kind != FocusSection {
		return out
	}
	marks := map[string][]Mark{}
	for _, sm := range m.syms {
		marks[sm.cell] = append(marks[sm.cell], sm.marks...)
	}
	seen := map[string]bool{}
	for _, ix := range []*Index{m.head, m.base} {
		for _, s := range ix.Sections {
			if s.Parent == m.focus.ID && s.ID != m.focus.ID && !seen[s.ID] {
				seen[s.ID] = true
				out = append(out, MarkCell{ID: s.ID, Kind: "section", Name: s.Name, Lines: s.Lines, Changed: m.changed[s.ID], Marks: countMarks(marks[s.ID], false)})
			}
		}
		for _, f := range ix.Files {
			if f.Section == m.focus.ID && !seen[f.Path] {
				seen[f.Path] = true
				out = append(out, MarkCell{ID: f.Path, Kind: "file", Name: path.Base(f.Path), Lines: f.Lines, Changed: m.fileChanged(f.Path), Marks: countMarks(marks[f.Path], false)})
			}
		}
	}
	slices.SortFunc(out, func(a, b MarkCell) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// fileChanged counts the changed symbols of a file, plus one for a changed file with no symbols.
func (m *marker) fileChanged(p string) int {
	n := 0
	for _, s := range m.imp.Symbols {
		if s.File == p {
			n++
		}
	}
	for _, f := range m.imp.Files {
		if f.Path == p && ownCount(m.head, m.base, p) {
			n++
		}
	}
	return n
}

// nodes gives the nodes of the flow map: the child sections at the root, else the functions with marks.
func (m *marker) nodes() []FlowNode {
	marks := map[string][]Mark{}
	syms := map[string]Symbol{}
	for _, sm := range m.syms {
		marks[sm.node] = append(marks[sm.node], sm.marks...)
		syms[sm.node] = sm.sym
	}
	out := []FlowNode{}
	for id, list := range marks {
		n := FlowNode{ID: id, Kind: "symbol", Marks: countMarks(list, false)}
		if m.focus.Kind == FocusSection && m.root {
			n.Kind, n.State = "section", m.sectionState(id)
			if s, ok := m.section(id); ok {
				n.Name = s.Name
			}
		} else {
			s := syms[id]
			n.Name, n.File, n.Line, n.State = symbolName(s), s.File, s.Lines[0], m.symbolState(s.ID)
		}
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b FlowNode) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// sectionState gives the state of a section node. The root node holds only the own files of the root.
func (m *marker) sectionState(id string) string {
	_, inHead := m.head.Section(id)
	_, inBase := m.base.Section(id)
	switch {
	case !inBase:
		return StateNew
	case !inHead:
		return StateRemoved
	}
	n := m.changed[id]
	if id == m.focus.ID {
		n = 0
		for _, s := range m.imp.Symbols {
			if s.Section == id {
				n++
			}
		}
	}
	if n > 0 {
		return StateChanged
	}
	return StateSame
}

func (m *marker) symbolState(id string) string {
	switch m.changes[id] {
	case "added":
		return StateNew
	case "modified":
		return StateChanged
	case "removed":
		return StateRemoved
	}
	return StateSame
}

// resources groups the marks by resource, and gives the edges of the flow map for the I/O kinds.
func (m *marker) resources() ([]Resource, []FlowEdge) {
	sets := map[string]*resourceSet{}
	edges := map[[2]string][]Mark{}
	for _, sm := range m.syms {
		for _, mk := range sm.marks {
			res := resourceOf(mk, sm.sym)
			set := sets[res.Key]
			if set == nil {
				set = &resourceSet{res: res, files: map[string]bool{}, cells: map[string]bool{}}
				sets[res.Key] = set
			}
			set.marks = append(set.marks, mk)
			set.files[sm.sym.File] = true
			if sm.cell != "" {
				set.cells[sm.cell] = true
			}
			switch {
			case mk.Kind == MarkIn:
				edges[[2]string{res.Key, sm.node}] = append(edges[[2]string{res.Key, sm.node}], mk)
			case isIOKind(mk.Kind):
				edges[[2]string{sm.node, res.Key}] = append(edges[[2]string{sm.node, res.Key}], mk)
			}
		}
	}
	resources := []Resource{}
	for _, set := range sets {
		r := set.res
		r.Ops, r.State, r.Files, r.Cells = opsOf(set.marks), groupState(set.marks), sortedKeys(set.files), sortedKeys(set.cells)
		for _, mk := range set.marks {
			if mk.State != StateRemoved {
				r.Count++
			}
		}
		resources = append(resources, r)
	}
	slices.SortFunc(resources, func(a, b Resource) int { return strings.Compare(a.Key, b.Key) })
	flow := []FlowEdge{}
	for k, marks := range edges {
		flow = append(flow, FlowEdge{From: k[0], To: k[1], Ops: opsOf(marks), State: groupState(marks)})
	}
	slices.SortFunc(flow, func(a, b FlowEdge) int { return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To)) })
	return resources, flow
}

// symbols gives the functions of a file focus that have marks, by line.
func (m *marker) symbols() []SymbolMarks {
	out := []SymbolMarks{}
	if m.focus.Kind != FocusFile {
		return out
	}
	for _, sm := range m.syms {
		out = append(out, SymbolMarks{ID: sm.sym.ID, Name: symbolName(sm.sym), Line: sm.sym.Lines[0], Change: m.changes[sm.sym.ID], Marks: sm.marks})
	}
	slices.SortFunc(out, func(a, b SymbolMarks) int { return cmp.Or(cmp.Compare(a.Line, b.Line), strings.Compare(a.ID, b.ID)) })
	return out
}

// diffMarks compares the marks of one function in head and in base. The key is the mark kind, the fact kind and
// the value. The details of a key are a multiset: other details make the marks of the key changed.
func diffMarks(head, base []Mark) []Mark {
	type key struct{ kind, fact, value string }
	keyOf := func(mk Mark) key { return key{mk.Kind, mk.Fact, mk.Value} }
	var keys []key
	hg, bg := map[key][]Mark{}, map[key][]Mark{}
	for _, list := range []struct {
		marks []Mark
		g     map[key][]Mark
	}{{head, hg}, {base, bg}} {
		for _, mk := range list.marks {
			k := keyOf(mk)
			if _, ok := hg[k]; !ok {
				if _, ok := bg[k]; !ok {
					keys = append(keys, k)
				}
			}
			list.g[k] = append(list.g[k], mk)
		}
	}
	out := []Mark{}
	for _, k := range keys {
		out = append(out, diffGroup(hg[k], bg[k])...)
	}
	slices.SortStableFunc(out, func(a, b Mark) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Value, b.Value))
	})
	return out
}

// diffGroup gives the states of the marks of one key.
func diffGroup(head, base []Mark) []Mark {
	set := func(list []Mark, state string) []Mark {
		out := slices.Clone(list)
		for i := range out {
			out[i].State = state
		}
		return out
	}
	switch {
	case len(base) == 0:
		return set(head, StateNew)
	case len(head) == 0:
		return set(base, StateRemoved)
	}
	left := map[string]int{}
	for _, mk := range base {
		left[mk.Detail]++
	}
	var unmatched []int
	for i, mk := range head {
		if left[mk.Detail] > 0 {
			left[mk.Detail]--
		} else {
			unmatched = append(unmatched, i)
		}
	}
	if len(unmatched) == 0 && len(head) == len(base) {
		return set(head, StateSame)
	}
	out := set(head, StateChanged)
	var old []string
	for _, mk := range base {
		if left[mk.Detail] > 0 {
			left[mk.Detail]--
			old = append(old, mk.Detail)
		}
	}
	for j, i := range unmatched {
		if j < len(old) {
			out[i].Base = old[j]
		}
	}
	return out
}

// resourceOf gives the resource of a mark of the function s. Only Key, Kind, Name and Dir are set.
func resourceOf(mk Mark, s Symbol) Resource {
	r := Resource{Kind: mk.Kind, Name: mk.Value}
	switch mk.Kind {
	case MarkSQL:
		verb, table, _ := strings.Cut(mk.Value, " ")
		r.Name = cmp.Or(table, verb)
		r.Dir = path.Dir(s.File)
		r.Key = MarkSQL + ":" + r.Name + "@" + r.Dir
		return r
	case MarkIn:
		r.Name = "HTTP server"
		if netValue(mk.Value) {
			r.Name = "listener"
		}
	case MarkOut:
		r.Name = "HTTP client"
		if netValue(mk.Value) {
			r.Name = "dial"
		}
	case MarkExe:
		r.Name = cmp.Or(mk.Detail, "process")
	}
	r.Key = r.Kind + ":" + r.Name
	return r
}

// netValue tells whether a fact value is a call of package net, not of net/http.
func netValue(v string) bool {
	return strings.HasPrefix(v, "net.") || strings.HasPrefix(v, "Dialer.")
}

// countMarks counts the marks of each kind in the fixed order. all keeps the kinds with no marks.
func countMarks(marks []Mark, all bool) []MarkCount {
	by := map[string][]Mark{}
	for _, mk := range marks {
		by[mk.Kind] = append(by[mk.Kind], mk)
	}
	out := []MarkCount{}
	for _, k := range markKinds() {
		list := by[k]
		if len(list) == 0 && !all {
			continue
		}
		c := MarkCount{Kind: k, State: groupState(list)}
		for _, mk := range list {
			switch mk.State {
			case StateNew:
				c.New++
			case StateChanged:
				c.Changed++
			case StateRemoved:
				c.Removed++
			}
			if mk.State != StateRemoved {
				c.Count++
			}
		}
		out = append(out, c)
	}
	return out
}

// groupState gives the state of a group of marks: new when none is in base, removed when none is in head,
// changed when one is not the same, else same.
func groupState(marks []Mark) string {
	inHead, inBase, diff := false, false, false
	for _, mk := range marks {
		inHead = inHead || mk.State != StateRemoved
		inBase = inBase || mk.State != StateNew
		diff = diff || mk.State != StateSame
	}
	switch {
	case len(marks) == 0:
		return StateSame
	case !inBase:
		return StateNew
	case !inHead:
		return StateRemoved
	case diff:
		return StateChanged
	}
	return StateSame
}

func opsOf(marks []Mark) []string {
	out := []string{}
	for _, mk := range marks {
		if mk.Op != "" && !slices.Contains(out, mk.Op) {
			out = append(out, mk.Op)
		}
	}
	slices.Sort(out)
	return out
}

func sqlOp(verb string) string {
	switch verb {
	case "INSERT", "REPLACE":
		return "C"
	case "SELECT", "WITH":
		return "R"
	case "UPDATE":
		return "U"
	case "DELETE":
		return "D"
	case "CREATE", "DROP", "ALTER", "PRAGMA", "VACUUM":
		return "S"
	}
	return ""
}

func isIOKind(k string) bool {
	return k == MarkSQL || k == MarkFile || k == MarkOut || k == MarkExe
}

// markKinds gives the mark kinds in the fixed order.
func markKinds() []string {
	return []string{MarkSQL, MarkFile, MarkIn, MarkOut, MarkExe, MarkLoop, MarkWait, MarkConc, MarkCPU, MarkJoin, MarkScan, MarkStar, MarkSort, MarkMat}
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
