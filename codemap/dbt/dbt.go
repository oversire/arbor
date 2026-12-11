// Package dbt is the front end for dbt projects. A project is a folder with a dbt_project.yml.
//
// Models, sources, exposures, macros and seeds are symbols. ref, source and macro calls are edges. The front end
// renders each model with gonja and stubs for the dbt functions, and gives the SQL to the query analyzer. It never
// runs dbt and never reads the SQL in target/. The macros of the packages come from dbt_packages/ of the worktree.
package dbt

import (
	"bytes"
	"cmp"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/oversire/arbor/codemap"
)

// Version is the version of the output of the front end. A change of the output increases it.
const Version = 1

// ErrProfiles means that profiles.yml gives no adapter type for the profile. It never holds a value of the file.
var ErrProfiles = errors.New("dbt: profiles.yml gives no adapter type")

// Options configures a Frontend. A nil Cache means no disk cache. An empty profiles folder is not read.
type Options struct {
	Cache           *codemap.DiskCache
	EnvProfilesDir  string // DBT_PROFILES_DIR
	HomeProfilesDir string // $HOME/.dbt
}

// Frontend indexes dbt projects. It is safe for calls from many goroutines.
type Frontend struct {
	o         Options
	log       *slog.Logger
	mu        sync.Mutex
	projects  *lru // *project by the key of the root and its files
	macroSets *lru // *macroLoad by macroKey

	parses  atomic.Int64 // gonja parses of a single macro, for the tests
	renders atomic.Int64 // model renders, for the tests
}

// project is one dbt project root and what the front end knows of it.
type project struct {
	root, name, profile, packagesDir, targetDir string
	modelPaths, macroPaths, seedPaths           []string
	vars                                        map[string]string
	mats                                        matTree
	models, sources                             map[string]string // name to symbol ID
	dialect, dialectFrom, key, macroKey         string

	adapter    string            // the adapter type, "" when it is not known
	parseErr   string            // the cause when dbt_project.yml does not parse
	macroFiles map[string]string // project macro name to its file
	ownMacros  []codemap.TreeFile
	packages   []pkg
}

// pkg is one package in the packages folder: its namespace and its macro files (outside the tree).
type pkg struct {
	name  string
	files []codemap.TreeFile
}

// macroLoad is one load of a macro set. done closes when set and err are ready.
type macroLoad struct {
	done chan struct{}
	set  *macroSet
	err  error
}

// lru is a small LRU map. The caller holds the lock of the Frontend.
type lru struct {
	limit int
	order *list.List
	items map[string]*list.Element
}

type lruEntry struct {
	key string
	val any
}

// edgeSet collects the calls of one symbol by target and kind.
type edgeSet struct {
	from  string
	calls map[[2]string]*codemap.Call
}

const (
	projectFile  = "dbt_project.yml"
	unitProject  = "project"
	unitModel    = "model"
	unitSchema   = "schema"
	unitMacro    = "macro"
	unitSeed     = "seed"
	maxCause     = 200
	maxDetail    = 160
	maxSignature = 300
	lruProjects  = 4
	lruMacroSets = 4
)

var (
	configCall = regexp.MustCompile(`\bconfig\s*\(`)
	matArg     = regexp.MustCompile(`\bmaterialized\s*=\s*['"](\w+)['"]`)
	incrOpen   = regexp.MustCompile(`\{%-?\s*if\s+is_incremental\(\s*\)\s*-?%\}`)
	ifTag      = regexp.MustCompile(`\{%-?\s*(if|endif)\b[^%]*-?%\}`)
	forTag     = regexp.MustCompile(`\{%-?\s*for\s+(.+?)\s+in\s+(.+?)\s*-?%\}`)
)

// New gives a Frontend with the options.
func New(o Options) *Frontend {
	return &Frontend{
		o: o, log: slog.Default().With("source", "dbt"),
		projects: newLRU(lruProjects), macroSets: newLRU(lruMacroSets),
	}
}

func (f *Frontend) Lang() string { return "dbt" }

func (f *Frontend) Version() int { return Version }

// MakesQueries is true: each model that renders gives a Query.
func (f *Frontend) MakesQueries() bool { return true }

// Owns tells whether files hold a dbt_project.yml with no dbt_packages, dbt_modules or target folder in its path.
func (f *Frontend) Owns(files []codemap.TreeFile) bool {
	return len(candidateRoots(files)) > 0
}

// Global is true for each .sql, .yml, .yaml file and each dbt config file. A change of one of them can change the
// project key. The Part LRU then serves the units whose Key did not change.
func (f *Frontend) Global(p string) bool {
	if configNames[path.Base(p)] {
		return true
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".sql", ".yml", ".yaml":
		return true
	}
	return false
}

// Units gives one unit for each model, schema file, macro file and seed, and one unit for the other files of
// each project, with the ID of its dbt_project.yml. It reads the project again: the packages and the dialect.
func (f *Frontend) Units(ctx context.Context, t codemap.Tree, files []codemap.TreeFile) ([]codemap.Unit, error) {
	projects, byRoot, err := f.layout(ctx, t, files, true)
	if err != nil {
		return nil, err
	}
	var units []codemap.Unit
	for _, p := range projects {
		groups := map[string][]codemap.TreeFile{}
		for _, tf := range byRoot[p.root] {
			switch p.kindOf(tf.Path) {
			case "":
			case unitProject:
				id := path.Join(p.root, projectFile)
				groups[id] = append(groups[id], tf)
			default:
				groups[tf.Path] = []codemap.TreeFile{tf}
			}
		}
		for id, g := range groups {
			slices.SortFunc(g, func(a, b codemap.TreeFile) int { return strings.Compare(a.Path, b.Path) })
			u := codemap.Unit{ID: id, Key: codemap.UnitKey(append(slices.Clone(g), codemap.TreeFile{Path: "\x00project", Hash: p.key})...)}
			for _, tf := range g {
				u.Files = append(u.Files, tf.Path)
			}
			units = append(units, u)
		}
	}
	slices.SortFunc(units, func(a, b codemap.Unit) int { return strings.Compare(a.ID, b.ID) })
	return units, nil
}

// Dialect gives the dialect of the first project root, by path, and where it comes from.
func (f *Frontend) Dialect(ctx context.Context, t codemap.Tree, files []codemap.TreeFile) (string, string, error) {
	projects, _, err := f.layout(ctx, t, files, false)
	if err != nil || len(projects) == 0 {
		return "", "", err
	}
	return projects[0].dialect, projects[0].dialectFrom, nil
}

// Index indexes the units. A render error or a YAML error goes in Part.Errors. Only a tree error or ctx gives an
// error.
func (f *Frontend) Index(ctx context.Context, t codemap.Tree, files []codemap.TreeFile, units []string) (*codemap.Part, error) {
	projects, _, err := f.layout(ctx, t, files, false)
	if err != nil {
		return nil, err
	}
	part := &codemap.Part{}
	for _, id := range units {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p := ownerOf(projects, id)
		if p == nil {
			continue
		}
		switch p.kindOf(id) {
		case unitProject:
			if p.parseErr != "" {
				part.Errors = append(part.Errors, codemap.IndexError{File: id, Line: 1, Message: "parse: " + p.parseErr})
			}
		case unitModel:
			err = f.indexModel(ctx, t, p, id, part)
		case unitSchema:
			err = p.indexSchema(ctx, t, id, part)
		case unitMacro:
			err = p.indexMacros(ctx, t, id, part)
		case unitSeed:
			err = p.indexSeed(ctx, t, id, part)
		}
		if err != nil {
			return nil, err
		}
	}
	return part, nil
}

// layout finds the project roots of files and gives their projects, sorted by root, and the files of each root.
// fresh reads each project again; else the LRU serves it.
func (f *Frontend) layout(ctx context.Context, t codemap.Tree, files []codemap.TreeFile, fresh bool) ([]*project, map[string][]codemap.TreeFile, error) {
	var roots []string
	skip := map[string][]string{} // root to its packages and target folders
	for _, r := range candidateRoots(files) {
		if slices.ContainsFunc(roots, func(outer string) bool {
			return slices.ContainsFunc(skip[outer], func(d string) bool { _, ok := under(r, d); return ok })
		}) {
			continue
		}
		b, err := readTree(ctx, t, path.Join(r, projectFile))
		if err != nil {
			return nil, nil, err
		}
		pf, _ := parseProject(b) //nolint:errcheck // the defaults stand; Index reports the error
		roots = append(roots, r)
		skip[r] = []string{path.Join(r, pf.packagesDir), path.Join(r, pf.targetDir)}
	}
	byRoot := map[string][]codemap.TreeFile{}
	for _, tf := range files {
		if r := deepest(roots, tf.Path); r != "" {
			byRoot[r] = append(byRoot[r], tf)
		}
	}
	out := make([]*project, 0, len(roots))
	for _, r := range roots {
		p, err := f.project(ctx, t, byRoot[r], r, fresh)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, p)
	}
	return out, byRoot, nil
}

// project gives the project of a root. The LRU keeps it by the root and the paths and hashes of its files.
// With fresh, it reads the project again and replaces the LRU entry.
func (f *Frontend) project(ctx context.Context, t codemap.Tree, files []codemap.TreeFile, root string, fresh bool) (*project, error) {
	h := sha256.New()
	h.Write([]byte(root + "\x00"))
	for _, tf := range files {
		h.Write([]byte(tf.Path + ":" + tf.Hash + "\n"))
	}
	key := hex.EncodeToString(h.Sum(nil))
	if !fresh {
		f.mu.Lock()
		v, ok := f.projects.get(key)
		f.mu.Unlock()
		if ok {
			return v.(*project), nil
		}
	}
	p, err := f.readProject(ctx, t, files, root)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.projects.put(key, p)
	f.mu.Unlock()
	return p, nil
}

// readProject reads dbt_project.yml, the names of the models, seeds, sources and macros, the package macros and
// the dialect, and computes the keys.
func (f *Frontend) readProject(ctx context.Context, t codemap.Tree, files []codemap.TreeFile, root string) (*project, error) {
	b, err := readTree(ctx, t, path.Join(root, projectFile))
	if err != nil {
		return nil, err
	}
	pv, perr := parseProject(b)
	p := &pv
	p.root, p.models, p.sources, p.macroFiles = root, map[string]string{}, map[string]string{}, map[string]string{}
	if perr != nil {
		p.parseErr = limit(oneLine(perr.Error()), maxCause)
	}
	key := sha256.New()
	var shape []string
	for _, tf := range files {
		switch p.kindOf(tf.Path) {
		case unitModel, unitSeed:
			name := stem(tf.Path)
			if _, ok := p.models[name]; !ok {
				p.models[name] = tf.Path + "#" + name
			}
			shape = append(shape, tf.Path)
		case unitSchema:
			fmt.Fprintf(key, "%s:%s\n", tf.Path, tf.Hash)
			if err := p.readSources(ctx, t, tf.Path); err != nil {
				return nil, err
			}
		case unitMacro:
			fmt.Fprintf(key, "%s:%s\n", tf.Path, tf.Hash)
			if err := p.readMacroFile(ctx, t, tf); err != nil {
				return nil, err
			}
		case unitProject:
			if tf.Path == path.Join(root, projectFile) {
				fmt.Fprintf(key, "%s:%s\n", tf.Path, tf.Hash)
			}
		}
	}
	if err := p.readPackages(ctx, t); err != nil {
		return nil, err
	}
	p.adapter, p.dialectFrom = f.dialect(ctx, t, p)
	p.dialect = dialectOf(p.adapter)
	slices.Sort(shape)
	p.setKeys(hex.EncodeToString(key.Sum(nil)), shape)
	return p, nil
}

// readMacroFile adds a macro file of the project and the names of its macros.
func (p *project) readMacroFile(ctx context.Context, t codemap.Tree, tf codemap.TreeFile) error {
	p.ownMacros = append(p.ownMacros, tf)
	src, err := readTree(ctx, t, tf.Path)
	if err != nil {
		return err
	}
	for _, m := range macroBlocks(string(src)) {
		if _, ok := p.macroFiles[m.name]; !ok {
			p.macroFiles[m.name] = tf.Path
		}
	}
	return nil
}

// setKeys sets the key of the project and the key of its macro set.
func (p *project) setKeys(ownSum string, shape []string) {
	pkgKey := sha256.New()
	for _, pk := range p.packages {
		for _, tf := range pk.files {
			fmt.Fprintf(pkgKey, "%s:%s:%s\n", pk.name, tf.Path, tf.Hash)
		}
	}
	pkgSum := hex.EncodeToString(pkgKey.Sum(nil))
	p.key = hashOf("project", strconv.Itoa(Version), p.adapter, p.dialect, ownSum, pkgSum, strings.Join(shape, "\n"))
	macroKey := sha256.New()
	for _, tf := range p.ownMacros {
		fmt.Fprintf(macroKey, "%s:%s\n", tf.Path, tf.Hash)
	}
	p.macroKey = hashOf("macros", strconv.Itoa(macroFormat), p.adapter, hex.EncodeToString(macroKey.Sum(nil)), pkgSum)
}

// readSources adds the source tables of a schema file to p.sources. A file that does not parse adds none.
func (p *project) readSources(ctx context.Context, t codemap.Tree, file string) error {
	b, err := readTree(ctx, t, file)
	if err != nil {
		return err
	}
	sf, err := parseSchema(b)
	if err != nil {
		return nil //nolint:nilerr // indexSchema reports it
	}
	for _, s := range sf.sources {
		if _, ok := p.sources[s.name]; !ok {
			p.sources[s.name] = file + "#source:" + s.name
		}
	}
	return nil
}

// readPackages lists the macro files of each package in the packages folder, through Outside. The namespace of
// a package is the name in its dbt_project.yml, else the folder name.
func (p *project) readPackages(ctx context.Context, t codemap.Tree) error {
	out, ok := t.(codemap.Outside)
	if !ok {
		return nil
	}
	dir := path.Join(p.root, p.packagesDir)
	listed, err := out.ListOutside(ctx, dir)
	if err != nil {
		return fmt.Errorf("list %s: %w", dir, err)
	}
	byFolder := map[string][]codemap.TreeFile{}
	var folders []string
	for _, tf := range listed {
		rel, _ := under(tf.Path, dir)
		folder, _, ok := strings.Cut(rel, "/")
		if !ok {
			continue
		}
		if _, seen := byFolder[folder]; !seen {
			folders = append(folders, folder)
		}
		byFolder[folder] = append(byFolder[folder], tf)
	}
	for _, folder := range folders {
		base := path.Join(dir, folder)
		pk := pkg{name: folder}
		macroPaths := []string{"macros"}
		if b, err := out.ReadOutside(ctx, path.Join(base, projectFile)); err == nil {
			if pp, err := parseProject(b); err == nil {
				pk.name = cmp.Or(pp.name, folder)
				macroPaths = pp.macroPaths
			}
		}
		for _, tf := range byFolder[folder] {
			rel, _ := under(tf.Path, base)
			if strings.EqualFold(path.Ext(rel), ".sql") && inAny(rel, macroPaths) {
				pk.files = append(pk.files, tf)
			}
		}
		if len(pk.files) > 0 {
			p.packages = append(p.packages, pk)
		}
	}
	return nil
}

// kindOf gives the unit kind of a file of the project, or "" when the front end does not claim it.
func (p *project) kindOf(file string) string {
	rel, ok := under(file, p.root)
	if !ok || inAny(rel, []string{p.packagesDir, p.targetDir}) {
		return ""
	}
	if configNames[rel] {
		return unitProject
	}
	switch strings.ToLower(path.Ext(rel)) {
	case ".sql":
		if inAny(rel, p.modelPaths) {
			return unitModel
		}
		if inAny(rel, p.macroPaths) {
			return unitMacro
		}
	case ".yml", ".yaml":
		if inAny(rel, p.modelPaths) || inAny(rel, p.seedPaths) {
			return unitSchema
		}
	case ".csv":
		if inAny(rel, p.seedPaths) {
			return unitSeed
		}
	default:
		return ""
	}
	return unitProject
}

// packageNames gives the namespaces of the packages.
func (p *project) packageNames() []string {
	out := make([]string, len(p.packages))
	for i, pk := range p.packages {
		out[i] = pk.name
	}
	return out
}

// hasMacro tells whether the project defines a macro.
func (p *project) hasMacro(name string) bool {
	_, ok := p.macroFiles[name]
	return ok
}

// matOf gives the materialization of a model and its line: config(materialized=...) in the source, then the
// rendered config, then the models: tree of dbt_project.yml, then view.
func (p *project) matOf(file, src string, r rendered) (string, int) {
	line := 1
	if loc := configCall.FindStringIndex(src); loc != nil {
		line = lineAt(src, loc[0])
		end := len(src)
		if e := strings.Index(src[loc[1]:], "}}"); e >= 0 {
			end = loc[1] + e
		}
		if m := matArg.FindStringSubmatch(src[loc[1]:end]); m != nil {
			return m[1], line
		}
	}
	if v := r.config["materialized"]; v != "" {
		return v, line
	}
	for _, mp := range p.modelPaths {
		rel, _ := under(file, p.root)
		if in, ok := under(rel, mp); ok {
			if v, ok := p.mats.of(path.Dir(in)); ok {
				return v, 1
			}
		}
	}
	return "view", 1
}

// indexModel renders one model and adds its symbol, calls, facts, table and query.
func (f *Frontend) indexModel(ctx context.Context, t codemap.Tree, p *project, file string, part *codemap.Part) error {
	b, err := readTree(ctx, t, file)
	if err != nil {
		return err
	}
	src := string(b)
	name := stem(file)
	sym := codemap.Symbol{
		ID: file + "#" + name, Kind: "model", Name: name, File: file, Lines: [2]int{1, lineCount(src)},
		Signature: "model " + name, Hash: shortHash(b),
	}
	ms, err := f.macros(ctx, t, p)
	if err != nil {
		return err
	}
	f.renders.Add(1)
	r, rerr := ms.render(src, renderEnv{adapter: p.adapter, model: name, project: p.name, vars: p.vars})
	refs, sources := regexEdges(src)
	edges := newEdgeSet(sym.ID)
	if rerr != nil {
		part.Errors = append(part.Errors, codemap.IndexError{File: file, Line: 1, Message: "render: " + cause(rerr)})
		edges.addNames(src, p.models, refs, nil, "ref", "name")
		edges.addNames(src, p.sources, sources, nil, "source", "name")
	} else {
		conf := ""
		if len(r.stubbed) > 0 {
			conf = "name"
		}
		edges.addNames(src, p.models, r.refs, nil, "ref", "")
		edges.addNames(src, p.models, refs, r.refs, "ref", conf)
		edges.addNames(src, p.sources, r.sources, nil, "source", "")
		edges.addNames(src, p.sources, sources, r.sources, "source", conf)
		part.Queries = append(part.Queries, codemap.Query{
			Symbol: sym.ID, File: file, Line: 1, Text: strings.TrimSpace(r.sql), Dialect: p.dialect,
		})
	}
	rewritten := rewrite(src, p.packageNames(), p.adapter, p.hasMacro)
	edges.addMacros(rewritten, 1, p.macroFiles)
	mat, matLine := p.matOf(file, src, r)
	sym.Facts = append(sym.Facts, codemap.Fact{Kind: "mat", Value: mat, Line: matLine, Src: "static"})
	sym.Facts = append(sym.Facts, textFacts(src)...)
	slices.SortStableFunc(sym.Facts, func(a, b codemap.Fact) int { return a.Line - b.Line })
	part.Symbols = append(part.Symbols, sym)
	part.Calls = append(part.Calls, edges.list()...)
	part.Tables = append(part.Tables, codemap.Table{Name: name, Kind: "model", File: file, Line: 1, Symbol: sym.ID, Mat: mat})
	return nil
}

// textFacts gives the incr facts (each is_incremental block) and the jinja facts (each for tag) of a model.
func textFacts(src string) []codemap.Fact {
	var out []codemap.Fact
	for _, loc := range incrOpen.FindAllStringIndex(src, -1) {
		end, depth := len(src), 1
		for _, tag := range ifTag.FindAllStringSubmatchIndex(src[loc[1]:], -1) {
			if src[loc[1]+tag[2]:loc[1]+tag[3]] == "if" {
				depth++
			} else if depth--; depth == 0 {
				end = loc[1] + tag[0]
				break
			}
		}
		out = append(out, codemap.Fact{
			Kind: "incr", Value: "is_incremental()", Detail: limit(oneLine(src[loc[1]:end]), maxDetail),
			Line: lineAt(src, loc[0]), Src: "static",
		})
	}
	for _, m := range forTag.FindAllStringSubmatchIndex(src, -1) {
		value := "for " + oneLine(src[m[2]:m[3]]) + " in " + oneLine(src[m[4]:m[5]])
		out = append(out, codemap.Fact{Kind: "jinja", Value: value, Line: lineAt(src, m[0]), Src: "static"})
	}
	return out
}

// indexSchema adds the sources and the exposures of a schema file.
func (p *project) indexSchema(ctx context.Context, t codemap.Tree, file string, part *codemap.Part) error {
	b, err := readTree(ctx, t, file)
	if err != nil {
		return err
	}
	sf, err := parseSchema(b)
	if err != nil {
		part.Errors = append(part.Errors, codemap.IndexError{File: file, Line: 1, Message: "parse: " + limit(oneLine(err.Error()), maxCause)})
		return nil
	}
	seen := map[string]bool{}
	for _, s := range sf.sources {
		id := file + "#source:" + s.name
		if seen[id] {
			continue
		}
		seen[id] = true
		part.Symbols = append(part.Symbols, codemap.Symbol{
			ID: id, Kind: "source", Name: s.name, File: file, Lines: [2]int{s.line, s.line},
			Signature: "source " + s.name, Hash: s.hash,
		})
		part.Tables = append(part.Tables, codemap.Table{Name: s.name, Kind: "source", File: file, Line: s.line, Symbol: id})
	}
	for _, e := range sf.exposures {
		id := file + "#exposure:" + e.name
		if seen[id] {
			continue
		}
		seen[id] = true
		part.Symbols = append(part.Symbols, codemap.Symbol{
			ID: id, Kind: "exposure", Name: e.name, File: file, Lines: [2]int{e.line, e.line},
			Signature: limit("exposure "+e.name, maxSignature), Hash: e.hash,
		})
		part.Entries = append(part.Entries, codemap.Entry{Symbol: id, Kind: "exposure", Route: e.url, File: file, Line: e.line})
		edges := newEdgeSet(id)
		for _, d := range e.deps {
			if m := depRef.FindStringSubmatch(d.name); m != nil {
				edges.add(p.models[m[1]], "ref", "", d.line)
			} else if m := depSource.FindStringSubmatch(d.name); m != nil {
				edges.add(p.sources[m[1]+"."+m[2]], "source", "", d.line)
			}
		}
		part.Calls = append(part.Calls, edges.list()...)
	}
	return nil
}

// indexMacros adds one symbol for each macro of a macro file, with its calls of the other project macros.
func (p *project) indexMacros(ctx context.Context, t codemap.Tree, file string, part *codemap.Part) error {
	b, err := readTree(ctx, t, file)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, m := range macroBlocks(string(b)) {
		id := file + "#" + m.name
		if seen[id] {
			continue
		}
		seen[id] = true
		sum := sha256.Sum256([]byte(m.body))
		part.Symbols = append(part.Symbols, codemap.Symbol{
			ID: id, Kind: "macro", Name: m.name, File: file, Lines: [2]int{m.start, m.end},
			Signature: limit(m.header, maxSignature), Hash: hex.EncodeToString(sum[:])[:16],
		})
		edges := newEdgeSet(id)
		body := m.body
		if i := strings.Index(body, "%}"); i >= 0 {
			body = strings.Repeat("\n", strings.Count(body[:i], "\n")) + body[i:] // the header is not a call
		}
		edges.addMacros(rewrite(body, p.packageNames(), p.adapter, p.hasMacro), m.start, p.macroFiles)
		part.Calls = append(part.Calls, edges.list()...)
	}
	return nil
}

// indexSeed adds the symbol and the table of a seed.
func (p *project) indexSeed(ctx context.Context, t codemap.Tree, file string, part *codemap.Part) error {
	b, err := readTree(ctx, t, file)
	if err != nil {
		return err
	}
	name := stem(file)
	id := file + "#" + name
	part.Symbols = append(part.Symbols, codemap.Symbol{
		ID: id, Kind: "seed", Name: name, File: file, Lines: [2]int{1, lineCount(string(b))},
		Signature: "seed " + name, Hash: shortHash(b),
	})
	part.Tables = append(part.Tables, codemap.Table{Name: name, Kind: "seed", File: file, Line: 1, Symbol: id})
	return nil
}

// macros gives the macro set of a project. The memory LRU and the disk cache keep it by p.macroKey. A miss loads
// the project macros (through t) and the package macros (through Outside) and parses each macro alone.
func (f *Frontend) macros(ctx context.Context, t codemap.Tree, p *project) (*macroSet, error) {
	f.mu.Lock()
	if v, ok := f.macroSets.get(p.macroKey); ok {
		f.mu.Unlock()
		l := v.(*macroLoad)
		select {
		case <-l.done:
			return l.set, l.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	l := &macroLoad{done: make(chan struct{})}
	f.macroSets.put(p.macroKey, l)
	f.mu.Unlock()
	l.set, l.err = f.loadMacros(ctx, t, p)
	if l.err != nil {
		f.mu.Lock()
		f.macroSets.remove(p.macroKey)
		f.mu.Unlock()
	}
	close(l.done)
	return l.set, l.err
}

// loadMacros reads the macro set from the disk cache, or loads and parses it and writes the cache.
func (f *Frontend) loadMacros(ctx context.Context, t codemap.Tree, p *project) (*macroSet, error) {
	name := "dbt/" + p.macroKey + ".bin"
	if b, ok := f.o.Cache.Get(ctx, name); ok {
		var ms macroSet
		if gob.NewDecoder(bytes.NewReader(b)).Decode(&ms) == nil && ms.Format == macroFormat && ms.Bodies != nil {
			return &ms, nil
		}
	}
	pkgs := p.packageNames()
	blocks, err := p.rewrittenMacros(ctx, t, pkgs)
	if err != nil {
		return nil, err
	}
	bad := make([]bool, len(blocks))
	if err := parallel(ctx, len(blocks), func(i int) { bad[i] = parseMacro(blocks[i].body, &f.parses) != nil }); err != nil {
		return nil, err
	}
	ms := &macroSet{Format: macroFormat, Packages: pkgs, Bodies: map[string]string{}}
	for i, bl := range blocks {
		if _, ok := ms.Bodies[bl.name]; ok {
			continue
		}
		if bad[i] {
			ms.Bad = append(ms.Bad, bl.name)
			continue
		}
		ms.Bodies[bl.name] = bl.body
	}
	slices.Sort(ms.Bad)
	ms.Bad = slices.Compact(ms.Bad)
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(ms); err == nil {
		if err := f.o.Cache.Put(ctx, name, buf.Bytes()); err != nil {
			f.log.Debug("write the macro cache", "err", err)
		}
	}
	return ms, nil
}

// rewrittenMacros reads the macros of the packages and of the project, and gives each macro block after the
// rewrite. A package macro gets the prefix of its package.
func (p *project) rewrittenMacros(ctx context.Context, t codemap.Tree, pkgs []string) ([]macroBlock, error) {
	var blocks []macroBlock
	add := func(text, prefix string) {
		local := map[string]bool{}
		for _, m := range macroBlocks(text) {
			local[m.name] = true
		}
		has := p.hasMacro
		if prefix != "" {
			has = func(n string) bool { return local[n] }
		}
		text = rewrite(text, pkgs, p.adapter, has)
		if prefix != "" {
			text = prefixCalls(text, local, prefix)
		}
		blocks = append(blocks, macroBlocks(text)...)
	}
	out, _ := t.(codemap.Outside)
	for _, pk := range p.packages {
		for _, tf := range pk.files {
			b, err := out.ReadOutside(ctx, tf.Path)
			if err != nil {
				if errors.Is(err, codemap.ErrNotFound) {
					continue
				}
				return nil, fmt.Errorf("read %s: %w", tf.Path, err)
			}
			add(string(b), pk.name+"__")
		}
	}
	for _, tf := range p.ownMacros {
		b, err := readTree(ctx, t, tf.Path)
		if err != nil {
			return nil, err
		}
		add(string(b), "")
	}
	return blocks, nil
}

// prefixCalls renames the calls (and the definitions) of the names in local to <prefix><name>.
func prefixCalls(text string, local map[string]bool, prefix string) string {
	var b strings.Builder
	last := 0
	for _, m := range callName.FindAllStringSubmatchIndex(text, -1) {
		start := m[2]
		if !local[text[m[2]:m[3]]] || start > 0 && (text[start-1] == '.' || isWord(text[start-1])) {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(prefix)
		last = start
	}
	b.WriteString(text[last:])
	return b.String()
}

// parallel runs fn for 0..n-1 in GOMAXPROCS goroutines. It stops at ctx.
func parallel(ctx context.Context, n int, fn func(i int)) error {
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(n, runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for i := range next {
				fn(i)
			}
		})
	}
send:
	for i := range n {
		select {
		case next <- i:
		case <-ctx.Done():
			break send
		}
	}
	close(next)
	wg.Wait()
	return ctx.Err()
}

func newEdgeSet(from string) *edgeSet {
	return &edgeSet{from: from, calls: map[[2]string]*codemap.Call{}}
}

// add adds one call. An empty target adds none. A second call of the same target and kind counts up; an exact
// call wins over a match by name.
func (e *edgeSet) add(to, via, conf string, line int) {
	if to == "" {
		return
	}
	k := [2]string{to, via}
	if c, ok := e.calls[k]; ok {
		c.Count++
		c.Line = min(c.Line, line)
		if conf == "" {
			c.Conf = ""
		}
		return
	}
	e.calls[k] = &codemap.Call{From: e.from, To: to, Line: line, Count: 1, Via: via, Conf: conf}
}

// addNames adds one call for each name in names that is not in skip and that ids knows. Line is the first match of
// the name in src (else 1) and Count the count of matches (at least 1).
func (e *edgeSet) addNames(src string, ids map[string]string, names, skip []string, via, conf string) {
	for _, n := range uniq(names) {
		to := ids[n]
		if to == "" || slices.Contains(skip, n) {
			continue
		}
		if _, ok := e.calls[[2]string{to, via}]; ok {
			continue
		}
		line, count := matchesOf(src, n, via)
		e.calls[[2]string{to, via}] = &codemap.Call{From: e.from, To: to, Line: line, Count: count, Via: via, Conf: conf}
	}
}

// addMacros adds a macro call for each project macro that text calls. first is the line of the start of text.
func (e *edgeSet) addMacros(text string, first int, files map[string]string) {
	for _, m := range callName.FindAllStringSubmatchIndex(text, -1) {
		start, name := m[2], text[m[2]:m[3]]
		file, ok := files[name]
		if !ok || start > 0 && (text[start-1] == '.' || isWord(text[start-1])) {
			continue
		}
		e.add(file+"#"+name, "macro", "", first+strings.Count(text[:start], "\n"))
	}
}

// list gives the calls, sorted by target and kind.
func (e *edgeSet) list() []codemap.Call {
	out := make([]codemap.Call, 0, len(e.calls))
	for _, c := range e.calls {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b codemap.Call) int { return cmp.Or(strings.Compare(a.To, b.To), strings.Compare(a.Via, b.Via)) })
	return out
}

// matchesOf gives the line of the first ref or source call of name in src (else 1) and the count (at least 1).
func matchesOf(src, name, via string) (int, int) {
	re := refCall
	if via == "source" {
		re = sourceCall
	}
	line, count := 0, 0
	for _, m := range re.FindAllStringSubmatchIndex(src, -1) {
		got := src[m[2]:m[3]]
		if via == "ref" && m[4] >= 0 {
			got = src[m[4]:m[5]]
		}
		if via == "source" {
			got += "." + src[m[4]:m[5]]
		}
		if got != name {
			continue
		}
		count++
		if line == 0 {
			line = lineAt(src, m[0])
		}
	}
	return max(line, 1), max(count, 1)
}

// candidateRoots gives the folders of the dbt_project.yml files that are not in a dbt_packages, dbt_modules or
// target folder, sorted.
func candidateRoots(files []codemap.TreeFile) []string {
	var out []string
	for _, tf := range files {
		if path.Base(tf.Path) != projectFile {
			continue
		}
		dir := path.Dir(tf.Path)
		if !slices.ContainsFunc(strings.Split(dir, "/"), func(s string) bool {
			return s == "dbt_packages" || s == "dbt_modules" || s == "target"
		}) {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return out
}

// ownerOf gives the project with the deepest root above file.
func ownerOf(projects []*project, file string) *project {
	var best *project
	for _, p := range projects {
		if _, ok := under(file, p.root); ok && (best == nil || len(p.root) > len(best.root)) {
			best = p
		}
	}
	return best
}

// deepest gives the deepest root above file, or "".
func deepest(roots []string, file string) string {
	best := ""
	for _, r := range roots {
		if _, ok := under(file, r); ok && (best == "" || len(r) > len(best)) {
			best = r
		}
	}
	return best
}

// under gives the path of p relative to dir when p is in dir. The dir "." holds each path.
func under(p, dir string) (string, bool) {
	if dir == "." || dir == "" {
		return p, true
	}
	rest, ok := strings.CutPrefix(p, dir+"/")
	return rest, ok
}

// inAny tells whether rel is in one of the folders.
func inAny(rel string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool { _, ok := under(rel, d); return ok })
}

// readTree reads a file of the tree. A missing file gives no bytes.
func readTree(ctx context.Context, t codemap.Tree, p string) ([]byte, error) {
	b, err := t.Read(ctx, p)
	if errors.Is(err, codemap.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	return b, nil
}

// cause gives the innermost message of err, on one line, at 200 characters at most.
func cause(err error) string {
	if errors.Is(err, ErrNeedsDB) {
		return "needs a database (run_query, statement or adapter)"
	}
	inner := err
	for next := errors.Unwrap(inner); next != nil; next = errors.Unwrap(inner) {
		inner = next
	}
	return limit(cmp.Or(oneLine(inner.Error()), oneLine(err.Error())), maxCause)
}

func newLRU(limit int) *lru {
	return &lru{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

func (l *lru) get(key string) (any, bool) {
	e, ok := l.items[key]
	if !ok {
		return nil, false
	}
	l.order.MoveToFront(e)
	return e.Value.(*lruEntry).val, true
}

func (l *lru) put(key string, val any) {
	if e, ok := l.items[key]; ok {
		e.Value.(*lruEntry).val = val
		l.order.MoveToFront(e)
		return
	}
	l.items[key] = l.order.PushFront(&lruEntry{key: key, val: val})
	if l.order.Len() > l.limit {
		last := l.order.Back()
		l.order.Remove(last)
		delete(l.items, last.Value.(*lruEntry).key)
	}
}

func (l *lru) remove(key string) {
	if e, ok := l.items[key]; ok {
		l.order.Remove(e)
		delete(l.items, key)
	}
}

func hashOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// stem gives the base name of p without its extension.
func stem(p string) string {
	base := path.Base(p)
	return strings.TrimSuffix(base, path.Ext(base))
}

func uniq(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}

// lineAt gives the line of the byte offset i in src.
func lineAt(src string, i int) int { return 1 + strings.Count(src[:i], "\n") }

// lineCount gives the count of lines of src, at least 1.
func lineCount(src string) int {
	n := strings.Count(src, "\n")
	if len(src) > 0 && !strings.HasSuffix(src, "\n") {
		n++
	}
	return max(n, 1)
}

// oneLine joins the words of s with one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// limit cuts s to n bytes at most, at a rune boundary.
func limit(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
