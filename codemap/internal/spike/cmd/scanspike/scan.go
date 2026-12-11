package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/internal/spike"
)

// phase is the time of one part of a scan.
type phase struct {
	Name    string  `json:"name"`
	Files   int     `json:"files"`
	Seconds float64 `json:"seconds"`
	Note    string  `json:"note,omitempty"`
}

type scanRun struct {
	Phases  []phase `json:"phases"`
	Total   float64 `json:"total_seconds"`
	Cold    bool    `json:"cold"`
	Changed int     `json:"changed,omitempty"`
}

// scanner holds the inputs of one scan target.
type scanner struct {
	root, lib, dialect, manifest string
	workers                      int
}

func cmdScan(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	lib := fs.String("lib", os.Getenv("ARBOR_POLYGLOT_LIB"), "polyglot library")
	dialect := fs.String("dialect", "snowflake", "SQL dialect")
	manifest := fs.String("manifest", "", "manifest.json")
	out := fs.String("out", "", "output folder for JSON")
	runs := fs.Int("runs", 5, "runs")
	workers := fs.Int("workers", 8, "workers")
	changed := fs.Int("changed", 20, "files for the branch-like scan")
	_ = fs.Parse(args)
	for _, root := range fs.Args() {
		s := &scanner{root: root, lib: *lib, dialect: *dialect, manifest: *manifest, workers: *workers}
		res, err := s.run(ctx, *runs, *changed)
		if err != nil {
			return fmt.Errorf("%s: %w", root, err)
		}
		if err := writeJSON(*out, "scan-"+filepath.Base(root)+".json", res); err != nil {
			return err
		}
	}
	return nil
}

type scanResult struct {
	Repo   string    `json:"repo"`
	Full   []scanRun `json:"full"`
	Branch []scanRun `json:"branch,omitempty"`
	Diff   []string  `json:"diff_files,omitempty"`
}

func (s *scanner) run(ctx context.Context, runs, changed int) (*scanResult, error) {
	res := &scanResult{Repo: filepath.Base(s.root)}
	all, err := listFiles(s.root, append([]string{".go", ".sql"}, scriptExts...)...)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		r, err := s.once(ctx, all, i == 0, false)
		if err != nil {
			return nil, err
		}
		res.Full = append(res.Full, *r)
		fmt.Printf("%s full run %d: %s\n", res.Repo, i, r)
	}
	diff := s.diffFiles(ctx, changed, all)
	res.Diff = diff
	if len(diff) == 0 {
		fmt.Printf("%s: no changed files found for the branch-like scan\n", res.Repo)
		return res, nil
	}
	for i := range runs {
		r, err := s.once(ctx, diff, false, true)
		if err != nil {
			return nil, err
		}
		r.Changed = len(diff)
		res.Branch = append(res.Branch, *r)
		fmt.Printf("%s branch(%d files) run %d: %s\n", res.Repo, len(diff), i, r)
	}
	return res, nil
}

func (r *scanRun) String() string {
	var b strings.Builder
	for _, p := range r.Phases {
		fmt.Fprintf(&b, "%s=%d files %.0fms; ", p.Name, p.Files, p.Seconds*1000)
	}
	fmt.Fprintf(&b, "total=%.0fms", r.Total*1000)
	return b.String()
}

// diffFiles takes the changed code files of the latest commits of the repo, up to n.
func (s *scanner) diffFiles(ctx context.Context, n int, all []string) []string {
	if _, err := os.Stat(filepath.Join(s.root, ".git")); err != nil {
		return nil
	}
	have := map[string]bool{}
	for _, f := range all {
		rel, _ := filepath.Rel(s.root, f)
		have[rel] = true
	}
	for back := 1; back <= 200; back *= 2 {
		out, err := exec.CommandContext(ctx, "git", "-C", s.root, "diff", "--name-only", fmt.Sprintf("HEAD~%d", back), "HEAD").Output()
		if err != nil {
			return nil
		}
		var picked []string
		for _, line := range strings.Fields(string(out)) {
			if have[line] {
				picked = append(picked, filepath.Join(s.root, line))
			}
		}
		if len(picked) >= n || back >= 128 {
			return picked[:min(n, len(picked))]
		}
	}
	return nil
}

// once runs the phases on the files. Each phase takes the files of its own language.
func (s *scanner) once(ctx context.Context, files []string, cold, only bool) (*scanRun, error) {
	run := &scanRun{Cold: cold}
	by := func(exts ...string) []string {
		var out []string
		for _, f := range files {
			for _, e := range exts {
				if strings.HasSuffix(f, e) {
					out = append(out, f)
					break
				}
			}
		}
		return out
	}
	add := func(name string, n int, d time.Duration, note string) {
		run.Phases = append(run.Phases, phase{Name: name, Files: n, Seconds: d.Seconds(), Note: note})
		run.Total += d.Seconds()
	}
	if goFiles := by(".go"); len(goFiles) > 0 {
		d, err := s.goFull(ctx, goFiles)
		if err != nil {
			return nil, err
		}
		add("go", len(goFiles), d, "codemap.Builder.Full on the folder")
	}
	if tsFiles := by(scriptExts...); len(tsFiles) > 0 {
		r, err := (&spike.TSProbe{Workers: s.workers}).Scan(ctx, tsFiles)
		if err != nil {
			return nil, err
		}
		add("ts+py", len(tsFiles), r.Elapsed, fmt.Sprintf("%d files with ERROR nodes", r.ErrorFiles))
	}
	if dbt := s.isDbt(); dbt {
		if sqlFiles := by(".sql"); len(sqlFiles) > 0 {
			d, n, err := s.dbtFull(ctx, sqlFiles, only)
			if err != nil {
				return nil, err
			}
			add("dbt", n, d, "gonja render and analyze of the rendered models")
		}
	} else if sqlFiles := by(".sql"); len(sqlFiles) > 0 && s.lib != "" {
		d, err := s.sqlFull(sqlFiles)
		if err != nil {
			return nil, err
		}
		add("sql", len(sqlFiles), d, "polyglot parse")
	}
	return run, nil
}

func (s *scanner) isDbt() bool {
	_, err := os.Stat(filepath.Join(s.root, "dbt_project.yml"))
	return err == nil
}

// goFull indexes a folder of Go files through the real builder. It copies nothing.
func (s *scanner) goFull(ctx context.Context, goFiles []string) (time.Duration, error) {
	all, err := listFiles(s.root, ".go", "go.mod")
	if err != nil {
		return 0, err
	}
	tfs := make([]codemap.TreeFile, 0, len(all))
	for _, f := range all {
		rel, _ := filepath.Rel(s.root, f)
		b, err := os.ReadFile(f)
		if err != nil {
			return 0, err
		}
		tfs = append(tfs, codemap.TreeFile{Path: filepath.ToSlash(rel), Hash: codemap.BlobHash(b), Size: int64(len(b))})
	}
	_ = goFiles
	dt, err := codemap.NewDirTree(s.root, tfs)
	if err != nil {
		return 0, err
	}
	defer dt.Close()
	b := codemap.NewBuilder(codemap.BuilderOptions{Now: time.Now, Frontends: []codemap.Frontend{codemap.NewGoIndexer()}})
	t := time.Now()
	if _, err := b.Full(ctx, dt, strings.Repeat("0", 40), "root"); err != nil {
		return 0, err
	}
	return time.Since(t), nil
}

func (s *scanner) sqlFull(sqlFiles []string) (time.Duration, error) {
	l, err := spike.LoadLib(s.lib, polyglotVersion)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	ch := make(chan string)
	t := time.Now()
	for range s.workers {
		wg.Go(func() {
			for f := range ch {
				if b, err := os.ReadFile(f); err == nil {
					_, _ = l.Parse(string(b), s.dialect) //nolint:errcheck // timing only
				}
			}
		})
	}
	for _, f := range sqlFiles {
		ch <- f
	}
	close(ch)
	wg.Wait()
	return time.Since(t), nil
}

// dbtFull renders all models of the project. With a branch list, it renders only the listed models.
func (s *scanner) dbtFull(ctx context.Context, sqlFiles []string, only bool) (time.Duration, int, error) {
	p := &spike.DbtProbe{Lib: s.lib, Dialect: s.dialect, Manifest: s.manifest, Version: polyglotVersion, Workers: s.workers}
	if only {
		p.Only = sqlFiles
	}
	t := time.Now()
	st, err := p.Run(ctx, s.root, true)
	if err != nil {
		return 0, 0, err
	}
	return time.Since(t), st.Models, nil
}
