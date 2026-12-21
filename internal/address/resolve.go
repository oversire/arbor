package address

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/oversire/arbor/internal/git"
)

// Workspaces gives the roots of the workspace list.
type Workspaces interface {
	Roots(ctx context.Context) ([]string, error)
}

// Target is the resolved form of an address and the output of the resolve op.
type Target struct {
	Workspace string     `json:"workspace,omitempty"` // absolute root
	Worktree  string     `json:"worktree,omitempty"`  // id below the workspace root; absolute when outside
	Folder    string     `json:"folder,omitempty"`    // changes view, and a folder in no worktree: the folder below the workspace root ("." is the root)
	View      View       `json:"view"`
	Rev       string     `json:"rev,omitempty"`     // blob rev, commit rev, compare head, as written
	Commit    string     `json:"commit,omitempty"`  // full sha of Rev
	Subject   string     `json:"subject,omitempty"` // subject of Commit (commit view)
	Base      string     `json:"base,omitempty"`    // compare base; diff ?base= (a ref or checkout); changes ?base=
	Mode      string     `json:"mode,omitempty"`    // diff ?mode= (all, commits, uncommitted); empty is all
	File      string     `json:"file,omitempty"`    // slash path below the worktree; changes: the sub path below Folder
	Line      int        `json:"line,omitempty"`
	EndLine   int        `json:"end_line,omitempty"`
	Side      Side       `json:"side,omitempty"`
	Parts     []string   `json:"parts,omitempty"`    // changes ?part=, in the given order
	Keep      url.Values `json:"-"`                  // UI keys that pass through: layout, scope, group
	Redirect  string     `json:"redirect,omitempty"` // the canonical url when the input was not canonical
	URL       string     `json:"url"`
}

// Want is the target of `arbor open`.
type Want struct {
	Path    string
	At      string
	Commit  string
	Diff    bool
	Compare string
	Old     bool
}

// Resolver turns addresses and local paths into targets.
type Resolver struct {
	git      *git.Runner
	spaces   Workspaces
	home     string
	loopback func() string
	log      *slog.Logger
}

// NewResolver makes a Resolver. home is $HOME of the hub. loopback gives http://127.0.0.1:<port>.
func NewResolver(g *git.Runner, spaces Workspaces, home string, loopback func() string) *Resolver {
	return &Resolver{git: g, spaces: spaces, home: home, loopback: loopback, log: slog.Default().With("source", "address")}
}

// Resolve turns an address URL, a path address or a local path into a Target.
func (r *Resolver) Resolve(ctx context.Context, target, origin string) (Target, error) {
	if origin == "" {
		origin = r.loopback()
	}
	inputRel := inputRelative(target)
	a, err := Parse(target, r.home)
	if err != nil {
		return Target{}, err
	}
	if a.Legacy {
		rel, ok := r.redirectLegacy(ctx, target, "")
		if !ok || rel == "/" {
			return r.workspacesTarget(origin, inputRel), nil
		}
		if a, err = Parse(rel, r.home); err != nil {
			return Target{}, err
		}
	}
	if a.View == ViewWorkspaces {
		return r.workspacesTarget(origin, inputRel), nil
	}
	a = r.fixSuffix(a)
	root, resolved, ok, err := r.lookupWorkspace(ctx, a.Path)
	if err != nil {
		return Target{}, err
	}
	if !ok {
		return Target{}, r.notInWorkspace(a.Path)
	}
	var t Target
	if a.View == "" {
		t, err = r.resolvePlain(ctx, a, root, resolved)
	} else {
		t, err = r.resolveView(ctx, a, root, resolved)
	}
	if err != nil {
		return Target{}, err
	}
	t.Keep = keepQuery(a.Query)
	t.URL = r.Link(t, origin)
	r.setRedirect(&t, inputRel, origin)
	return t, nil
}

// Build makes the target of `arbor open`.
func (r *Resolver) Build(ctx context.Context, w Want) (Target, error) {
	if err := w.check(); err != nil {
		return Target{}, err
	}
	p, lines, err := cleanWantPath(w.Path)
	if err != nil {
		return Target{}, err
	}
	t, err := r.buildLocation(ctx, w, p)
	if err != nil {
		return Target{}, err
	}
	r.applyBuildLines(&t, w, lines)
	origin := r.loopback()
	t.URL = r.Link(t, origin)
	r.setRedirect(&t, inputRelative(w.Path), origin)
	return t, nil
}

// Link builds origin + path + query + hash for a Target.
func (r *Resolver) Link(t Target, origin string) string {
	if t.View == ViewWorkspaces {
		return joinOrigin(origin, "/")
	}
	var segs []string
	segs = append(segs, pathSegs(r.basePath(t), r.home)...)
	switch t.View {
	case ViewCode, ViewFolder:
		segs = append(segs, slashSegs(t.File)...)
	case ViewBlob:
		segs = append(segs, "-", "blob")
		segs = append(segs, slashSegs(t.Rev)...)
		segs = append(segs, slashSegs(t.File)...)
	case ViewCommit:
		segs = append(segs, "-", "commit")
		segs = append(segs, slashSegs(t.Rev)...)
		segs = append(segs, slashSegs(t.File)...)
	case ViewCompare:
		segs = append(segs, "-", "compare")
		segs = append(segs, slashSegs(t.Base+"..."+t.Rev)...)
		segs = append(segs, slashSegs(t.File)...)
	case ViewDiff:
		segs = append(segs, "-", "diff")
		segs = append(segs, slashSegs(t.File)...)
	case ViewChanges:
		segs = append(segs, "-", "changes")
		segs = append(segs, slashSegs(t.File)...)
	default:
		segs = append(segs, "-", string(t.View))
	}
	path := "/" + strings.Join(segs, "/")
	q := linkQuery(t)
	hash := Lines{Line: t.Line, End: t.EndLine, Side: t.Side}.Hash()
	rel := path
	if q != "" {
		rel += "?" + q
	}
	rel += hash
	return joinOrigin(origin, rel)
}

// Redirect gives the redirect of a page request, or false.
func (r *Resolver) Redirect(ctx context.Context, u *url.URL, referer string) (string, bool) {
	if u == nil {
		return "", false
	}
	esc := u.EscapedPath()
	if esc == "/" && u.Query().Get("wt") != "" {
		return r.redirectLegacy(ctx, u.String(), referer)
	}
	base, lines, ok := SplitLines(esc)
	if !ok {
		return "", false
	}
	if existsOnDisk(esc, r.home) {
		return "", false
	}
	out := base
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	out += lines.Hash()
	return out, true
}

func (w Want) check() error {
	set := 0
	for _, on := range []bool{w.At != "", w.Commit != "", w.Diff, w.Compare != ""} {
		if on {
			set++
		}
	}
	if set > 1 {
		return badAddress("Give only one of --at, --commit, --diff and --compare.")
	}
	if w.Old && w.Commit == "" && !w.Diff && w.Compare == "" {
		return badAddress("--old needs --commit, --diff or --compare.")
	}
	return nil
}

func (w Want) revView() bool {
	return w.At != "" || w.Commit != "" || w.Diff || w.Compare != ""
}

func (r *Resolver) workspacesTarget(origin, inputRel string) Target {
	t := Target{View: ViewWorkspaces}
	t.URL = r.Link(t, origin)
	r.setRedirect(&t, inputRel, origin)
	return t
}

func (r *Resolver) setRedirect(t *Target, inputRel, origin string) {
	rel := strings.TrimPrefix(t.URL, strings.TrimRight(origin, "/"))
	if inputRel != rel {
		t.Redirect = rel
	}
}

// fixSuffix keeps the suffix in the name when the full path exists.
func (r *Resolver) fixSuffix(a Address) Address {
	if !a.Suffix {
		return a
	}
	suffix := ":" + strconv.Itoa(a.Lines.Line)
	if a.Lines.End > 0 {
		suffix += "-" + strconv.Itoa(a.Lines.End)
	}
	if a.View == "" {
		if _, err := os.Stat(a.Path + suffix); err == nil {
			a.Path += suffix
			a.Lines = Lines{}
			a.Suffix = false
		}
		return a
	}
	if a.Rest == "" {
		return a
	}
	fullRest := a.Rest + suffix
	candidate := filepath.Join(a.Path, filepath.FromSlash(unescapeRest(fullRest)))
	if _, err := os.Stat(candidate); err == nil {
		a.Rest = fullRest
		a.Lines = Lines{}
		a.Suffix = false
	}
	return a
}

func (r *Resolver) notInWorkspace(path string) error {
	p := filepath.Clean(path)
	folder := p
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		folder = filepath.Dir(p)
	}
	return &Error{
		Kind: ErrNotInWorkspace,
		Msg: fmt.Sprintf("%s is not in a workspace. Add it with arbor workspace add %s.",
			tilde(r.home, p), tilde(r.home, folder)),
	}
}

func (r *Resolver) resolvePlain(ctx context.Context, a Address, root, resolved string) (Target, error) {
	info, err := os.Stat(resolved)
	if err != nil {
		return Target{}, badAddress(fmt.Sprintf("%s does not exist.", tilde(r.home, a.Path)))
	}
	isDir := info.IsDir()
	t := Target{Workspace: root, View: ViewFolder}
	dir := resolved
	if !isDir {
		dir = filepath.Dir(resolved)
		t.View = ViewCode
	}
	top, err := r.git.TopLevel(ctx, dir)
	switch {
	case err == nil:
		top = realPath(top)
		t.Worktree = relID(root, top)
		rel, rerr := filepath.Rel(top, resolved)
		if rerr != nil {
			return Target{}, fmt.Errorf("relative path of %s: %w", resolved, rerr)
		}
		if rel = filepath.ToSlash(rel); rel != "." {
			t.File = rel
		}
	case errors.Is(err, git.ErrNotRepo):
		t.Worktree = ""
		rel, rerr := filepath.Rel(root, resolved)
		if rerr != nil {
			return Target{}, fmt.Errorf("relative path of %s: %w", resolved, rerr)
		}
		t.Folder = filepath.ToSlash(rel)
		if !isDir {
			t.Folder = filepath.ToSlash(filepath.Dir(rel))
			t.File = filepath.Base(resolved)
			if t.Folder == "." && rel == filepath.Base(resolved) {
				t.Folder = "."
			}
		}
	default:
		return Target{}, fmt.Errorf("find the worktree of %s: %w", resolved, err)
	}
	setLines(&t, a.Lines, false)
	return t, nil
}

func (r *Resolver) resolveView(ctx context.Context, a Address, root, resolved string) (Target, error) {
	if a.View == ViewChanges {
		return r.resolveChanges(a, root, resolved)
	}
	top, err := r.git.TopLevel(ctx, resolved)
	if err != nil {
		if errors.Is(err, git.ErrNotRepo) {
			return Target{}, r.notWorktree(a.Path)
		}
		return Target{}, fmt.Errorf("find the worktree of %s: %w", resolved, err)
	}
	if realPath(top) != resolved {
		return Target{}, r.notWorktree(a.Path)
	}
	t := Target{Workspace: root, Worktree: relID(root, resolved), View: a.View}
	switch a.View {
	case ViewBlob:
		rev, file, commit, err := r.splitRevFile(ctx, resolved, a.Rest)
		if err != nil {
			return Target{}, err
		}
		t.Rev, t.File, t.Commit = rev, file, commit
		setLines(&t, a.Lines, false)
	case ViewCommit:
		rev, file, commit, err := r.splitRevFile(ctx, resolved, a.Rest)
		if err != nil {
			return Target{}, err
		}
		t.Rev, t.File, t.Commit = rev, file, commit
		subject, err := r.commitSubject(ctx, resolved, commit)
		if err != nil {
			return Target{}, err
		}
		t.Subject = subject
		setLines(&t, a.Lines, true)
	case ViewCompare:
		base, err := r.resolveCompare(ctx, resolved, &t, a.Rest)
		if err != nil {
			return Target{}, err
		}
		t.Base = base
		setLines(&t, a.Lines, true)
	case ViewDiff:
		t.File = unescapeRest(a.Rest)
		t.Base = a.Query.Get("base")
		t.Mode = a.Query.Get("mode")
		switch t.Mode {
		case "", "all", "commits", "uncommitted":
		default:
			return Target{}, badAddress("The mode must be all, commits or uncommitted.")
		}
		setLines(&t, a.Lines, true)
	default:
		setLines(&t, a.Lines, false)
	}
	return t, nil
}

func (r *Resolver) resolveChanges(a Address, root, resolved string) (Target, error) {
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return Target{}, fmt.Errorf("relative path of %s: %w", resolved, err)
	}
	t := Target{Workspace: root, View: ViewChanges, Folder: filepath.ToSlash(rel)}
	if f := unescapeRest(a.Rest); f != "" && f != "." {
		t.File = f
	}
	t.Base = a.Query.Get("base")
	for _, part := range a.Query["part"] {
		if !validPart(part) {
			return Target{}, badAddress(fmt.Sprintf("The part %q is not a relative path.", part))
		}
		t.Parts = append(t.Parts, part)
	}
	setLines(&t, a.Lines, false)
	return t, nil
}

func (r *Resolver) resolveCompare(ctx context.Context, dir string, t *Target, rest string) (string, error) {
	baseEsc, headRest, _ := strings.Cut(rest, "...")
	base := unescapeRest(baseEsc)
	if _, err := r.resolveRev(ctx, dir, base); err != nil {
		return "", err
	}
	rev, file, commit, err := r.splitRevFile(ctx, dir, headRest)
	if err != nil {
		return "", err
	}
	t.Rev, t.File, t.Commit = rev, file, commit
	return base, nil
}

func (r *Resolver) splitRevFile(ctx context.Context, dir, rest string) (rev, file, commit string, err error) {
	refs, err := r.refNames(ctx, dir)
	if err != nil {
		return "", "", "", err
	}
	segs := strings.Split(unescapeRest(rest), "/")
	for n := len(segs); n >= 1; n-- {
		candidate := strings.Join(segs[:n], "/")
		if refs[candidate] {
			commit, err := r.resolveRev(ctx, dir, candidate)
			if err != nil {
				return "", "", "", err
			}
			return candidate, strings.Join(segs[n:], "/"), commit, nil
		}
	}
	first := segs[0]
	commit, err = r.resolveRev(ctx, dir, first)
	if err != nil {
		return "", "", "", err
	}
	return first, strings.Join(segs[1:], "/"), commit, nil
}

func (r *Resolver) refNames(ctx context.Context, dir string) (map[string]bool, error) {
	out, err := r.git.Read(ctx, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads", "refs/tags", "refs/remotes")
	if err != nil {
		return nil, fmt.Errorf("list the refs of %s: %w", dir, err)
	}
	refs := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			refs[line] = true
		}
	}
	return refs, nil
}

func (r *Resolver) resolveRev(ctx context.Context, dir, rev string) (string, error) {
	commit, err := r.git.ResolveCommit(ctx, dir, rev)
	if err == nil {
		return commit, nil
	}
	if errors.Is(err, git.ErrUnknownRev) {
		return "", &Error{
			Kind: ErrUnknownRev,
			Msg:  fmt.Sprintf("%s is not a commit, a branch or a tag of %s.", rev, tilde(r.home, dir)),
		}
	}
	return "", fmt.Errorf("resolve %s: %w", rev, err)
}

func (r *Resolver) commitSubject(ctx context.Context, dir, commit string) (string, error) {
	out, err := r.git.Read(ctx, dir, "log", "-1", "--format=%s", commit)
	if err != nil {
		return "", fmt.Errorf("read the subject of %s: %w", commit, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *Resolver) notWorktree(path string) error {
	return &Error{Kind: ErrNotWorktree, Msg: fmt.Sprintf("%s is not a git worktree.", tilde(r.home, path))}
}

func (r *Resolver) buildView(ctx context.Context, t *Target, w Want, top, resolved string, isDir, inRepo bool) error {
	file, err := buildFile(t.Workspace, resolved, top, isDir, inRepo)
	if err != nil {
		return err
	}
	switch {
	case w.At != "":
		return r.buildAt(ctx, t, w.At, top, file)
	case w.Commit != "":
		return r.buildCommit(ctx, t, w.Commit, top, file)
	case w.Diff:
		t.View, t.File = ViewDiff, file
		return nil
	case w.Compare != "":
		return r.buildCompare(ctx, t, w.Compare, top, file)
	}
	if isDir {
		t.View = ViewFolder
		if inRepo {
			t.File = file
		}
		return nil
	}
	t.View, t.File = ViewCode, file
	return nil
}

func (r *Resolver) buildAt(ctx context.Context, t *Target, rev, top, file string) error {
	commit, err := r.resolveRev(ctx, top, rev)
	if err != nil {
		return err
	}
	t.View, t.Rev, t.Commit, t.File = ViewBlob, rev, commit, file
	return nil
}

func (r *Resolver) buildCommit(ctx context.Context, t *Target, rev, top, file string) error {
	commit, err := r.resolveRev(ctx, top, rev)
	if err != nil {
		return err
	}
	subject, err := r.commitSubject(ctx, top, commit)
	if err != nil {
		return err
	}
	t.View, t.Rev, t.Commit, t.Subject, t.File = ViewCommit, rev, commit, subject, file
	return nil
}

func (r *Resolver) buildCompare(ctx context.Context, t *Target, spec, top, file string) error {
	base, head, ok := strings.Cut(spec, "...")
	if !ok || base == "" || head == "" {
		return badAddress("Give --compare as BASE...HEAD.")
	}
	commit, err := r.resolveRev(ctx, top, head)
	if err != nil {
		return err
	}
	if _, err := r.resolveRev(ctx, top, base); err != nil {
		return err
	}
	t.View, t.Base, t.Rev, t.Commit, t.File = ViewCompare, base, head, commit, file
	return nil
}

func cleanWantPath(raw string) (string, Lines, error) {
	p := filepath.Clean(raw)
	if !filepath.IsAbs(p) {
		return "", Lines{}, badAddress("Give an absolute path.")
	}
	if _, err := os.Stat(p); err == nil {
		return p, Lines{}, nil
	}
	if base, lines, ok := SplitLines(p); ok {
		return base, lines, nil
	}
	return p, Lines{}, nil
}

func (r *Resolver) buildLocation(ctx context.Context, w Want, p string) (Target, error) {
	root, resolved, ok, err := r.lookupWorkspace(ctx, p)
	if err != nil {
		return Target{}, err
	}
	if !ok {
		return Target{}, r.notInWorkspace(p)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && (w.At != "" || w.Commit != "") {
			return r.buildMissing(ctx, w, p, resolved, root)
		}
		return Target{}, badAddress(fmt.Sprintf("%s does not exist.", tilde(r.home, p)))
	}
	isDir := info.IsDir()
	if w.At != "" && isDir {
		return Target{}, badAddress("--at needs a file.")
	}
	inRepo, top, err := r.worktreeTop(ctx, resolved, isDir)
	if err != nil {
		return Target{}, err
	}
	if w.revView() && !inRepo {
		return Target{}, &Error{Kind: ErrNotWorktree, Msg: fmt.Sprintf("%s is not a git worktree.", tilde(r.home, p))}
	}
	t := Target{Workspace: root}
	if inRepo {
		t.Worktree = relID(root, top)
	} else {
		t.Folder = folderOf(root, resolved, isDir)
	}
	if err := r.buildView(ctx, &t, w, top, resolved, isDir, inRepo); err != nil {
		return Target{}, err
	}
	return t, nil
}

// buildMissing makes the target of a file that is not in the working tree, for --at or --commit.
func (r *Resolver) buildMissing(ctx context.Context, w Want, p, resolved, root string) (Target, error) {
	dir := filepath.Dir(resolved)
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	inRepo, top, err := r.worktreeTop(ctx, dir, true)
	if err != nil {
		return Target{}, err
	}
	if !inRepo {
		return Target{}, &Error{Kind: ErrNotWorktree, Msg: fmt.Sprintf("%s is not a git worktree.", tilde(r.home, p))}
	}
	t := Target{Workspace: root, Worktree: relID(root, top)}
	if err := r.buildView(ctx, &t, w, top, resolved, false, true); err != nil {
		return Target{}, err
	}
	return t, nil
}

func (r *Resolver) applyBuildLines(t *Target, w Want, lines Lines) {
	if lines.Line == 0 {
		if w.Old {
			t.Side = SideOld
		}
		return
	}
	allowOld := t.View == ViewDiff || t.View == ViewCommit || t.View == ViewCompare
	if w.Old && allowOld {
		lines.Side = SideOld
	}
	setLines(t, lines, allowOld)
}

func buildFile(workspace, resolved, top string, isDir, inRepo bool) (string, error) {
	if inRepo {
		rel, err := filepath.Rel(top, resolved)
		if err != nil {
			return "", fmt.Errorf("relative path of %s: %w", resolved, err)
		}
		if rel = filepath.ToSlash(rel); rel != "." {
			return rel, nil
		}
		return "", nil
	}
	if isDir {
		return "", nil
	}
	rel, err := filepath.Rel(workspace, resolved)
	if err != nil {
		return "", fmt.Errorf("relative path of %s: %w", resolved, err)
	}
	return filepath.Base(rel), nil
}

func (r *Resolver) worktreeTop(ctx context.Context, resolved string, isDir bool) (bool, string, error) {
	dir := resolved
	if !isDir {
		dir = filepath.Dir(resolved)
	}
	top, err := r.git.TopLevel(ctx, dir)
	if errors.Is(err, git.ErrNotRepo) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("find the worktree of %s: %w", resolved, err)
	}
	return true, realPath(top), nil
}

func (r *Resolver) lookupWorkspace(ctx context.Context, path string) (root, resolved string, ok bool, err error) {
	roots, err := r.spaces.Roots(ctx)
	if err != nil {
		return "", "", false, fmt.Errorf("read workspaces: %w", err)
	}
	resolved = resolveExisting(path)
	best := ""
	for _, rt := range roots {
		rt = realPath(rt)
		if holds(rt, resolved) && len(rt) > len(best) {
			best = rt
		}
	}
	if best == "" {
		return "", resolved, false, nil
	}
	return best, resolved, true, nil
}

func (r *Resolver) basePath(t Target) string {
	if t.View == ViewChanges {
		return joinBelow(t.Workspace, t.Folder)
	}
	if filepath.IsAbs(t.Worktree) {
		return t.Worktree
	}
	if t.Worktree != "" && t.Worktree != "." {
		return joinBelow(t.Workspace, t.Worktree)
	}
	if t.Worktree == "." {
		return t.Workspace
	}
	if t.Folder != "" {
		return joinBelow(t.Workspace, t.Folder)
	}
	return t.Workspace
}

func (r *Resolver) redirectLegacy(ctx context.Context, rawURL, referer string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	q := u.Query()
	wt := q.Get("wt")
	if wt == "" {
		return "", false
	}
	workspace := ""
	if !filepath.IsAbs(wt) {
		workspace = r.workspaceOfReferer(ctx, u, referer)
		if workspace == "" {
			candidates, err := r.worktreeWorkspaces(ctx, wt)
			if err != nil {
				r.log.Debug("find legacy worktree", "wt", wt, "err", err)
				return "", false
			}
			if len(candidates) != 1 {
				return "/", true
			}
			workspace = candidates[0]
		}
	}
	t := Target{Workspace: workspace, Worktree: filepath.ToSlash(filepath.Clean(wt)), Keep: url.Values{}}
	if filepath.IsAbs(wt) {
		t.Worktree = wt
	}
	f := q.Get("f")
	switch kind := q.Get("kind"); kind {
	case "diff":
		t.View, t.File, t.Base, t.Mode = ViewDiff, f, q.Get("base"), q.Get("mode")
	case "clean", "flow", "map", "scan":
		t.View = View(kind)
	default:
		if ref := q.Get("ref"); ref != "" {
			t.View, t.Rev, t.File = ViewBlob, ref, f
		} else {
			t.View, t.File = ViewCode, f
		}
	}
	for _, key := range []string{"layout", "scope", "group"} {
		if v := q.Get(key); v != "" {
			t.Keep.Set(key, v)
		}
	}
	return r.Link(t, ""), true
}

func (r *Resolver) workspaceOfReferer(ctx context.Context, u *url.URL, referer string) string {
	if referer == "" {
		return ""
	}
	ref, err := url.Parse(referer)
	if err != nil {
		return ""
	}
	if ref.IsAbs() {
		if u.Host != "" && ref.Host != u.Host {
			return ""
		}
	} else if !strings.HasPrefix(referer, "/") {
		return ""
	}
	a, err := Parse(referer, r.home)
	if err != nil {
		return ""
	}
	root, _, ok, err := r.lookupWorkspace(ctx, a.Path)
	if err != nil || !ok {
		return ""
	}
	return root
}

func (r *Resolver) worktreeWorkspaces(ctx context.Context, wt string) ([]string, error) {
	roots, err := r.spaces.Roots(ctx)
	if err != nil {
		return nil, fmt.Errorf("read workspaces: %w", err)
	}
	var out []string
	for _, rt := range roots {
		rt = realPath(rt)
		p := filepath.Join(rt, filepath.FromSlash(wt))
		top, err := r.git.TopLevel(ctx, p)
		if err != nil {
			continue
		}
		if realPath(top) == realPath(p) {
			out = append(out, rt)
		}
	}
	return out, nil
}

func linkQuery(t Target) string {
	var pairs [][2]string
	if t.View == ViewDiff || t.View == ViewChanges {
		if t.Base != "" {
			pairs = append(pairs, [2]string{"base", t.Base})
		}
	}
	if t.View == ViewDiff && t.Mode != "" {
		pairs = append(pairs, [2]string{"mode", t.Mode})
	}
	for _, part := range t.Parts {
		pairs = append(pairs, [2]string{"part", part})
	}
	for _, key := range []string{"layout", "scope", "group"} {
		if v := t.Keep.Get(key); v != "" {
			pairs = append(pairs, [2]string{key, v})
		}
	}
	var b strings.Builder
	for i, kv := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(kv[0]))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(kv[1]))
	}
	return b.String()
}

func keepQuery(q url.Values) url.Values {
	keep := url.Values{}
	for _, key := range []string{"layout", "scope", "group"} {
		if v := q.Get(key); v != "" {
			keep.Set(key, v)
		}
	}
	return keep
}

func setLines(t *Target, l Lines, allowOld bool) {
	t.Line, t.EndLine = l.Line, l.End
	if l.Line == 0 || !allowOld {
		t.Side = ""
		return
	}
	if l.Side == SideOld {
		t.Side = SideOld
	} else {
		t.Side = SideNew
	}
}

func pathSegs(abs, home string) []string {
	clean := filepath.Clean(abs)
	rel := filepath.ToSlash(clean)
	if home != "" {
		h := filepath.Clean(home)
		switch {
		case clean == h:
			rel = "~"
		case strings.HasPrefix(clean, h+string(filepath.Separator)):
			rel = "~/" + filepath.ToSlash(clean[len(h)+1:])
		}
	}
	parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		out = append(out, escapeSeg(p))
	}
	return out
}

func slashSegs(p string) []string {
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		out = append(out, escapeSeg(part))
	}
	return out
}

func escapeSeg(s string) string {
	if s == "-" {
		return "%2D"
	}
	return url.PathEscape(s)
}

func joinOrigin(origin, rel string) string {
	if origin == "" {
		return rel
	}
	return strings.TrimRight(origin, "/") + rel
}

func joinBelow(base, rel string) string {
	if rel == "" || rel == "." {
		return base
	}
	if filepath.IsAbs(rel) {
		return filepath.FromSlash(rel)
	}
	return filepath.Join(base, filepath.FromSlash(rel))
}

func relID(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

func folderOf(root, resolved string, isDir bool) string {
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return "."
	}
	if !isDir {
		rel = filepath.Dir(rel)
	}
	return filepath.ToSlash(rel)
}

func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

func resolveExisting(path string) string {
	p := filepath.Clean(path)
	tail := ""
	cur := p
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			if tail == "" {
				return real
			}
			return filepath.Join(real, tail)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

func holds(root, path string) bool {
	if root == path {
		return true
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(path, root)
}

func unescapeRest(rest string) string {
	if rest == "" {
		return ""
	}
	parts := strings.Split(rest, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if s, err := url.PathUnescape(part); err == nil {
			part = s
		}
		out = append(out, part)
	}
	return strings.Join(out, "/")
}

func validPart(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func inputRelative(raw string) string {
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		rel := u.EscapedPath()
		if u.RawQuery != "" {
			rel += "?" + u.RawQuery
		}
		if u.Fragment != "" {
			rel += "#" + u.EscapedFragment()
		}
		return rel
	}
	return raw
}

// existsOnDisk checks the unescaped path with its :LINE suffix, as written.
func existsOnDisk(esc, home string) bool {
	pre, post, hasView := strings.Cut(esc, "/-/")
	segs, err := unescapePath(pre, home)
	if err != nil {
		return false
	}
	path := joinPath(segs)
	if !hasView {
		_, err := os.Stat(path)
		return err == nil
	}
	_, rest, _ := strings.Cut(post, "/")
	if rest == "" {
		_, err := os.Stat(path)
		return err == nil
	}
	_, err = os.Stat(filepath.Join(path, filepath.FromSlash(unescapeRaw(rest))))
	return err == nil
}

func unescapeRaw(rest string) string {
	parts := strings.Split(rest, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if s, err := url.PathUnescape(part); err == nil {
			part = s
		}
		out = append(out, part)
	}
	return strings.Join(out, "/")
}

func tilde(home, path string) string {
	if home == "" {
		return path
	}
	h := filepath.Clean(home)
	p := filepath.Clean(path)
	if p == h {
		return "~"
	}
	if strings.HasPrefix(p, h+string(filepath.Separator)) {
		return "~" + p[len(h):]
	}
	return path
}
