// Package scan finds the repos, the worktrees and the groups under a start folder.
package scan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
)

// Repo is one git repo. Its id is the id of its main checkout.
type Repo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	CommonDir string `json:"common_dir"`
	Base      string `json:"base"`
	Inside    bool   `json:"inside"`
	Worktrees int    `json:"worktrees"`
}

// Worktree is one checkout of a repo. NestedIn is the id of the worktree whose folder holds this one.
type Worktree struct {
	ID         string `json:"id"`
	Repo       string `json:"repo"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	Head       string `json:"head"`
	Group      string `json:"group"`
	NestedIn   string `json:"nested_in"`
	LockReason string `json:"lock_reason"`
	Main       bool   `json:"main"`
	Detached   bool   `json:"detached"`
	Locked     bool   `json:"locked"`
	Prunable   bool   `json:"prunable"`
	Gone       bool   `json:"gone"`
	Inside     bool   `json:"inside"`

	Status *files.Status `json:"status,omitempty"`
}

// Group is a folder `.wt/<group>/` with worktrees. Branch is "" when the branches differ.
type Group struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	Branch    string   `json:"branch"`
	Worktrees []string `json:"worktrees"`
}

// Snapshot is the result of one scan. RootKind is "repo" or "folder". Callers must not change it.
type Snapshot struct {
	Root      string     `json:"root"`
	RootKind  string     `json:"root_kind"`
	Repos     []Repo     `json:"repos"`
	Worktrees []Worktree `json:"worktrees"`
	Groups    []Group    `json:"groups"`
	ScannedAt time.Time  `json:"scanned_at"`
}

// Service scans the start folder and caches the result for a short time.
type Service struct {
	root   string
	depth  int
	git    *git.Runner
	ttl    time.Duration
	scanMu sync.Mutex
	mu     sync.Mutex
	last   *Snapshot
	log    *slog.Logger
}

// ErrNotFound is the error for an unknown worktree, group or repo.
var ErrNotFound = errors.New("scan: not found")

const (
	snapshotTTL = 10 * time.Second
	kindFolder  = "folder"
	kindRepo    = "repo"
	wtDir       = ".wt"
)

// repoScan is the result of the git calls for one repo.
type repoScan struct {
	repo      Repo
	worktrees []Worktree
}

func NewService(root string, depth int, g *git.Runner) *Service {
	return &Service{
		root: root, depth: depth, git: g, ttl: snapshotTTL,
		log: slog.Default().With("source", "scan"),
	}
}

// Root gives the root folder. After the first scan it is the top level of the worktree that holds the start folder.
func (s *Service) Root() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil {
		return s.last.Root
	}
	return s.root
}

// Snapshot gives the cached snapshot when it is younger than the ttl and fresh is false. Else it scans.
func (s *Service) Snapshot(ctx context.Context, fresh bool) (*Snapshot, error) {
	snap, _, err := s.snapshot(ctx, fresh)
	return snap, err
}

// Last gives the last snapshot with no ttl check, or nil before the first scan.
func (s *Service) Last() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Resolve finds a worktree by id, or by an absolute path in it. The deepest worktree wins.
// A miss scans again one time.
func (s *Service) Resolve(ctx context.Context, ref string) (Worktree, error) {
	return find(ctx, s, func(snap *Snapshot) (Worktree, bool) { return snap.match(ref) })
}

// Group gives a group and its worktrees.
func (s *Service) Group(ctx context.Context, id string) (Group, []Worktree, error) {
	type found struct {
		group Group
		wts   []Worktree
	}
	res, err := find(ctx, s, func(snap *Snapshot) (found, bool) {
		for _, g := range snap.Groups {
			if g.ID != id {
				continue
			}
			var wts []Worktree
			for _, wt := range snap.Worktrees {
				if wt.Group == g.ID {
					wts = append(wts, wt)
				}
			}
			return found{g, wts}, true
		}
		return found{}, false
	})
	return res.group, res.wts, err
}

// Kind and Signature make Service an events.Source.
func (s *Service) Kind() string { return "scan.changed" }

// Signature hashes the worktree list for the root level. Other worktrees give "".
func (s *Service) Signature(ctx context.Context, worktree string) (string, error) {
	if worktree != "" {
		return "", nil
	}
	snap, err := s.Snapshot(ctx, false)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(snap.Worktrees))
	for _, wt := range snap.Worktrees {
		lines = append(lines, fmt.Sprintf("%s|%s|%s|%t", wt.ID, wt.Head, wt.Branch, wt.Gone))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

// snapshot is Snapshot. It also tells if it ran a scan.
func (s *Service) snapshot(ctx context.Context, fresh bool) (*Snapshot, bool, error) {
	if !fresh {
		if snap := s.cached(); snap != nil {
			return snap, false, nil
		}
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if snap := s.cached(); snap != nil && !fresh {
		return snap, false, nil
	}
	snap, err := s.scan(ctx)
	if err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	s.last = snap
	s.mu.Unlock()
	return snap, true, nil
}

func (s *Service) cached() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil && time.Since(s.last.ScannedAt) < s.ttl {
		return s.last
	}
	return nil
}

// find runs pick on the cached snapshot, and on a fresh one when the first try misses.
func find[T any](ctx context.Context, s *Service, pick func(*Snapshot) (T, bool)) (T, error) {
	var zero T
	for _, fresh := range []bool{false, true} {
		snap, scanned, err := s.snapshot(ctx, fresh)
		if err != nil {
			return zero, err
		}
		if v, ok := pick(snap); ok {
			return v, nil
		}
		if scanned {
			break
		}
	}
	return zero, ErrNotFound
}

func (snap *Snapshot) match(ref string) (Worktree, bool) {
	for _, wt := range snap.Worktrees {
		if wt.ID == ref {
			return wt, true
		}
	}
	if !filepath.IsAbs(ref) {
		return Worktree{}, false
	}
	paths := []string{filepath.Clean(ref)}
	if real, err := filepath.EvalSymlinks(ref); err == nil && real != paths[0] {
		paths = append(paths, real)
	}
	var best Worktree
	for _, wt := range snap.Worktrees {
		for _, p := range paths {
			if within(wt.Path, p) && len(wt.Path) > len(best.Path) {
				best = wt
			}
		}
	}
	return best, best.ID != ""
}

// scan makes a new snapshot.
func (s *Service) scan(ctx context.Context) (*Snapshot, error) {
	root, kind, err := s.locate(ctx)
	if err != nil {
		return nil, err
	}
	dirs, err := s.walk(ctx, root)
	if err != nil {
		return nil, err
	}
	scans, err := s.scanRepos(ctx, s.commonDirs(ctx, dirs))
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Root: root, RootKind: kind, ScannedAt: time.Now().UTC()}
	snap.assemble(scans)
	return snap, nil
}

// locate gives the root and its kind. A start folder inside a worktree moves up to its top level.
func (s *Service) locate(ctx context.Context) (string, string, error) {
	root := s.root
	top, err := s.git.TopLevel(ctx, root)
	switch {
	case err == nil:
		if real, rerr := filepath.EvalSymlinks(top); rerr == nil {
			root = real
		}
	case errors.Is(err, git.ErrNotRepo):
	default:
		return "", "", fmt.Errorf("scan %s: %w", root, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return root, kindRepo, nil
	}
	return root, kindFolder, nil
}

// walk gives the folders under root that hold a ".git" entry.
func (s *Service) walk(ctx context.Context, root string) ([]string, error) {
	var found []string
	var visit func(dir string, d int) error
	visit = func(dir string, d int) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("scan %s: %w", root, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if dir == root {
				return fmt.Errorf("scan %s: %w", root, err)
			}
			s.log.Warn("read folder failed", "dir", dir, "err", err)
			return nil
		}
		for _, e := range entries {
			if e.Name() == ".git" {
				found = append(found, dir)
			}
		}
		if d == s.depth {
			return nil
		}
		for _, e := range entries {
			if e.IsDir() && e.Type()&os.ModeSymlink == 0 && s.keep(dir, e.Name()) {
				if err := visit(filepath.Join(dir, e.Name()), d+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(root, 0); err != nil {
		return nil, err
	}
	return found, nil
}

// keep tells if the walk enters the child folder name of dir.
func (s *Service) keep(dir, name string) bool {
	switch {
	case filepath.Base(dir) == ".claude":
		return name == "worktrees"
	case slices.Contains([]string{"node_modules", ".build", "vendor", "dist", "target"}, name):
		return false
	case strings.HasPrefix(name, "."):
		return name == wtDir || name == ".worktrees" || name == ".claude"
	}
	return true
}

// commonDirs gives one checkout folder for each repo, in the order of dirs.
func (s *Service) commonDirs(ctx context.Context, dirs []string) []string {
	common := make([]string, len(dirs))
	var wg sync.WaitGroup
	for i, dir := range dirs {
		wg.Go(func() {
			c, err := s.git.CommonDir(ctx, dir)
			if err != nil {
				s.log.Debug("skip folder", "dir", dir, "err", err)
				return
			}
			common[i] = c
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	var out []string
	for i, c := range common {
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, dirs[i])
		}
	}
	return out
}

// scanRepos lists the worktrees of each repo. The Runner limits the parallel git calls.
func (s *Service) scanRepos(ctx context.Context, dirs []string) ([]repoScan, error) {
	scans := make([]repoScan, len(dirs))
	var wg sync.WaitGroup
	for i, dir := range dirs {
		wg.Go(func() {
			if rs, err := s.scanRepo(ctx, dir); err != nil {
				s.log.Warn("list worktrees failed", "dir", dir, "err", err)
			} else {
				scans[i] = rs
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("scan: %w", err)
	}
	return slices.DeleteFunc(scans, func(rs repoScan) bool { return rs.repo.CommonDir == "" }), nil
}

func (s *Service) scanRepo(ctx context.Context, dir string) (repoScan, error) {
	common, err := s.git.CommonDir(ctx, dir)
	if err != nil {
		return repoScan{}, err
	}
	out, err := s.git.Read(ctx, dir, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return repoScan{}, fmt.Errorf("list worktrees of %s: %w", dir, err)
	}
	wts := parsePorcelain(out)
	repo := Repo{CommonDir: common, Path: common}
	for i := range wts {
		wts[i].Path = realPath(wts[i].Path)
		if wts[i].Main {
			repo.Path = wts[i].Path
		}
	}
	repo.Name = filepath.Base(repo.Path)
	repo.Base = s.DefaultBase(ctx, repo)
	return repoScan{repo: repo, worktrees: wts}, nil
}

// assemble sets the ids and the links of the worktrees. It drops a worktree that an earlier repo already listed.
func (snap *Snapshot) assemble(scans []repoScan) {
	seen := map[string]bool{}
	for _, rs := range scans {
		repo := rs.repo
		repo.ID, repo.Inside = snap.id(repo.Path)
		for _, wt := range rs.worktrees {
			if seen[wt.Path] {
				continue
			}
			seen[wt.Path] = true
			wt.ID, wt.Inside = snap.id(wt.Path)
			wt.Repo = repo.ID
			wt.Name = filepath.Base(wt.Path)
			_, statErr := os.Stat(wt.Path)
			wt.Gone = statErr != nil
			snap.Worktrees = append(snap.Worktrees, wt)
			repo.Worktrees++
		}
		snap.Repos = append(snap.Repos, repo)
	}
	less := func(a, b string) int { return strings.Compare(a, b) }
	slices.SortFunc(snap.Repos, func(a, b Repo) int { return less(a.ID, b.ID) })
	slices.SortFunc(snap.Worktrees, func(a, b Worktree) int {
		if a.Inside != b.Inside {
			if a.Inside {
				return -1
			}
			return 1
		}
		return less(a.ID, b.ID)
	})
	snap.link()
}

// link sets Group and NestedIn on the worktrees and makes the groups.
func (snap *Snapshot) link() {
	groups := map[string]*Group{}
	for i := range snap.Worktrees {
		wt := &snap.Worktrees[i]
		parent := filepath.Dir(wt.Path)
		if filepath.Base(filepath.Dir(parent)) == wtDir {
			g, ok := groups[parent]
			if !ok {
				id, _ := snap.id(parent)
				g = &Group{ID: id, Name: filepath.Base(parent), Path: parent, Branch: wt.Branch}
				groups[parent] = g
			} else if g.Branch != wt.Branch {
				g.Branch = ""
			}
			g.Worktrees = append(g.Worktrees, wt.ID)
			wt.Group = g.ID
		}
		var nest *Worktree
		for j := range snap.Worktrees {
			other := &snap.Worktrees[j]
			if i != j && within(other.Path, wt.Path) && (nest == nil || len(other.Path) > len(nest.Path)) {
				nest = other
			}
		}
		if nest != nil {
			wt.NestedIn = nest.ID
		}
	}
	for _, g := range groups {
		snap.Groups = append(snap.Groups, *g)
	}
	slices.SortFunc(snap.Groups, func(a, b Group) int { return strings.Compare(a.ID, b.ID) })
}

// id gives the id of a path: the path below the root, or the absolute path when it is outside.
func (snap *Snapshot) id(path string) (string, bool) {
	if within(snap.Root, path) {
		rel, err := filepath.Rel(snap.Root, path)
		if err == nil {
			return filepath.ToSlash(rel), true
		}
	}
	return path, false
}

// within tells if path is dir or is under dir.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// realPath follows symlinks. A path that is gone stays as it is.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// parsePorcelain reads the output of `git worktree list --porcelain -z`. The first record is the main checkout.
func parsePorcelain(out []byte) []Worktree {
	var wts []Worktree
	var cur Worktree
	var bare, open bool
	first := true
	flush := func() {
		if open && !bare {
			cur.Main = first
			wts = append(wts, cur)
		}
		if open {
			first = false
		}
		cur, bare, open = Worktree{}, false, false
	}
	for _, field := range bytes.Split(out, []byte{0}) {
		if len(field) == 0 {
			flush()
			continue
		}
		key, val, _ := strings.Cut(string(field), " ")
		open = true
		switch key {
		case "worktree":
			cur.Path = val
		case "HEAD":
			cur.Head = val
		case "branch":
			cur.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "detached":
			cur.Detached = true
		case "bare":
			bare = true
		case "locked":
			cur.Locked, cur.LockReason = true, val
		case "prunable":
			cur.Prunable = true
		}
	}
	flush()
	return wts
}
