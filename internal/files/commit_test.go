package files

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/git"
)

func TestCommit(t *testing.T) {
	t.Parallel()
	svc, repo := newRepo(t, DefaultLimits())
	repo.Write("a.txt", "a\n")
	root := repo.Commit("root")
	repo.Write("b.txt", "b\n")
	body := repo.Commit("subject line\n\nbody line 1\nbody line 2")
	repo.Git("tag", "v1", body)
	repo.Git("checkout", "-q", "-b", "feat", "main")
	repo.Write("f.txt", "f\n")
	feat := repo.Commit("feat")
	repo.Git("checkout", "-q", "main")
	repo.Write("m.txt", "m\n")
	mainChange := repo.Commit("main change")
	repo.Git("merge", "--no-ff", "-q", "-m", "merge feat", "feat")
	merge := repo.Git("rev-parse", "HEAD")
	when := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		rev  string
		want func(t *testing.T, d CommitDetail)
	}{
		{"body", body, func(t *testing.T, d CommitDetail) {
			if d.SHA != body || d.Subject != "subject line" || d.Body != "body line 1\nbody line 2" {
				t.Errorf("commit = %+v", d)
			}
			if d.Author != "Test" || d.AuthorEmail != "test@example.com" || d.Committer != "Test" {
				t.Errorf("names = %+v", d)
			}
			if !d.AuthoredAt.Equal(when) || !d.CommittedAt.Equal(when) || d.AuthoredAt.Location() != time.UTC || d.CommittedAt.Location() != time.UTC {
				t.Errorf("times = %v %v", d.AuthoredAt, d.CommittedAt)
			}
			if !slices.Equal(d.Parents, []string{root}) {
				t.Errorf("parents = %v, want [%s]", d.Parents, root)
			}
			if !slices.Equal(d.Refs, []string{"v1"}) {
				t.Errorf("refs = %v, want [v1]", d.Refs)
			}
		}},
		{"root", root, func(t *testing.T, d CommitDetail) {
			if d.Parents == nil || len(d.Parents) != 0 || d.Refs == nil || len(d.Refs) != 0 {
				t.Errorf("parents %v refs %v, want empty lists", d.Parents, d.Refs)
			}
			if d.Subject != "root" || d.Body != "" {
				t.Errorf("commit = %+v", d)
			}
		}},
		{"merge", merge, func(t *testing.T, d CommitDetail) {
			if !slices.Equal(d.Parents, []string{mainChange, feat}) {
				t.Errorf("parents = %v, want [%s %s]", d.Parents, mainChange, feat)
			}
			if d.Subject != "merge feat" || !slices.Equal(d.Refs, []string{"main"}) {
				t.Errorf("commit = %+v", d)
			}
		}},
		{"tag", "v1", func(t *testing.T, d CommitDetail) {
			if d.SHA != body || !slices.Contains(d.Refs, "v1") {
				t.Errorf("commit = %+v", d)
			}
		}},
		{"unknown", "nope", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d, err := svc.Commit(context.Background(), Checkout{Dir: repo.Dir}, tc.rev)
			if tc.want == nil {
				if !errors.Is(err, git.ErrUnknownRev) {
					t.Errorf("err = %v, want ErrUnknownRev", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.want(t, d)
		})
	}
}
