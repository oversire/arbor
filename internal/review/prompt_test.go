package review

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oversire/arbor/internal/git/gittest"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func TestPromptGolden(t *testing.T) {
	t.Parallel()
	e := promptEnv(t)
	ctx := context.Background()
	otherRepo := gittest.New(t, filepath.Join(e.root, "other"))
	otherRepo.Write("x.go", "package x\n\nfunc X() {}\n")
	otherRepo.Commit("first")
	other := Checkout{ID: "other", Path: otherRepo.Dir, Branch: "main", Base: "main", Main: true}
	mustAdd(t, e, other, NewNote{Kind: Must, Text: "Handle the error.", Path: "x.go", Line: 3})

	tests := []struct {
		name   string
		req    PromptRequest
		golden string
		count  int
	}{
		{"worktree scope", PromptRequest{Scope: "worktree", Checkouts: []Checkout{e.wt}, Repos: []string{"solo"}}, "prompt_worktree.golden", 5},
		{"group scope with two repos", PromptRequest{Scope: ScopeGroup, Checkouts: []Checkout{e.wt, other}, Repos: []string{"solo", "other"}}, "prompt_group.golden", 6},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := e.store.Prompt(ctx, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if p.Count != tc.count || p.Text() != p.Body {
				t.Errorf("count = %d, want %d", p.Count, tc.count)
			}
			golden(t, tc.golden, p.Body)
		})
	}
}

func TestPromptFilterAndOutdated(t *testing.T) {
	t.Parallel()
	e := promptEnv(t)
	ctx := context.Background()
	req := PromptRequest{Scope: "worktree", Checkouts: []Checkout{e.wt}, Repos: []string{"solo"}, Kinds: []Kind{Must}}
	p, err := e.store.Prompt(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Count != 1 || !strings.Contains(p.Body, "[must]") || strings.Contains(p.Body, "[nit]") || strings.Contains(p.Body, "[should]") {
		t.Errorf("must only: %d notes\n%s", p.Count, p.Body)
	}
	e.wtRepo.Write("a.txt", "nothing\n")
	req.Kinds = nil
	p, err = e.store.Prompt(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Body, "Lines 2 to 3 [must] (outdated): Check the value.") {
		t.Errorf("no outdated mark:\n%s", p.Body)
	}
	if strings.Contains(p.Body, "(outdated)") && strings.Count(p.Body, "(outdated)") != 2 {
		t.Errorf("the outdated count is wrong:\n%s", p.Body)
	}
	empty, err := e.store.Prompt(ctx, PromptRequest{Scope: "worktree", Checkouts: []Checkout{e.main}, Repos: []string{"solo"}})
	if err != nil || empty.Count != 0 || len(empty.Worktrees) != 0 {
		t.Errorf("empty = %+v, %v", empty, err)
	}
}

func TestPromptTemplate(t *testing.T) {
	t.Parallel()
	e := promptEnv(t)
	ctx := context.Background()
	dir := t.TempDir()
	req := PromptRequest{Scope: "worktree", Checkouts: []Checkout{e.wt}, Repos: []string{"solo"}, TemplatePath: filepath.Join(dir, "prompt.md")}

	if p, err := e.store.Prompt(ctx, req); err != nil || !strings.HasPrefix(p.Body, "Review notes for branch g1.") {
		t.Fatalf("no file must give the default: %v\n%s", err, p.Body)
	}
	if err := os.WriteFile(req.TemplatePath, []byte("{{.Scope}}: {{range .Worktrees}}{{range .Files}}{{len .Notes}} {{end}}{{end}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := e.store.Prompt(ctx, req)
	if err != nil || p.Body != "worktree: 1 2 1 1 " {
		t.Errorf("custom template: %q, %v", p.Body, err)
	}
	for _, bad := range []string{"{{.Scope", "{{.Nope}}"} {
		if err := os.WriteFile(req.TemplatePath, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := e.store.Prompt(ctx, req)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), req.TemplatePath) {
			t.Errorf("template %q: err = %v", bad, err)
		}
	}
	if _, err := e.store.Prompt(ctx, PromptRequest{Scope: "worktree", Checkouts: []Checkout{e.wt}}); !errors.Is(err, ErrValidation) {
		t.Errorf("no repo names: err = %v", err)
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func mustAdd(t *testing.T, e *env, c Checkout, n NewNote) Note {
	t.Helper()
	note, _, err := e.store.Add(context.Background(), c, n, "")
	if err != nil {
		t.Fatalf("add %+v: %v", n, err)
	}
	return note
}

// promptEnv adds notes of each shape to the worktree g1.
func promptEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	mustAdd(t, e, e.wt, NewNote{Kind: Nit, Text: "Rename this name.", Path: "a.txt", Line: 4})
	mustAdd(t, e, e.wt, NewNote{Kind: Must, Text: "Check the value.\nIt can be empty.", Path: "a.txt", Line: 2, EndLine: 3})
	mustAdd(t, e, e.wt, NewNote{Kind: Question, Text: "Why is this file here?", Path: "c.txt"})
	mustAdd(t, e, e.wt, NewNote{Kind: Should, Text: "Split this change in two.", Target: OnChange})
	mustAdd(t, e, e.wt, NewNote{Kind: Should, Text: "Add a test.", Target: OnSymbol, Symbol: "a#Run", Path: "sub/b.txt", Line: 2})
	return e
}
