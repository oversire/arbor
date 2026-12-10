package codemap

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Store reads and writes the index files in <git common dir>/codemap and makes worktree indexes.
// An index that it returns is shared. Do not change it.
type Store struct {
	git   Git
	build *Builder
	log   *slog.Logger

	mu    sync.Mutex
	cache map[string]cacheEntry
	order []string
}

// Worktree names a worktree folder and the base commit-ish of its changes.
type Worktree struct {
	Dir  string
	Base string
}

// Change is one changed file. Added holds the new line ranges and Removed the old ones, from git diff -U0.
type Change struct {
	Path, Status   string
	Added, Removed [][2]int
}

// WorktreeIndex is the index of a worktree with the commit index that it builds on.
// Dirty is true when the worktree has changes that are not committed.
type WorktreeIndex struct {
	Index   *Index
	Base    *Index
	Changes []Change
	Dirty   bool
}

// cacheEntry holds a decoded index. A file entry stays valid while the size and time of its file stay the same.
type cacheEntry struct {
	ix      *Index
	wi      *WorktreeIndex
	newer   bool // the file has a newer schema: ix is the build in memory, or nil before the first build
	size    int64
	modTime time.Time
}

const (
	cacheSize  = 8
	keepIndex  = 64
	lockFolder = "codemap"
)

func NewStore(git Git, build *Builder) *Store {
	return &Store{git: git, build: build, log: slog.Default().With("source", "codemap"), cache: map[string]cacheEntry{}}
}

// Commit gives the index of a commit. It reads the file in the common dir, or builds and writes it.
// A build starts from the index of the first parent when that file exists.
// An unknown rev gives ErrNotFound.
func (s *Store) Commit(ctx context.Context, dir, rev string) (*Index, error) {
	return s.commit(ctx, dir, rev, false)
}

// Rebuild builds the index of a commit again and replaces its file, also when the file is current.
// A file with a newer schema stays as it is.
func (s *Store) Rebuild(ctx context.Context, dir, rev string) (*Index, error) {
	return s.commit(ctx, dir, rev, true)
}

// Worktree gives the index of the files of a worktree: the changes against the merge base of HEAD and wt.Base,
// committed, staged, unstaged and untracked. It writes no file. A call with the same file content gives the same pointer.
func (s *Store) Worktree(ctx context.Context, wt Worktree) (*WorktreeIndex, error) {
	top, err := s.line(ctx, wt.Dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("find worktree %s: %w", wt.Dir, err)
	}
	head, err := s.resolve(ctx, top, "HEAD")
	if err != nil {
		return nil, err
	}
	mb, err := s.mergeBase(ctx, top, head, wt.Base)
	if err != nil {
		return nil, err
	}
	base, err := s.Commit(ctx, top, mb)
	if err != nil {
		return nil, err
	}
	changes, err := s.changes(ctx, top, base.Commit)
	if err != nil {
		return nil, err
	}
	dirty, err := s.dirty(ctx, top)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return &WorktreeIndex{Index: base, Base: base, Dirty: dirty}, nil
	}
	dt, err := NewDirTree(top, nil)
	if err != nil {
		return nil, err
	}
	defer dt.Close()
	list, hash, err := s.listChanged(ctx, dt, base, changes)
	if err != nil {
		return nil, err
	}
	key := top + "\x00" + base.Commit + "\x00" + head + "\x00" + hash
	if wi := s.cached(key); wi != nil {
		return wi, nil
	}
	dt.files = list
	ix, err := s.build.Overlay(ctx, base, dt, changes)
	if err != nil {
		return nil, err
	}
	ix.Kind, ix.Base, ix.Commit = "worktree", base.Commit, head
	wi := &WorktreeIndex{Index: ix, Base: base, Changes: changes, Dirty: dirty}
	s.remember(key, cacheEntry{wi: wi})
	return wi, nil
}

// Path gives the path of the index file of a commit. The file may not exist.
func (s *Store) Path(ctx context.Context, dir, commit string) (string, error) {
	_, file, err := s.locate(ctx, dir, commit)
	return file, err
}

// Prune removes the oldest index files of the repo of dir until keep files remain. It returns the number removed.
func (s *Store) Prune(ctx context.Context, dir string, keep int) (int, error) {
	common, err := s.commonDir(ctx, dir)
	if err != nil {
		return 0, err
	}
	folder := filepath.Join(common, lockFolder)
	unlock, err := lockDir(ctx, folder)
	if err != nil {
		return 0, err
	}
	defer func() {
		if uerr := unlock(); uerr != nil {
			s.log.Warn("unlock", "dir", folder, "err", uerr)
		}
	}()
	entries, err := os.ReadDir(folder)
	if err != nil {
		return 0, fmt.Errorf("list %s: %w", folder, err)
	}
	type aged struct {
		name string
		mod  time.Time
	}
	var files []aged
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		files = append(files, aged{e.Name(), info.ModTime()})
	}
	slices.SortFunc(files, func(a, b aged) int {
		if c := a.mod.Compare(b.mod); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	removed := 0
	for i := 0; i < len(files)-keep; i++ {
		if err := os.Remove(filepath.Join(folder, files[i].name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, fmt.Errorf("remove %s: %w", files[i].name, err)
		}
		removed++
	}
	return removed, nil
}

func (s *Store) commit(ctx context.Context, dir, rev string, force bool) (*Index, error) {
	commit, file, err := s.locate(ctx, dir, rev)
	if err != nil {
		return nil, err
	}
	if !force {
		ix, _, err := s.readFile(file, commit)
		if err != nil || ix != nil {
			return ix, err
		}
	}
	ix, err := s.buildLocked(ctx, dir, commit, file, force)
	if err != nil {
		return nil, err
	}
	if _, perr := s.Prune(ctx, dir, keepIndex); perr != nil {
		s.log.Warn("prune index files", "err", perr)
	}
	return ix, nil
}

// locate resolves rev and gives the commit and the path of its index file.
func (s *Store) locate(ctx context.Context, dir, rev string) (commit, file string, err error) {
	common, err := s.commonDir(ctx, dir)
	if err != nil {
		return "", "", err
	}
	commit, err = s.resolve(ctx, dir, rev)
	if err != nil {
		return "", "", err
	}
	return commit, filepath.Join(common, lockFolder, commit+".json"), nil
}

func (s *Store) commonDir(ctx context.Context, dir string) (string, error) {
	common, err := s.line(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("git common dir of %s: %w", dir, err)
	}
	return common, nil
}

// resolve gives the full commit SHA of rev. An unknown rev gives ErrNotFound.
func (s *Store) resolve(ctx context.Context, dir, rev string) (string, error) {
	out, err := s.git.Read(ctx, dir, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: revision %q", ErrNotFound, rev)
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *Store) line(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := s.git.Read(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *Store) mergeBase(ctx context.Context, dir, head, base string) (string, error) {
	if base == "" {
		return head, nil
	}
	target, err := s.resolve(ctx, dir, base)
	if err != nil {
		return "", err
	}
	mb, err := s.line(ctx, dir, "merge-base", head, target)
	if err != nil {
		return "", fmt.Errorf("merge base of HEAD and %s: %w", base, err)
	}
	return mb, nil
}

// readFile reads an index file. It gives nil when the file is missing, is for an older schema or indexer,
// or is not for this commit. A file of a newer schema gives newer == true and nil.
func (s *Store) readFile(file, commit string) (ix *Index, newer bool, err error) {
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("stat %s: %w", file, err)
	}
	if ce, ok := s.cacheGet(file); ok && ce.size == info.Size() && ce.modTime.Equal(info.ModTime()) {
		return ce.ix, ce.newer && ce.ix == nil, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", file, err)
	}
	ix, err = Decode(bytes.NewReader(b))
	switch {
	case errors.Is(err, ErrSchema):
		s.remember(file, cacheEntry{newer: true, size: info.Size(), modTime: info.ModTime()})
		return nil, true, nil
	case err != nil:
		s.log.Warn("ignore index file", "path", file, "err", err)
		return nil, false, nil
	case ix.Commit != commit || !fresh(ix):
		return nil, false, nil
	}
	s.remember(file, cacheEntry{ix: ix, size: info.Size(), modTime: info.ModTime()})
	return ix, false, nil
}

// fresh tells whether the Go indexer version of the index is the current one or newer.
func fresh(ix *Index) bool {
	for _, in := range ix.Indexers {
		if in.Lang == "go" && in.Version < GoIndexerVersion {
			return false
		}
	}
	return true
}

// buildLocked builds the index under the lock of the common dir and writes the file.
func (s *Store) buildLocked(ctx context.Context, dir, commit, file string, force bool) (ix *Index, err error) {
	folder := filepath.Dir(file)
	unlock, err := lockDir(ctx, folder)
	if err != nil {
		return nil, err
	}
	defer func() {
		if uerr := unlock(); uerr != nil {
			err = errors.Join(err, fmt.Errorf("unlock %s: %w", folder, uerr))
		}
	}()
	cached, newer, err := s.readFile(file, commit)
	if err != nil || (cached != nil && !force) {
		return cached, err
	}
	ix, err = s.buildCommit(ctx, dir, commit, folder)
	if err != nil {
		return nil, err
	}
	if newer {
		s.log.Info("index file has a newer schema, not written", "path", file)
		if info, serr := os.Stat(file); serr == nil {
			s.remember(file, cacheEntry{ix: ix, newer: true, size: info.Size(), modTime: info.ModTime()})
		}
		return ix, nil
	}
	if err := writeIndex(file, ix); err != nil {
		return nil, err
	}
	if info, serr := os.Stat(file); serr == nil {
		s.remember(file, cacheEntry{ix: ix, size: info.Size(), modTime: info.ModTime()})
	}
	return ix, nil
}

// buildCommit makes an overlay on the index of the first parent when that file exists, else a full build.
func (s *Store) buildCommit(ctx context.Context, dir, commit, folder string) (*Index, error) {
	tree := NewCommitTree(s.git, dir, commit)
	ix, err := s.overlayParent(ctx, dir, commit, folder, tree)
	if err != nil || ix != nil {
		return ix, err
	}
	return s.build.Full(ctx, tree, commit, rootName(folder))
}

// overlayParent builds on the index file of the first parent. It gives nil when there is no such file.
func (s *Store) overlayParent(ctx context.Context, dir, commit, folder string, tree Tree) (*Index, error) {
	parent, err := s.resolve(ctx, dir, commit+"^1")
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pix, _, err := s.readFile(filepath.Join(folder, parent+".json"), parent)
	if err != nil || pix == nil {
		return nil, err
	}
	changes, err := s.treeChanges(ctx, dir, parent, commit)
	if err != nil {
		return nil, err
	}
	ix, err := s.build.Overlay(ctx, pix, tree, changes)
	if err != nil {
		return nil, err
	}
	ix.Commit = commit
	return ix, nil
}

// rootName names the section ".": the folder of the main worktree, which is the same for all linked worktrees.
func rootName(folder string) string {
	common := filepath.Dir(folder)
	if filepath.Base(common) == ".git" {
		common = filepath.Dir(common)
	}
	return strings.TrimSuffix(filepath.Base(common), ".git")
}

// treeChanges lists the files that differ between two commits.
func (s *Store) treeChanges(ctx context.Context, dir, from, to string) ([]Change, error) {
	out, err := s.git.Read(ctx, dir, "diff-tree", "-r", "--no-renames", "--name-status", "-z", "--no-commit-id", from, to)
	if err != nil {
		return nil, fmt.Errorf("diff %s %s: %w", from, to, err)
	}
	return parseNameStatus(out)
}

// changes lists the differences between a commit and the worktree: tracked changes and untracked files.
func (s *Store) changes(ctx context.Context, top, base string) ([]Change, error) {
	names, err := s.git.Read(ctx, top, "diff", "--name-status", "-z", "--no-renames", "--no-ext-diff", base)
	if err != nil {
		return nil, fmt.Errorf("diff against %s: %w", base, err)
	}
	changes, err := parseNameStatus(names)
	if err != nil {
		return nil, err
	}
	patch, err := s.git.Read(ctx, top, "-c", "core.quotePath=false", "diff", "-U0", "--no-color", "--no-ext-diff", "--no-renames", base)
	if err != nil {
		return nil, fmt.Errorf("diff against %s: %w", base, err)
	}
	if err := parseHunks(patch, changes); err != nil {
		return nil, err
	}
	untracked, err := s.git.Read(ctx, top, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("list untracked files: %w", err)
	}
	dt, err := NewDirTree(top, nil)
	if err != nil {
		return nil, err
	}
	defer dt.Close()
	for p := range strings.SplitSeq(string(untracked), "\x00") {
		if p == "" {
			continue
		}
		c := Change{Path: p, Status: "A"}
		if b, err := dt.Read(ctx, p); err == nil {
			if n := countLines(b); n > 0 {
				c.Added = [][2]int{{1, n}}
			}
		}
		changes = append(changes, c)
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return changes, nil
}

// dirty tells whether the worktree has changes that are not committed.
func (s *Store) dirty(ctx context.Context, top string) (bool, error) {
	out, err := s.git.Read(ctx, top, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, fmt.Errorf("status of %s: %w", top, err)
	}
	return len(bytes.TrimSpace(out)) > 0, nil
}

// listChanged builds the file list of the worktree tree: the base files without the changed paths, plus the changed
// files that exist now. It also gives a hash of the changed content for the cache key.
// A changed path that is not a readable file (a deleted file, a submodule) is not in the list.
func (s *Store) listChanged(ctx context.Context, dt *DirTree, base *Index, changes []Change) ([]TreeFile, string, error) {
	changed := make(map[string]bool, len(changes))
	sum := sha256.New()
	var added []TreeFile
	for _, c := range changes {
		changed[c.Path] = true
		b, err := dt.Read(ctx, c.Path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			fmt.Fprintf(sum, "%s:-\n", c.Path)
			continue
		}
		h := BlobHash(b)
		fmt.Fprintf(sum, "%s:%s\n", c.Path, h)
		added = append(added, TreeFile{Path: c.Path, Hash: h, Size: int64(len(b))})
	}
	list := make([]TreeFile, 0, len(base.Files)+len(added))
	for _, f := range base.Files {
		if !changed[f.Path] {
			list = append(list, TreeFile{Path: f.Path, Hash: f.Hash, Size: int64(f.Bytes)})
		}
	}
	list = append(list, added...)
	slices.SortFunc(list, func(a, b TreeFile) int { return strings.Compare(a.Path, b.Path) })
	return list, hex.EncodeToString(sum.Sum(nil)), nil
}

func (s *Store) cached(key string) *WorktreeIndex {
	if ce, ok := s.cacheGet(key); ok {
		return ce.wi
	}
	return nil
}

func (s *Store) cacheGet(key string) (cacheEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ce, ok := s.cache[key]
	return ce, ok
}

// remember keeps an entry. At most cacheSize entries stay: the oldest one goes first.
func (s *Store) remember(key string, ce cacheEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.cache[key]; ok {
		s.order = slices.DeleteFunc(s.order, func(k string) bool { return k == key })
	}
	s.cache[key] = ce
	s.order = append(s.order, key)
	for len(s.order) > cacheSize {
		delete(s.cache, s.order[0])
		s.order = s.order[1:]
	}
}

// writeIndex writes the file through a temporary file and a rename, so a reader never sees half a file.
func writeIndex(file string, ix *Index) error {
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("random name: %w", err)
	}
	tmp := file + ".tmp-" + strconv.Itoa(os.Getpid()) + "-" + hex.EncodeToString(rnd[:])
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	w := bufio.NewWriter(f)
	err = ix.Encode(w)
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		_ = os.Remove(tmp) // the write error is the one that matters
		return fmt.Errorf("write %s: %w", file, err)
	}
	return nil
}

// parseNameStatus reads the output of git diff --name-status -z.
func parseNameStatus(out []byte) ([]Change, error) {
	parts := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(parts) == 1 && parts[0] == "" {
		return nil, nil
	}
	if len(parts)%2 != 0 {
		return nil, fmt.Errorf("%w: odd name-status output", ErrInvalid)
	}
	changes := make([]Change, 0, len(parts)/2)
	for i := 0; i < len(parts); i += 2 {
		status := parts[i][:1]
		if status == "T" {
			status = "M"
		}
		changes = append(changes, Change{Status: status, Path: parts[i+1]})
	}
	return changes, nil
}

// parseHunks reads the hunk headers of git diff -U0. The n-th "diff --git" block belongs to changes[n].
func parseHunks(patch []byte, changes []Change) error {
	n := -1
	for line := range strings.SplitSeq(string(patch), "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			n++
			if n >= len(changes) {
				return fmt.Errorf("%w: more diff blocks than changed files", ErrInvalid)
			}
		case strings.HasPrefix(line, "@@ ") && n >= 0:
			oldStart, oldCount, newStart, newCount, ok := parseHunkHeader(line)
			if !ok {
				return fmt.Errorf("%w: hunk header %q", ErrInvalid, line)
			}
			if oldCount > 0 {
				changes[n].Removed = append(changes[n].Removed, [2]int{oldStart, oldStart + oldCount - 1})
			}
			if newCount > 0 {
				changes[n].Added = append(changes[n].Added, [2]int{newStart, newStart + newCount - 1})
			}
		}
	}
	if n+1 != len(changes) {
		return fmt.Errorf("%w: %d diff blocks for %d changed files", ErrInvalid, n+1, len(changes))
	}
	return nil
}

// parseHunkHeader reads "@@ -a[,b] +c[,d] @@". A missing count is 1.
func parseHunkHeader(line string) (oldStart, oldCount, newStart, newCount int, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return 0, 0, 0, 0, false
	}
	var ok1, ok2 bool
	oldStart, oldCount, ok1 = parseRange(fields[1][1:])
	newStart, newCount, ok2 = parseRange(fields[2][1:])
	return oldStart, oldCount, newStart, newCount, ok1 && ok2
}

func parseRange(s string) (start, count int, ok bool) {
	a, b, hasCount := strings.Cut(s, ",")
	start, err := strconv.Atoi(a)
	if err != nil {
		return 0, 0, false
	}
	count = 1
	if hasCount {
		if count, err = strconv.Atoi(b); err != nil {
			return 0, 0, false
		}
	}
	return start, count, true
}

func countLines(b []byte) int {
	n := bytes.Count(b, []byte{'\n'})
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}
