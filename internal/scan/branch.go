package scan

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Branch is a local or remote branch of a repo. Worktree is the id of the worktree that has it checked out.
type Branch struct {
	Repo        string    `json:"repo"`
	Name        string    `json:"name"`
	Head        string    `json:"head"`
	Upstream    string    `json:"upstream"`
	Worktree    string    `json:"worktree"`
	Subject     string    `json:"subject"`
	Remote      bool      `json:"remote"`
	Ahead       int       `json:"ahead"`
	Behind      int       `json:"behind"`
	CommittedAt time.Time `json:"committed_at"`
}

// BaseCheckout is the base rule: the branch of the main checkout of the repo.
const BaseCheckout = "checkout"

const (
	branchFields = "%(refname)%00%(objectname)%00%(upstream:short)%00%(upstream:track,nobracket)%00" +
		"%(worktreepath)%00%(committerdate:iso-strict)%00%(contents:subject)"
	branchFieldCount = 7
)

// Branches lists the branches of a repo, or of all repos when repo is "".
// repo is a repo id, or any worktree of the repo. Local branches come first.
func (s *Service) Branches(ctx context.Context, repo string, remote bool) ([]Branch, error) {
	var repoID string
	if repo != "" {
		wt, err := s.Resolve(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("branches of %q: %w", repo, err)
		}
		repoID = wt.Repo
	}
	snap, err := s.Snapshot(ctx, false)
	if err != nil {
		return nil, err
	}
	repos := snap.Repos
	if repoID != "" {
		repos = slices.DeleteFunc(slices.Clone(repos), func(r Repo) bool { return r.ID != repoID })
	}
	lists := make([][]Branch, len(repos))
	errs := make([]error, len(repos))
	var wg sync.WaitGroup
	for i, r := range repos {
		wg.Go(func() { lists[i], errs[i] = s.repoBranches(ctx, snap, r, remote) })
	}
	wg.Wait()
	var out []Branch
	for i := range repos {
		if errs[i] != nil {
			return nil, errs[i]
		}
		out = append(out, lists[i]...)
	}
	return out, nil
}

// BaseFor gives the base ref for a repo with a base rule. rule "" gives the default base of the repo,
// BaseCheckout gives the branch of its main checkout, and any other rule is a ref. The note explains a
// fallback when the repo has no main checkout.
func (snap *Snapshot) BaseFor(repo, rule string) (ref, note string) {
	var r Repo
	for _, item := range snap.Repos {
		if item.ID == repo {
			r = item
			break
		}
	}
	switch rule {
	case "":
		return r.Base, ""
	case BaseCheckout:
		for _, wt := range snap.Worktrees {
			if wt.Repo != repo || !wt.Main || wt.Gone {
				continue
			}
			if wt.Detached {
				return wt.Head, ""
			}
			return wt.Branch, ""
		}
		ref = r.Base
		return ref, fmt.Sprintf("%s has no main checkout. Arbor uses the base %s.", r.Name, ref)
	default:
		return rule, ""
	}
}

// DefaultBase gives the base of a repo: origin/HEAD, then main, then master, else HEAD.
func (s *Service) DefaultBase(ctx context.Context, repo Repo) string {
	dir := repo.gitDir()
	candidates := []string{"refs/heads/main", "refs/heads/master"}
	if out, err := s.git.Read(ctx, dir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		candidates = slices.Insert(candidates, 0, strings.TrimSpace(string(out)))
	}
	for _, ref := range candidates {
		if _, err := s.git.ResolveCommit(ctx, dir, ref); err == nil {
			return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/")
		}
	}
	return "HEAD"
}

func (s *Service) repoBranches(ctx context.Context, snap *Snapshot, repo Repo, remote bool) ([]Branch, error) {
	args := []string{"for-each-ref", "--sort=refname", "--sort=-committerdate", "--format=" + branchFields, "refs/heads"}
	if remote {
		args = append(args, "refs/remotes")
	}
	out, err := s.git.Read(ctx, repo.gitDir(), args...)
	if err != nil {
		return nil, fmt.Errorf("list branches of %s: %w", repo.ID, err)
	}
	ids := map[string]string{}
	for _, wt := range snap.Worktrees {
		ids[wt.Path] = wt.ID
	}
	var branches []Branch
	for line := range strings.SplitSeq(string(out), "\n") {
		parts := strings.Split(line, "\x00")
		if len(parts) != branchFieldCount {
			continue
		}
		b, ok := newBranch(repo.ID, parts)
		if !ok {
			continue
		}
		b.Worktree = ids[realPath(parts[4])]
		branches = append(branches, b)
	}
	slices.SortStableFunc(branches, func(a, b Branch) int {
		if a.Remote != b.Remote {
			if b.Remote {
				return -1
			}
			return 1
		}
		return 0
	})
	return branches, nil
}

// gitDir gives the folder for the git calls of the repo. It works when the main checkout is gone.
func (r Repo) gitDir() string {
	if r.CommonDir != "" {
		return r.CommonDir
	}
	return r.Path
}

// newBranch reads the fields of one for-each-ref line. It skips the symbolic ref origin/HEAD.
func newBranch(repo string, f []string) (Branch, bool) {
	b := Branch{Repo: repo, Head: f[1], Upstream: f[2], Subject: f[6]}
	switch {
	case strings.HasPrefix(f[0], "refs/heads/"):
		b.Name = strings.TrimPrefix(f[0], "refs/heads/")
	case strings.HasPrefix(f[0], "refs/remotes/"):
		b.Name, b.Remote = strings.TrimPrefix(f[0], "refs/remotes/"), true
		if strings.HasSuffix(b.Name, "/HEAD") {
			return Branch{}, false
		}
	default:
		return Branch{}, false
	}
	b.Ahead, b.Behind = parseTrack(f[3])
	if t, err := time.Parse(time.RFC3339, f[5]); err == nil {
		b.CommittedAt = t.UTC()
	}
	return b, true
}

// parseTrack reads "ahead 1, behind 2". Other text (empty or "gone") gives 0 and 0.
func parseTrack(track string) (ahead, behind int) {
	for part := range strings.SplitSeq(track, ",") {
		key, val, _ := strings.Cut(strings.TrimSpace(part), " ")
		n, err := strconv.Atoi(val)
		if err != nil {
			continue
		}
		switch key {
		case "ahead":
			ahead = n
		case "behind":
			behind = n
		}
	}
	return ahead, behind
}
