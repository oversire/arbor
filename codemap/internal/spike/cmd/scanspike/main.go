// Command scanspike runs the probes of the scanner spike (OVERSIRE-807). It is throwaway code.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/oversire/arbor/codemap/internal/corpus"
	"github.com/oversire/arbor/codemap/internal/spike"
)

const polyglotVersion = "0.14.5"

func main() {
	if len(os.Args) < 2 {
		fatal(fmt.Errorf("usage: scanspike ts|sql|explain|dbt|size|scan|corpus [flags]"))
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "ts":
		err = cmdTS(ctx, os.Args[2:])
	case "sql":
		err = cmdSQL(ctx, os.Args[2:])
	case "explain":
		err = cmdExplain(os.Args[2:])
	case "dbt":
		err = cmdDbt(ctx, os.Args[2:])
	case "size":
		err = cmdSize(os.Args[2:])
	case "scan":
		err = cmdScan(ctx, os.Args[2:])
	case "render":
		out, rerr := spike.RenderOne(os.Args[2], os.Args[3], len(os.Args) > 4)
		fmt.Println(out)
		err = rerr
	case "tpl":
		out, rerr := spike.RenderString(os.Args[2])
		fmt.Println(out)
		err = rerr
	case "corpus":
		err = cmdCorpus(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "scanspike:", err)
	os.Exit(1)
}

func writeJSON(dir, name string, v any) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), append(b, '\n'), 0o644)
}

var skipDirs = map[string]bool{".git": true, "node_modules": true, "dbt_packages": true, "target": true, "dist": true, "build": true, "vendor": true, ".venv": true, "venv": true, "__pycache__": true, ".next": true}

// listFiles lists the files under root with one of the extensions, sorted.
func listFiles(root string, exts ...string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		for _, e := range exts {
			if strings.HasSuffix(p, e) {
				out = append(out, p)
				break
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

var scriptExts = []string{".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts", ".py"}

func cmdTS(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ts", flag.ExitOnError)
	out := fs.String("out", "", "output folder for JSON")
	workers := fs.Int("workers", 8, "workers")
	_ = fs.Parse(args)
	for _, root := range fs.Args() {
		files, err := listFiles(root, scriptExts...)
		if err != nil {
			return err
		}
		st, err := (&spike.TSProbe{Workers: *workers}).Run(ctx, files)
		if err != nil {
			return err
		}
		name := filepath.Base(root)
		for _, l := range st.Langs {
			fmt.Printf("%-28s %-10s files=%-5d bytes=%-9d load=%-10s p50=%-9s p95=%-9s files/s=%-7.0f MB/s=%-5.1f err=%d (%.1f%%) same=%v/%v allocs/file=%.0f B/file=%.0f\n",
				name, l.Lang, l.Files, l.Bytes, l.GrammarLoad, l.Parse.P50Human, l.Parse.P95Human, l.FilesPerSec, l.MBPerSec,
				l.ErrorFiles, 100*float64(l.ErrorFiles)/float64(l.Files), l.Deterministic, l.ParallelSame, l.AllocsPerFile, l.BytesPerFile)
			for _, e := range l.ErrorExamples {
				fmt.Println("   ERROR in", e)
			}
			for _, e := range l.SlowFiles {
				fmt.Println("   SLOW", e)
			}
		}
		if err := writeJSON(*out, "ts-"+name+".json", st); err != nil {
			return err
		}
	}
	return nil
}

func cmdSQL(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sql", flag.ExitOnError)
	lib := fs.String("lib", os.Getenv("ARBOR_POLYGLOT_LIB"), "polyglot library")
	dialect := fs.String("dialect", "sqlite", "dialect")
	out := fs.String("out", "", "output folder for JSON")
	rounds := fs.Int("rounds", 5, "rounds")
	_ = fs.Parse(args)
	for _, root := range fs.Args() {
		stmts, err := spike.GoSQLStrings(root, *dialect)
		if err != nil {
			return err
		}
		st, err := (&spike.SQLProbe{Rounds: *rounds, Version: polyglotVersion}).Run(ctx, *lib, stmts)
		if err != nil {
			return err
		}
		printSQL(filepath.Base(root), st)
		if err := writeJSON(*out, "sql-"+filepath.Base(root)+"-"+*dialect+".json", st); err != nil {
			return err
		}
	}
	return nil
}

func printSQL(name string, st *spike.SQLStats) {
	defer func() {
		fmt.Printf("   parse+decode p50=%s p95=%s avg ast bytes=%.0f; slowest analyze: %v\n", st.ParseDecode.P50Human, st.ParseDecode.P95Human, st.ASTBytes, st.Slowest)
	}()
	fmt.Printf("%s lib=%s v%s load=%s stmts=%d parse_ok=%d analyze_ok=%d/%d parse p50=%s p95=%s analyze p50=%s p95=%s avgbytes=%.0f\n",
		name, filepath.Base(st.Lib), st.Version, st.LoadTime, st.Stmts, st.ParseOK, st.AnalyzeOK, st.Queries,
		st.Parse.P50Human, st.Parse.P95Human, st.Analyze.P50Human, st.Analyze.P95Human, st.AvgBytes)
	for _, f := range spike.TopFailures(st.ParseFail, 6) {
		fmt.Println("   parse fail:", f)
	}
	for _, f := range spike.TopFailures(st.AnalyzeFail, 6) {
		fmt.Println("   analyze fail:", f)
	}
}

func cmdDbt(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("dbt", flag.ExitOnError)
	lib := fs.String("lib", os.Getenv("ARBOR_POLYGLOT_LIB"), "polyglot library")
	dialect := fs.String("dialect", "snowflake", "dialect")
	manifest := fs.String("manifest", "", "manifest.json")
	out := fs.String("out", "", "output folder for JSON")
	workers := fs.Int("workers", 1, "workers")
	_ = fs.Parse(args)
	for _, project := range fs.Args() {
		for _, pk := range []bool{false, true} {
			p := &spike.DbtProbe{Lib: *lib, Dialect: *dialect, Manifest: *manifest, Version: polyglotVersion, Workers: *workers}
			st, err := p.Run(ctx, project, pk)
			if err != nil {
				return err
			}
			fmt.Printf("%s packages=%v models=%d rendered=%d (%.1f%%) needs_db_static=%d needs_db_hit=%d macros=%d/%d bad, names=%d render p50=%s p95=%s wall=%s edges ok=%d/%d refs=%d sources=%d\n",
				st.Project, pk, st.Models, st.Rendered, 100*float64(st.Rendered)/float64(max(st.Models, 1)), st.NeedsDB, st.NeedsDBHit,
				st.MacroFiles-st.MacroFilesBad, st.MacroFiles, st.MacroNames, st.Render.P50Human, st.Render.P95Human, st.WallTime, st.EdgeEqual, st.EdgeChecked, st.RefEdges, st.SourceEdges)
			for _, f := range spike.TopFailures(st.Failures, 12) {
				fmt.Println("   fail:", f)
			}
			for _, f := range st.EdgeSamples {
				fmt.Println("   edge:", f)
			}
			if st.SQL != nil {
				printSQL("   analyze rendered", st.SQL)
			}
			if err := writeJSON(*out, fmt.Sprintf("dbt-%s-pkg%v.json", st.Project, pk), st); err != nil {
				return err
			}
		}
	}
	return nil
}

func cmdSize(args []string) error {
	fs := flag.NewFlagSet("size", flag.ExitOnError)
	_ = fs.Parse(args)
	for _, f := range fs.Args() {
		fi, err := os.Stat(f)
		if err != nil {
			return err
		}
		gz, err := exec.Command("sh", "-c", "gzip -9 -c "+f+" | wc -c").Output()
		if err != nil {
			return err
		}
		fmt.Printf("%-60s %10d %s", f, fi.Size(), gz)
	}
	return nil
}

func cmdCorpus(args []string) error {
	fs := flag.NewFlagSet("corpus", flag.ExitOnError)
	lang := fs.String("lang", "go", "language")
	files := fs.Int("files", 1000, "files")
	funcs := fs.Int("funcs", 4, "functions per file")
	calls := fs.Int("calls", 3, "calls per function")
	seed := fs.Int64("seed", 1, "seed")
	_ = fs.Parse(args)
	paths, err := corpus.Write(fs.Arg(0), corpus.Spec{Lang: *lang, Files: *files, FuncsPerFile: *funcs, CallsPerFunc: *calls, Seed: *seed})
	if err != nil {
		return err
	}
	fmt.Println(len(paths), "files")
	return nil
}
