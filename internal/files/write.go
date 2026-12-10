package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oversire/arbor/internal/events"
)

// WriteRequest is one file write. IfMatch is the revision that the caller read.
// Worktree is the id of the worktree, for the change hint.
type WriteRequest struct {
	C        Checkout
	Worktree string
	Path     string
	IfMatch  string
	Content  []byte
}

// WriteResult describes a saved file.
type WriteResult struct {
	Path      string    `json:"path"`
	Revision  string    `json:"revision"`
	Bytes     int       `json:"bytes"`
	WrittenAt time.Time `json:"written_at"`
}

var (
	ErrConflict = errors.New("the file changed since you read it. Read it again, then save")
	ErrReadOnly = errors.New("the main checkout is read-only. Run `arbor config set edit_main true` to change it")
)

const tempPrefix = ".arbor-"

// Write replaces the content of one text file in the working tree. The file must exist.
// It refuses a stale IfMatch. The write goes through a temp file and a rename, so a reader never sees half a file.
// A process outside Arbor can still write between the check and the rename. This small window is accepted.
func (s *Service) Write(ctx context.Context, req WriteRequest) (WriteResult, error) {
	rel, err := s.checkWrite(req)
	if err != nil {
		return WriteResult{}, err
	}
	root, err := os.OpenRoot(req.C.Dir)
	if err != nil {
		return WriteResult{}, fmt.Errorf("%w: %s: %w", ErrNotFound, req.C.Dir, err)
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	switch {
	case missing(err):
		return WriteResult{}, fmt.Errorf("%w: %s", ErrNotFound, rel)
	case err != nil:
		return WriteResult{}, fmt.Errorf("%w: %s: %w", ErrBadPath, rel, err)
	case !info.Mode().IsRegular():
		return WriteResult{}, fmt.Errorf("%w: %s is not a regular file", ErrBadPath, rel)
	case info.Size() > s.lim.MaxRead:
		return WriteResult{}, fmt.Errorf("%w: %s is too large to edit", ErrBadPath, rel)
	}
	if err := ctx.Err(); err != nil {
		return WriteResult{}, fmt.Errorf("write %s: %w", rel, err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	current, err := root.ReadFile(rel)
	if err != nil {
		return WriteResult{}, diskErr(rel, err)
	}
	if Revision(current) != req.IfMatch {
		return WriteResult{}, ErrConflict
	}
	if err := replace(root, rel, req.Content, info.Mode().Perm()); err != nil {
		return WriteResult{}, err
	}
	res := WriteResult{Path: rel, Revision: Revision(req.Content), Bytes: len(req.Content), WrittenAt: time.Now().UTC()}
	if s.pub != nil {
		s.pub.Publish(events.Event{Kind: "worktree.changed", Worktree: req.Worktree, Path: rel})
	}
	return res, nil
}

// checkWrite finds the rules that need no disk read. It gives the clean path.
func (s *Service) checkWrite(req WriteRequest) (string, error) {
	switch {
	case req.C.Ref != "":
		return "", fmt.Errorf("%w: a ref is read-only", ErrReadOnly)
	case req.C.Main && (s.config == nil || !s.config().EditMain):
		return "", ErrReadOnly
	}
	rel, err := s.clean(req.C, req.Path)
	if err != nil {
		return "", err
	}
	if rel == "" {
		return "", fmt.Errorf("%w: a file path is required", ErrBadPath)
	}
	if slices.Contains(strings.Split(rel, "/"), ".git") {
		return "", fmt.Errorf("%w: %q is in the git folder", ErrBadPath, req.Path)
	}
	if !utf8.Valid(req.Content) || strings.IndexByte(string(req.Content), 0) >= 0 {
		return "", fmt.Errorf("%w: the content is not UTF-8 text", ErrBadPath)
	}
	if int64(len(req.Content)) > s.lim.MaxRead {
		return "", fmt.Errorf("%w: the content is larger than %d bytes", ErrBadPath, s.lim.MaxRead)
	}
	return rel, nil
}

// replace writes content next to rel and renames it over rel. The temp file never stays.
func replace(root *os.Root, rel string, content []byte, perm os.FileMode) (err error) {
	var salt [6]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return fmt.Errorf("make temp name: %w", err)
	}
	tmp := path.Join(path.Dir(rel), tempPrefix+hex.EncodeToString(salt[:])+".tmp")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("write %s: %w", rel, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, root.Remove(tmp))
		}
	}()
	if _, err = f.Write(content); err == nil {
		err = f.Chmod(perm)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", rel, err)
	}
	if err = root.Rename(tmp, rel); err != nil {
		return fmt.Errorf("replace %s: %w", rel, err)
	}
	return nil
}
