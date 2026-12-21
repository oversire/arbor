package files

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// CommitDetail is the full data of one commit.
type CommitDetail struct {
	SHA         string    `json:"sha"`
	Parents     []string  `json:"parents"`
	Author      string    `json:"author"`
	AuthorEmail string    `json:"author_email"`
	AuthoredAt  time.Time `json:"authored_at"`
	Committer   string    `json:"committer"`
	CommittedAt time.Time `json:"committed_at"`
	Subject     string    `json:"subject"`
	Body        string    `json:"body"`
	Refs        []string  `json:"refs"`
}

// Commit gives the detail of one commit. rev is a commit, a branch or a tag.
func (s *Service) Commit(ctx context.Context, c Checkout, rev string) (CommitDetail, error) {
	sha, err := s.git.ResolveCommit(ctx, c.Dir, rev)
	if err != nil {
		return CommitDetail{}, fmt.Errorf("show commit %s: %w", rev, err)
	}
	out, err := s.git.Read(ctx, c.Dir, "log", "-1", "-z",
		"--format=%H%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%cn%x1f%cI%x1f%D%x1f%s%x1f%b", sha)
	if err != nil {
		return CommitDetail{}, fmt.Errorf("show commit %s: %w", sha, err)
	}
	rec := strings.TrimSuffix(string(out), "\x00")
	f := strings.Split(rec, "\x1f")
	if len(f) != 10 {
		return CommitDetail{}, fmt.Errorf("show commit %s: bad log record", sha)
	}
	d := CommitDetail{
		SHA:         f[0],
		Parents:     strings.Fields(f[1]),
		Author:      f[2],
		AuthorEmail: f[3],
		Committer:   f[5],
		Subject:     f[8],
		Body:        strings.TrimRight(f[9], "\n"),
		Refs:        refNames(f[7]),
	}
	if d.Parents == nil {
		d.Parents = []string{}
	}
	if t, err := time.Parse(time.RFC3339, f[4]); err == nil {
		d.AuthoredAt = t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, f[6]); err == nil {
		d.CommittedAt = t.UTC()
	}
	return d, nil
}

// refNames reads the decorations of git log into names. It drops HEAD and the prefix of a tag.
func refNames(deco string) []string {
	refs := []string{}
	for part := range strings.SplitSeq(deco, ", ") {
		part = strings.TrimSpace(part)
		switch {
		case part == "", part == "HEAD":
			continue
		case strings.HasPrefix(part, "HEAD -> "):
			refs = append(refs, strings.TrimPrefix(part, "HEAD -> "))
		default:
			refs = append(refs, strings.TrimPrefix(part, "tag: "))
		}
	}
	return refs
}
