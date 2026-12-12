package codemap

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const (
	RiskHigh   = "high"
	RiskMedium = "medium"
	RiskLow    = "low"
	RiskGain   = "gain"

	ModeBaseline = "baseline"
	ModeDiff     = "diff"

	maxEntries = 3
)

// ScanOptions sets one scan. Accepted maps a finding ID to the code hash at the time of the accept.
// Kinds filters the findings by mark kind. Limit 0 gives all findings.
type ScanOptions struct {
	Diff         bool
	Kinds        []string
	Accepted     map[string]string
	ShowAccepted bool
	Limit        int
}

// ScanSide is one side of a scan. The op sets Ref.
type ScanSide struct {
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit"`
	Dirty  bool   `json:"dirty"`
}

// ScanVersions holds the versions that made a report: the indexers and the rules.
type ScanVersions struct {
	Indexers []IndexerInfo `json:"indexers"`
	Rules    int           `json:"rules"`
}

// ScanSummary counts the findings after the kinds filter and before the limit. An accepted finding counts only in
// Accepted. Shown is the number of findings in the report.
type ScanSummary struct {
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Gain     int `json:"gain"`
	Accepted int `json:"accepted"`
	Shown    int `json:"shown"`
}

// LoopSite is the loop of a finding: its owner symbol and the line of the loop fact.
type LoopSite struct {
	Symbol string `json:"symbol"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

// Finding is one risky cost of the code. Path holds the symbol IDs from the loop owner, or from Symbol, down to
// Symbol. Entries holds at most 3 entry labels above the loop owner or Symbol. Lowered gives the reasons that make
// the risk lower: conf-name, conf-guess and index. Also names the other rules that match the same site.
type Finding struct {
	ID         string    `json:"id"`
	Risk       string    `json:"risk"`
	Rule       string    `json:"rule"`
	Symbol     string    `json:"symbol"`
	Name       string    `json:"name"`
	File       string    `json:"file"`
	Line       int       `json:"line"`
	Mark       Mark      `json:"mark"`
	Loop       *LoopSite `json:"loop,omitempty"`
	Path       []string  `json:"path"`
	Entries    []string  `json:"entries"`
	EntryCount int       `json:"entry_count"`
	Detail     string    `json:"detail"`
	Check      string    `json:"check"`
	Answered   string    `json:"answered,omitempty"`
	Lowered    []string  `json:"lowered,omitempty"`
	Also       []string  `json:"also,omitempty"`
	CodeHash   string    `json:"code_hash"`
	Accepted   bool      `json:"accepted,omitempty"`
}

// ScanReport is the result of a scan. The op sets Worktree and the Ref of the two sides.
// The report has no time, so two scans of the same code give the same bytes.
type ScanReport struct {
	Schema   int          `json:"schema"`
	Worktree string       `json:"worktree"`
	Mode     string       `json:"mode"`
	Base     ScanSide     `json:"base"`
	Head     ScanSide     `json:"head"`
	Versions ScanVersions `json:"versions"`
	Summary  ScanSummary  `json:"summary"`
	Kinds    []MarkCount  `json:"kinds"`
	Findings []Finding    `json:"findings"`
}

// costScanner holds the state of one ScanOf call, with a reach cache and an entry cache for each index.
type costScanner struct {
	head, base *Index
	o          ScanOptions
	rules      []Rule
	reach      map[*Index]map[string][]reachHit
	below      map[*Index]map[string][]int
}

// candidate is a finding with the site and the rule that made it.
type candidate struct {
	f    Finding
	st   site
	rule *Rule
}

// AtOrAbove counts the findings that are not accepted, at risk or above. A gain never counts.
func (s ScanSummary) AtOrAbove(risk string) int {
	switch risk {
	case RiskHigh:
		return s.High
	case RiskMedium:
		return s.High + s.Medium
	case RiskLow:
		return s.High + s.Medium + s.Low
	}
	return 0
}

// ScanOf runs the cost rules on a worktree index and compares the findings with the base.
// Baseline mode gives all findings of the head. Diff mode gives the new and changed findings, the findings of the
// diff rules and the gains. imp can be nil. Test symbols and types give no findings.
// A kind that is not in RuleKinds, or a negative limit, gives ErrInvalid.
func ScanOf(wi *WorktreeIndex, imp *Impact, o ScanOptions) (*ScanReport, error) {
	if o.Limit < 0 {
		return nil, invalidf("limit %d is negative", o.Limit)
	}
	for _, k := range o.Kinds {
		if !slices.Contains(RuleKinds(), k) {
			return nil, invalidf("kind %q is not one of %s", k, strings.Join(RuleKinds(), " "))
		}
	}
	marks, err := MarksOf(wi, imp, Focus{Kind: FocusSection, ID: "."})
	if err != nil {
		return nil, err
	}
	s := &costScanner{
		head: wi.Index, base: wi.Base, o: o, rules: Rules(),
		reach: map[*Index]map[string][]reachHit{}, below: map[*Index]map[string][]int{},
	}
	all := s.compare()
	out := &ScanReport{
		Schema: SchemaVersion, Mode: ModeBaseline,
		Base:     ScanSide{Commit: wi.Base.Commit},
		Head:     ScanSide{Commit: wi.Index.Commit, Dirty: wi.Dirty},
		Versions: ScanVersions{Indexers: orEmpty(wi.Index.Indexers), Rules: RulesVersion},
		Kinds:    marks.Kinds,
	}
	if o.Diff {
		out.Mode = ModeDiff
	}
	out.Findings, out.Summary = s.keep(all)
	slices.SortFunc(out.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(riskRank(a.Risk), riskRank(b.Risk)), cmp.Compare(b.EntryCount, a.EntryCount), strings.Compare(a.ID, b.ID))
	})
	if o.Limit > 0 && len(out.Findings) > o.Limit {
		out.Findings = out.Findings[:o.Limit]
	}
	out.Summary.Shown = len(out.Findings)
	return out, nil
}

// keep applies the kinds filter and the accepted list, and counts the findings that pass.
func (s *costScanner) keep(all []Finding) ([]Finding, ScanSummary) {
	out := []Finding{}
	var sum ScanSummary
	for _, f := range all {
		if !s.passKinds(f) {
			continue
		}
		if h, ok := s.o.Accepted[f.ID]; ok && h == f.CodeHash && f.Risk != RiskGain {
			f.Accepted = true
			sum.Accepted++
			if !s.o.ShowAccepted {
				continue
			}
		} else {
			switch f.Risk {
			case RiskHigh:
				sum.High++
			case RiskMedium:
				sum.Medium++
			case RiskLow:
				sum.Low++
			case RiskGain:
				sum.Gain++
			}
		}
		out = append(out, f)
	}
	return out, sum
}

// compare runs the rules on the head and on the base and sets the state of each head finding. In diff mode it keeps
// only the changes and adds the gains.
func (s *costScanner) compare() []Finding {
	base := map[string]candidate{}
	baseList := s.findings(s.base, false)
	for _, c := range baseList {
		base[c.f.ID] = c
	}
	inHead := map[string]bool{}
	var out []Finding
	for _, c := range s.findings(s.head, s.o.Diff) {
		inHead[c.f.ID] = true
		f := c.f
		b, had := base[f.ID]
		switch {
		case c.rule.Diff:
			f.Mark.State = c.rule.state
		case !had:
			f.Mark.State = StateNew
		case b.f.Mark.Detail != f.Mark.Detail:
			f.Mark.State, f.Mark.Base = StateChanged, b.f.Mark.Detail
		default:
			f.Mark.State = StateSame
		}
		if s.o.Diff && !c.rule.Diff && f.Mark.State == StateSame {
			continue
		}
		f.Detail = c.rule.detail(s, c.st, &f)
		s.lower(&f, c)
		s.entries(s.head, &f)
		out = append(out, f)
	}
	if !s.o.Diff {
		return out
	}
	for _, c := range baseList {
		if inHead[c.f.ID] || (c.rule.Risk != RiskHigh && c.rule.Risk != RiskMedium) {
			continue
		}
		out = append(out, s.gain(c))
	}
	return out
}

// gain makes the cost-removed finding of a base finding that is not in the head.
func (s *costScanner) gain(c candidate) Finding {
	b := c.f
	loop := ""
	if b.Loop != nil {
		loop = b.Loop.Symbol
	}
	f := Finding{
		ID: FindingID(ruleCostRemoved, b.Symbol, b.Mark.Kind, b.ID, loop), Risk: RiskGain, Rule: ruleCostRemoved,
		Symbol: b.Symbol, Name: b.Name, File: b.File, Line: b.Line, Mark: b.Mark, Loop: b.Loop, Path: b.Path,
		Detail:   fmt.Sprintf("%s is gone: %s %q", b.Rule, strings.ToUpper(b.Mark.Kind), b.Mark.Value),
		CodeHash: b.CodeHash,
	}
	f.Mark.State, f.Mark.Base = StateRemoved, ""
	s.entries(s.base, &f)
	return f
}

// findings runs the rules on each site of an index. diff adds the diff rules. The first matching rule of a site
// gives the finding, and the other rules go to Also. A second site with the same ID adds nothing.
func (s *costScanner) findings(ix *Index, diff bool) []candidate {
	var out []candidate
	seen := map[string]bool{}
	for _, st := range s.sites(ix) {
		var first *Rule
		var also []string
		for i := range s.rules {
			r := &s.rules[i]
			if r.match == nil || (r.Diff && !diff) || !r.match(s, ix, st) {
				continue
			}
			if first == nil {
				first = r
			} else {
				also = append(also, r.Name)
			}
		}
		if first == nil {
			continue
		}
		key, loop := st.fact.Value, ""
		if first.keyless {
			key = ""
		}
		if st.loop != nil {
			loop = st.loop.Symbol
		}
		id := FindingID(first.Name, st.sym.ID, st.kind, key, loop)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, candidate{st: st, rule: first, f: Finding{
			ID: id, Risk: first.Risk, Rule: first.Name, Symbol: st.sym.ID, Name: symbolName(st.sym),
			File: st.sym.File, Line: st.fact.Line, Loop: st.loop, Path: st.path, Check: first.Check, Also: also,
			Mark: Mark{
				Kind: st.kind, Fact: st.fact.Kind, Value: st.fact.Value, Detail: st.fact.Detail, Op: FactOp(st.fact),
				Line: st.fact.Line,
			},
			CodeHash: codeHash(ix, st.path),
		}})
	}
	return out
}

// sites gives the sites of an index: each fact with a mark kind, and each I/O fact that a loop call reaches.
// The order is the symbol ID, then the fact order.
func (s *costScanner) sites(ix *Index) []site {
	keep := func(sym Symbol) bool { return sym.Kind != "type" && !sym.inTest() }
	var out []site
	for _, sym := range ix.Symbols {
		if !keep(sym) {
			continue
		}
		for _, f := range sym.Facts {
			if f.Kind == MarkLoop {
				loop := &LoopSite{Symbol: sym.ID, File: sym.File, Line: f.Line}
				for _, h := range s.reachIO(ix, f.Value) {
					hs, ok := ix.Symbol(h.Symbol)
					if !ok || h.Symbol == sym.ID || !keep(hs) {
						continue
					}
					i := slices.IndexFunc(hs.Facts, func(hf Fact) bool { return MarkKindOf(hf) == h.Kind })
					out = append(out, site{sym: hs, fact: hs.Facts[i], kind: h.Kind, loop: loop, path: append([]string{sym.ID}, h.Path...)})
				}
				continue
			}
			kind := MarkKindOf(f)
			if kind == "" {
				continue
			}
			st := site{sym: sym, fact: f, kind: kind, path: []string{sym.ID}}
			if f.InLoop {
				st.loop = &LoopSite{Symbol: sym.ID, File: sym.File, Line: f.Line}
			}
			out = append(out, st)
		}
	}
	return out
}

// lower makes the risk one step lower for a match by name or a guess, and for an index that covers the columns.
func (s *costScanner) lower(f *Finding, c candidate) {
	if f.Risk == RiskGain {
		return
	}
	switch c.st.fact.Conf {
	case "name":
		f.Risk, f.Lowered = lowerRisk(f.Risk), append(f.Lowered, "conf-name")
		f.Detail += "; the match is by name only, so the risk is one step lower"
	case "guess":
		f.Risk, f.Lowered = lowerRisk(f.Risk), append(f.Lowered, "conf-guess")
		f.Detail += "; the match is a guess, so the risk is one step lower"
	}
	switch f.Rule {
	case "sql-in-loop", "sql-changed", "new-join", "new-scan":
		if a := answered(s.head, c.st.fact); a != "" {
			f.Risk, f.Answered, f.Lowered = lowerRisk(f.Risk), a, append(f.Lowered, "index")
		}
	}
}

// entries sets the entry labels above the loop owner, or above the symbol when there is no loop.
func (s *costScanner) entries(ix *Index, f *Finding) {
	owner := f.Symbol
	if f.Loop != nil {
		owner = f.Loop.Symbol
	}
	labels := map[string]bool{}
	for _, i := range s.entriesBelow(ix)[owner] {
		labels[ix.EntryLabel(ix.Entries[i])] = true
	}
	list := sortedKeys(labels)
	f.EntryCount = len(list)
	f.Entries = list[:min(maxEntries, len(list))]
}

// passKinds tells whether a finding passes the kinds filter.
func (s *costScanner) passKinds(f Finding) bool {
	if len(s.o.Kinds) == 0 || slices.Contains(s.o.Kinds, f.Mark.Kind) {
		return true
	}
	return f.Loop != nil && slices.Contains(s.o.Kinds, MarkLoop)
}

// reachIO gives the I/O hits below a loop callee, loopReach levels deep, with a cache for each index.
func (s *costScanner) reachIO(ix *Index, id string) []reachHit {
	cache := s.reach[ix]
	if cache == nil {
		cache = map[string][]reachHit{}
		s.reach[ix] = cache
	}
	if hits, ok := cache[id]; ok {
		return hits
	}
	hits := ix.reachIO(id, loopReach)
	cache[id] = hits
	return hits
}

// entriesBelow maps each symbol to the indexes of the entries above it: a walk down from each entry, requestReach
// levels below the entry symbol. impl edges do not count. An entry in a test file counts for nothing.
func (s *costScanner) entriesBelow(ix *Index) map[string][]int {
	if m, ok := s.below[ix]; ok {
		return m
	}
	m := map[string][]int{}
	for i, e := range ix.Entries {
		if sym, ok := ix.Symbol(e.Symbol); !ok || sym.inTest() || IsTestPath(e.File) {
			continue
		}
		seen := map[string]bool{e.Symbol: true}
		level := []string{e.Symbol}
		for d := 0; d <= requestReach && len(level) > 0; d++ {
			var next []string
			for _, x := range level {
				m[x] = append(m[x], i)
				for _, c := range ix.Callees(x) {
					if c.Via != "impl" && !seen[c.To] {
						seen[c.To] = true
						next = append(next, c.To)
					}
				}
			}
			level = next
		}
	}
	s.below[ix] = m
	return m
}
