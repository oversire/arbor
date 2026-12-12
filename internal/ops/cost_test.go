package ops

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/internal/accept"
	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/git/gittest"
	"github.com/oversire/arbor/internal/scan"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const costSource = `package a

import (
	"os/exec"
	"regexp"
)

// Run packs each file.
func Run(xs []string) {
	for _, x := range xs {
		exec.Command("tar", x).Run()
	}
}

// Match compiles each pattern.
func Match(ps []string) {
	for _, p := range ps {
		regexp.MustCompile(p)
	}
}
`

func TestScanOps(t *testing.T) {
	t.Parallel()
	ops, pub := costEnv(t)
	solo := map[string]any{"worktree": "solo"}
	out, _ := mustMap(t, ops, "scan", solo)
	rep := out.(ScanResult)
	if len(rep.Findings) != 2 || rep.Findings[0].Rule != "exe-in-loop" || rep.Findings[1].Rule != "cpu-in-loop" || rep.Mode != codemap.ModeBaseline {
		t.Fatalf("findings = %+v", rep.Findings)
	}
	if rep.Worktree != "solo" || rep.Base.Ref != "main" || rep.Head.Ref != "main" {
		t.Errorf("sides = %s %+v %+v", rep.Worktree, rep.Base, rep.Head)
	}
	high := rep.Findings[0].ID

	acc, _ := mustMap(t, ops, "scan accept", map[string]any{"worktree": "solo", "id": []any{high}, "note": "a short list"})
	if got := acc.(ScanAccepted).Accepted; len(got) != 1 || got[0].ID != high || got[0].Note != "a short list" || got[0].Worktree != "solo" {
		t.Errorf("accepted = %+v", got)
	}
	if !slices.Contains(pub.kinds(), "findings.changed@solo") {
		t.Errorf("events = %v", pub.kinds())
	}
	out, _ = mustMap(t, ops, "scan", solo)
	if r := out.(ScanResult); len(r.Findings) != 1 || r.Summary.Accepted != 1 || r.Summary.High != 0 {
		t.Errorf("after accept: %+v %+v", r.Summary, r.Findings)
	}
	out, _ = mustMap(t, ops, "scan", map[string]any{"worktree": "solo", "accepted": true})
	if r := out.(ScanResult); len(r.Findings) != 2 || !r.Findings[0].Accepted {
		t.Errorf("with accepted: %+v", r.Findings)
	}

	re, _ := mustMap(t, ops, "scan reopen", map[string]any{"worktree": "solo", "id": []any{high}})
	if got := re.(ScanReopened).Reopened; !slices.Equal(got, []string{high}) {
		t.Errorf("reopened = %v", got)
	}
	out, _ = mustMap(t, ops, "scan", solo)
	if r := out.(ScanResult); len(r.Findings) != 2 || r.Summary.Accepted != 0 {
		t.Errorf("after reopen: %+v", r.Summary)
	}

	if _, err := runMap(t, ops, "scan accept", map[string]any{"worktree": "solo", "id": []any{"nope"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("accept unknown: %v", err)
	}
	if _, err := runMap(t, ops, "scan reopen", map[string]any{"worktree": "solo", "id": []any{"nope"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("reopen unknown: %v", err)
	}
	g1 := map[string]any{"worktree": ".wt/g1/solo", "base": "main"}
	out, _ = mustMap(t, ops, "scan", g1)
	r := out.(ScanResult)
	if len(r.Findings) != 1 || r.Findings[0].Risk != codemap.RiskGain || r.Mode != codemap.ModeDiff {
		t.Fatalf("diff findings = %+v", r.Findings)
	}
	if _, err := runMap(t, ops, "scan accept", map[string]any{"worktree": ".wt/g1/solo", "base": "main", "id": []any{r.Findings[0].ID}}); !errors.Is(err, ErrValidation) {
		t.Errorf("accept a gain: %v", err)
	}
	if _, err := runMap(t, ops, "scan", map[string]any{"worktree": "solo", "kinds": []any{"nope"}}); !errors.Is(err, ErrValidation) {
		t.Errorf("bad kind: %v", err)
	}
}

func TestScanFormats(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "codemap", "testdata", "fixtures", "scan", "diff.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rep codemap.ScanReport
	if err := json.Unmarshal(data, &rep); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "md"} {
		r := ScanResult{ScanReport: &rep, FailOn: "high", Failed: true, format: format}
		checkGolden(t, filepath.Join("testdata", "scan", format+".golden"), r.Text())
	}
	r := ScanResult{ScanReport: &rep, format: "json"}
	var want bytes.Buffer
	if err := Encode(&want, r); err != nil {
		t.Fatal(err)
	}
	if r.Text() != want.String() {
		t.Errorf("json text = %s, want %s", r.Text(), want.String())
	}
	if md := (ScanResult{ScanReport: &rep, format: "md"}); md.Text() != md.markdown() {
		t.Error("md text is not the markdown")
	}
}

func TestScanFailOn(t *testing.T) {
	t.Parallel()
	ops, _ := costEnv(t)
	out, _ := mustMap(t, ops, "scan", map[string]any{"worktree": "solo", "fail_on": "high"})
	if r := out.(ScanResult); !r.Failed || r.ExitCode() != exitFindings {
		t.Errorf("high: failed %t, exit %d", r.Failed, r.ExitCode())
	}
	out, _ = mustMap(t, ops, "scan", map[string]any{"worktree": ".wt/g1/solo", "fail_on": "medium"})
	if r := out.(ScanResult); r.Failed || r.ExitCode() != 0 || r.Summary.Low != 1 {
		t.Errorf("only low: failed %t, exit %d, %+v", r.Failed, r.ExitCode(), r.Summary)
	}
}

// costEnv makes a repo "solo" with an exec call and a regexp compile in loops, and a worktree "g1" that removes the
// exec loop.
func costEnv(t *testing.T) (map[string]Op, *recordPublisher) {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(real, "ws")
	repo := gittest.New(t, filepath.Join(root, "solo"))
	repo.Write("go.mod", "module example.com/m\n\ngo 1.26\n")
	repo.Write("a/a.go", costSource)
	repo.Commit("first")
	g1 := repo.Worktree(filepath.Join(root, ".wt", "g1", "solo"), "g1")
	src := []byte(costSource)
	src = bytes.Replace(src, []byte("\tfor _, x := range xs {\n\t\texec.Command(\"tar\", x).Run()\n\t}\n"), []byte("\texec.Command(\"tar\", xs...).Run()\n"), 1)
	g1.Write("a/a.go", string(src))
	g1.Commit("pack all files with one call")
	g := gittest.Runner(t)
	pub := &recordPublisher{}
	sc := scan.NewService(root, 4, g)
	store := codemap.NewStore(g, codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}}), codemap.StoreOptions{})
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	out := map[string]Op{}
	for _, op := range CostOps(store, sc, files.NewService(g, files.DefaultLimits(), nil, nil), accept.NewStore(g, time.Now), pub) {
		out[op.Name] = op
	}
	return out, pub
}

func checkGolden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s\nwant:\n%s", path, got, want)
	}
}
