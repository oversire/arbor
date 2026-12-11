package dbt

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/config"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
	"go.yaml.in/yaml/v3"
)

// macroFormat is the version of the macroSet layout and of its rules. A change increases it.
const macroFormat = 1

// macroSet holds the macros that gonja parses, by name. A package macro has the name <package>__<name>.
// Bad holds the names of the macros that do not parse. It is gob data for the disk cache.
type macroSet struct {
	Format   int
	Packages []string
	Bodies   map[string]string
	Bad      []string
}

// renderEnv is the input of one render.
type renderEnv struct {
	adapter, model, project string
	vars                    map[string]string
}

// rendered is the result of one render. refs and sources are the names that the stubs saw. stubbed holds the
// unknown names that got a stub.
type rendered struct {
	sql           string
	refs, sources []string
	config        map[string]string
	stubbed       []string
	needsDB       bool
}

// relation is the value of this: it prints as the model name.
type relation struct{ Database, Schema, Identifier, Name, Table string }

func (r relation) String() string { return r.Identifier }

var (
	macroDef      = regexp.MustCompile(`\{%-?\s*macro\s+([A-Za-z_]\w*)\s*\(`)
	endMacro      = regexp.MustCompile(`\{%-?\s*endmacro\s*-?%\}`)
	dispatchCall  = regexp.MustCompile(`adapter\.dispatch\(\s*['"]([A-Za-z_]\w*)['"]\s*(?:,\s*[^)]*)?\)\s*\(`)
	configMethod  = regexp.MustCompile(`\bconfig\.(get|require|set)\(`)
	dbtCoreEmpty  = regexp.MustCompile(`\bdbt\.(\w+)\(\s*\)`)
	dbtCore       = regexp.MustCompile(`\bdbt\.(\w+)\(`)
	trailingComma = regexp.MustCompile(`,(\s*)\)`)
	callName      = regexp.MustCompile(`([A-Za-z_]\w*)\s*\(`)
	jinjaTag      = regexp.MustCompile(`(?s)\{\{.*?\}\}|\{%.*?%\}`)
	setName       = regexp.MustCompile(`\{%-?\s*set\s+([A-Za-z_]\w*)`)
	adapterAttr   = regexp.MustCompile(`\badapter\.(\w+)`)
	refCall       = regexp.MustCompile(`\bref\(\s*['"]([^'"]+)['"]\s*(?:,\s*['"]([^'"]+)['"]\s*)?(?:,\s*\w+\s*=[^)]*)?\)`)
	sourceCall    = regexp.MustCompile(`\bsource\(\s*['"]([^'"]+)['"]\s*,\s*['"]([^'"]+)['"]\s*\)`)
	needsDBRe     = regexp.MustCompile(`\b(run_query|statement)\s*\(|\{%-?\s*call\s+statement|\badapter\.(\w+)`)
)

// jinjaWords are the words before "(" that are not calls.
var jinjaWords = map[string]bool{ //nolint:gochecknoglobals // a fixed set of words
	"if": true, "elif": true, "in": true, "and": true, "or": true, "not": true, "is": true, "for": true,
	"macro": true, "call": true, "caller": true, "set": true, "return": true, "super": true, "loop": true,
	"filter": true, "with": true, "else": true,
}

// ErrNeedsDB means that a stub of run_query, statement or adapter.* ran. The model needs a database.
var ErrNeedsDB = errors.New("dbt: needs a database")

// has tells whether the set holds a macro.
func (m *macroSet) has(name string) bool {
	_, ok := m.Bodies[name]
	return ok
}

// calls gives the names of the known macros that text calls, sorted, with no repeats.
func (m *macroSet) calls(text string) []string {
	var out []string
	for _, name := range calledNames(text) {
		if m.has(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// closure gives the macros that src calls and, in turn, the macros that these call, sorted.
func (m *macroSet) closure(src string) []string {
	seen := map[string]bool{}
	todo := []string{src}
	for len(todo) > 0 {
		text := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, n := range m.calls(text) {
			if !seen[n] {
				seen[n] = true
				todo = append(todo, m.Bodies[n])
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// render renders a model with the stubs. It puts the closure of the called macros in front of the model text.
// Errors: ErrNeedsDB, or a gonja parse or render error.
func (m *macroSet) render(src string, env renderEnv) (rendered, error) {
	src = rewrite(src, m.Packages, env.adapter, m.has)
	var full strings.Builder
	for _, n := range m.closure(src) {
		full.WriteString(m.Bodies[n])
		full.WriteString("\n")
	}
	full.WriteString(src)
	text := full.String()
	out := rendered{config: map[string]string{}}
	stubs := baseStubs(&out, env, text)
	known := map[string]bool{}
	for _, mt := range macroDef.FindAllStringSubmatch(text, -1) {
		known[mt[1]] = true
	}
	for _, mt := range setName.FindAllStringSubmatch(text, -1) {
		known[mt[1]] = true
	}
	for _, tag := range jinjaTag.FindAllString(text, -1) {
		for _, n := range calledNames(tag) {
			if _, ok := stubs[n]; ok || known[n] || jinjaWords[n] || builtins.GlobalFunctions.Has(n) {
				continue
			}
			known[n] = true
			out.stubbed = append(out.stubbed, n)
			stubs[n] = func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") }
		}
	}
	slices.Sort(out.stubbed)
	sql, err := execute(text, stubs)
	switch {
	case out.needsDB:
		return out, ErrNeedsDB
	case err != nil:
		return out, err
	}
	out.sql = sql
	return out, nil
}

// execute parses and renders text in a new environment with the stubs.
func execute(text string, stubs map[string]any) (string, error) {
	ctx := exec.EmptyContext().Update(builtins.GlobalFunctions).Update(builtins.GlobalVariables)
	ctx.Update(exec.NewContext(stubs))
	tpl, err := parse(text, ctx)
	if err != nil {
		return "", err
	}
	s, err := tpl.ExecuteToString(nil)
	if err != nil {
		return "", fmt.Errorf("render: %w", err)
	}
	return s, nil
}

// parse parses text in an environment with the dbt filters.
func parse(text string, ctx *exec.Context) (*exec.Template, error) {
	filters := exec.NewFilterSet(map[string]exec.FilterFunction{})
	filters.Update(builtins.Filters)
	same := func(_ *exec.Evaluator, in *exec.Value, _ *exec.VarArgs) *exec.Value { return in }
	for _, n := range []string{"as_bool", "as_native", "as_number", "as_text"} {
		if !filters.Exists(n) {
			_ = filters.Register(n, same) //nolint:errcheck // the name is new: Exists is false
		}
	}
	env := &exec.Environment{
		Context: ctx, Filters: filters, Tests: builtins.Tests, ControlStructures: builtins.ControlStructures,
		Methods: builtins.Methods,
	}
	loader, err := loaders.NewMemoryLoader(map[string]string{"/model.sql": text})
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	tpl, err := exec.NewTemplate("/model.sql", config.New(), loader, env)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	return tpl, nil
}

// parseMacro parses one macro alone. parses counts the calls.
func parseMacro(body string, parses *atomic.Int64) error {
	parses.Add(1)
	var r rendered
	ctx := exec.EmptyContext().Update(builtins.GlobalFunctions).Update(builtins.GlobalVariables)
	ctx.Update(exec.NewContext(baseStubs(&r, renderEnv{}, body)))
	_, err := parse(body, ctx)
	return err
}

// baseStubs gives the dbt names of one render. They record into out. text is the full template, for the
// adapter.* names.
//
//nolint:gocyclo,funlen // a flat table of small stubs
func baseStubs(out *rendered, env renderEnv, text string) map[string]any {
	arg := func(a *exec.VarArgs, i int) string {
		if i < len(a.Args) {
			return a.Args[i].String()
		}
		return ""
	}
	needsDB := func(*exec.Evaluator, *exec.VarArgs) *exec.Value {
		out.needsDB = true
		return exec.AsValue(ErrNeedsDB)
	}
	empty := func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue("") }
	first := func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value { return a.First() }
	adapter := map[string]any{"quote": first}
	for _, mt := range adapterAttr.FindAllStringSubmatch(text, -1) {
		if mt[1] != "quote" {
			adapter[mt[1]] = needsDB
		}
	}
	configGet := func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
		if v, ok := out.config[arg(a, 0)]; ok {
			return exec.AsValue(v)
		}
		if len(a.Args) > 1 {
			return a.Args[1]
		}
		return a.GetKeywordArgument("default", nil)
	}
	stubs := map[string]any{
		"ref": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if len(a.Args) == 0 {
				return exec.AsValue(errors.New("ref needs a name"))
			}
			name := arg(a, len(a.Args)-1)
			out.refs = append(out.refs, name)
			return exec.AsValue(name)
		},
		"source": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if len(a.Args) < 2 {
				return exec.AsValue(errors.New("source needs two names"))
			}
			name := arg(a, 0) + "." + arg(a, 1)
			out.sources = append(out.sources, name)
			return exec.AsValue(name)
		},
		"config": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			for _, k := range []string{"materialized", "unique_key", "incremental_strategy"} {
				if v, ok := a.KwArgs[k]; ok {
					out.config[k] = v.String()
				}
			}
			return exec.AsValue("")
		},
		"config_get":     configGet,
		"config_require": configGet,
		"config_set":     empty,
		"var": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if v, ok := env.vars[arg(a, 0)]; ok {
				return exec.AsValue(v)
			}
			if len(a.Args) > 1 {
				return a.Args[1]
			}
			return exec.AsValue("var_" + arg(a, 0))
		},
		"env_var": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			if len(a.Args) > 1 {
				return a.Args[1]
			}
			return exec.AsValue("")
		},
		"is_incremental": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue(false) },
		"this":           relation{"analytics", "analytics", env.model, env.model, env.model},
		"target":         map[string]any{"name": "prod", "type": env.adapter, "schema": "analytics", "database": "analytics", "threads": 4},
		"execute":        false,
		"run_query":      needsDB,
		"statement":      needsDB,
		"adapter":        adapter,
		"return":         first,
		"dbtcore": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var parts []string
			for _, v := range a.Args[min(1, len(a.Args)):] {
				parts = append(parts, v.String())
			}
			return exec.AsValue(arg(a, 0) + "(" + strings.Join(parts, ", ") + ")")
		},
		"fromyaml": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var v any
			if err := yaml.Unmarshal([]byte(arg(a, 0)), &v); err != nil {
				return exec.AsValue(fmt.Errorf("fromyaml: %w", err))
			}
			return exec.AsValue(v)
		},
		"fromjson": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			var v any
			if err := json.Unmarshal([]byte(arg(a, 0)), &v); err != nil {
				return exec.AsValue(fmt.Errorf("fromjson: %w", err))
			}
			return exec.AsValue(v)
		},
		"tojson": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
			b, err := json.Marshal(a.First().Interface())
			if err != nil {
				return exec.AsValue(fmt.Errorf("tojson: %w", err))
			}
			return exec.AsValue(string(b))
		},
		"zip": func(*exec.Evaluator, *exec.VarArgs) *exec.Value { return exec.AsValue([]any{}) },
		"log": empty,
		"exceptions": map[string]any{
			"raise_compiler_error": func(_ *exec.Evaluator, a *exec.VarArgs) *exec.Value {
				return exec.AsValue(fmt.Errorf("compiler error: %s", arg(a, 0)))
			},
			"warn": empty,
		},
		"model":              map[string]any{"name": env.model, "config": map[string]any{}},
		"invocation_id":      "00000000",
		"run_started_at":     "2026-01-01 00:00:00",
		"api":                map[string]any{"Relation": map[string]any{}},
		"flags":              map[string]any{"FULL_REFRESH": false},
		"dbt_version":        "1.10.0",
		"project_name":       env.project,
		"schema":             "analytics",
		"database":           "analytics",
		"graph":              map[string]any{"nodes": map[string]any{}, "sources": map[string]any{}},
		"selected_resources": []any{},
	}
	return stubs
}

// calledNames gives the names before "(" in text that are not a method (a.b() or a filter (|f()).
func calledNames(text string) []string {
	var out []string
	for _, mt := range callName.FindAllStringSubmatchIndex(text, -1) {
		start := mt[2]
		before := strings.TrimRight(text[:start], " \t")
		if start > 0 && (text[start-1] == '.' || isWord(text[start-1])) || strings.HasSuffix(before, "|") {
			continue
		}
		out = append(out, text[mt[2]:mt[3]])
	}
	return out
}

func isWord(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// rewrite changes the dbt forms that gonja cannot run. adapter.dispatch('x', ...)( becomes <adapter>__x( when has
// knows it, else default__x(. pkg.x( becomes pkg__x(. config.get( becomes config_get(. dbt.x( becomes
// dbtcore('x', ...). A trailing comma before ")" goes away.
func rewrite(s string, pkgs []string, adapter string, has func(string) bool) string {
	s = dispatchCall.ReplaceAllStringFunc(s, func(m string) string {
		name := dispatchCall.FindStringSubmatch(m)[1]
		if adapter != "" && has(adapter+"__"+name) {
			return adapter + "__" + name + "("
		}
		return "default__" + name + "("
	})
	s = configMethod.ReplaceAllString(s, "config_$1(")
	if len(pkgs) > 0 {
		quoted := make([]string, len(pkgs))
		for i, p := range pkgs {
			quoted[i] = regexp.QuoteMeta(p)
		}
		s = regexp.MustCompile(`\b(`+strings.Join(quoted, "|")+`)\.(\w+)\s*\(`).ReplaceAllString(s, "${1}__$2(")
	}
	s = dbtCoreEmpty.ReplaceAllString(s, "dbtcore('$1')")
	s = dbtCore.ReplaceAllString(s, "dbtcore('$1', ")
	return trailingComma.ReplaceAllString(s, "$1)")
}

// regexEdges finds ref('m'), ref('pkg', 'm'), ref('m', v=N) and source('s', 't') in src, in order, with repeats.
func regexEdges(src string) (refs, sources []string) {
	for _, m := range refCall.FindAllStringSubmatch(src, -1) {
		refs = append(refs, cmp.Or(m[2], m[1]))
	}
	for _, m := range sourceCall.FindAllStringSubmatch(src, -1) {
		sources = append(sources, m[1]+"."+m[2])
	}
	return refs, sources
}

// needsDBStatic tells whether src names run_query, statement or adapter.* (not adapter.dispatch).
func needsDBStatic(src string) bool {
	return needsDBRe.MatchString(strings.ReplaceAll(src, "adapter.dispatch", "dispatch"))
}

// macroBlock is one {% macro %} of a file: its name, its text and its lines.
type macroBlock struct {
	name, body string
	start, end int
	header     string
}

// macroBlocks finds the macros of a file. A body ends at the first endmacro. A materialization or test block is
// not a macro.
func macroBlocks(text string) []macroBlock {
	var out []macroBlock
	for _, m := range macroDef.FindAllStringSubmatchIndex(text, -1) {
		end := len(text)
		if e := endMacro.FindStringIndex(text[m[0]:]); e != nil {
			end = m[0] + e[1]
		}
		header := text[m[0]:end]
		if i := strings.Index(header, "%}"); i >= 0 {
			header = header[:i]
		}
		header = strings.Join(strings.Fields(strings.TrimLeft(header, "{%-")), " ")
		start := 1 + strings.Count(text[:m[0]], "\n")
		out = append(out, macroBlock{
			name: text[m[2]:m[3]], body: text[m[0]:end], header: header,
			start: start, end: start + strings.Count(text[m[0]:end], "\n"),
		})
	}
	return out
}
