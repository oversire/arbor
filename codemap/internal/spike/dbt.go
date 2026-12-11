package spike

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nikolalohinski/gonja/v2"
	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
	"github.com/sirupsen/logrus"
	"go.yaml.in/yaml/v3"
)

// ErrNoProject means that the folder has no dbt_project.yml.
var ErrNoProject = errors.New("no dbt_project.yml")

// errNeedsDB is raised by a stub that needs a database.
var errNeedsDB = errors.New("needs a database")

// DbtProbe renders the models of a dbt project with gonja and the stubs.
type DbtProbe struct {
	// Lib is the polyglot library. An empty value skips the analyze step.
	Lib     string
	Dialect string
	// Manifest is the path of target/manifest.json. An empty value skips the edge check.
	Manifest string
	Version  string
	Workers  int
	// Only limits the run to these model paths (absolute or relative to the project).
	Only []string
}

// DbtStats is the result of one render run.
type DbtStats struct {
	Project       string         `json:"project"`
	Packages      bool           `json:"packages"`
	Models        int            `json:"models"`
	Rendered      int            `json:"rendered"`
	NeedsDB       int            `json:"needs_db_static"`
	NeedsDBHit    int            `json:"needs_db_at_render"`
	MacroFiles    int            `json:"macros_total"`
	MacroFilesBad int            `json:"macros_unparsed"`
	MacroNames    int            `json:"macro_names"`
	BadMacros     []string       `json:"macros_unparsed_causes,omitempty"`
	Render        Dist           `json:"render"`
	WallTime      string         `json:"wall_time"`
	MacroLoad     string         `json:"macro_load"`
	Failures      map[string]int `json:"failures"`
	FailSamples   []string       `json:"fail_samples,omitempty"`
	EdgeChecked   int            `json:"edge_checked"`
	EdgeEqual     int            `json:"edge_equal"`
	EdgeSamples   []string       `json:"edge_diff_samples,omitempty"`
	RefEdges      int            `json:"ref_edges"`
	SourceEdges   int            `json:"source_edges"`
	SQL           *SQLStats      `json:"sql,omitempty"`
	Statements    []Stmt         `json:"-"`
}

var (
	macroDef    = regexp.MustCompile(`\{%-?\s*macro\s+([A-Za-z0-9_]+)\s*\(`)
	dispatchRe  = regexp.MustCompile(`adapter\.dispatch\(\s*['"]([A-Za-z0-9_]+)['"]\s*(?:,\s*[^)]*)?\)\s*\(`)
	configGet   = regexp.MustCompile(`\bconfig\.(get|require|set)\(`)
	needsDBRe   = regexp.MustCompile(`\b(run_query|statement)\s*\(|\{%-?\s*call\s+statement|\badapter\.(\w+)`)
	causeNum    = regexp.MustCompile(`\d+`)
	causeQuoted = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

// recorder keeps what one render calls.
type recorder struct {
	refs, sources []string
	needsDB       bool
}

type macroLib struct {
	byName  map[string]bool   // macro names, packages first, then the project
	bodies  map[string]string // macro name -> its text
	pkgs    []string          // package namespaces
	callRe  *regexp.Regexp    // finds a call of any known macro
	total   int
	bad     int
	badList []string
}

// Run renders each model of project. With packages, the macros of dbt_packages are loaded.
func (p *DbtProbe) Run(ctx context.Context, project string, packages bool) (*DbtStats, error) {
	if _, err := os.Stat(filepath.Join(project, "dbt_project.yml")); err != nil {
		return nil, fmt.Errorf("%w in %s", ErrNoProject, project)
	}
	gonja.SetLoggerOutput(io.Discard)
	logrus.SetLevel(logrus.PanicLevel)
	wall := time.Now()
	st := &DbtStats{Project: filepath.Base(project), Packages: packages, Failures: map[string]int{}}
	tm := time.Now()
	lib, err := loadMacros(project, packages)
	if err != nil {
		return nil, err
	}
	st.MacroLoad = time.Since(tm).String()
	st.MacroFiles, st.MacroFilesBad, st.MacroNames, st.BadMacros = lib.total, lib.bad, len(lib.byName), lib.badList
	models, err := listModels(project)
	if err != nil {
		return nil, err
	}
	if len(p.Only) > 0 {
		want := map[string]bool{}
		for _, o := range p.Only {
			if filepath.IsAbs(o) {
				if rel, err := filepath.Rel(project, o); err == nil {
					o = rel
				}
			}
			want[o] = true
		}
		models = slices.DeleteFunc(models, func(m string) bool { return !want[m] })
	}
	st.Models = len(models)
	manifest := p.loadManifest()
	type result struct {
		src, out string
		rec      *recorder
		err      error
		dur      time.Duration
		needsDB  bool
	}
	res := make([]result, len(models))
	workers := max(p.Workers, 1)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				src, rerr := os.ReadFile(filepath.Join(project, models[i]))
				if rerr != nil {
					res[i] = result{err: fmt.Errorf("read %s: %w", models[i], rerr), rec: &recorder{}}
					continue
				}
				r := result{src: string(src), needsDB: lib.staticNeedsDB(string(src))}
				t := time.Now()
				r.out, r.rec, r.err = lib.render(r.src)
				r.dur = time.Since(t)
				res[i] = r
			}
		})
	}
	for i := range models {
		if err := ctx.Err(); err != nil {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err //nolint:wrapcheck // spike
	}
	var times []time.Duration
	for i, m := range models {
		r := res[i]
		name := strings.TrimSuffix(filepath.Base(m), ".sql")
		times = append(times, r.dur)
		if r.needsDB {
			st.NeedsDB++
		}
		if r.rec.needsDB {
			st.NeedsDBHit++
		}
		if r.err != nil {
			st.Failures[cause(r.err)]++
			if len(st.FailSamples) < 40 {
				st.FailSamples = append(st.FailSamples, fmt.Sprintf("%s: %s", m, short(r.err.Error(), 2500)))
			}
			continue
		}
		st.Rendered++
		st.RefEdges += len(r.rec.refs)
		st.SourceEdges += len(r.rec.sources)
		st.Statements = append(st.Statements, Stmt{SQL: r.out, Dialect: p.Dialect, Src: m})
		if want, ok := manifest[name]; ok && manifest != nil {
			st.EdgeChecked++
			if d := diffEdges(r.rec, want); d == "" {
				st.EdgeEqual++
			} else if len(st.EdgeSamples) < 15 {
				st.EdgeSamples = append(st.EdgeSamples, m+": "+d)
			}
		}
	}
	st.WallTime = time.Since(wall).String()
	st.Render = NewDist(times)
	if p.Lib != "" && len(st.Statements) > 0 {
		sp := &SQLProbe{Rounds: 3, Version: p.Version}
		if st.SQL, err = sp.Run(ctx, p.Lib, st.Statements); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n]
	}
	return s
}

// cause reduces an error to a short group name. It takes the innermost error of the chain.
func cause(err error) string {
	if errors.Is(err, errNeedsDB) {
		return "needs a database (run_query, adapter, statement)"
	}
	inner := err
	for {
		next := errors.Unwrap(inner)
		if next == nil {
			break
		}
		inner = next
	}
	s := short(inner.Error(), 400)
	if s == "" {
		s = short(err.Error(), 2000)
		s = s[max(0, len(s)-110):]
	}
	if strings.HasPrefix(s, "failed to parse template") || strings.Contains(s, "failed to parse template") {
		if i := strings.LastIndex(s, "expected"); i >= 0 {
			s = "parse: " + s[i:]
		} else if i := strings.LastIndex(s, "Unknown"); i >= 0 {
			s = "parse: " + s[i:]
		}
	}
	s = causeQuoted.ReplaceAllString(s, "'X'")
	s = causeNum.ReplaceAllString(s, "N")
	return short(s, 140)
}

func listModels(project string) ([]string, error) {
	var out []string
	root := filepath.Join(project, "models")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".sql") {
			rel, _ := filepath.Rel(project, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk models: %w", err)
	}
	sort.Strings(out)
	return out, nil
}

var endMacro = regexp.MustCompile(`\{%-?\s*endmacro\s*-?%\}`)

// loadMacros reads the macros of dbt_packages (with packages) and of the project. A package macro gets the name
// <package>__<name>, so that two packages can define the same name. Each macro is parsed alone: one that gonja
// cannot parse stays out and its cause is kept.
func loadMacros(project string, packages bool) (*macroLib, error) {
	lib := &macroLib{byName: map[string]bool{}, bodies: map[string]string{}}
	type src struct{ file, text string }
	var order []string // package names; "" is the project
	roots := map[string]string{"": filepath.Join(project, "macros")}
	if packages {
		entries, _ := os.ReadDir(filepath.Join(project, "dbt_packages"))
		for _, e := range entries {
			if e.IsDir() {
				order = append(order, e.Name())
				roots[e.Name()] = filepath.Join(project, "dbt_packages", e.Name(), "macros")
				lib.pkgs = append(lib.pkgs, e.Name())
			}
		}
	}
	order = append(order, "")
	for _, pkg := range order {
		var files []src
		err := filepath.WalkDir(roots[pkg], func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".sql") {
				return nil //nolint:nilerr // a missing folder is fine
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(roots[pkg], p)
			files = append(files, src{rel, rewrite(string(raw), lib.pkgs)})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk macros: %w", err)
		}
		if pkg != "" {
			files = prefixPackage(pkg, files, func(f src) string { return f.text }, func(f src, t string) src { return src{f.file, t} })
		}
		for _, f := range files {
			lib.addMacros(pkg, f.file, f.text)
		}
	}
	names := make([]string, 0, len(lib.byName))
	for n := range lib.byName {
		names = append(names, regexp.QuoteMeta(n))
	}
	sort.Strings(names)
	lib.callRe = regexp.MustCompile(`\b(` + strings.Join(names, "|") + `)\s*\(`)
	return lib, nil
}

// prefixPackage renames the macros of one package to <package>__<name> in all its files.
func prefixPackage[T any](pkg string, files []T, text func(T) string, with func(T, string) T) []T {
	var names []string
	for _, f := range files {
		for _, m := range macroDef.FindAllStringSubmatch(text(f), -1) {
			names = append(names, regexp.QuoteMeta(m[1]))
		}
	}
	if len(names) == 0 {
		return files
	}
	re := regexp.MustCompile(`\b(` + strings.Join(names, "|") + `)\s*\(`)
	out := make([]T, len(files))
	for i, f := range files {
		out[i] = with(f, re.ReplaceAllString(text(f), pkg+"__$1("))
	}
	return out
}

// addMacros parses each macro of a file alone and keeps the ones that gonja accepts.
func (l *macroLib) addMacros(pkg, file, text string) {
	for _, m := range macroDef.FindAllStringSubmatchIndex(text, -1) {
		end := len(text)
		if e := endMacro.FindStringIndex(text[m[0]:]); e != nil {
			end = m[0] + e[1]
		}
		name, body := text[m[2]:m[3]], text[m[0]:end]
		l.total++
		if _, err := parseOnly(body); err != nil {
			l.bad++
			l.badList = append(l.badList, fmt.Sprintf("%s/%s %s: %s", pkg, file, name, cause(err)))
			continue
		}
		l.byName[name] = true
		l.bodies[name] = body
	}
}

func mapKeys[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

var (
	trailingComma = regexp.MustCompile(`,(\s*)\)`)
	dbtCoreEmpty  = regexp.MustCompile(`\bdbt\.(\w+)\(\s*\)`)
	dbtCore       = regexp.MustCompile(`\bdbt\.(\w+)\(`)
)

// rewrite changes the dbt idioms that gonja cannot run: dispatch, config.get, the namespace of a package,
// the macros of dbt itself, and a trailing comma in a call.
func rewrite(s string, pkgs []string) string {
	s = dispatchRe.ReplaceAllString(s, "default__$1(")
	s = configGet.ReplaceAllString(s, "config_$1(")
	if len(pkgs) > 0 {
		s = regexp.MustCompile(`\b(`+strings.Join(pkgs, "|")+`)\.(\w+)\s*\(`).ReplaceAllString(s, "${1}__$2(")
	}
	s = dbtCoreEmpty.ReplaceAllString(s, "dbtcore('$1')")
	s = dbtCore.ReplaceAllString(s, "dbtcore('$1', ")
	return trailingComma.ReplaceAllString(s, "$1)")
}

func parseOnly(src string) (*exec.Template, error) {
	env := baseEnv(&recorder{})
	loader := loaders.MustNewMemoryLoader(map[string]string{"/t.sql": src})
	return exec.NewTemplate("/t.sql", gonja.DefaultConfig, loader, env)
}

func (l *macroLib) staticNeedsDB(src string) bool {
	if needsDBRe.MatchString(stripDispatch(src)) {
		return true
	}
	for _, n := range l.closure(src) {
		if needsDBRe.MatchString(stripDispatch(l.bodies[n])) {
			return true
		}
	}
	return false
}

func stripDispatch(s string) string { return strings.ReplaceAll(s, "adapter.dispatch", "dispatch") }

// closure lists the macros that src calls and, in turn, the macros that these call.
func (l *macroLib) closure(src string) []string {
	seen := map[string]bool{}
	var walk func(text string)
	walk = func(text string) {
		for _, m := range l.callRe.FindAllStringSubmatch(text, -1) {
			if n := m[1]; !seen[n] {
				seen[n] = true
				walk(l.bodies[n])
			}
		}
	}
	walk(src)
	return slices.Sorted(mapKeys(seen))
}

// render renders one model. The macros that it needs go in front of its text, so that they see each other.
func (l *macroLib) render(src string) (string, *recorder, error) {
	rec := &recorder{}
	src = rewrite(src, l.pkgs)
	var full strings.Builder
	for _, n := range l.closure(src) {
		full.WriteString(l.bodies[n])
		full.WriteString("\n")
	}
	full.WriteString(src)
	loader, err := loaders.NewMemoryLoader(map[string]string{"/model.sql": full.String()})
	if err != nil {
		return "", rec, fmt.Errorf("loader: %w", err)
	}
	tpl, err := exec.NewTemplate("/model.sql", gonja.DefaultConfig, loader, baseEnv(rec))
	if err != nil {
		return "", rec, fmt.Errorf("parse: %w", err)
	}
	out, err := tpl.ExecuteToString(nil)
	if err != nil {
		return "", rec, fmt.Errorf("render: %w", err)
	}
	if rec.needsDB {
		return out, rec, errNeedsDB
	}
	return out, rec, nil
}

type relation struct{ Database, Schema, Identifier string }

func (r relation) String() string { return r.Database + "." + r.Schema + "." + r.Identifier }

// baseEnv builds the environment with the stubs of one recorder.
func baseEnv(rec *recorder) *exec.Environment {
	ctx := exec.EmptyContext().Update(builtins.GlobalFunctions).Update(builtins.GlobalVariables)
	strArg := func(a *exec.VarArgs, i int) string {
		if i < len(a.Args) {
			return a.Args[i].String()
		}
		return ""
	}
	needsDB := func(*exec.Evaluator, *exec.VarArgs) *exec.Value {
		rec.needsDB = true
		return exec.AsValue(errNeedsDB)
	}
	stubs := map[string]any{
		"ref": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			name := strArg(a, len(a.Args)-1)
			if len(a.Args) == 0 {
				return exec.AsValue(errors.New("ref needs a name"))
			}
			rec.refs = append(rec.refs, name)
			return exec.AsValue("analytics." + name)
		},
		"source": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if len(a.Args) < 2 {
				return exec.AsValue(errors.New("source needs two names"))
			}
			rec.sources = append(rec.sources, strArg(a, 0)+"."+strArg(a, 1))
			return exec.AsValue("raw_" + strArg(a, 0) + "." + strArg(a, 1))
		},
		"config": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") },
		"config_get": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			return a.GetKeywordArgument("default", valueOr(a, 1))
		},
		"config_require": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") },
		"config_set":     func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") },
		"var": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if len(a.Args) > 1 {
				return a.Args[1]
			}
			return exec.AsValue("var_" + strArg(a, 0))
		},
		"env_var": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if len(a.Args) > 1 {
				return a.Args[1]
			}
			return exec.AsValue("")
		},
		"is_incremental": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue(false) },
		"this":           relation{"db", "analytics", "this_model"},
		"target":         map[string]any{"name": "prod", "type": "snowflake", "schema": "analytics", "database": "db", "threads": 4},
		"execute":        false,
		"run_query":      needsDB,
		"statement":      needsDB,
		"adapter": map[string]any{
			"get_columns_in_relation": needsDB, "get_relation": needsDB, "dispatch": needsDB,
			"get_missing_columns": needsDB, "quote": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value { return a.First() },
		},
		"return": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value { return a.First() },
		"dbtcore": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var parts []string
			for _, v := range a.Args[1:] {
				parts = append(parts, v.String())
			}
			return exec.AsValue(strArg(a, 0) + "(" + strings.Join(parts, ", ") + ")")
		},
		"fromyaml": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var v any
			if err := yaml.Unmarshal([]byte(strArg(a, 0)), &v); err != nil {
				return exec.AsValue(err)
			}
			return exec.AsValue(v)
		},
		"fromjson": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var v any
			if err := json.Unmarshal([]byte(strArg(a, 0)), &v); err != nil {
				return exec.AsValue(err)
			}
			return exec.AsValue(v)
		},
		"tojson": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			b, err := json.Marshal(a.First().Interface())
			if err != nil {
				return exec.AsValue(err)
			}
			return exec.AsValue(string(b))
		},
		"zip": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value { return exec.AsValue([]any{}) },
		"log": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") },
		"exceptions": map[string]any{
			"raise_compiler_error": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
				return exec.AsValue(fmt.Errorf("compiler error: %s", strArg(a, 0)))
			},
			"warn": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") },
		},
		"model":              map[string]any{"name": "this_model", "config": map[string]any{}},
		"invocation_id":      "00000000",
		"run_started_at":     "2026-01-01 00:00:00",
		"api":                map[string]any{"Relation": map[string]any{}},
		"flags":              map[string]any{"FULL_REFRESH": false},
		"dbt_version":        "1.12.4",
		"project_name":       "project",
		"schema":             "analytics",
		"database":           "db",
		"graph":              map[string]any{"nodes": map[string]any{}},
		"selected_resources": []any{},
	}
	dbtNS := map[string]any{}
	for _, n := range []string{"hash", "concat", "type_string", "type_int", "type_bigint", "type_float", "type_numeric", "type_timestamp", "type_boolean",
		"string_literal", "safe_cast", "cast_bool_to_text", "split_part", "length", "replace", "right", "position", "listagg", "date_trunc", "dateadd", "datediff"} {
		dbtNS[n] = func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var parts []string
			for _, v := range a.Args {
				parts = append(parts, v.String())
			}
			return exec.AsValue(n + "(" + strings.Join(parts, ", ") + ")")
		}
	}
	stubs["dbt"] = dbtNS
	ctx.Update(exec.NewContext(stubs))
	filters := exec.NewFilterSet(map[string]exec.FilterFunction{})
	filters.Update(builtins.Filters)
	for _, n := range []string{"as_bool", "as_native", "as_number", "as_text"} {
		_ = filters.Register(n, func(_ *exec.Evaluator, in *exec.Value, _ *exec.VarArgs) *exec.Value { return in }) //nolint:errcheck // names are new
	}
	return &exec.Environment{Context: ctx, Filters: filters, Tests: builtins.Tests, ControlStructures: builtins.ControlStructures, Methods: builtins.Methods}
}

func valueOr(a *exec.VarArgs, i int) any {
	if i < len(a.Args) {
		return a.Args[i]
	}
	return ""
}

// manifestEdges is the depends_on of one model: the model names and the "source.table" names.
type manifestEdges struct{ refs, sources []string }

func (p *DbtProbe) loadManifest() map[string]manifestEdges {
	if p.Manifest == "" {
		return nil
	}
	raw, err := os.ReadFile(p.Manifest)
	if err != nil {
		return nil
	}
	var m struct {
		Nodes map[string]struct {
			ResourceType string `json:"resource_type"`
			Name         string `json:"name"`
			DependsOn    struct {
				Nodes []string `json:"nodes"`
			} `json:"depends_on"`
		} `json:"nodes"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := map[string]manifestEdges{}
	for _, n := range m.Nodes {
		if n.ResourceType != "model" {
			continue
		}
		var e manifestEdges
		for _, d := range n.DependsOn.Nodes {
			parts := strings.Split(d, ".")
			switch parts[0] {
			case "model", "seed", "snapshot":
				e.refs = append(e.refs, parts[len(parts)-1])
			case "source":
				if len(parts) >= 4 {
					e.sources = append(e.sources, parts[len(parts)-2]+"."+parts[len(parts)-1])
				}
			}
		}
		out[n.Name] = e
	}
	return out
}

func dedupSorted(s []string) []string {
	s = slices.Clone(s)
	sort.Strings(s)
	return slices.Compact(s)
}

func diffEdges(rec *recorder, want manifestEdges) string {
	gr, wr := dedupSorted(rec.refs), dedupSorted(want.refs)
	gs, ws := dedupSorted(rec.sources), dedupSorted(want.sources)
	var parts []string
	if !slices.Equal(gr, wr) {
		parts = append(parts, fmt.Sprintf("refs got %v want %v", gr, wr))
	}
	if !slices.Equal(gs, ws) {
		parts = append(parts, fmt.Sprintf("sources got %v want %v", gs, ws))
	}
	return short(strings.Join(parts, "; "), 300)
}

// RenderOne renders one model of a project and gives the text or the error. It is for debugging.
func RenderOne(project, model string, packages bool) (string, error) {
	lib, err := loadMacros(project, packages)
	if err != nil {
		return "", err
	}
	src, err := os.ReadFile(filepath.Join(project, model))
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	out, _, err := lib.render(string(src))
	return out, err
}

// RenderString renders a template text with the stubs. It is for debugging.
func RenderString(src string) (string, error) {
	out, _, err := (&macroLib{byName: map[string]bool{}, bodies: map[string]string{}, callRe: regexp.MustCompile(`$^`)}).render(src)
	return out, err
}
