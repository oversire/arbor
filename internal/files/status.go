package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Status is the state of one checkout. Ahead and Behind count against the upstream. AheadOfBase counts against the merge base.
type Status struct {
	Branch      string `json:"branch"`
	Head        string `json:"head"`
	Upstream    string `json:"upstream"`
	Detached    bool   `json:"detached"`
	Dirty       bool   `json:"dirty"`
	Ahead       int    `json:"ahead"`
	Behind      int    `json:"behind"`
	AheadOfBase int    `json:"ahead_of_base"`
	BehindBase  int    `json:"behind_base"`
	Staged      int    `json:"staged"`
	Unstaged    int    `json:"unstaged"`
	Untracked   int    `json:"untracked"`
	Conflicted  int    `json:"conflicted"`
	Changed     int    `json:"changed"`
	Base        Base   `json:"base"`
}

// Source is an events source: it gives a signature that changes when a worktree changes.
type Source struct {
	files   *Service
	resolve func(ctx context.Context, id string) (string, error)
}

// Status reads the state of the checkout. A checkout with no commit has no base.
func (s *Service) Status(ctx context.Context, c Checkout, want, fallback string) (Status, error) {
	out, err := s.porcelain(ctx, c.Dir)
	if err != nil {
		return Status{}, err
	}
	st := parseStatus(out)
	if st.Head == "" {
		return st, nil
	}
	if st.Base, err = s.Base(ctx, c, want, fallback); err != nil {
		return st, err
	}
	count, err := s.git.Read(ctx, c.Dir, "rev-list", "--left-right", "--count", st.Base.Commit+"...HEAD")
	if err != nil {
		return st, fmt.Errorf("count commits of %s: %w", c.Dir, err)
	}
	fields := strings.Fields(string(count))
	if len(fields) == 2 {
		st.BehindBase, _ = strconv.Atoi(fields[0])  //nolint:errcheck // git prints a number
		st.AheadOfBase, _ = strconv.Atoi(fields[1]) //nolint:errcheck // git prints a number
	}
	changes, err := s.Changes(ctx, c, st.Base)
	if err != nil {
		return st, err
	}
	st.Changed = len(changes)
	return st, nil
}

// Text gives one line: the branch and the counts that are not zero.
func (st Status) Text() string {
	name := st.Branch
	if st.Detached {
		name = "(detached " + st.Head[:min(len(st.Head), 8)] + ")"
	}
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{st.AheadOfBase, "ahead of base"}, {st.BehindBase, "behind base"}, {st.Staged, "staged"}, {st.Unstaged, "unstaged"}, {st.Untracked, "untracked"}, {st.Conflicted, "conflicted"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "clean")
	}
	return name + ": " + strings.Join(parts, ", ")
}

// Source gives the events source of the service. resolve maps a worktree id to its folder.
func (s *Service) Source(resolve func(ctx context.Context, id string) (string, error)) *Source {
	return &Source{files: s, resolve: resolve}
}

// Kind gives the kind of the events of this source.
func (s *Source) Kind() string { return "worktree.changed" }

// Signature hashes the status of one worktree, plus the size and the time of each changed file.
// A second edit of a modified file changes no status line, so the file stats are needed.
func (s *Source) Signature(ctx context.Context, worktree string) (string, error) {
	if worktree == "" {
		return "", nil
	}
	dir, err := s.resolve(ctx, worktree)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); err != nil {
		return "gone", nil //nolint:nilerr // a folder that is gone is a state, not a failure
	}
	out, err := s.files.porcelain(ctx, dir)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	sum.Write(out)
	for _, p := range statusPaths(out) {
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p))); err == nil {
			fmt.Fprintf(sum, "%s|%d|%d\n", p, info.Size(), info.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// parseStatus reads `git status --porcelain=v2 --branch -z`. The counts of Base and Changed stay 0.
func parseStatus(out []byte) Status {
	var st Status
	fields := splitZ(out)
	for i := 0; i < len(fields); i++ {
		rec := fields[i]
		switch {
		case strings.HasPrefix(rec, "# branch.oid "):
			if oid := strings.TrimPrefix(rec, "# branch.oid "); oid != "(initial)" {
				st.Head = oid
			}
		case strings.HasPrefix(rec, "# branch.head "):
			if name := strings.TrimPrefix(rec, "# branch.head "); name == "(detached)" {
				st.Detached = true
			} else {
				st.Branch = name
			}
		case strings.HasPrefix(rec, "# branch.upstream "):
			st.Upstream = strings.TrimPrefix(rec, "# branch.upstream ")
		case strings.HasPrefix(rec, "# branch.ab "):
			fmt.Sscanf(rec, "# branch.ab +%d -%d", &st.Ahead, &st.Behind) //nolint:errcheck // a bad line leaves 0 and 0
		case strings.HasPrefix(rec, "1 ") || strings.HasPrefix(rec, "2 "):
			if len(rec) > 4 {
				countXY(&st, rec[2], rec[3])
			}
			if rec[0] == '2' {
				i++ // the next field is the old path
			}
		case strings.HasPrefix(rec, "u "):
			st.Conflicted++
		case strings.HasPrefix(rec, "? "):
			st.Untracked++
		}
	}
	st.Dirty = st.Staged+st.Unstaged+st.Untracked+st.Conflicted > 0
	return st
}

func countXY(st *Status, x, y byte) {
	if x != '.' {
		st.Staged++
	}
	if y != '.' {
		st.Unstaged++
	}
}

// statusPaths gives the paths of the entries of a porcelain v2 output.
func statusPaths(out []byte) []string {
	var paths []string
	fields := splitZ(out)
	for i := 0; i < len(fields); i++ {
		rec := fields[i]
		var n int // the number of space separated fields before the path
		switch {
		case strings.HasPrefix(rec, "1 "):
			n = 9
		case strings.HasPrefix(rec, "2 "):
			n = 10
			i++
		case strings.HasPrefix(rec, "u "):
			n = 11
		case strings.HasPrefix(rec, "? "):
			n = 2
		default:
			continue
		}
		if f := strings.SplitN(rec, " ", n); len(f) == n {
			paths = append(paths, strings.TrimSuffix(f[n-1], "/"))
		}
	}
	return paths
}

// porcelain runs `git status` in the machine format. It lists each untracked file.
func (s *Service) porcelain(ctx context.Context, dir string) ([]byte, error) {
	out, err := s.git.Read(ctx, dir, "status", "--porcelain=v2", "--branch", "--untracked-files=all", "-z")
	if err != nil {
		return nil, fmt.Errorf("status of %s: %w", dir, err)
	}
	return out, nil
}
