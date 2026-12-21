package files

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oversire/arbor/internal/git"
)

// Diff modes.
const (
	ModeAll         = "all"
	ModeCommits     = "commits"
	ModeUncommitted = "uncommitted"
	ModeCommit      = "commit"

	maxCommits = 500
	toWorktree = "worktree"
)

// DiffQuery picks what to compare. Mode is one of all, commits, uncommitted and commit.
// Base is a ref name. Commit is for the mode commit. Path limits the diff to a file or a folder.
type DiffQuery struct {
	Base, Mode, Commit, Path string
	Context                  int
	IgnoreWhitespace, Stat   bool
}

// Line is one line of a hunk. Kind is context, add or del. Old is 0 for an add. New is 0 for a del.
type Line struct {
	Kind string `json:"kind"`
	Old  int    `json:"old"`
	New  int    `json:"new"`
	Text string `json:"text"`
}

// Hunk is one block of changed lines. ID stays the same while the text of the hunk stays the same.
type Hunk struct {
	ID           string `json:"id"`
	Section      string `json:"section"`
	OldStart     int    `json:"old_start"`
	OldLines     int    `json:"old_lines"`
	NewStart     int    `json:"new_start"`
	NewLines     int    `json:"new_lines"`
	Lines        []Line `json:"lines"`
	NoNewlineOld bool   `json:"no_newline_old"`
	NoNewlineNew bool   `json:"no_newline_new"`
}

// FileDiff is the diff of one file. Status is added, modified, deleted, renamed, copied, type_changed or untracked.
// A binary, a truncated or a stat-only file has no hunks.
type FileDiff struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path"`
	Status    string `json:"status"`
	OldMode   string `json:"old_mode"`
	NewMode   string `json:"new_mode"`
	Binary    bool   `json:"binary"`
	Generated bool   `json:"generated"`
	Truncated bool   `json:"truncated"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Hunks     []Hunk `json:"hunks"`
}

// Commit is one commit of the mode menu.
type Commit struct {
	SHA     string    `json:"sha"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
}

// DiffStats are the totals of a diff.
type DiffStats struct {
	Files     int `json:"files"`
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

// Diff is the result of Service.Diff. To is a sha or "worktree". Commits is merge_base..HEAD, newest first.
type Diff struct {
	Ref     string     `json:"ref"`
	Mode    string     `json:"mode"`
	From    string     `json:"from"`
	To      string     `json:"to"`
	Base    Base       `json:"base"`
	Head    string     `json:"head"`
	Files   []FileDiff `json:"files"`
	Stats   DiffStats  `json:"stats"`
	Commits []Commit   `json:"commits"`
}

// filePatch is one `diff --git` part of a patch.
type filePatch struct {
	header           string
	oldMode, newMode string
	binary           bool
	hunks            []Hunk
}

// generatedNames are the files that fold in a diff without a `linguist-generated` attribute.
var generatedNames = []string{"go.sum", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock", "Package.resolved"} //nolint:gochecknoglobals // read-only list

var statusNames = map[string]string{ //nolint:gochecknoglobals // read-only map
	"A": "added", "M": "modified", "D": "deleted", "R": "renamed", "C": "copied", "T": "type_changed",
}

// Diff compares the checkout with a base. fallback is the base ref when q.Base is empty.
func (s *Service) Diff(ctx context.Context, c Checkout, q DiffQuery, fallback string) (Diff, error) {
	if q.Mode == "" {
		q.Mode = ModeAll
	}
	if c.Ref != "" && q.Mode != ModeAll {
		return Diff{}, fmt.Errorf("%w: a ref works with the mode %s only", ErrBadQuery, ModeAll)
	}
	spec, err := s.clean(c, q.Path)
	if err != nil {
		return Diff{}, err
	}
	base, err := s.Base(ctx, c, q.Base, fallback)
	if err != nil {
		return Diff{}, err
	}
	head, err := s.git.ResolveCommit(ctx, c.Dir, headRef)
	if err != nil {
		return Diff{}, fmt.Errorf("diff %s: %w", c.Dir, err)
	}
	d := Diff{Ref: c.Ref, Mode: q.Mode, Base: base, Head: head, Files: []FileDiff{}, Commits: []Commit{}}
	args, err := s.rangeArgs(ctx, c, q, &d)
	if err != nil {
		return d, err
	}
	if d.Files, err = s.tracked(ctx, c, args, q, spec); err != nil {
		return d, err
	}
	if c.Ref == "" && (q.Mode == ModeAll || q.Mode == ModeUncommitted) {
		if err := s.addUntracked(ctx, c, spec, &d); err != nil {
			return d, err
		}
	}
	slices.SortStableFunc(d.Files, func(a, b FileDiff) int { return strings.Compare(a.Path, b.Path) })
	s.finish(ctx, c, q, &d)
	if d.Commits, err = s.commits(ctx, c, base); err != nil {
		return d, err
	}
	return d, nil
}

// rangeArgs gives the revision arguments of `git diff` for the mode and sets From and To.
func (s *Service) rangeArgs(ctx context.Context, c Checkout, q DiffQuery, d *Diff) ([]string, error) {
	mb := d.Base.MergeBase
	switch q.Mode {
	case ModeAll:
		if c.Ref != "" {
			commit, err := s.git.ResolveCommit(ctx, c.Dir, c.Ref)
			if err != nil {
				return nil, fmt.Errorf("diff at %s: %w", c.Ref, err)
			}
			d.From, d.To = mb, commit
			return []string{mb, c.Ref}, nil
		}
		d.From, d.To = mb, toWorktree
		return []string{mb}, nil
	case ModeCommits:
		d.From, d.To = mb, d.Head
		return []string{mb, headRef}, nil
	case ModeUncommitted:
		d.From, d.To = d.Head, toWorktree
		return []string{headRef}, nil
	case ModeCommit:
		if q.Commit == "" {
			return nil, fmt.Errorf("%w: the mode %s needs a commit", ErrBadQuery, ModeCommit)
		}
		sha, err := s.git.ResolveCommit(ctx, c.Dir, q.Commit)
		if err != nil {
			return nil, fmt.Errorf("diff of commit %s: %w", q.Commit, err)
		}
		d.To = sha
		d.From = s.emptyTree(ctx, c)
		if parent, err := s.git.ResolveCommit(ctx, c.Dir, sha+"^"); err == nil {
			d.From = parent
		}
		return []string{d.From, sha}, nil
	}
	return nil, fmt.Errorf("%w: unknown mode %q", ErrBadQuery, q.Mode)
}

// emptyTree gives the id of the empty tree. A root commit has it as its parent for a diff.
func (s *Service) emptyTree(ctx context.Context, c Checkout) string {
	out, err := s.git.Read(ctx, c.Dir, "hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	}
	return strings.TrimSpace(string(out))
}

// tracked gives the diff of the tracked files: the names from `--name-status`, the hunks from the patch.
func (s *Service) tracked(ctx context.Context, c Checkout, args []string, q DiffQuery, spec string) ([]FileDiff, error) {
	names, err := s.nameStatus(ctx, c, args, spec)
	if err != nil || len(names) == 0 {
		return []FileDiff{}, err
	}
	parts, err := s.patch(ctx, c, args, q, spec, names)
	if err != nil {
		return nil, err
	}
	out := make([]FileDiff, 0, len(names))
	for i, ch := range names {
		p := parts[i]
		if q.IgnoreWhitespace && ch.Status == "M" && len(p.hunks) == 0 && !p.binary && p.oldMode == p.newMode {
			continue
		}
		out = append(out, FileDiff{
			Path: ch.Path, OldPath: ch.OldPath, Status: statusNames[ch.Status],
			OldMode: p.oldMode, NewMode: p.newMode, Binary: p.binary, Hunks: p.hunks,
		})
	}
	return out, nil
}

func (s *Service) nameStatus(ctx context.Context, c Checkout, args []string, spec string) ([]Change, error) {
	out, err := s.git.Read(ctx, c.Dir, pathArgs([]string{"diff", "--name-status", "-z", "-M"}, args, spec)...)
	if err != nil {
		return nil, fmt.Errorf("list changes of %s: %w", c.Dir, err)
	}
	return parseNameStatus(out)
}

// patch runs `git diff` for the patch text and gives one part for each name. A name with no part has no text change.
// In stat mode it uses no context lines.
func (s *Service) patch(ctx context.Context, c Checkout, args []string, q DiffQuery, spec string, names []Change) ([]filePatch, error) {
	lines := q.Context
	if q.Stat {
		lines = 0
	}
	head := []string{"diff", "--no-color", "--no-ext-diff", "-M", "--unified=" + strconv.Itoa(max(lines, 0))}
	if q.IgnoreWhitespace {
		head = append(head, "-w")
	}
	out, err := s.git.Read(ctx, c.Dir, pathArgs(head, args, spec)...)
	if err != nil {
		return nil, fmt.Errorf("diff %s: %w", c.Dir, err)
	}
	// With -w, git lists a whitespace-only file in the names but not in the patch, so match by header.
	parts := make([]filePatch, len(names))
	next := 0
	for _, p := range parsePatch(out) {
		k := next
		for k < len(names) && p.header != "a/"+cmp.Or(names[k].OldPath, names[k].Path)+" b/"+names[k].Path {
			k++
		}
		if k == len(names) {
			k = next // a quoted path: keep the order
		}
		if k >= len(names) {
			break
		}
		parts[k], next = *p, k+1
	}
	return parts, nil
}

// pathArgs builds `git [--literal-pathspecs] <head...> <revs...> [-- spec]`.
func pathArgs(head, revs []string, spec string) []string {
	var out []string
	if spec != "" {
		out = append(out, "--literal-pathspecs")
	}
	out = append(out, head...)
	out = append(out, revs...)
	if spec != "" {
		out = append(out, "--", spec)
	}
	return out
}

// addUntracked adds the untracked files as added files, with all lines as add lines.
func (s *Service) addUntracked(ctx context.Context, c Checkout, spec string, d *Diff) error {
	list, err := s.untracked(ctx, c, spec)
	if err != nil {
		return err
	}
	for _, ch := range list {
		fd := FileDiff{Path: ch.Path, Status: "untracked", Hunks: []Hunk{}}
		f, err := s.Read(ctx, c, ch.Path)
		switch {
		case errors.Is(err, ErrNotFound):
			continue
		case err != nil:
			return err
		case f.Binary:
			fd.Binary = true
		case f.TooLarge:
			fd.Truncated = true
		default:
			fd.Hunks = untrackedHunks(f.Text)
		}
		d.Files = append(d.Files, fd)
	}
	return nil
}

// finish counts the lines, sets Generated and Truncated, and fills the stats.
func (s *Service) finish(ctx context.Context, c Checkout, q DiffQuery, d *Diff) {
	generated := s.generated(ctx, c, d.Files)
	total := 0
	for i := range d.Files {
		fd := &d.Files[i]
		fd.Generated = generated[fd.Path]
		if fd.Hunks == nil {
			fd.Hunks = []Hunk{}
		}
		for j := range fd.Hunks {
			h := &fd.Hunks[j]
			h.ID = hunkID(fd.Path, h)
			for _, l := range h.Lines {
				switch l.Kind {
				case "add":
					fd.Additions++
				case "del":
					fd.Deletions++
				}
			}
		}
		if q.Stat || fd.Binary {
			fd.Hunks = []Hunk{}
		}
		if total > s.lim.MaxDiffLines {
			fd.Truncated, fd.Hunks = true, []Hunk{}
		}
		for _, h := range fd.Hunks {
			total += len(h.Lines)
		}
		d.Stats.Additions += fd.Additions
		d.Stats.Deletions += fd.Deletions
	}
	d.Stats.Files = len(d.Files)
}

// generated tells for each path if it is a generated file: by name, or by the attribute linguist-generated.
func (s *Service) generated(ctx context.Context, c Checkout, files []FileDiff) map[string]bool {
	out := map[string]bool{}
	var in bytes.Buffer
	for _, f := range files {
		if slices.Contains(generatedNames, path.Base(f.Path)) {
			out[f.Path] = true
			continue
		}
		in.WriteString(f.Path)
		in.WriteByte(0)
	}
	if in.Len() == 0 {
		return out
	}
	res, err := s.git.Run(ctx, git.Cmd{Dir: c.Dir, Args: []string{"check-attr", "-z", "--stdin", "linguist-generated"}, Stdin: in.Bytes()})
	if err != nil {
		s.log.Warn("check-attr failed", "dir", c.Dir, "err", err)
		return out
	}
	f := splitZ(res)
	for i := 0; i+2 < len(f); i += 3 {
		if f[i+2] == "set" || f[i+2] == "true" {
			out[f[i]] = true
		}
	}
	return out
}

// commits lists merge_base..HEAD, or merge_base..ref for a ref checkout, newest first.
func (s *Service) commits(ctx context.Context, c Checkout, b Base) ([]Commit, error) {
	head := headRef
	if c.Ref != "" {
		head = c.Ref
	}
	out, err := s.git.Read(ctx, c.Dir, "log", "-z", "--max-count="+strconv.Itoa(maxCommits), "--format=%H%x1f%s%x1f%an%x1f%aI", b.MergeBase+".."+head)
	if err != nil {
		return nil, fmt.Errorf("list commits of %s: %w", c.Dir, err)
	}
	list := []Commit{}
	for _, rec := range splitZ(out) {
		f := strings.Split(rec, "\x1f")
		if len(f) != 4 {
			continue
		}
		cm := Commit{SHA: f[0], Subject: f[1], Author: f[2]}
		if t, err := time.Parse(time.RFC3339, f[3]); err == nil {
			cm.Time = t.UTC()
		}
		list = append(list, cm)
	}
	return list, nil
}

// untrackedHunks makes the one hunk of a new file.
func untrackedHunks(text string) []Hunk {
	if text == "" {
		return []Hunk{}
	}
	noNewline := !strings.HasSuffix(text, "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	h := Hunk{NewStart: 1, NewLines: len(lines), NoNewlineNew: noNewline, Lines: make([]Line, len(lines))}
	for i, l := range lines {
		h.Lines[i] = Line{Kind: "add", New: i + 1, Text: l}
	}
	return []Hunk{h}
}

// hunkID is "h_" and 8 hex digits of a hash of the path, the start line and the changed lines.
func hunkID(name string, h *Hunk) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\x00%d\x00", name, h.OldStart)
	for _, l := range h.Lines {
		switch l.Kind {
		case "add":
			fmt.Fprintf(sum, "+%s\n", l.Text)
		case "del":
			fmt.Fprintf(sum, "-%s\n", l.Text)
		}
	}
	return "h_" + hex.EncodeToString(sum.Sum(nil))[:8]
}

// parsePatch splits the output of `git diff` into one part for each `diff --git` header.
func parsePatch(out []byte) []*filePatch {
	var parts []*filePatch
	var cur *filePatch
	var hunk *Hunk
	var oldNo, newNo int
	flush := func() {
		if hunk != nil {
			cur.hunks = append(cur.hunks, *hunk)
		}
		hunk = nil
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(out), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			cur = &filePatch{header: strings.TrimPrefix(line, "diff --git ")}
			parts = append(parts, cur)
		case cur == nil:
		case strings.HasPrefix(line, "@@ "):
			flush()
			if hunk = parseHunkHeader(line); hunk != nil {
				oldNo, newNo = hunk.OldStart, hunk.NewStart
			}
		case hunk == nil:
			parseHeader(cur, line)
		default:
			oldNo, newNo = addLine(hunk, line, oldNo, newNo)
		}
	}
	if cur != nil {
		flush()
	}
	return parts
}

// parseHeader reads one extended header line of a file part.
func parseHeader(p *filePatch, line string) {
	switch {
	case strings.HasPrefix(line, "old mode "):
		p.oldMode = strings.TrimPrefix(line, "old mode ")
	case strings.HasPrefix(line, "new mode "):
		p.newMode = strings.TrimPrefix(line, "new mode ")
	case strings.HasPrefix(line, "new file mode "):
		p.newMode = strings.TrimPrefix(line, "new file mode ")
	case strings.HasPrefix(line, "deleted file mode "):
		p.oldMode = strings.TrimPrefix(line, "deleted file mode ")
	case strings.HasPrefix(line, "Binary files "):
		p.binary = true
	}
}

// parseHunkHeader reads `@@ -a,b +c,d @@ section`. It gives nil for a bad line.
func parseHunkHeader(line string) *Hunk {
	rest := strings.TrimPrefix(line, "@@ ")
	ranges, section, ok := strings.Cut(rest, " @@")
	if !ok {
		return nil
	}
	oldR, newR, ok := strings.Cut(ranges, " ")
	if !ok || !strings.HasPrefix(oldR, "-") || !strings.HasPrefix(newR, "+") {
		return nil
	}
	h := &Hunk{Section: strings.TrimPrefix(section, " "), Lines: []Line{}}
	h.OldStart, h.OldLines = parseRange(oldR[1:])
	h.NewStart, h.NewLines = parseRange(newR[1:])
	return h
}

// parseRange reads "start,count". A missing count is 1.
func parseRange(r string) (start, count int) {
	a, b, hasCount := strings.Cut(r, ",")
	start, _ = strconv.Atoi(a) //nolint:errcheck // a bad number gives 0
	count = 1
	if hasCount {
		count, _ = strconv.Atoi(b) //nolint:errcheck // a bad number gives 0
	}
	return start, count
}

// addLine adds one body line to the hunk and gives the next line numbers.
func addLine(h *Hunk, line string, oldNo, newNo int) (int, int) {
	if line == "" {
		line = " "
	}
	text := line[1:]
	switch line[0] {
	case '+':
		h.Lines = append(h.Lines, Line{Kind: "add", New: newNo, Text: text})
		return oldNo, newNo + 1
	case '-':
		h.Lines = append(h.Lines, Line{Kind: "del", Old: oldNo, Text: text})
		return oldNo + 1, newNo
	case '\\':
		if n := len(h.Lines); n > 0 {
			switch h.Lines[n-1].Kind {
			case "del":
				h.NoNewlineOld = true
			case "add":
				h.NoNewlineNew = true
			default:
				h.NoNewlineOld, h.NoNewlineNew = true, true
			}
		}
		return oldNo, newNo
	}
	h.Lines = append(h.Lines, Line{Kind: "context", Old: oldNo, New: newNo, Text: text})
	return oldNo + 1, newNo + 1
}
