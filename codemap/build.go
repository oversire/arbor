package codemap

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Builder makes indexes. now gives created_at.
type Builder struct {
	gox *GoIndexer
	now func() time.Time
}

// memoTree keeps the content of the Go files and go.mod files, which the builder reads twice.
type memoTree struct {
	Tree
	mu   sync.Mutex
	memo map[string][]byte
}

const (
	maxLineBytes = 1 << 20
	maxTests     = 20
	readWorkers  = 8
)

var generatedLine = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.\r?$`)

func NewBuilder(gox *GoIndexer, now func() time.Time) *Builder {
	return &Builder{gox: gox, now: now}
}

// Full indexes all files of a tree. root is the name of the section ".".
func (b *Builder) Full(ctx context.Context, t Tree, commit, root string) (*Index, error) {
	files, err := t.Files(ctx)
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	mt := &memoTree{Tree: t, memo: map[string][]byte{}}
	described, err := b.describe(ctx, mt, files)
	if err != nil {
		return nil, err
	}
	lens, err := LensFor(ctx, mt, root)
	if err != nil {
		return nil, err
	}
	dirs := b.gox.Dirs(files)
	part, err := b.gox.Index(ctx, mt, files, dirs)
	if err != nil {
		return nil, fmt.Errorf("index go: %w", err)
	}
	ix := &Index{
		Schema: SchemaVersion, Kind: "commit", Commit: commit, Lens: lens.Name(), CreatedAt: b.now().UTC(),
		Indexers: []IndexerInfo{}, Symbols: part.Symbols, Calls: part.Calls, Errors: part.Errors,
	}
	if len(dirs) > 0 {
		ix.Indexers = append(ix.Indexers, IndexerInfo{Lang: "go", Version: GoIndexerVersion})
	}
	ix.Sections, ix.Files = lens.Assign(described)
	b.finish(ix)
	if err := ix.Validate(); err != nil {
		return nil, fmt.Errorf("built index: %w", err)
	}
	return ix, nil
}

// Overlay makes the index of a tree from the index of an earlier tree and the changed paths.
// It indexes again each Go package folder that holds a changed Go file. It runs the lens again on all files.
// A changed go.mod makes it index all Go packages again. The result equals Full on the same tree.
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
	if err := b.overlayFiles(ctx, ix, t, all, paths); err != nil {
		return nil, err
	}
	dirs := b.changedDirs(ix, all, paths)
	if err := b.overlayGo(ctx, ix, t, all, dirs); err != nil {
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

// changedDirs lists the Go package folders to index again. A changed go.mod gives all folders of the tree and of the index.
func (b *Builder) changedDirs(ix *Index, all []TreeFile, paths map[string]bool) map[string]bool {
	dirs := map[string]bool{}
	everything := false
	for p := range paths {
		if path.Base(p) == "go.mod" {
			everything = true
		}
		if b.gox.IsGoFile(p) {
			dirs[path.Dir(p)] = true
		}
	}
	if everything {
		for _, d := range b.gox.Dirs(all) {
			dirs[d] = true
		}
		for _, s := range ix.Symbols {
			dirs[path.Dir(s.File)] = true
		}
	}
	return dirs
}

// overlayGo drops the symbols of the folders and indexes the folders that still hold Go files.
func (b *Builder) overlayGo(ctx context.Context, ix *Index, t Tree, all []TreeFile, dirs map[string]bool) error {
	gone := map[string]bool{}
	ix.Symbols = slices.DeleteFunc(ix.Symbols, func(s Symbol) bool {
		if dirs[path.Dir(s.File)] {
			gone[s.ID] = true
			return true
		}
		return false
	})
	ix.Calls = slices.DeleteFunc(ix.Calls, func(c Call) bool { return gone[c.From] })
	ix.Errors = slices.DeleteFunc(ix.Errors, func(e IndexError) bool { return dirs[path.Dir(e.File)] })
	present := map[string]bool{}
	for _, d := range b.gox.Dirs(all) {
		present[d] = true
	}
	var todo []string
	for d := range dirs {
		if present[d] {
			todo = append(todo, d)
		}
	}
	slices.Sort(todo)
	if len(todo) > 0 {
		part, err := b.gox.Index(ctx, t, all, todo)
		if err != nil {
			return fmt.Errorf("index go: %w", err)
		}
		ix.Symbols = append(ix.Symbols, part.Symbols...)
		ix.Calls = append(ix.Calls, part.Calls...)
		ix.Errors = append(ix.Errors, part.Errors...)
	}
	ix.Indexers = []IndexerInfo{}
	if len(present) > 0 {
		ix.Indexers = append(ix.Indexers, IndexerInfo{Lang: "go", Version: GoIndexerVersion})
	}
	return nil
}

func (m *memoTree) Read(ctx context.Context, p string) ([]byte, error) {
	keep := strings.HasSuffix(p, ".go") || path.Base(p) == "go.mod"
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

// dropDangling removes the calls and loop facts that name an unknown symbol, and all impl edges.
func (ix *Index) dropDangling() {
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
