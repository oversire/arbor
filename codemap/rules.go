package codemap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// RulesVersion is the version of the cost rules. A change of a rule or of its text increases it.
const RulesVersion = 1

const (
	// requestReach is the number of call levels below an http entry that net-in-request reads.
	requestReach = 8
	// sharedReaders is the number of readers that makes a view shared.
	sharedReaders = 3
)

// Rule is one cost rule of the scan. Kind is the mark kind of the main fact. A Diff rule runs only in diff mode.
// Check is the question for the reviewer.
type Rule struct {
	Name    string `json:"name"`
	Risk    string `json:"risk"`
	Diff    bool   `json:"diff"`
	Kind    string `json:"kind"`
	Check   string `json:"check"`
	Summary string `json:"summary"`

	keyless bool   // the finding ID has no key
	state   string // the mark state of a Diff rule
	match   func(*costScanner, *Index, site) bool
	detail  func(*costScanner, site, *Finding) string
}

// site is one place that a rule reads: a main fact of a symbol, with the loop around it when there is one.
// path holds the symbol IDs from the loop owner, or from sym, down to sym.
type site struct {
	sym  Symbol
	fact Fact
	kind string
	loop *LoopSite
	path []string
}

const (
	flagCross     = "cross"
	flagFnFilter  = "fn-on-filter"
	flagNoTimeout = "no-timeout"
	flagNoLimit   = "no-limit"
)

// Rules gives the rules in their fixed order. The first rule that matches a site gives the finding.
//
//nolint:gocyclo,funlen // a flat table of rules, each with small functions
func Rules() []Rule {
	return []Rule{
		loopRule("sql-in-loop", MarkSQL, "How many times can this loop run? Can one query read or change all the rows?", "A query runs one time for each pass of a loop."),
		loopRule("out-in-loop", MarkOut, "How many calls can this loop make? Can one batch call do the work?", "A network call runs one time for each pass of a loop."),
		loopRule("file-in-loop", MarkFile, "How many files can this loop read or write? Can one read or write do the work?", "A file read or write runs one time for each pass of a loop."),
		loopRule("exe-in-loop", MarkExe, "How many processes can this loop start? Can one process do the work?", "A process starts one time for each pass of a loop."),
		{
			Name: "go-in-loop-no-limit", Risk: RiskHigh, Kind: MarkConc,
			Check:   "How many goroutines can this loop start? What limits them?",
			Summary: "A loop starts goroutines, and the function has no limit.",
			match: func(_ *costScanner, _ *Index, st site) bool {
				return st.loop != nil && st.fact.Kind == MarkConc && st.fact.Value == "go" && st.fact.InLoop && hasFlag(st.fact, flagNoLimit)
			},
			detail: func(_ *costScanner, st site, f *Finding) string {
				return fmt.Sprintf("%sCONC \"go\", one time for each pass of the loop at %s:%d, with no limit", statePrefix(f.Mark.State), st.loop.File, st.loop.Line)
			},
		},
		{
			Name: "incremental-filter-removed", Risk: RiskHigh, Diff: true, Kind: MarkMat, keyless: true, state: StateChanged,
			Check:   "Does each run now read the full source? Is this on purpose?",
			Summary: "An incremental model lost its is_incremental() filter.",
			match: func(s *costScanner, _ *Index, st site) bool {
				if st.fact.Kind != MarkMat || st.fact.Value != "incremental" || hasFact(st.sym, "incr") {
					return false
				}
				b, ok := s.base.Symbol(st.sym.ID)
				return ok && hasFact(b, "incr")
			},
			detail: func(*costScanner, site, *Finding) string {
				return "the is_incremental() filter is gone, and the model is still incremental"
			},
		},
		{
			Name: "cross-join", Risk: RiskHigh, Kind: MarkJoin,
			Check:   "How many rows does each side have? Is the cross join on purpose?",
			Summary: "A query joins two tables with no join condition.",
			match: func(_ *costScanner, _ *Index, st site) bool {
				return st.kind == MarkJoin && hasFlag(st.fact, flagCross)
			},
			detail: func(_ *costScanner, st site, f *Finding) string {
				return fmt.Sprintf("%scross join %q", statePrefix(f.Mark.State), st.fact.Value)
			},
		},
		{
			Name: "net-in-request", Risk: RiskMedium, Kind: MarkOut,
			Check:   "Can this run after the response, or with a timeout?",
			Summary: "A network call, a process or a wait is at most 8 call levels below an HTTP handler.",
			match: func(s *costScanner, ix *Index, st site) bool {
				if st.kind != MarkOut && st.kind != MarkExe && st.kind != MarkWait {
					return false
				}
				return slices.ContainsFunc(s.entriesBelow(ix)[st.sym.ID], func(i int) bool { return ix.Entries[i].Kind == "http" })
			},
			detail: func(_ *costScanner, st site, f *Finding) string {
				text := fmt.Sprintf("%s%s %q in the request path", statePrefix(f.Mark.State), strings.ToUpper(st.kind), st.fact.Value)
				if hasFlag(st.fact, flagNoTimeout) {
					text += "; it has no timeout"
				}
				return text
			},
		},
		{
			Name: "sql-changed", Risk: RiskMedium, Diff: true, Kind: MarkSQL, state: StateChanged,
			Check:   "Is there an index for the new filter or join? How many rows can come back?",
			Summary: "The SQL text of a query changed.",
			match: func(s *costScanner, _ *Index, st site) bool {
				_, ok := s.oldSQL(st)
				return ok
			},
			detail: func(s *costScanner, st site, f *Finding) string {
				f.Mark.Base, _ = s.oldSQL(st)
				return fmt.Sprintf("the SQL text changed from %q to %q", f.Mark.Base, st.fact.Detail)
			},
		},
		{
			Name: "client-no-timeout", Risk: RiskMedium, Kind: MarkOut,
			Check:   "What stops this call when the server does not answer?",
			Summary: "A network call has no timeout.",
			match: func(_ *costScanner, _ *Index, st site) bool {
				return st.kind == MarkOut && hasFlag(st.fact, flagNoTimeout)
			},
			detail: func(_ *costScanner, st site, _ *Finding) string {
				return fmt.Sprintf("%s %q has no timeout", strings.ToUpper(st.kind), st.fact.Value)
			},
		},
		{
			Name: "mat-changed", Risk: RiskMedium, Diff: true, Kind: MarkMat, keyless: true, state: StateChanged,
			Check:   "Who reads this model, and how often does it build now?",
			Summary: "The materialization of a model changed.",
			match: func(s *costScanner, _ *Index, st site) bool {
				_, ok := s.oldMat(st)
				return ok
			},
			detail: func(s *costScanner, st site, f *Finding) string {
				f.Mark.Base, _ = s.oldMat(st)
				return fmt.Sprintf("the materialization changed from %s to %s", f.Mark.Base, st.fact.Value)
			},
		},
		{
			Name: "new-join", Risk: RiskMedium, Diff: true, Kind: MarkJoin, state: StateNew,
			Check:   "Is there an index on the join columns? Can the join make more rows?",
			Summary: "A query has a new join.",
			match: func(s *costScanner, _ *Index, st site) bool {
				return st.kind == MarkJoin && !hasFlag(st.fact, flagCross) &&
					!s.inBase(st, func(f Fact) bool { return f.Kind == st.fact.Kind && f.Value == st.fact.Value })
			},
			detail: func(_ *costScanner, st site, _ *Finding) string {
				return fmt.Sprintf("new join %q", st.fact.Value)
			},
		},
		{
			Name: "new-scan", Risk: RiskMedium, Diff: true, Kind: MarkScan, state: StateNew,
			Check:   "How large is this table? Can a filter use an index?",
			Summary: "A query has a new full scan, or a new function on a filter column.",
			match: func(s *costScanner, _ *Index, st site) bool {
				return st.kind == MarkScan && !s.inBase(st, func(f Fact) bool {
					return f.Kind == st.fact.Kind && f.Value == st.fact.Value && slices.Equal(f.Flags, st.fact.Flags)
				})
			},
			detail: func(_ *costScanner, st site, _ *Finding) string {
				if hasFlag(st.fact, flagFnFilter) {
					return fmt.Sprintf("a function on a filter column of %q", st.fact.Value)
				}
				return fmt.Sprintf("new full scan of %q", st.fact.Value)
			},
		},
		{
			Name: "sort-in-shared-view", Risk: RiskMedium, Kind: MarkSort,
			Check:   "Each reader runs this sort again. Can this model be a table, or can the sort move to the readers?",
			Summary: "A view that 3 or more models read has a sort.",
			match: func(_ *costScanner, ix *Index, st site) bool {
				return st.kind == MarkSort && hasFactValue(st.sym, MarkMat, "view") && ix.readers(st.sym.ID) >= sharedReaders
			},
			detail: func(s *costScanner, st site, _ *Finding) string {
				return fmt.Sprintf("the view sorts %q, and %d models read it", st.fact.Value, s.head.readers(st.sym.ID))
			},
		},
		{
			Name: "cpu-in-loop", Risk: RiskLow, Kind: MarkCPU,
			Check:   "How many times can this loop run? Can the work move out of the loop?",
			Summary: "CPU work runs one time for each pass of a loop.",
			match: func(_ *costScanner, _ *Index, st site) bool {
				return st.kind == MarkCPU && st.fact.InLoop
			},
			detail: func(_ *costScanner, st site, f *Finding) string {
				return fmt.Sprintf("%sCPU work %q in a loop", statePrefix(f.Mark.State), st.fact.Value)
			},
		},
		{
			Name: "jinja-loop", Risk: RiskLow, Kind: MarkLoop,
			Check:   "How many SQL blocks can this loop make?",
			Summary: "A Jinja loop makes SQL.",
			match: func(_ *costScanner, _ *Index, st site) bool {
				return st.fact.Kind == "jinja"
			},
			detail: func(_ *costScanner, st site, _ *Finding) string {
				return fmt.Sprintf("Jinja loop %q", st.fact.Value)
			},
		},
		{
			Name: "star-in-shared-model", Risk: RiskLow, Kind: MarkStar,
			Check:   "Do the readers need all the columns?",
			Summary: "A model that other models read has SELECT *.",
			match: func(_ *costScanner, ix *Index, st site) bool {
				return st.kind == MarkStar && hasFact(st.sym, MarkMat) && ix.readers(st.sym.ID) >= 1
			},
			detail: func(s *costScanner, st site, _ *Finding) string {
				return fmt.Sprintf("SELECT * from %q, and %d models read it", st.fact.Value, s.head.readers(st.sym.ID))
			},
		},
		{
			Name: ruleCostRemoved, Risk: RiskGain, Diff: true, Kind: "",
			Summary: "A High or Medium finding of the base is gone.",
		},
	}
}

const ruleCostRemoved = "cost-removed"

// RuleKinds gives the kinds that the kinds filter of a scan accepts.
func RuleKinds() []string {
	return []string{MarkSQL, MarkFile, MarkOut, MarkExe, MarkLoop, MarkConc, MarkWait, MarkCPU, MarkJoin, MarkScan, MarkStar, MarkSort, MarkMat}
}

// FindingID gives the ID of a finding: <rule>:<symbol>:<h>. h is the first 8 hex digits of the sha256 of the five
// values. The ID has no file and no line, so a move keeps it. loop is the loop owner symbol, or "".
func FindingID(rule, symbol, kind, key, loop string) string {
	sum := sha256.Sum256([]byte(rule + "\x00" + symbol + "\x00" + kind + "\x00" + key + "\x00" + loop))
	return rule + ":" + symbol + ":" + hex.EncodeToString(sum[:4])
}

// loopRule makes a rule for an I/O fact in a loop: in the loop body, or in a callee of the loop, loopReach levels deep.
func loopRule(name, kind, check, summary string) Rule {
	return Rule{
		Name: name, Risk: RiskHigh, Kind: kind, Check: check, Summary: summary,
		match: func(_ *costScanner, _ *Index, st site) bool {
			return st.loop != nil && st.kind == kind
		},
		detail: func(_ *costScanner, st site, f *Finding) string {
			return fmt.Sprintf("%s%s %q, one time for each pass of the loop at %s:%d", statePrefix(f.Mark.State), strings.ToUpper(kind), st.fact.Value, st.loop.File, st.loop.Line)
		},
	}
}

// codeHash gives the first 16 hex digits of the sha256 of the hashes of the symbols of path, in order.
func codeHash(ix *Index, path []string) string {
	h := sha256.New()
	for _, id := range path {
		s, _ := ix.Symbol(id)
		h.Write([]byte(s.Hash + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// lowerRisk gives the risk one step lower. Low stays low, and a gain does not change.
func lowerRisk(r string) string {
	switch r {
	case RiskHigh:
		return RiskMedium
	case RiskMedium:
		return RiskLow
	}
	return r
}

func riskRank(r string) int {
	return slices.Index([]string{RiskHigh, RiskMedium, RiskLow, RiskGain}, r)
}

func statePrefix(state string) string {
	if state == StateNew || state == StateChanged {
		return state + " "
	}
	return ""
}

func hasFlag(f Fact, flag string) bool {
	return slices.Contains(f.Flags, flag)
}

func hasFact(s Symbol, kind string) bool {
	return slices.ContainsFunc(s.Facts, func(f Fact) bool { return f.Kind == kind })
}

func hasFactValue(s Symbol, kind, value string) bool {
	return slices.ContainsFunc(s.Facts, func(f Fact) bool { return f.Kind == kind && f.Value == value })
}

// readers counts the callers of a symbol that are not tests.
func (ix *Index) readers(id string) int {
	n := 0
	for _, c := range ix.Callers(id) {
		if s, ok := ix.Symbol(c.From); ok && !s.inTest() {
			n++
		}
	}
	return n
}

// inBase tells whether the symbol of the site has a fact in the base that keep accepts.
func (s *costScanner) inBase(st site, keep func(Fact) bool) bool {
	b, ok := s.base.Symbol(st.sym.ID)
	return ok && slices.ContainsFunc(b.Facts, keep)
}

// oldSQL gives the base detail of an SQL fact whose text changed: the base symbol has an SQL fact with the same
// value and another detail, and no SQL fact with the same value and the same detail.
func (s *costScanner) oldSQL(st site) (string, bool) {
	if st.kind != MarkSQL {
		return "", false
	}
	b, ok := s.base.Symbol(st.sym.ID)
	if !ok {
		return "", false
	}
	old, found := "", false
	for _, f := range b.Facts {
		if MarkKindOf(f) != MarkSQL || f.Value != st.fact.Value {
			continue
		}
		if f.Detail == st.fact.Detail {
			return "", false
		}
		if !found {
			old, found = f.Detail, true
		}
	}
	return old, found
}

// oldMat gives the base value of a mat fact when it is not the same as the head value.
func (s *costScanner) oldMat(st site) (string, bool) {
	if st.fact.Kind != MarkMat {
		return "", false
	}
	b, ok := s.base.Symbol(st.sym.ID)
	if !ok {
		return "", false
	}
	for _, f := range b.Facts {
		if f.Kind == MarkMat {
			return f.Value, f.Value != st.fact.Value
		}
	}
	return "", false
}

// answered gives the index that covers a column of the fact, or "". The head index gives the tables.
func answered(ix *Index, f Fact) string {
	for _, col := range f.Cols {
		i := strings.LastIndex(col, ".")
		if i < 0 {
			continue
		}
		t, ok := ix.Table(col[:i])
		if !ok {
			continue
		}
		for _, in := range t.Indexes {
			if len(in.Columns) > 0 && strings.EqualFold(in.Columns[0], col[i+1:]) {
				return fmt.Sprintf("index %s on %s(%s) at %s:%d", in.Name, t.Name, strings.Join(in.Columns, ", "), in.File, in.Line)
			}
		}
	}
	return ""
}
