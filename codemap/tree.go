package codemap

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // git names blobs by SHA-1
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Git runs one read-only git command in dir. *git.Runner of Arbor satisfies it. ExecGit is the plain version.
type Git interface {
	Read(ctx context.Context, dir string, args ...string) ([]byte, error)
}

// ExecGit runs the git binary with --no-optional-locks.
type ExecGit struct{}

// TreeFile is one file of a tree. Hash is the git blob SHA-1.
type TreeFile struct {
	Path string
	Hash string
	Size int64
}

// Tree is a set of files that the builder reads: a commit or a folder on disk.
type Tree interface {
	Files(ctx context.Context) ([]TreeFile, error)
	Read(ctx context.Context, path string) ([]byte, error)
}

// CommitTree reads the files of one commit.
type CommitTree struct {
	git    Git
	dir    string
	commit string

	mu     sync.Mutex
	files  []TreeFile
	hashes map[string]string
}

// DirTree reads files from a folder on disk. No path leaves the folder.
type DirTree struct {
	root  *os.Root
	files []TreeFile
}

func (ExecGit) Read(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func NewCommitTree(git Git, dir, commit string) *CommitTree {
	return &CommitTree{git: git, dir: dir, commit: commit}
}

// Files lists the blobs of the commit. Submodules are not in the list.
func (c *CommitTree) Files(ctx context.Context) ([]TreeFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list(ctx)
}

// Read gives the content of a file. An unknown path gives ErrNotFound.
func (c *CommitTree) Read(ctx context.Context, path string) ([]byte, error) {
	c.mu.Lock()
	_, err := c.list(ctx)
	hash, ok := c.hashes[path]
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: %s in %s", ErrNotFound, path, c.commit)
	}
	b, err := c.git.Read(ctx, c.dir, "cat-file", "blob", hash)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

func (c *CommitTree) list(ctx context.Context) ([]TreeFile, error) {
	if c.files != nil {
		return c.files, nil
	}
	out, err := c.git.Read(ctx, c.dir, "ls-tree", "-r", "-z", "--full-tree", "-l", c.commit)
	if err != nil {
		return nil, fmt.Errorf("list files of %s: %w", c.commit, err)
	}
	files := []TreeFile{}
	hashes := map[string]string{}
	for rec := range strings.SplitSeq(string(out), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 4 || f[1] != "blob" {
			continue
		}
		size, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: ls-tree size %q", ErrInvalid, f[3])
		}
		files = append(files, TreeFile{Path: path, Hash: f[2], Size: size})
		hashes[path] = f[2]
	}
	c.files, c.hashes = files, hashes
	return files, nil
}

// NewDirTree opens dir. The caller gives the file list and calls Close.
func NewDirTree(dir string, files []TreeFile) (*DirTree, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	return &DirTree{root: root, files: files}, nil
}

func (d *DirTree) Files(context.Context) ([]TreeFile, error) { return d.files, nil }

// Read gives the content of a file. A missing file, or a path that leaves the folder, gives ErrNotFound.
func (d *DirTree) Read(ctx context.Context, path string) ([]byte, error) {
	return readIn(ctx, d.root, path)
}

// ReadOutside reads a file of the folder that need not be in the file list. It is the same as Read.
func (d *DirTree) ReadOutside(ctx context.Context, path string) ([]byte, error) {
	return readIn(ctx, d.root, path)
}

// ListOutside lists the files under dir on disk, with a stamp of the size and the time as Hash.
func (d *DirTree) ListOutside(ctx context.Context, dir string) ([]TreeFile, error) {
	return listIn(ctx, d.root, dir)
}

func (d *DirTree) Close() error { return d.root.Close() }

// ReadOutside reads a file of the worktree folder, for example a file that git ignores.
// A missing file, or a path that leaves the folder, gives ErrNotFound.
func (c *CommitTree) ReadOutside(ctx context.Context, path string) ([]byte, error) {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", c.dir, err)
	}
	defer root.Close()
	return readIn(ctx, root, path)
}

// ListOutside lists the files under dir in the worktree folder, with a stamp of the size and the time as Hash.
func (c *CommitTree) ListOutside(ctx context.Context, dir string) ([]TreeFile, error) {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", c.dir, err)
	}
	defer root.Close()
	return listIn(ctx, root, dir)
}

// readIn reads path in root. A missing file, or a path that leaves root, gives ErrNotFound.
func readIn(ctx context.Context, root *os.Root, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := root.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || !fs.ValidPath(path) || strings.Contains(err.Error(), "escapes") {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

// listIn lists the regular files under dir in root, sorted by path. Hash is "<size>-<unix nanoseconds>".
// A missing folder, or a folder that leaves root, gives no files.
func listIn(ctx context.Context, root *os.Root, dir string) ([]TreeFile, error) {
	var out []TreeFile
	if !fs.ValidPath(dir) {
		return nil, nil
	}
	err := fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return fs.SkipAll
			}
			return nil //nolint:nilerr // a folder that does not read has no files
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // a file that goes away has no stamp
		}
		out = append(out, TreeFile{Path: p, Hash: strconv.FormatInt(info.Size(), 10) + "-" + strconv.FormatInt(info.ModTime().UnixNano(), 10), Size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b TreeFile) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// BlobHash gives the git blob SHA-1 of b, the same value as git hash-object.
func BlobHash(b []byte) string {
	h := sha1.New() //nolint:gosec // git names blobs by SHA-1
	fmt.Fprintf(h, "blob %d\x00", len(b))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}
