package clean

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxTrashBytes is the limit of the untracked files that Arbor saves before it removes a dirty worktree.
const maxTrashBytes = 100 << 20

// trashMeta is trash/<stamp>-<name>/meta.json.
type trashMeta struct {
	Path      string    `json:"path"`
	Branch    string    `json:"branch"`
	Head      string    `json:"head"`
	Base      string    `json:"base"`
	RemovedAt time.Time `json:"removed_at"`
	Files     []string  `json:"files"`
}

// saveTrash saves the changes of a dirty worktree to <git common dir>/arbor/trash/<stamp>-<name>/ and gives that folder.
// changes.patch has the changes of the tracked files. untracked/ has a copy of each untracked file.
func (p *Planner) saveTrash(ctx context.Context, t target) (string, error) {
	files, size, err := p.untracked(ctx, t)
	if err != nil {
		return "", err
	}
	if size > maxTrashBytes {
		return "", fmt.Errorf("%w: too large to save. Remove the worktree by hand", ErrInvalid)
	}
	patch, err := p.git.Read(ctx, t.wt.Path, "diff", "--binary", "HEAD")
	if err != nil {
		return "", fmt.Errorf("make the patch of %s: %w", t.wt.Path, err)
	}
	root := filepath.Join(t.repo.CommonDir, "arbor", "trash")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("make %s: %w", root, err)
	}
	dir, err := makeUnique(root, p.now().UTC().Format("20060102T150405Z")+"-"+filepath.Base(t.wt.Path))
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "changes.patch"), patch, 0o600); err != nil {
		return "", fmt.Errorf("write the patch in %s: %w", dir, err)
	}
	for _, name := range files {
		if err := copyFile(filepath.Join(t.wt.Path, name), filepath.Join(dir, "untracked", name)); err != nil {
			return "", fmt.Errorf("save %s in %s: %w", name, dir, err)
		}
	}
	meta := trashMeta{Path: t.wt.Path, Branch: t.wt.Branch, Head: t.wt.Head, Base: t.v.Base, RemovedAt: p.now().UTC(), Files: append([]string{}, files...)}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode meta: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), append(data, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("write meta in %s: %w", dir, err)
	}
	return dir, nil
}

// untracked lists the untracked files that are not ignored, and their size. A nested repo stops the removal.
func (p *Planner) untracked(ctx context.Context, t target) ([]string, int64, error) {
	out, err := p.git.Read(ctx, t.wt.Path, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, 0, fmt.Errorf("list untracked files of %s: %w", t.wt.Path, err)
	}
	var names []string
	var size int64
	for name := range strings.SplitSeq(string(out), "\x00") {
		if name == "" {
			continue
		}
		if strings.HasSuffix(name, "/") {
			return nil, 0, fmt.Errorf("%w: %s is a nested repo. Remove the worktree by hand", ErrInvalid, name)
		}
		info, err := os.Lstat(filepath.Join(t.wt.Path, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, fmt.Errorf("check %s: %w", name, err)
		}
		size += info.Size()
		names = append(names, name)
	}
	return names, size, nil
}

// makeUnique makes the folder root/name. When it exists, it adds -2, -3 and so on.
func makeUnique(root, name string) (string, error) {
	for n := 1; ; n++ {
		dir := filepath.Join(root, name)
		if n > 1 {
			dir = fmt.Sprintf("%s-%d", dir, n)
		}
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("make %s: %w", dir, err)
		}
	}
}

// copyFile copies a regular file or a symlink. It makes the parent folders.
func copyFile(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	case info.Mode().IsRegular():
		src, err := os.Open(from)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, src)
		return errors.Join(err, dst.Close())
	}
	return nil
}
