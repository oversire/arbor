package home

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Workspace is one entry of workspaces.json.
type Workspace struct {
	Root       string    `json:"root"`
	AddedAt    time.Time `json:"added_at"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
	Repos      int       `json:"repos,omitempty"`
	Worktrees  int       `json:"worktrees,omitempty"`
}

// workspacesFile is the file layout of workspaces.json, version 1.
type workspacesFile struct {
	Version    int         `json:"version"`
	Workspaces []Workspace `json:"workspaces"`
}

// Workspaces is the list of workspace roots and its file. It reads the file again when its stamp changes.
type Workspaces struct {
	home  Home
	now   func() time.Time
	mu    sync.Mutex
	stamp stamp
	list  []Workspace
}

// Added is the result of Add. Holder is the root that holds the path (nothing changes).
// TakenIn are the old roots below the new root.
type Added struct {
	Workspace Workspace
	New       bool
	Holder    string
	TakenIn   []string
}

var (
	ErrNotWorkspace = errors.New("not a workspace")
	ErrNotFolder    = errors.New("not a folder")
	ErrBadRoot      = errors.New("this folder cannot be a workspace")
)

// NewWorkspaces makes the list. The first List reads the file.
func (h Home) NewWorkspaces(now func() time.Time) *Workspaces {
	if now == nil {
		now = time.Now
	}
	return &Workspaces{home: h, now: now, stamp: stamp{size: -1}}
}

// List gives a copy of the list, sorted by root. A bad file keeps the last good list.
func (w *Workspaces) List() []Workspace {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reloadLocked()
	return slices.Clone(w.list)
}

// Lookup gives the entry with the longest root that is path or holds it.
func (w *Workspaces) Lookup(path string) (Workspace, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reloadLocked()
	return lookup(w.list, filepath.Clean(path))
}

// Add adds a folder as a workspace. A folder inside a workspace changes nothing.
// A folder above workspaces takes them in.
func (w *Workspaces) Add(ctx context.Context, path string) (Added, error) {
	resolved, err := resolveFolder(path)
	if err != nil {
		return Added{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	lock, err := w.home.lockWait(ctx, w.home.WorkspacesFile()+".lock")
	if err != nil {
		return Added{}, err
	}
	defer lock.Unlock() //nolint:errcheck // the data is written
	list, err := w.home.readWorkspaces()
	if err != nil {
		return Added{}, err
	}
	return w.addLocked(list, resolved)
}

// Remove removes the entry whose root is path. A folder inside a root gives ErrNotWorkspace.
func (w *Workspaces) Remove(ctx context.Context, path string) (Workspace, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	lock, err := w.home.lockWait(ctx, w.home.WorkspacesFile()+".lock")
	if err != nil {
		return Workspace{}, err
	}
	defer lock.Unlock() //nolint:errcheck // the data is written
	list, err := w.home.readWorkspaces()
	if err != nil {
		return Workspace{}, err
	}
	target := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = filepath.Clean(resolved)
	}
	i := slices.IndexFunc(list, func(e Workspace) bool { return e.Root == target })
	if i < 0 {
		return Workspace{}, fmt.Errorf("%w: %s", ErrNotWorkspace, path)
	}
	removed := list[i]
	list = slices.Delete(list, i, i+1)
	if err := w.saveLocked(list); err != nil {
		return Workspace{}, err
	}
	return removed, nil
}

// Touch sets the last use of root. A root that is not in the list is not an error.
func (w *Workspaces) Touch(ctx context.Context, root string, at time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	lock, err := w.home.lockWait(ctx, w.home.WorkspacesFile()+".lock")
	if err != nil {
		return err
	}
	defer lock.Unlock() //nolint:errcheck // the data is written
	list, err := w.home.readWorkspaces()
	if err != nil {
		return err
	}
	root = filepath.Clean(root)
	i := slices.IndexFunc(list, func(e Workspace) bool { return e.Root == root })
	if i < 0 {
		return nil
	}
	list[i].LastUsedAt = at
	return w.saveLocked(list)
}

// SetCounts stores the repo and worktree counts of root. It does not write when they did not change.
func (w *Workspaces) SetCounts(ctx context.Context, root string, repos, worktrees int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	lock, err := w.home.lockWait(ctx, w.home.WorkspacesFile()+".lock")
	if err != nil {
		return err
	}
	defer lock.Unlock() //nolint:errcheck // the data is stored
	list, err := w.home.readWorkspaces()
	if err != nil {
		return err
	}
	root = filepath.Clean(root)
	i := slices.IndexFunc(list, func(e Workspace) bool { return e.Root == root })
	if i < 0 || (list[i].Repos == repos && list[i].Worktrees == worktrees) {
		return nil
	}
	list[i].Repos, list[i].Worktrees = repos, worktrees
	return w.saveLocked(list)
}

// Roots gives the roots of the list.
func (w *Workspaces) Roots(context.Context) ([]string, error) {
	list := w.List()
	roots := make([]string, 0, len(list))
	for _, e := range list {
		roots = append(roots, e.Root)
	}
	return roots, nil
}

// reloadLocked reads the file again when its stamp changed.
func (w *Workspaces) reloadLocked() {
	st := w.home.statWorkspaces()
	if st == w.stamp {
		return
	}
	w.stamp = st
	list, err := w.home.readWorkspaces()
	if err != nil {
		return
	}
	w.list = list
}

// saveLocked writes the list and updates the cache.
func (w *Workspaces) saveLocked(list []Workspace) error {
	slices.SortFunc(list, func(a, b Workspace) int { return strings.Compare(a.Root, b.Root) })
	if list == nil {
		list = []Workspace{}
	}
	data, err := json.MarshalIndent(workspacesFile{Version: 1, Workspaces: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode workspaces: %w", err)
	}
	if err := w.home.writeFile(w.home.WorkspacesFile(), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write workspaces: %w", err)
	}
	w.list = list
	w.stamp = w.home.statWorkspaces()
	return nil
}

// readWorkspaces reads workspaces.json. A missing file gives an empty list.
func (h Home) readWorkspaces() ([]Workspace, error) {
	data, err := os.ReadFile(h.WorkspacesFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workspaces: %w", err)
	}
	var f workspacesFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("read %s: %w", h.WorkspacesFile(), err)
	}
	slices.SortFunc(f.Workspaces, func(a, b Workspace) int { return strings.Compare(a.Root, b.Root) })
	return f.Workspaces, nil
}

func (h Home) statWorkspaces() stamp {
	info, err := os.Stat(h.WorkspacesFile())
	if err != nil {
		return stamp{}
	}
	return stamp{mtime: info.ModTime(), size: info.Size()}
}

// lookup gives the entry with the longest root that is path or holds it.
func lookup(list []Workspace, path string) (Workspace, bool) {
	var best Workspace
	found := false
	for _, e := range list {
		if !holds(e.Root, path) {
			continue
		}
		if !found || len(e.Root) > len(best.Root) {
			best, found = e, true
		}
	}
	return best, found
}

// holds tells if root is path or a parent folder of path. It compares whole path parts.
func holds(root, path string) bool {
	if root == path {
		return true
	}
	if root == string(filepath.Separator) {
		return strings.HasPrefix(path, root)
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}

// resolveFolder resolves the symlinks of path and checks that it is a folder that is not /.
func resolveFolder(path string) (string, error) {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("%w: %s is not an absolute path", ErrBadRoot, path)
	}
	if clean == string(filepath.Separator) {
		return "", fmt.Errorf("%w: %s", ErrBadRoot, clean)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s: %w", ErrNotFolder, path, err)
		}
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrNotFolder, path)
	}
	resolved = filepath.Clean(resolved)
	if resolved == string(filepath.Separator) {
		return "", fmt.Errorf("%w: %s", ErrBadRoot, resolved)
	}
	return resolved, nil
}

// addLocked adds the resolved folder to list under the file lock.
func (w *Workspaces) addLocked(list []Workspace, resolved string) (Added, error) {
	now := w.now()
	if i := slices.IndexFunc(list, func(e Workspace) bool { return e.Root == resolved }); i >= 0 {
		entry := list[i]
		entry.LastUsedAt = now
		list[i] = entry
		if err := w.saveLocked(list); err != nil {
			return Added{}, err
		}
		return Added{Workspace: entry}, nil
	}
	if holder, ok := lookup(list, resolved); ok {
		return Added{Workspace: holder, Holder: holder.Root}, nil
	}
	var taken []string
	kept := make([]Workspace, 0, len(list)+1)
	for _, e := range list {
		if e.Root != resolved && holds(resolved, e.Root) {
			taken = append(taken, e.Root)
			continue
		}
		kept = append(kept, e)
	}
	entry := Workspace{Root: resolved, AddedAt: now}
	kept = append(kept, entry)
	if err := w.saveLocked(kept); err != nil {
		return Added{}, err
	}
	return Added{Workspace: entry, New: true, TakenIn: taken}, nil
}
