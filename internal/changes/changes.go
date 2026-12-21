// Package changes lists the changes of every worktree below a folder, grouped by part.
package changes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git"
	"github.com/oversire/arbor/internal/scan"
)

// ErrNotFound is the error for a missing folder or a folder with no worktree.
var ErrNotFound = errors.New("changes: not found")

// ErrBadQuery is the error for a part that is not a relative folder below the query folder.
var ErrBadQuery = errors.New("changes: bad query")

// Query selects the folder, the parts and the base rule of the changes list.
// Folder is absolute ("" is the scan root). Parts are folders relative to Folder. Base is "", "checkout" or a ref.
type Query struct {
	Folder string
	Parts  []string
	Base   string
}

// Result is the changes of all worktrees below the folder.
type Result struct {
	Folder  string          `json:"folder"`
	Base    string          `json:"base"`
	Parts   []Part          `json:"parts"`
	Missing []string        `json:"missing"`
	Stats   files.DiffStats `json:"stats"`
}

// Part is one group of worktrees: a .wt/<name> folder, the query folder or a solo worktree.
type Part struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Key   string          `json:"key"`
	Path  string          `json:"path"`
	Group bool            `json:"group"`
	Stats files.DiffStats `json:"stats"`
	Repos []Repo          `json:"repos"`
}

// Repo is the change of one worktree against its base.
type Repo struct {
	Worktree string           `json:"worktree"`
	Repo     string           `json:"repo"`
	Name     string           `json:"name"`
	Path     string           `json:"path"`
	Branch   string           `json:"branch"`
	Head     string           `json:"head"`
	Detached bool             `json:"detached"`
	Main     bool             `json:"main"`
	Base     files.Base       `json:"base"`
	Note     string           `json:"note"`
	Ahead    int              `json:"ahead"`
	Behind   int              `json:"behind"`
	Dirty    bool             `json:"dirty"`
	Stats    files.DiffStats  `json:"stats"`
	Files    []files.FileDiff `json:"files"`
	Error    string           `json:"error"`
}

// Service reads the changes of the worktrees below a folder.
type Service struct {
	scan  *scan.Service
	files *files.Service
	git   *git.Runner
	depth int
	log   *slog.Logger
}

// NewService makes the changes service. depth is the scan depth of a one-time scan outside the root.
func NewService(sc *scan.Service, fs *files.Service, g *git.Runner, depth int) *Service {
	return &Service{scan: sc, files: fs, git: g, depth: depth, log: slog.Default().With("source", "changes")}
}

// wtItem is one worktree and its sub path when the query folder is inside it.
type wtItem struct {
	wt  scan.Worktree
	sub string
}

// partItems is a part while the repos are filled.
type partItems struct {
	part  Part
	items []wtItem
}

// List gives the changes of the worktrees below the query folder.
func (s *Service) List(ctx context.Context, q Query) (Result, error) {
	folder, err := s.cleanFolder(q.Folder)
	if err != nil {
		return Result{}, err
	}
	parts, err := cleanParts(q.Parts)
	if err != nil {
		return Result{}, err
	}
	snap, err := s.snapshotFor(ctx, folder)
	if err != nil {
		return Result{}, err
	}
	if folder == "" {
		folder = snap.Root
	}
	selected, err := selectWorktrees(snap, folder, parts)
	if err != nil {
		return Result{}, err
	}
	built := buildParts(folder, parts, selected)
	res := Result{Folder: folder, Base: q.Base, Parts: []Part{}, Missing: missingParts(built, parts)}
	s.fillRepos(ctx, snap, q.Base, built)
	res.Parts, res.Stats = finishParts(built, folder, len(parts) == 0)
	return res, nil
}

func (s *Service) snapshotFor(ctx context.Context, folder string) (*scan.Snapshot, error) {
	if folder == "" || within(s.scan.Root(), folder) {
		return s.scan.Snapshot(ctx, false)
	}
	return scan.NewService(folder, s.depth, s.git).Snapshot(ctx, true)
}

// selectWorktrees picks the worktrees below the folder and inside the parts.
func selectWorktrees(snap *scan.Snapshot, folder string, parts []string) ([]wtItem, error) {
	if len(parts) > 0 {
		return selectPartWorktrees(snap, folder, parts), nil
	}
	var selected []wtItem
	for _, wt := range snap.Worktrees {
		if wt.Gone || !within(folder, wt.Path) {
			continue
		}
		selected = append(selected, wtItem{wt: wt})
	}
	if len(selected) > 0 {
		return selected, nil
	}
	wt, ok := containing(snap, folder)
	if !ok {
		return nil, fmt.Errorf("%w: no worktree below %s", ErrNotFound, folder)
	}
	sub := relSlash(wt.Path, folder)
	if sub == "." {
		sub = ""
	}
	return []wtItem{{wt: wt, sub: sub}}, nil
}

func selectPartWorktrees(snap *scan.Snapshot, folder string, parts []string) []wtItem {
	var selected []wtItem
	for _, wt := range snap.Worktrees {
		if wt.Gone || !within(folder, wt.Path) {
			continue
		}
		for _, part := range parts {
			partAbs := filepath.Join(folder, filepath.FromSlash(part))
			if within(partAbs, wt.Path) {
				selected = append(selected, wtItem{wt: wt})
				break
			}
		}
	}
	return selected
}

func missingParts(built []partItems, parts []string) []string {
	missing := []string{}
	for _, part := range parts {
		if !slices.ContainsFunc(built, func(b partItems) bool { return b.part.ID == part }) {
			missing = append(missing, part)
		}
	}
	return missing
}

// fillRepos gives each worktree of each part its changes, in parallel.
func (s *Service) fillRepos(ctx context.Context, snap *scan.Snapshot, base string, built []partItems) {
	repos := make(map[string]scan.Repo, len(snap.Repos))
	for _, r := range snap.Repos {
		repos[r.ID] = r
	}
	var wg sync.WaitGroup
	for pi := range built {
		built[pi].part.Repos = make([]Repo, len(built[pi].items))
		for ri := range built[pi].items {
			wg.Add(1)
			go func(pi, ri int) {
				defer wg.Done()
				it := built[pi].items[ri]
				built[pi].part.Repos[ri] = s.repoChange(ctx, snap, repos, base, it)
			}(pi, ri)
		}
	}
	wg.Wait()
}

func (s *Service) repoChange(ctx context.Context, snap *scan.Snapshot, repos map[string]scan.Repo, base string, it wtItem) Repo {
	wt := it.wt
	r := repos[wt.Repo]
	out := Repo{
		Worktree: wt.ID, Repo: wt.Repo, Name: r.Name, Path: wt.Path,
		Branch: wt.Branch, Head: wt.Head, Detached: wt.Detached, Main: wt.Main,
		Files: []files.FileDiff{},
	}
	ref, note := snap.BaseFor(wt.Repo, base)
	out.Note = note
	ck := files.Checkout{Dir: wt.Path, Main: wt.Main}
	st, stErr := s.files.Status(ctx, ck, ref, r.Base)
	if st.Branch != "" || st.Detached {
		out.Branch, out.Detached = st.Branch, st.Detached
	}
	if st.Head != "" {
		out.Head = st.Head
	}
	out.Dirty, out.Ahead, out.Behind = st.Dirty, st.AheadOfBase, st.BehindBase
	if stErr != nil {
		out.Error = stErr.Error()
		return out
	}
	d, err := s.files.Diff(ctx, ck, files.DiffQuery{Base: ref, Mode: files.ModeAll, Path: it.sub, Stat: true}, r.Base)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Base, out.Stats = d.Base, d.Stats
	if d.Files != nil {
		out.Files = d.Files
	}
	return out
}

// finishParts drops clean main checkouts when no part is given, sums the stats and sorts the result.
func finishParts(built []partItems, folder string, dropMain bool) ([]Part, files.DiffStats) {
	var total files.DiffStats
	out := make([]Part, 0, len(built))
	for _, b := range built {
		part := b.part
		part.Repos = slices.DeleteFunc(part.Repos, func(r Repo) bool {
			return dropMain && r.Main && len(r.Files) == 0 && !r.Dirty && !within(r.Path, folder)
		})
		if len(part.Repos) == 0 {
			continue
		}
		slices.SortStableFunc(part.Repos, func(a, b Repo) int {
			if c := strings.Compare(a.Name, b.Name); c != 0 {
				return c
			}
			return strings.Compare(a.Worktree, b.Worktree)
		})
		part.Stats = files.DiffStats{}
		for _, r := range part.Repos {
			addStats(&part.Stats, r.Stats)
		}
		part.Repos = nonNil(part.Repos)
		addStats(&total, part.Stats)
		out = append(out, part)
	}
	if dropMain {
		slices.SortStableFunc(out, func(a, b Part) int {
			if a.Group != b.Group {
				if a.Group {
					return -1
				}
				return 1
			}
			return cmp.Compare(a.ID, b.ID)
		})
	}
	return nonNil(out), total
}

// cleanFolder checks the query folder and gives its cleaned absolute path. "" stays "".
func (s *Service) cleanFolder(folder string) (string, error) {
	if folder == "" {
		return "", nil
	}
	folder = filepath.Clean(folder)
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("%w: folder %q is not absolute", ErrBadQuery, folder)
	}
	info, err := os.Stat(folder)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, folder)
		}
		return "", fmt.Errorf("stat %s: %w", folder, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %s is not a folder", ErrNotFound, folder)
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		return real, nil
	}
	return folder, nil
}

// cleanParts checks the part folders: relative, cleaned and with no parent folder.
func cleanParts(parts []string) ([]string, error) {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, fmt.Errorf("%w: empty part", ErrBadQuery)
		}
		if filepath.IsAbs(part) || strings.HasPrefix(part, "/") || strings.HasPrefix(part, `\`) {
			return nil, fmt.Errorf("%w: part %q is absolute", ErrBadQuery, part)
		}
		slash := filepath.ToSlash(part)
		if slices.Contains(strings.Split(slash, "/"), "..") {
			return nil, fmt.Errorf("%w: part %q leaves the folder", ErrBadQuery, part)
		}
		cleaned := path.Clean(slash)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return nil, fmt.Errorf("%w: part %q leaves the folder", ErrBadQuery, part)
		}
		out = append(out, cleaned)
	}
	return out, nil
}

// buildParts gives each selected worktree its part and orders the parts.
func buildParts(folder string, parts []string, selected []wtItem) []partItems {
	if len(parts) > 0 {
		return buildQueryParts(folder, parts, selected)
	}
	return buildSoloParts(folder, selected)
}

func buildQueryParts(folder string, parts []string, selected []wtItem) []partItems {
	var out []partItems
	byID := map[string]int{}
	for _, part := range parts {
		partAbs := filepath.Join(folder, filepath.FromSlash(part))
		var items []wtItem
		for _, it := range selected {
			if within(partAbs, it.wt.Path) {
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			continue
		}
		if i, ok := byID[part]; ok {
			out[i].items = append(out[i].items, items...)
			continue
		}
		name := filepath.Base(partAbs)
		p := Part{ID: part, Name: name, Key: strings.ToUpper(name), Path: partAbs, Group: isGroupFolder(partAbs)}
		byID[part] = len(out)
		out = append(out, partItems{part: p, items: items})
	}
	return out
}

// partOf gives the part folder, id and name of a worktree for a query with no parts.
func partOf(folder string, wt scan.Worktree) (partAbs, id, name string) {
	groupDir := ""
	if wt.Group != "" {
		groupDir = filepath.Dir(wt.Path)
	}
	switch {
	case groupDir != "" && within(folder, groupDir):
		return groupDir, relSlash(folder, groupDir), filepath.Base(groupDir)
	case (groupDir != "" && within(groupDir, folder)) || within(wt.Path, folder):
		return folder, ".", filepath.Base(folder)
	default:
		return wt.Path, relSlash(folder, wt.Path), filepath.Base(wt.Path)
	}
}

func buildSoloParts(folder string, selected []wtItem) []partItems {
	var out []partItems
	index := map[string]int{}
	for _, it := range selected {
		partAbs, id, name := partOf(folder, it.wt)
		key := id
		if id == "." {
			key = ""
		}
		if i, ok := index[key]; ok {
			out[i].items = append(out[i].items, it)
			continue
		}
		p := Part{ID: id, Name: name, Key: strings.ToUpper(name), Path: partAbs, Group: isGroupFolder(partAbs)}
		index[key] = len(out)
		out = append(out, partItems{part: p, items: []wtItem{it}})
	}
	slices.SortStableFunc(out, func(a, b partItems) int {
		if a.part.Group != b.part.Group {
			if a.part.Group {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.part.ID, b.part.ID)
	})
	return out
}

// containing finds the deepest worktree that holds the folder.
func containing(snap *scan.Snapshot, folder string) (scan.Worktree, bool) {
	var best scan.Worktree
	for _, wt := range snap.Worktrees {
		if wt.Gone || !within(wt.Path, folder) {
			continue
		}
		if best.ID == "" || len(wt.Path) > len(best.Path) {
			best = wt
		}
	}
	return best, best.ID != ""
}

func isGroupFolder(p string) bool {
	return filepath.Base(filepath.Dir(p)) == ".wt"
}

// relSlash gives the path from base to target in slash form.
func relSlash(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return filepath.ToSlash(target)
	}
	return filepath.ToSlash(rel)
}

// within tells if p is dir or is under dir.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func addStats(dst *files.DiffStats, src files.DiffStats) {
	dst.Files += src.Files
	dst.Additions += src.Additions
	dst.Deletions += src.Deletions
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
