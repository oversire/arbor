package codemap

import (
	"bytes"
	"cmp"
	"container/list"
	"context"
	"fmt"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Builder makes indexes. It gives each file to the first front end that claims it.
type Builder struct {
	fronts  []Frontend
	now     func() time.Time
	workers int
	parts   *partCache
	queries QueryAnalyzer
}

// BuilderOptions configures a Builder.
type BuilderOptions struct {
	Now       func() time.Time // created_at; nil gives time.Now
	Frontends []Frontend       // in claim order: the first claim wins
	Workers   int              // the size of the pool; 0 gives runtime.GOMAXPROCS(0)
	PartCache int              // the cap of the Part LRU; 0 gives 4096; a negative value turns it off
	Queries   QueryAnalyzer    // the analyzer of the Queries of the Parts; nil gives no query facts
}

// claimed is the claim of one front end. files is the list that the front end saw.
// unitOf maps each claimed file to its unit ID.
type claimed struct {
	front  Frontend
	units  []Unit
	files  []TreeFile
	unitOf map[string]string
}

// indexJob is one Index call: one unit with a Key, or a batch of units without a Key.
type indexJob struct {
	c   *claimed
	ids []string
	key string
}

// memoTree keeps the content of the files in keep (the claimed files and the Global files),
// which the builder reads twice.
type memoTree struct {
	Tree
	keep map[string]bool
	mu   sync.Mutex
	memo map[string][]byte
}

// partCache is an LRU of Parts. It keeps and gives deep copies, because finish changes a Part in place.
// A nil cache keeps nothing.
type partCache struct {
	mu    sync.Mutex
	limit int
	order *list.List
	items map[string]*list.Element
}

type cachedPart struct {
	key  string
	part *Part
}

const (
	maxLineBytes     = 1 << 20
	maxTests         = 20
	readWorkers      = 8
	defaultPartCache = 4096
)

var generatedLine = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.\r?$`)

// NewBuilder keeps the front ends in their order. A second front end with the same Lang is ignored.
func NewBuilder(o BuilderOptions) *Builder {
	b := &Builder{now: o.Now, workers: o.Workers, queries: o.Queries}
	if b.now == nil {
		b.now = time.Now
	}
	if b.workers <= 0 {
		b.workers = runtime.GOMAXPROCS(0)
	}
	switch {
	case o.PartCache == 0:
		b.parts = newPartCache(defaultPartCache)
	case o.PartCache > 0:
		b.parts = newPartCache(o.PartCache)
	}
	seen := map[string]bool{}
	for _, f := range o.Frontends {
		if !seen[f.Lang()] {
			seen[f.Lang()] = true
			b.fronts = append(b.fronts, f)
		}
	}
	return b
}

// Full indexes all files of a tree. root is the name of the section ".".
func (b *Builder) Full(ctx context.Context, t Tree, commit, root string) (*Index, error) {
	files, err := t.Files(ctx)
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	mt := &memoTree{Tree: t, keep: map[string]bool{}, memo: map[string][]byte{}}
	claims, err := b.claim(ctx, mt, files)
	if err != nil {
		return nil, err
	}
	ids := map[string][]string{}
	for _, c := range claims {
		for _, u := range c.units {
			ids[c.front.Lang()] = append(ids[c.front.Lang()], u.ID)
		}
		for p := range c.unitOf {
			mt.keep[p] = true
		}
	}
	for _, f := range files {
		mt.keep[f.Path] = mt.keep[f.Path] || slices.ContainsFunc(b.fronts, func(fe Frontend) bool { return fe.Global(f.Path) })
	}
	described, err := b.describe(ctx, mt, files)
	if err != nil {
		return nil, err
	}
	lens, err := LensFor(ctx, mt, root)
	if err != nil {
		return nil, err
	}
	part, err := b.indexUnits(ctx, mt, claims, ids)
	if err != nil {
		return nil, err
	}
	ix := &Index{
		Schema: SchemaVersion, Kind: "commit", Commit: commit, Lens: lens.Name(), CreatedAt: b.now().UTC(),
		Symbols: part.Symbols, Calls: part.Calls, Errors: part.Errors, Entries: part.Entries, Tables: part.Tables,
	}
	if err := b.analyzeQueries(ctx, ix, part.Queries); err != nil {
		return nil, err
	}
	if ix.Indexers, err = b.indexersOf(ctx, mt, claims); err != nil {
		return nil, err
	}
	ix.Sections, ix.Files = lens.Assign(described)
	b.finish(ix)
	if err := ix.Validate(); err != nil {
		return nil, fmt.Errorf("built index: %w", err)
	}
	return ix, nil
}

// Overlay makes the index of a tree from the index of an earlier tree and the changed paths.
// It indexes again each unit that holds a changed file, and all units of a front end when a Global file changes.
// It runs the lens again on all files. The result equals Full on the same tree.
func (b *Builder) Overlay(ctx context.Context, base *Index, t Tree, changes []Change) (*Index, error) {
	all, err := t.Files(ctx)
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	ix := base.Clone()
	paths := make(map[string]bool, len(changes))
	for _, c := range changes {
		paths[c.Path] = true
	}
	root := "."
	if sec, ok := base.Section("."); ok {
		root = sec.Name
	}
	old, err := b.claim(ctx, t, treeFiles(base.Files))
	if err != nil {
		return nil, err
	}
	cur, err := b.claim(ctx, t, all)
	if err != nil {
		return nil, err
	}
	if err := b.overlayFiles(ctx, ix, t, all, paths); err != nil {
		return nil, err
	}
	queries, err := b.overlayUnits(ctx, ix, t, old, cur, b.changedUnits(old, cur, paths))
	if err != nil {
		return nil, err
	}
	if err := b.analyzeQueries(ctx, ix, queries); err != nil {
		return nil, err
	}
	if ix.Indexers, err = b.indexersOf(ctx, t, cur); err != nil {
		return nil, err
	}
	lens, err := LensFor(ctx, t, root)
	if err != nil {
		return nil, err
	}
	ix.Lens, ix.CreatedAt = lens.Name(), b.now().UTC()
	ix.Sections, ix.Files = lens.Assign(ix.Files)
	b.finish(ix)
	if err := ix.Validate(); err != nil {
		return nil, fmt.Errorf("built index: %w", err)
	}
	return ix, nil
}

// Fresh tells whether a stored index is current for the front ends of the builder. It has no tree, so it asks
// Owns with the file list of the index. A front end that owns files needs an IndexerInfo of its version or newer,
// and of its catalog version or newer. With an analyzer, a front end that makes queries needs the same Analyzer
// value. An IndexerInfo of an unknown lang does not make the index stale.
func (b *Builder) Fresh(ix *Index) bool {
	files := treeFiles(ix.Files)
	for _, f := range b.fronts {
		if !f.Owns(files) {
			continue
		}
		i := slices.IndexFunc(ix.Indexers, func(in IndexerInfo) bool { return in.Lang == f.Lang() })
		if i < 0 || ix.Indexers[i].Version < f.Version() {
			return false
		}
		if cv, ok := f.(CatalogVersioned); ok && ix.Indexers[i].Catalog < cv.CatalogVersion() {
			return false
		}
		if b.queries != nil && makesQueries(f) && ix.Indexers[i].Analyzer != b.queries.Analyzer() {
			return false
		}
	}
	return true
}

// claim calls each front end in order with the files that are still free.
func (b *Builder) claim(ctx context.Context, t Tree, files []TreeFile) ([]claimed, error) {
	out := make([]claimed, 0, len(b.fronts))
	free := files
	for _, f := range b.fronts {
		units, err := f.Units(ctx, t, free)
		if err != nil {
			return nil, fmt.Errorf("units of %s: %w", f.Lang(), err)
		}
		c := claimed{front: f, units: units, files: free, unitOf: map[string]string{}}
		for _, u := range units {
			for _, p := range u.Files {
				c.unitOf[p] = u.ID
			}
		}
		out = append(out, c)
		if len(c.unitOf) > 0 {
			free = slices.DeleteFunc(slices.Clone(free), func(tf TreeFile) bool {
				_, ok := c.unitOf[tf.Path]
				return ok
			})
		}
	}
	return out, nil
}

// indexUnits indexes the units in ids (lang to sorted unit IDs) in one bounded pool for all front ends.
// The merge keeps the job order and finish sorts the result, so the pool size does not change the bytes.
// The first error stops the pool.
func (b *Builder) indexUnits(ctx context.Context, t Tree, claims []claimed, ids map[string][]string) (*Part, error) {
	var jobs []indexJob
	for i := range claims {
		jobs = append(jobs, b.jobs(&claims[i], ids[claims[i].front.Lang()])...)
	}
	parts := make([]*Part, len(jobs))
	for i, j := range jobs {
		if p, ok := b.parts.get(j.key); ok {
			parts[i] = p
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
	)
	next := make(chan int)
	for range min(b.workers, len(jobs)) {
		wg.Go(func() {
			for i := range next {
				j := jobs[i]
				p, err := j.c.front.Index(ctx, t, j.c.files, j.ids)
				if err != nil {
					mu.Lock()
					if first == nil {
						first = fmt.Errorf("index %s: %w", j.c.front.Lang(), err)
					}
					mu.Unlock()
					cancel()
					continue
				}
				b.parts.put(j.key, p)
				parts[i] = p
			}
		})
	}
send:
	for i := range jobs {
		if parts[i] != nil {
			continue
		}
		select {
		case next <- i:
		case <-ctx.Done():
			break send
		}
	}
	close(next)
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := &Part{}
	for _, p := range parts {
		out.Symbols = append(out.Symbols, p.Symbols...)
		out.Calls = append(out.Calls, p.Calls...)
		out.Errors = append(out.Errors, p.Errors...)
		out.Entries = append(out.Entries, p.Entries...)
		out.Tables = append(out.Tables, p.Tables...)
		out.Queries = append(out.Queries, p.Queries...)
	}
	return out, nil
}

// analyzeQueries adds the facts of the queries to their symbols and the tables to ix. It merges in query order,
// so the pool size does not change the bytes. A query of an unknown symbol is dropped. Only ctx gives an error.
func (b *Builder) analyzeQueries(ctx context.Context, ix *Index, queries []Query) error {
	if b.queries == nil || len(queries) == 0 {
		return nil
	}
	queries = slices.Clone(queries)
	slices.SortFunc(queries, cmpQuery)
	results, err := b.runQueries(ctx, queries)
	if err != nil {
		return err
	}
	bySymbol := make(map[string]int, len(ix.Symbols))
	for i, s := range ix.Symbols {
		bySymbol[s.ID] = i
	}
	changed := map[int]bool{}
	for i, q := range queries {
		si, ok := bySymbol[q.Symbol]
		if !ok {
			continue
		}
		if len(results[i].facts) > 0 {
			ix.Symbols[si].Facts = append(ix.Symbols[si].Facts, results[i].facts...)
			changed[si] = true
		}
		ix.Tables = append(ix.Tables, results[i].tables...)
	}
	for si := range changed {
		ix.Symbols[si].Facts = sortFacts(ix.Symbols[si].Facts)
	}
	return nil
}

// queryResult is the output of the analyzer for one query.
type queryResult struct {
	facts  []Fact
	tables []Table
}

// runQueries runs the analyzer on each query in a bounded pool. Each result goes to the slot of its query.
// The first error stops the pool.
func (b *Builder) runQueries(ctx context.Context, queries []Query) ([]queryResult, error) {
	results := make([]queryResult, len(queries))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
	)
	next := make(chan int)
	for range min(b.workers, len(queries)) {
		wg.Go(func() {
			for i := range next {
				facts, tables, err := b.queries.Analyze(ctx, queries[i])
				if err != nil {
					mu.Lock()
					first = cmp.Or(first, err)
					mu.Unlock()
					cancel()
					continue
				}
				results[i] = queryResult{facts, tables}
			}
		})
	}
send:
	for i := range queries {
		select {
		case next <- i:
		case <-ctx.Done():
			break send
		}
	}
	close(next)
	wg.Wait()
	if first != nil {
		return nil, fmt.Errorf("analyze queries: %w", first)
	}
	return results, ctx.Err()
}

// cmpQuery orders queries by symbol, line and text. The other fields break a tie.
func cmpQuery(a, b Query) int {
	loop := func(q Query) int {
		if q.InLoop {
			return 1
		}
		return 0
	}
	return cmp.Or(strings.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Line, b.Line), strings.Compare(a.Text, b.Text),
		strings.Compare(a.File, b.File), strings.Compare(a.Dialect, b.Dialect), cmp.Compare(loop(a), loop(b)))
}

// makesQueries tells whether the Parts of a front end can hold Queries.
func makesQueries(f Frontend) bool {
	qs, ok := f.(QuerySource)
	return ok && qs.MakesQueries()
}

// jobs splits the units of one front end into jobs. A unit with a Key goes alone, with its cache key.
// The units without a Key go in up to b.workers batches of contiguous IDs.
func (b *Builder) jobs(c *claimed, ids []string) []indexJob {
	var out []indexJob
	var plain []string
	for _, id := range ids {
		i, ok := slices.BinarySearchFunc(c.units, id, func(u Unit, id string) int { return strings.Compare(u.ID, id) })
		if !ok || c.units[i].Key == "" {
			plain = append(plain, id)
			continue
		}
		key := strings.Join([]string{c.front.Lang(), strconv.Itoa(c.front.Version()), id, c.units[i].Key}, "\x00")
		out = append(out, indexJob{c: c, ids: []string{id}, key: key})
	}
	if len(plain) == 0 {
		return out
	}
	size := (len(plain) + b.workers - 1) / b.workers
	for start := 0; start < len(plain); start += size {
		out = append(out, indexJob{c: c, ids: plain[start:min(start+size, len(plain))]})
	}
	return out
}

// overlayFiles replaces the entries of the changed files. A path that the tree no longer lists is gone.
func (b *Builder) overlayFiles(ctx context.Context, ix *Index, t Tree, all []TreeFile, paths map[string]bool) error {
	ix.Files = slices.DeleteFunc(ix.Files, func(f File) bool { return paths[f.Path] })
	var fresh []TreeFile
	for _, f := range all {
		if paths[f.Path] {
			fresh = append(fresh, f)
		}
	}
	described, err := b.describe(ctx, t, fresh)
	if err != nil {
		return err
	}
	ix.Files = append(ix.Files, described...)
	slices.SortFunc(ix.Files, func(a, c File) int { return strings.Compare(a.Path, c.Path) })
	return nil
}

// changedUnits gives the stale units of each lang, in the old claims and in the new claims.
// A changed path marks its unit. A changed Global path marks all units of its front end.
// An added or a deleted file marks all units with a Key: their Parts can have candidate edges to that file.
func (b *Builder) changedUnits(old, cur []claimed, paths map[string]bool) map[string]map[string]bool {
	stale := map[string]map[string]bool{}
	mark := func(lang, id string) {
		if stale[lang] == nil {
			stale[lang] = map[string]bool{}
		}
		stale[lang][id] = true
	}
	moved := addedOrDeleted(old, cur, paths)
	for _, c := range slices.Concat(old, cur) {
		lang := c.front.Lang()
		for p := range paths {
			if id, ok := c.unitOf[p]; ok {
				mark(lang, id)
			}
			if c.front.Global(p) {
				for _, u := range c.units {
					mark(lang, u.ID)
				}
			}
		}
		for _, u := range c.units {
			if moved && u.Key != "" {
				mark(lang, u.ID)
			}
		}
	}
	return stale
}

// overlayUnits drops the data of the files of the stale units in the old claims, then indexes the stale units
// that are in the new claims. It gives the queries of the new Parts.
func (b *Builder) overlayUnits(ctx context.Context, ix *Index, t Tree, old, cur []claimed, stale map[string]map[string]bool) ([]Query, error) {
	files := map[string]bool{}
	for _, c := range old {
		for p, id := range c.unitOf {
			if stale[c.front.Lang()][id] {
				files[p] = true
			}
		}
	}
	gone := map[string]bool{}
	ix.Symbols = slices.DeleteFunc(ix.Symbols, func(s Symbol) bool {
		gone[s.ID] = gone[s.ID] || files[s.File]
		return files[s.File]
	})
	ix.Calls = slices.DeleteFunc(ix.Calls, func(c Call) bool { return gone[c.From] })
	ix.Errors = slices.DeleteFunc(ix.Errors, func(e IndexError) bool { return files[e.File] })
	ix.Entries = slices.DeleteFunc(ix.Entries, func(e Entry) bool { return files[e.File] })
	ix.Tables = slices.DeleteFunc(ix.Tables, func(tb Table) bool { return files[tb.File] })
	ids := map[string][]string{}
	for _, c := range cur {
		for _, u := range c.units {
			if stale[c.front.Lang()][u.ID] {
				ids[c.front.Lang()] = append(ids[c.front.Lang()], u.ID)
			}
		}
	}
	part, err := b.indexUnits(ctx, t, cur, ids)
	if err != nil {
		return nil, err
	}
	ix.Symbols = append(ix.Symbols, part.Symbols...)
	ix.Calls = append(ix.Calls, part.Calls...)
	ix.Errors = append(ix.Errors, part.Errors...)
	ix.Entries = append(ix.Entries, part.Entries...)
	ix.Tables = append(ix.Tables, part.Tables...)
	return part.Queries, nil
}

func (m *memoTree) Read(ctx context.Context, p string) ([]byte, error) {
	keep := m.keep[p]
	if keep {
		m.mu.Lock()
		b, ok := m.memo[p]
		m.mu.Unlock()
		if ok {
			return b, nil
		}
	}
	b, err := m.Tree.Read(ctx, p)
	if err == nil && keep {
		m.mu.Lock()
		m.memo[p] = b
		m.mu.Unlock()
	}
	return b, err
}

// ReadOutside forwards to the inner tree when it reads files outside the tree. Else it gives ErrNotFound.
func (m *memoTree) ReadOutside(ctx context.Context, p string) ([]byte, error) {
	if o, ok := m.Tree.(Outside); ok {
		return o.ReadOutside(ctx, p)
	}
	return nil, fmt.Errorf("%w: %s outside the tree", ErrNotFound, p)
}

// ListOutside forwards to the inner tree when it reads files outside the tree. Else it gives no files.
func (m *memoTree) ListOutside(ctx context.Context, dir string) ([]TreeFile, error) {
	if o, ok := m.Tree.(Outside); ok {
		return o.ListOutside(ctx, dir)
	}
	return nil, nil
}

func newPartCache(limit int) *partCache {
	return &partCache{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

// get gives a copy of the Part of the key. An empty key is never in the cache.
func (c *partCache) get(key string) (*Part, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(e)
	return e.Value.(*cachedPart).part.clone(), true
}

// put keeps a copy of the Part. It drops the oldest Part when the cache is full.
func (c *partCache) put(key string, p *Part) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		e.Value.(*cachedPart).part = p.clone()
		c.order.MoveToFront(e)
		return
	}
	c.items[key] = c.order.PushFront(&cachedPart{key: key, part: p.clone()})
	if c.order.Len() > c.limit {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.items, last.Value.(*cachedPart).key)
	}
}

// addedOrDeleted tells whether a changed path is in only one of the two claims.
// The first front end sees all files, so its file lists are the full lists.
func addedOrDeleted(old, cur []claimed, paths map[string]bool) bool {
	if len(old) == 0 || len(cur) == 0 {
		return false
	}
	before := make(map[string]bool, len(old[0].files))
	for _, f := range old[0].files {
		before[f.Path] = true
	}
	after := make(map[string]bool, len(cur[0].files))
	for _, f := range cur[0].files {
		after[f.Path] = true
	}
	for p := range paths {
		if before[p] != after[p] {
			return true
		}
	}
	return false
}

// indexersOf gives one IndexerInfo for each front end with units, sorted by lang. A front end that makes queries
// gets the Analyzer value of the analyzer. Call it after analyzeQueries: a failed load in this build gives none.
// A DialectSource gives the dialect of its files. Only a tree error or ctx gives an error.
func (b *Builder) indexersOf(ctx context.Context, t Tree, claims []claimed) ([]IndexerInfo, error) {
	out := []IndexerInfo{}
	for _, c := range claims {
		if len(c.units) == 0 {
			continue
		}
		info := IndexerInfo{Lang: c.front.Lang(), Version: c.front.Version()}
		if cv, ok := c.front.(CatalogVersioned); ok {
			info.Catalog = cv.CatalogVersion()
		}
		if b.queries != nil && makesQueries(c.front) {
			info.Analyzer = b.queries.Analyzer()
		}
		if ds, ok := c.front.(DialectSource); ok {
			dialect, from, err := ds.Dialect(ctx, t, c.files)
			if err != nil {
				return nil, fmt.Errorf("dialect of %s: %w", c.front.Lang(), err)
			}
			info.Dialect, info.DialectFrom = dialect, from
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b IndexerInfo) int { return strings.Compare(a.Lang, b.Lang) })
	return out, nil
}

// treeFiles gives the tree files of the files of an index.
func treeFiles(files []File) []TreeFile {
	out := make([]TreeFile, len(files))
	for i, f := range files {
		out[i] = TreeFile{Path: f.Path, Hash: f.Hash, Size: int64(f.Bytes)}
	}
	return out
}

// describe makes the File entries: language, lines, bytes and hash. Files are read in parallel.
func (b *Builder) describe(ctx context.Context, t Tree, files []TreeFile) ([]File, error) {
	out := make([]File, len(files))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range readWorkers {
		wg.Go(func() {
			for i := range jobs {
				out[i] = describeFile(ctx, t, files[i])
			}
		})
	}
	for i := range files {
		select {
		case jobs <- i:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// describeFile counts the lines. A binary file, a big file or a file that does not read has 0 lines.
func describeFile(ctx context.Context, t Tree, f TreeFile) File {
	out := File{Path: f.Path, Lang: langOf(f.Path), Bytes: int(f.Size), Hash: f.Hash}
	if f.Size == 0 || f.Size > maxLineBytes {
		return out
	}
	content, err := t.Read(ctx, f.Path)
	if err != nil || bytes.IndexByte(content[:min(len(content), 8000)], 0) >= 0 {
		return out
	}
	out.Lines = bytes.Count(content, []byte{'\n'})
	if len(content) > 0 && content[len(content)-1] != '\n' {
		out.Lines++
	}
	out.Generated = out.Lang == "go" && generatedLine.Match(content)
	return out
}

func langOf(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return "go"
	case ".ts", ".tsx", ".mts", ".cts":
		return "ts"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "js"
	case ".swift":
		return "swift"
	case ".py":
		return "py"
	case ".md", ".markdown":
		return "md"
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".sql":
		return "sql"
	case ".sh", ".bash", ".zsh":
		return "sh"
	case ".html", ".htm":
		return "html"
	}
	return "other"
}

// finish makes the index whole after the parts are in: it drops calls to unknown symbols, adds the impl edges,
// fills the sections of the symbols, the test lists and the section totals, then sorts and links.
func (b *Builder) finish(ix *Index) {
	ix.sort()
	ix.link()
	ix.dropDangling()
	ix.addImpl()
	ix.sort()
	ix.link()
	ix.placeSymbols()
	ix.reachTests()
}

// dropDangling removes the calls, entries and loop facts that name an unknown symbol, and all impl edges.
func (ix *Index) dropDangling() {
	ix.Entries = slices.DeleteFunc(ix.Entries, func(e Entry) bool {
		_, ok := ix.byID[e.Symbol]
		return !ok
	})
	ix.Calls = slices.DeleteFunc(ix.Calls, func(c Call) bool {
		_, from := ix.byID[c.From]
		_, to := ix.byID[c.To]
		return !from || !to || c.Via == "impl"
	})
	for i := range ix.Symbols {
		ix.Symbols[i].Facts = slices.DeleteFunc(ix.Symbols[i].Facts, func(f Fact) bool {
			_, ok := ix.byID[f.Value]
			return f.Kind == "loop" && !ok
		})
	}
}

// addImpl adds an edge from each interface method to the same method of each type that has all the interface methods.
// The check uses names only.
func (ix *Index) addImpl() {
	byMethod := map[string][]int{}
	for i, s := range ix.Symbols {
		if s.Kind != "type" || s.Interface {
			continue
		}
		for _, m := range s.Methods {
			byMethod[m] = append(byMethod[m], i)
		}
	}
	for _, it := range ix.Symbols {
		if !it.Interface || len(it.Methods) == 0 {
			continue
		}
		rarest := it.Methods[0]
		for _, m := range it.Methods {
			if len(byMethod[m]) < len(byMethod[rarest]) {
				rarest = m
			}
		}
		for _, ti := range byMethod[rarest] {
			ix.implEdges(it, ix.Symbols[ti])
		}
	}
}

func (ix *Index) implEdges(it, concrete Symbol) {
	for _, m := range it.Methods {
		if _, ok := slices.BinarySearch(concrete.Methods, m); !ok {
			return
		}
	}
	for _, m := range it.Methods {
		from, to := it.ID+"."+m, concrete.ID+"."+m
		_, okFrom := ix.byID[from]
		_, okTo := ix.byID[to]
		if okFrom && okTo {
			ix.Calls = append(ix.Calls, Call{From: from, To: to, Count: 1, Via: "impl"})
		}
	}
}

// placeSymbols sets the section of each symbol from its file and counts the symbols of each section and its parents.
func (ix *Index) placeSymbols() {
	section := make(map[string]string, len(ix.Files))
	for _, f := range ix.Files {
		section[f.Path] = f.Section
	}
	for i := range ix.Sections {
		ix.Sections[i].Symbols = 0
	}
	for i := range ix.Symbols {
		s := &ix.Symbols[i]
		s.Section = section[s.File]
		for id := s.Section; id != ""; {
			j, ok := ix.bySection[id]
			if !ok {
				break
			}
			ix.Sections[j].Symbols++
			id = ix.Sections[j].Parent
		}
	}
}

type testDepth struct {
	test, depth int
}

// addNear keeps the nearest tests, ordered by depth then by test order (which is ID order).
func addNear(list []testDepth, td testDepth) []testDepth {
	if len(list) == maxTests && list[len(list)-1].depth <= td.depth {
		return list
	}
	pos, _ := slices.BinarySearchFunc(list, td, func(e, t testDepth) int {
		return cmp.Or(cmp.Compare(e.depth, t.depth), cmp.Compare(e.test, t.test))
	})
	list = slices.Insert(list, pos, td)
	return list[:min(len(list), maxTests)]
}

// reachTests fills test_count and tests. A breadth first walk from each test follows all edges.
func (ix *Index) reachTests() {
	n := len(ix.Symbols)
	out := make([][]int, n)
	for _, c := range ix.Calls {
		out[ix.byID[c.From]] = append(out[ix.byID[c.From]], ix.byID[c.To])
	}
	count := make([]int, n)
	near := make([][]testDepth, n)
	mark := make([]int, n)
	for ti, s := range ix.Symbols {
		if !s.Test {
			continue
		}
		mark[ti] = ti + 1
		queue, depth := []int{ti}, 0
		for len(queue) > 0 {
			depth++
			var next []int
			for _, v := range queue {
				for _, w := range out[v] {
					if mark[w] == ti+1 || ix.Symbols[w].Test {
						continue
					}
					mark[w] = ti + 1
					count[w]++
					near[w] = addNear(near[w], testDepth{ti, depth})
					next = append(next, w)
				}
			}
			queue = next
		}
	}
	for i := range ix.Symbols {
		ix.Symbols[i].TestCount, ix.Symbols[i].Tests = count[i], nil
		for _, td := range near[i] {
			ix.Symbols[i].Tests = append(ix.Symbols[i].Tests, ix.Symbols[td.test].ID)
		}
	}
}
