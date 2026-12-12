package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/internal/accept"
	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/scan"
)

// exitFindings is the CLI exit code when a scan has findings at or above --fail-on.
const exitFindings = 5

// ScanResult is the output of `scan`. Failed is true when a finding is at or above FailOn. Markdown is set for
// format md.
type ScanResult struct {
	*codemap.ScanReport
	FailOn   string `json:"fail_on,omitempty"`
	Failed   bool   `json:"failed"`
	Markdown string `json:"markdown,omitempty"`

	format       string
	showAccepted bool
}

// ScanAccepted is the output of `scan accept`.
type ScanAccepted struct {
	Accepted []accept.Entry `json:"accepted"`
}

// ScanReopened is the output of `scan reopen`.
type ScanReopened struct {
	Reopened []string `json:"reopened"`
}

// coster runs the cost scan ops.
type coster struct {
	m   *mapper
	acc *accept.Store
	pub publisher
}

// CostOps gives the ops of the cost scan.
func CostOps(maps *codemap.Store, sc *scan.Service, fs *files.Service, acc *accept.Store, pub publisher) []Op {
	c := &coster{
		m:   &mapper{maps: maps, f: &finder{sc: sc, fs: fs, log: slog.Default().With("source", "ops")}, pub: pub},
		acc: acc, pub: pub,
	}
	worktree := Arg{Name: "worktree", Type: TypeWorktree, Positional: true, Required: true, Help: "worktree id or path"}
	ids := Arg{Name: "id", Type: TypeList, Positional: true, Required: true, Help: "finding ids"}
	base := Arg{Name: "base", Type: TypeString, Help: "base ref; with a base the scan gives only the changes"}
	return []Op{
		{
			Name: "scan", Summary: "Scan a worktree for risky cost: database, disk, network and CPU", Kind: Read, Method: http.MethodGet, Path: "/v1/scan",
			Args: []Arg{
				worktree, base,
				{Name: "format", Type: TypeString, Default: "text", Enum: []string{"text", "json", "md"}, Help: "text form of the output"},
				{Name: "fail_on", Type: TypeString, Enum: []string{codemap.RiskHigh, codemap.RiskMedium, codemap.RiskLow}, Help: "exit 5 when a finding is at this risk or above"},
				{Name: "kinds", Type: TypeList, Enum: codemap.RuleKinds(), Help: "keep only the findings of these mark kinds"},
				{Name: "limit", Type: TypeInt, Help: "most findings to show, 0 is all"},
				{Name: "accepted", Type: TypeBool, Help: "also show the accepted findings"},
			},
			Run: c.scan,
		},
		{
			Name: "scan accept", Summary: "Accept scan findings until their code changes", Kind: Write, Method: http.MethodPost, Path: "/v1/scan/accept",
			Args: []Arg{worktree, ids, base, {Name: "note", Type: TypeText, Help: "the reason; - reads stdin"}},
			Run:  c.accept,
		},
		{
			Name: "scan reopen", Summary: "Show accepted scan findings again", Kind: Write, Method: http.MethodPost, Path: "/v1/scan/reopen",
			Args: []Arg{worktree, ids},
			Run:  c.reopen,
		},
	}
}

func (c *coster) scan(ctx context.Context, in Input) (any, error) {
	wt, b, wi, err := c.m.viewBase(ctx, in, false)
	if err != nil {
		return nil, err
	}
	list, err := c.acc.List(ctx, wt.Path)
	if err != nil {
		return nil, acceptErr(err)
	}
	rep, err := c.report(wt, b, wi, in, accept.Hashes(list))
	if err != nil {
		return nil, err
	}
	r := ScanResult{ScanReport: rep, FailOn: in.String("fail_on"), format: in.String("format"), showAccepted: in.Bool("accepted")}
	r.Failed = r.FailOn != "" && rep.Summary.AtOrAbove(r.FailOn) > 0
	if r.format == "md" {
		r.Markdown = r.markdown()
	}
	return r, nil
}

func (c *coster) accept(ctx context.Context, in Input) (any, error) {
	wt, b, wi, err := c.m.viewBase(ctx, in, false)
	if err != nil {
		return nil, err
	}
	rep, err := c.report(wt, b, wi, in, nil)
	if err != nil {
		return nil, err
	}
	var add []accept.Entry
	for _, id := range in.List("id") {
		i := slices.IndexFunc(rep.Findings, func(f codemap.Finding) bool { return f.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("%w: finding %s is not in the scan of %s", ErrNotFound, id, wt.ID)
		}
		f := rep.Findings[i]
		if f.Risk == codemap.RiskGain {
			return nil, fmt.Errorf("%w: %s: a gain finding needs no accept", ErrValidation, id)
		}
		add = append(add, accept.Entry{ID: f.ID, Rule: f.Rule, Symbol: f.Symbol, CodeHash: f.CodeHash, Note: in.String("note"), Worktree: wt.ID})
	}
	added, err := c.acc.Add(ctx, wt.Path, add)
	if err != nil {
		return nil, acceptErr(err)
	}
	c.pub.Publish(events.Event{Kind: "findings.changed", Worktree: wt.ID})
	return ScanAccepted{Accepted: added}, nil
}

func (c *coster) reopen(ctx context.Context, in Input) (any, error) {
	t, err := c.m.f.target(ctx, in.String("worktree"), "")
	if err != nil {
		return nil, err
	}
	removed, err := c.acc.Remove(ctx, t.wt.Path, in.List("id"))
	if err != nil {
		return nil, acceptErr(err)
	}
	out := ScanReopened{Reopened: []string{}}
	for _, e := range removed {
		out.Reopened = append(out.Reopened, e.ID)
	}
	c.pub.Publish(events.Event{Kind: "findings.changed", Worktree: t.wt.ID})
	return out, nil
}

// report runs the scan. The mode is diff when the caller gives a base.
func (c *coster) report(wt scan.Worktree, b files.Base, wi *codemap.WorktreeIndex, in Input, hashes map[string]string) (*codemap.ScanReport, error) {
	rep, err := codemap.ScanOf(wi, impactOf(wi), codemap.ScanOptions{
		Diff: in.String("base") != "", Kinds: in.List("kinds"), Accepted: hashes, ShowAccepted: in.Bool("accepted"), Limit: in.Int("limit"),
	})
	if err != nil {
		return nil, findErr(err)
	}
	rep.Worktree = wt.ID
	rep.Base.Ref = b.Ref
	rep.Head.Ref = wt.Branch
	return rep, nil
}

// acceptErr maps the errors of the accepted list to the op errors.
func acceptErr(err error) error {
	switch {
	case errors.Is(err, accept.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case errors.Is(err, accept.ErrValidation):
		return fmt.Errorf("%w: %w", ErrValidation, err)
	}
	return findErr(err)
}

// ExitCode gives 5 when a finding is at or above --fail-on.
func (r ScanResult) ExitCode() int {
	if r.Failed {
		return exitFindings
	}
	return 0
}

// Text gives the form that the format arg selects. The text has no time, so each run gives the same bytes.
func (r ScanResult) Text() string {
	switch r.format {
	case "md":
		if r.Markdown != "" {
			return r.Markdown
		}
		return r.markdown()
	case "json":
		var b bytes.Buffer
		Encode(&b, r) //nolint:errcheck // the report has only strings, numbers and lists: it always encodes
		return b.String()
	}
	var b strings.Builder
	b.WriteString(r.header() + "\n")
	for _, f := range r.Findings {
		b.WriteString("\n")
		where := fmt.Sprintf("%s  %s  %s  %s:%d", riskWord(f.Risk), f.Rule, f.Name, f.File, f.Line)
		if f.Accepted {
			where += "  (accepted)"
		}
		if f.Risk == codemap.RiskGain {
			fmt.Fprintf(&b, "%s  %s\n", where, f.Detail)
			continue
		}
		b.WriteString(where + "\n")
		fmt.Fprintf(&b, "    %s\n", f.Detail)
		if len(f.Entries) > 0 {
			fmt.Fprintf(&b, "    from %s\n", entryText(f))
		}
		if f.Answered != "" {
			fmt.Fprintf(&b, "    answered %s\n", f.Answered)
		}
		if len(f.Also) > 0 {
			fmt.Fprintf(&b, "    also %s\n", strings.Join(f.Also, ", "))
		}
		fmt.Fprintf(&b, "    check %s\n", f.Check)
	}
	b.WriteString("\n" + r.summaryLine() + "\n")
	return b.String()
}

func (r ScanResult) header() string {
	head := short(r.Head.Commit)
	if r.Head.Dirty {
		head += " + not committed"
	}
	vers := make([]string, 0, len(r.Versions.Indexers)+1)
	for _, ix := range r.Versions.Indexers {
		vers = append(vers, fmt.Sprintf("%s %d", ix.Lang, ix.Version))
	}
	vers = append(vers, fmt.Sprintf("rules %d", r.Versions.Rules))
	return fmt.Sprintf("scan %s (%s) against %s @ %s, head %s, %s", r.Worktree, r.Mode, r.Base.Ref, short(r.Base.Commit), head, strings.Join(vers, ", "))
}

// summaryLine counts the findings, the hidden accepted findings, the exit code and the findings that the limit cuts.
func (r ScanResult) summaryLine() string {
	s := r.Summary
	total := s.High + s.Medium + s.Low + s.Gain
	parts := []string{fmt.Sprintf("%d findings: %d high, %d medium, %d low, %d gain", total, s.High, s.Medium, s.Low, s.Gain)}
	listed := total
	if r.showAccepted {
		listed += s.Accepted
	} else if s.Accepted > 0 {
		parts = append(parts, fmt.Sprintf("%d accepted, hidden", s.Accepted))
	}
	if cut := listed - s.Shown; cut > 0 {
		parts = append(parts, fmt.Sprintf("%d not shown (--limit)", cut))
	}
	if r.Failed {
		parts = append(parts, fmt.Sprintf("exit %d (--fail-on %s)", exitFindings, r.FailOn))
	}
	return strings.Join(parts, "; ")
}

// markdown gives a pull request comment: a heading, the summary, a table and the limits of the scan.
func (r ScanResult) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### arbor scan: %d findings on %s\n\n", len(r.Findings), mdCell(r.Worktree))
	fmt.Fprintf(&b, "%s. Mode %s, base %s @ %s.\n\n", r.summaryLine(), r.Mode, mdCell(r.Base.Ref), short(r.Base.Commit))
	if len(r.Findings) > 0 {
		b.WriteString("| Risk | Rule | Where | What changed | Check |\n|---|---|---|---|---|\n")
		for _, f := range r.Findings {
			where := fmt.Sprintf("`%s` %s:%d", f.Name, f.File, f.Line)
			if len(f.Entries) > 0 {
				where += "<br>from " + entryText(f)
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", riskWord(f.Risk), f.Rule, mdCell(where), mdCell(f.Detail), mdCell(f.Check))
		}
		b.WriteString("\n")
	}
	b.WriteString("Arbor does not know table sizes or traffic. Each finding asks a question for the reviewer.\n")
	return b.String()
}

// Text prints one line for each accepted finding.
func (r ScanAccepted) Text() string {
	return table(len(r.Accepted), func(i int) []string {
		e := r.Accepted[i]
		return []string{"accepted", e.ID, e.Note}
	})
}

// Text prints one line for each reopened finding.
func (r ScanReopened) Text() string {
	return table(len(r.Reopened), func(i int) []string { return []string{"reopened", r.Reopened[i]} })
}

func riskWord(risk string) string {
	switch risk {
	case codemap.RiskHigh:
		return "▲ HIGH"
	case codemap.RiskMedium:
		return "◆ MEDIUM"
	case codemap.RiskLow:
		return "● LOW"
	}
	return "○ GAIN"
}

// entryText joins the entry labels and tells how many more entries reach the finding.
func entryText(f codemap.Finding) string {
	s := strings.Join(f.Entries, ", ")
	if more := f.EntryCount - len(f.Entries); more > 0 {
		s += fmt.Sprintf(" (+%d more)", more)
	}
	return s
}

// mdCell makes text safe in a Markdown table cell.
func mdCell(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}
