// Package files reads the files, the trees, the diffs and the status of a checkout. It writes only one file: Write.
package files

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/oversire/arbor/internal/events"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/home"
)

// Checkout is a folder to read. Ref "" means the working tree. Else it means the tree of that ref.
type Checkout struct {
	Dir  string
	Ref  string
	Main bool
}

// Limits caps the work of one call.
type Limits struct {
	MaxRead      int64
	MaxList      int
	MaxDiffLines int
}

// publisher sends change hints. *events.Hub is one.
type publisher interface{ Publish(events.Event) }

// Service reads checkouts through the git runner. It writes one file at a time, in Write.
type Service struct {
	git     *git.Runner
	lim     Limits
	pub     publisher
	config  func() home.Config
	writeMu sync.Mutex
	log     *slog.Logger
}

// File is one file at a ref or in the working tree. Text is empty for a binary or a too large file.
type File struct {
	Path     string `json:"path"`
	Ref      string `json:"ref"`
	Revision string `json:"revision"`
	Mode     string `json:"mode"`
	Size     int64  `json:"size"`
	Binary   bool   `json:"binary"`
	TooLarge bool   `json:"too_large"`
	ReadOnly bool   `json:"read_only"`
	Text     string `json:"text"`
}

// FileList is the list of the files of a checkout.
type FileList struct {
	Ref       string   `json:"ref"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated"`
}

// Entry is one line of a folder. Kind is file, dir, symlink, repo, worktree or submodule.
// Status is A, M, D, R, ? or "". Ops fill Worktree for a repo or a worktree.
type Entry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Worktree string `json:"worktree"`
	Changed  int    `json:"changed"`
	Ignored  bool   `json:"ignored"`
}

// TreeQuery picks a folder. Base is the ref for the change marks. Plain means a folder that is not in a checkout.
type TreeQuery struct {
	Path        string
	Base        string
	ChangedOnly bool
	Plain       bool
}

// Tree is the content of one folder.
type Tree struct {
	Path    string  `json:"path"`
	Ref     string  `json:"ref"`
	Base    string  `json:"base"`
	Entries []Entry `json:"entries"`
}

// Base is the ref that a diff starts from, and the point where the checkout left it.
type Base struct {
	Ref       string `json:"ref"`
	Commit    string `json:"commit"`
	MergeBase string `json:"merge_base"`
}

// Change is one changed path. Status is A, M, D, R or ?.
type Change struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path"`
	Status  string `json:"status"`
}

// treeItem is one line of `git ls-tree`.
type treeItem struct {
	mode, kind, sha, path string
	size                  int64
}

var (
	ErrNotFound = errors.New("files: not found")
	ErrBadPath  = errors.New("files: bad path")
	ErrBadQuery = errors.New("files: bad query")
)

const (
	KindFile      = "file"
	KindDir       = "dir"
	KindSymlink   = "symlink"
	KindRepo      = "repo"
	KindWorktree  = "worktree"
	KindSubmodule = "submodule"

	binaryProbe = 8000
	headRef     = "HEAD"
)

// DefaultLimits gives 4 MiB for a read, 50 000 files for a list and 20 000 lines for a diff.
func DefaultLimits() Limits {
	return Limits{MaxRead: 4 << 20, MaxList: 50_000, MaxDiffLines: 20_000}
}

// NewService makes the service. pub and config can be nil: no change hints, and a read-only main checkout.
func NewService(g *git.Runner, lim Limits, pub publisher, config func() home.Config) *Service {
	return &Service{git: g, lim: lim, pub: pub, config: config, log: slog.Default().With("source", "files")}
}

// Revision gives the revision of file content. A write uses it as the If-Match value.
func Revision(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Read reads one file from the working tree, or from the tree of c.Ref.
func (s *Service) Read(ctx context.Context, c Checkout, name string) (File, error) {
	rel, err := s.clean(c, name)
	if err != nil {
		return File{}, err
	}
	if rel == "" {
		return File{}, fmt.Errorf("%w: a file path is required", ErrBadPath)
	}
	f := File{Path: rel, Ref: c.Ref, ReadOnly: c.Ref != "" || c.Main}
	var data []byte
	if c.Ref == "" {
		data, err = s.readDisk(c, &f)
	} else {
		data, err = s.readBlob(ctx, c, &f)
	}
	if err != nil || f.TooLarge {
		return f, err
	}
	f.Revision = Revision(data)
	f.Binary = isBinary(data)
	if !f.Binary {
		f.Text = string(data)
	}
	return f, nil
}

// List gives the files of the working tree (tracked and untracked, not ignored) or of the tree of c.Ref.
func (s *Service) List(ctx context.Context, c Checkout) (FileList, error) {
	list := FileList{Ref: c.Ref, Files: []string{}}
	var names []string
	if c.Ref == "" {
		out, err := s.git.Read(ctx, c.Dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
		if err != nil {
			return list, fmt.Errorf("list files of %s: %w", c.Dir, err)
		}
		for _, n := range splitZ(out) {
			if !strings.HasSuffix(n, "/") && isFile(filepath.Join(c.Dir, filepath.FromSlash(n))) {
				names = append(names, n)
			}
		}
	} else {
		commit, err := s.git.ResolveCommit(ctx, c.Dir, c.Ref)
		if err != nil {
			return list, fmt.Errorf("list files at %s: %w", c.Ref, err)
		}
		items, err := s.lsTree(ctx, c.Dir, commit, true, "")
		if err != nil {
			return list, err
		}
		for _, it := range items {
			if it.kind == "blob" {
				names = append(names, it.path)
			}
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > s.lim.MaxList {
		names, list.Truncated = names[:s.lim.MaxList], true
	}
	if len(names) > 0 {
		list.Files = names
	}
	return list, nil
}

// Tree lists one folder. A folder that holds a repo or a worktree is one entry with no counts.
func (s *Service) Tree(ctx context.Context, c Checkout, q TreeQuery) (Tree, error) {
	rel, err := s.clean(c, q.Path)
	if err != nil {
		return Tree{}, err
	}
	tree := Tree{Path: rel, Ref: c.Ref, Entries: []Entry{}}
	entries, err := s.level(ctx, c, rel)
	if err != nil {
		return tree, err
	}
	if !q.Plain {
		base, err := s.Base(ctx, c, q.Base, "")
		if err != nil {
			return tree, err
		}
		tree.Base = base.Ref
		changes, err := s.Changes(ctx, c, base)
		if err != nil {
			return tree, err
		}
		entries = mark(entries, changes, rel)
		if c.Ref == "" {
			s.markIgnored(ctx, c, entries)
		}
	}
	if q.ChangedOnly {
		entries = slices.DeleteFunc(entries, func(e Entry) bool { return e.Changed == 0 && e.Status == "" })
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if a.isDir() != b.isDir() {
			if a.isDir() {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(entries) > 0 {
		tree.Entries = entries
	}
	return tree, nil
}

// Base finds the commit to diff from: want, else fallback, else HEAD. MergeBase is the common ancestor with the checkout.
func (s *Service) Base(ctx context.Context, c Checkout, want, fallback string) (Base, error) {
	ref := cmp.Or(want, fallback, headRef)
	commit, err := s.git.ResolveCommit(ctx, c.Dir, ref)
	if err != nil {
		return Base{}, err
	}
	other := headRef
	if c.Ref != "" {
		if other, err = s.git.ResolveCommit(ctx, c.Dir, c.Ref); err != nil {
			return Base{}, err
		}
	}
	out, err := s.git.Read(ctx, c.Dir, "merge-base", commit, other)
	var gitErr *git.Error
	if errors.As(err, &gitErr) && gitErr.Code == 1 {
		return Base{}, fmt.Errorf("%w: no common ancestor of %s and %s", git.ErrUnknownRev, ref, cmp.Or(c.Ref, headRef))
	}
	if err != nil {
		return Base{}, fmt.Errorf("merge base of %s: %w", ref, err)
	}
	return Base{Ref: ref, Commit: commit, MergeBase: strings.TrimSpace(string(out))}, nil
}

// Changes lists the paths that differ from the merge base. For the working tree it adds the untracked files.
func (s *Service) Changes(ctx context.Context, c Checkout, b Base) ([]Change, error) {
	args := []string{"diff", "--name-status", "-z", "-M", b.MergeBase}
	if c.Ref != "" {
		args = append(args, c.Ref)
	}
	out, err := s.git.Read(ctx, c.Dir, args...)
	if err != nil {
		return nil, fmt.Errorf("list changes of %s: %w", c.Dir, err)
	}
	changes, err := parseNameStatus(out)
	if err != nil {
		return nil, err
	}
	if c.Ref == "" {
		untracked, err := s.untracked(ctx, c, "")
		if err != nil {
			return nil, err
		}
		changes = append(changes, untracked...)
	}
	return changes, nil
}

func (s *Service) readDisk(c Checkout, f *File) ([]byte, error) {
	full := filepath.Join(c.Dir, filepath.FromSlash(f.Path))
	info, err := os.Lstat(full)
	if err != nil {
		return nil, diskErr(f.Path, err)
	}
	f.Mode = "100644"
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		f.Mode = "120000"
	case info.Mode().Perm()&0o111 != 0:
		f.Mode = "100755"
	}
	if info.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(full)
		if err != nil {
			return nil, diskErr(f.Path, err)
		}
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: %s is a folder", ErrBadPath, f.Path)
	}
	f.Size = info.Size()
	if f.Size > s.lim.MaxRead {
		f.TooLarge = true
		return nil, nil
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, diskErr(f.Path, err)
	}
	return data, nil
}

func (s *Service) readBlob(ctx context.Context, c Checkout, f *File) ([]byte, error) {
	commit, err := s.git.ResolveCommit(ctx, c.Dir, c.Ref)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", f.Path, c.Ref, err)
	}
	items, err := s.lsTree(ctx, c.Dir, commit, false, "--long", f.Path)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 || items[0].path != f.Path {
		return nil, fmt.Errorf("%w: %s at %s", ErrNotFound, f.Path, c.Ref)
	}
	it := items[0]
	if it.kind != "blob" {
		return nil, fmt.Errorf("%w: %s at %s is a %s", ErrBadPath, f.Path, c.Ref, it.kind)
	}
	f.Mode, f.Size = it.mode, it.size
	if f.Size > s.lim.MaxRead {
		f.TooLarge = true
		return nil, nil
	}
	data, err := s.git.Read(ctx, c.Dir, "cat-file", "blob", it.sha)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", f.Path, c.Ref, err)
	}
	return data, nil
}

// level reads the entries of one folder, from the disk or from the tree of the ref.
func (s *Service) level(ctx context.Context, c Checkout, rel string) ([]Entry, error) {
	if c.Ref != "" {
		return s.refLevel(ctx, c, rel)
	}
	dir := filepath.Join(c.Dir, filepath.FromSlash(rel))
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, diskErr(rel, err)
	}
	var out []Entry
	for _, it := range items {
		if it.Name() == ".git" {
			continue
		}
		e := Entry{Name: it.Name(), Path: path.Join(rel, it.Name()), Kind: KindFile}
		switch {
		case it.Type()&os.ModeSymlink != 0:
			e.Kind = KindSymlink
		case it.IsDir():
			e.Kind = KindDir
			if info, err := os.Lstat(filepath.Join(dir, it.Name(), ".git")); err == nil {
				e.Kind = KindRepo
				if !info.IsDir() {
					e.Kind = KindWorktree
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Service) refLevel(ctx context.Context, c Checkout, rel string) ([]Entry, error) {
	commit, err := s.git.ResolveCommit(ctx, c.Dir, c.Ref)
	if err != nil {
		return nil, fmt.Errorf("list %s at %s: %w", rel, c.Ref, err)
	}
	spec := ""
	if rel != "" {
		spec = rel + "/"
	}
	items, err := s.lsTree(ctx, c.Dir, commit, false, "", spec)
	if err != nil {
		return nil, err
	}
	if rel != "" && len(items) == 0 {
		return nil, fmt.Errorf("%w: %s at %s", ErrNotFound, rel, c.Ref)
	}
	var out []Entry
	for _, it := range items {
		e := Entry{Name: path.Base(it.path), Path: it.path, Kind: KindFile}
		switch {
		case it.kind == "tree":
			e.Kind = KindDir
		case it.kind == "commit":
			e.Kind = KindSubmodule
		case it.mode == "120000":
			e.Kind = KindSymlink
		}
		out = append(out, e)
	}
	return out, nil
}

// markIgnored sets Ignored with one `git check-ignore` call for the names of this level.
func (s *Service) markIgnored(ctx context.Context, c Checkout, entries []Entry) {
	var in bytes.Buffer
	for _, e := range entries {
		in.WriteString(e.Path)
		in.WriteByte(0)
	}
	if in.Len() == 0 {
		return
	}
	out, err := s.git.Run(ctx, git.Cmd{Dir: c.Dir, Args: []string{"check-ignore", "-z", "--stdin"}, Stdin: in.Bytes()})
	var gitErr *git.Error
	if err != nil && (!errors.As(err, &gitErr) || gitErr.Code != 1) {
		s.log.Warn("check-ignore failed", "dir", c.Dir, "err", err)
		return
	}
	ignored := map[string]bool{}
	for _, n := range splitZ(out) {
		ignored[strings.TrimSuffix(n, "/")] = true
	}
	for i := range entries {
		entries[i].Ignored = ignored[entries[i].Path]
	}
}

// untracked lists the untracked files that are not ignored. A nested repo (a name that ends in "/") is not a file.
func (s *Service) untracked(ctx context.Context, c Checkout, pathspec string) ([]Change, error) {
	args := []string{"--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "-z"}
	if pathspec != "" {
		args = append(args, "--", pathspec)
	}
	out, err := s.git.Read(ctx, c.Dir, args...)
	if err != nil {
		return nil, fmt.Errorf("list untracked files of %s: %w", c.Dir, err)
	}
	var changes []Change
	for _, n := range splitZ(out) {
		if !strings.HasSuffix(n, "/") {
			changes = append(changes, Change{Path: n, Status: "?"})
		}
	}
	return changes, nil
}

// clean checks a path inside a checkout and gives it in slash form. "" is the top folder.
// It refuses an absolute path, "..", and a path that leaves the checkout through a symlink.
func (s *Service) clean(c Checkout, name string) (string, error) {
	if strings.ContainsRune(name, 0) || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) {
		return "", fmt.Errorf("%w: %q", ErrBadPath, name)
	}
	if slices.Contains(strings.Split(filepath.ToSlash(name), "/"), "..") {
		return "", fmt.Errorf("%w: %q holds a parent folder", ErrBadPath, name)
	}
	rel := path.Clean(filepath.ToSlash(name))
	if rel == "." {
		rel = ""
	}
	if c.Ref != "" {
		return rel, nil
	}
	root, err := filepath.EvalSymlinks(c.Dir)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w", ErrNotFound, c.Dir, err)
	}
	// Check the deepest part that exists. A deleted file has no real path.
	probe := filepath.Join(root, filepath.FromSlash(rel))
	for {
		real, err := filepath.EvalSymlinks(probe)
		switch {
		case err == nil:
			if !within(root, real) {
				return "", fmt.Errorf("%w: %q leaves the worktree", ErrBadPath, name)
			}
			return rel, nil
		case !missing(err):
			return "", fmt.Errorf("check %s: %w", name, err)
		case probe == root:
			return rel, nil
		}
		probe = filepath.Dir(probe)
	}
}

// lsTree runs `git ls-tree -z` on a commit. long is "--long" or "". specs are the paths to list.
func (s *Service) lsTree(ctx context.Context, dir, commit string, recursive bool, long string, specs ...string) ([]treeItem, error) {
	args := []string{"--literal-pathspecs", "ls-tree", "-z"}
	if recursive {
		args = append(args, "-r")
	}
	if long != "" {
		args = append(args, long)
	}
	args = append(args, commit)
	if len(specs) > 0 && specs[0] != "" {
		args = append(args, "--")
		args = append(args, specs...)
	}
	out, err := s.git.Read(ctx, dir, args...)
	if err != nil {
		return nil, fmt.Errorf("list tree %s: %w", commit, err)
	}
	var items []treeItem
	for _, rec := range splitZ(out) {
		head, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(head)
		if !ok || len(f) < 3 {
			continue
		}
		it := treeItem{mode: f[0], kind: f[1], sha: f[2], path: name}
		if len(f) > 3 {
			it.size, _ = strconv.ParseInt(f[3], 10, 64) //nolint:errcheck // "-" for a tree gives size 0
		}
		items = append(items, it)
	}
	return items, nil
}

func (e Entry) isDir() bool {
	return e.Kind == KindDir || e.Kind == KindRepo || e.Kind == KindWorktree || e.Kind == KindSubmodule
}

// mark sets the status of the files and the changed count of the folders of one level.
// A deleted file in this folder gets its own entry.
func mark(entries []Entry, changes []Change, rel string) []Entry {
	present := map[string]int{}
	for i, e := range entries {
		present[e.Path] = i
	}
	for _, ch := range changes {
		if i, ok := present[ch.Path]; ok {
			if !entries[i].isDir() {
				entries[i].Status = ch.Status
			}
			continue
		}
		if ch.Status == "D" && path.Dir(ch.Path) == cmp.Or(rel, ".") {
			entries = append(entries, Entry{Name: path.Base(ch.Path), Path: ch.Path, Kind: KindFile, Status: "D"})
			continue
		}
		for i := range entries {
			if entries[i].Kind == KindDir && strings.HasPrefix(ch.Path, entries[i].Path+"/") {
				entries[i].Changed++
				break
			}
		}
	}
	return entries
}

// parseNameStatus reads `git diff --name-status -z`. R and C records have two paths.
func parseNameStatus(out []byte) ([]Change, error) {
	fields := splitZ(out)
	var changes []Change
	for i := 0; i < len(fields); i++ {
		code := fields[i]
		if code == "" {
			continue
		}
		ch := Change{Status: statusLetter(code[0])}
		need := 1
		if code[0] == 'R' || code[0] == 'C' {
			need = 2
		}
		if i+need >= len(fields) {
			return nil, fmt.Errorf("read changes: record %q is cut short", code)
		}
		ch.Path = fields[i+need]
		if need == 2 {
			ch.OldPath = fields[i+1]
		}
		i += need
		changes = append(changes, ch)
	}
	return changes, nil
}

// statusLetter maps a git status letter to A, M, D or R. A copy counts as an add, a type change as a change.
func statusLetter(b byte) string {
	switch b {
	case 'A', 'C':
		return "A"
	case 'D':
		return "D"
	case 'R':
		return "R"
	}
	return "M"
}

func splitZ(out []byte) []string {
	var parts []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) > 0 {
			parts = append(parts, string(p))
		}
	}
	return parts
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), binaryProbe)], 0) >= 0 || !utf8.Valid(data)
}

func isFile(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && !info.IsDir()
}

// missing tells if err means that the path or one of its parents is not there.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func diskErr(name string, err error) error {
	if missing(err) {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return fmt.Errorf("read %s: %w", name, err)
}

// within tells if p is dir or is under dir.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
