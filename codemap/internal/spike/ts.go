package spike

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

// TSProbe parses files with gotreesitter. Only four grammar packages are linked.
type TSProbe struct {
	Workers int
}

// LangStats is the result for one grammar.
type LangStats struct {
	Lang          string   `json:"lang"`
	Files         int      `json:"files"`
	Bytes         int64    `json:"bytes"`
	GrammarLoad   string   `json:"grammar_load"`
	Parse         Dist     `json:"parse"`
	FilesPerSec   float64  `json:"files_per_sec_workers"`
	MBPerSec      float64  `json:"mb_per_sec_workers"`
	ErrorFiles    int      `json:"error_files"`
	ErrorExamples []string `json:"error_examples,omitempty"`
	Deterministic bool     `json:"same_tree_twice"`
	ParallelSame  bool     `json:"same_tree_parallel"`
	AllocsPerFile float64  `json:"allocs_per_file"`
	BytesPerFile  float64  `json:"alloc_bytes_per_file"`
	SlowFiles     []string `json:"slow_files,omitempty"`
	Nodes         int64    `json:"nodes"`
	MissingFiles  int      `json:"missing_files"`
	StoppedEarly  int      `json:"stopped_early_files"`
	Funcs         int64    `json:"function_nodes"`
	Calls         int64    `json:"call_nodes"`
}

// TSStats holds the result for each language.
type TSStats struct {
	Langs   []LangStats `json:"langs"`
	Workers int         `json:"workers"`
}

type treeInfo struct {
	hash         [32]byte
	errors       int
	nodes        int
	funcs, calls int
}

// langOf maps an extension to a grammar name. An unknown extension gives "".
func langOf(path string) string {
	switch filepath.Ext(path) {
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".py":
		return "python"
	}
	return ""
}

func grammar(lang string) *gotreesitter.Language {
	switch lang {
	case "javascript":
		return javascript.Language()
	case "typescript":
		return typescript.Language()
	case "tsx":
		return tsx.Language()
	}
	return python.Language()
}

// Run parses each file twice in one thread, then once again with the workers.
func (p *TSProbe) Run(ctx context.Context, files []string) (*TSStats, error) {
	by := map[string][]string{}
	for _, f := range files {
		l := langOf(f)
		if l == "" {
			return nil, fmt.Errorf("unknown extension: %s", f)
		}
		by[l] = append(by[l], f)
	}
	workers := p.Workers
	if workers == 0 {
		workers = 8
	}
	st := &TSStats{Workers: workers}
	for _, lang := range []string{"javascript", "typescript", "tsx", "python"} {
		if len(by[lang]) == 0 {
			continue
		}
		ls, err := p.lang(ctx, lang, by[lang], workers)
		if err != nil {
			return nil, err
		}
		st.Langs = append(st.Langs, *ls)
	}
	return st, nil
}

func (p *TSProbe) lang(ctx context.Context, lang string, files []string, workers int) (*LangStats, error) {
	srcs := make([][]byte, len(files))
	ls := &LangStats{Lang: lang, Files: len(files)}
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f, err)
		}
		srcs[i] = b
		ls.Bytes += int64(len(b))
	}
	t0 := time.Now()
	g := grammar(lang)
	parser := gotreesitter.NewParser(g)
	if _, err := parser.Parse([]byte("x")); err != nil { // forces the lazy tables
		return nil, fmt.Errorf("warm up %s: %w", lang, err)
	}
	ls.GrammarLoad = time.Since(t0).String()

	// Sequential pass: time the first parse of each file, then parse it again for the hash check.
	times := make([]time.Duration, len(files))
	first := make([]treeInfo, len(files))
	var m0, m1 runtime.MemStats
	var allocMallocs, allocBytes uint64
	ls.Deterministic = true
	for i, src := range srcs {
		if err := ctx.Err(); err != nil {
			return nil, err //nolint:wrapcheck // spike
		}
		runtime.ReadMemStats(&m0)
		t := time.Now()
		tree, err := parser.Parse(src)
		times[i] = time.Since(t)
		runtime.ReadMemStats(&m1)
		allocMallocs += m1.Mallocs - m0.Mallocs
		allocBytes += m1.TotalAlloc - m0.TotalAlloc
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", files[i], err)
		}
		first[i] = inspect(tree, g)
		ls.Nodes += int64(first[i].nodes)
		ls.Funcs += int64(first[i].funcs)
		ls.Calls += int64(first[i].calls)
		if tree.RootNode().HasErrorOrMissing() && first[i].errors == 0 {
			ls.MissingFiles++
		}
		if tree.ParseStoppedEarly() {
			ls.StoppedEarly++
		}
		tree.Release()
		tree2, err := parser.Parse(src)
		if err != nil {
			return nil, fmt.Errorf("parse %s again: %w", files[i], err)
		}
		if inspect(tree2, g).hash != first[i].hash {
			ls.Deterministic = false
		}
		tree2.Release()
		if first[i].errors > 0 {
			ls.ErrorFiles++
			if len(ls.ErrorExamples) < 5 {
				ls.ErrorExamples = append(ls.ErrorExamples, files[i])
			}
		}
	}
	ls.Parse = NewDist(times)
	ls.AllocsPerFile = float64(allocMallocs) / float64(len(files))
	ls.BytesPerFile = float64(allocBytes) / float64(len(files))
	for i, d := range times {
		if d > 10*ls.Parse.P50 && d > 20*time.Millisecond && len(ls.SlowFiles) < 5 {
			ls.SlowFiles = append(ls.SlowFiles, fmt.Sprintf("%s %s", files[i], d))
		}
	}
	return ls, p.parallel(ctx, ls, g, srcs, first, workers)
}

// parallel parses all files with the workers. Each worker has its own parser. The timed pass does not hash.
// A second pass compares the hashes with the sequential pass.
func (p *TSProbe) parallel(ctx context.Context, ls *LangStats, g *gotreesitter.Language, srcs [][]byte, first []treeInfo, workers int) error {
	ls.ParallelSame = true
	run := func(check bool) time.Duration {
		var mu sync.Mutex
		next := 0
		var wg sync.WaitGroup
		start := time.Now()
		for range workers {
			wg.Go(func() {
				parser := gotreesitter.NewParser(g)
				for {
					mu.Lock()
					i := next
					next++
					mu.Unlock()
					if i >= len(srcs) || ctx.Err() != nil {
						return
					}
					tree, err := parser.Parse(srcs[i])
					if err != nil || (check && inspect(tree, g).hash != first[i].hash) {
						mu.Lock()
						ls.ParallelSame = false
						mu.Unlock()
					}
					if tree != nil {
						tree.Release()
					}
				}
			})
		}
		wg.Wait()
		return time.Since(start)
	}
	var best time.Duration
	for range 5 { // best of five: the pass is short
		if d := run(false); best == 0 || d < best {
			best = d
		}
	}
	run(true)
	ls.FilesPerSec = float64(len(srcs)) / best.Seconds()
	ls.MBPerSec = float64(ls.Bytes) / 1e6 / best.Seconds()
	return nil
}

// inspect hashes the tree shape: the symbol and the byte range of each node, in order.
func inspect(t *gotreesitter.Tree, g *gotreesitter.Language) treeInfo {
	h := sha256.New()
	var info treeInfo
	var buf [12]byte
	var walk func(n *gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		info.nodes++
		if n.IsError() {
			info.errors++
		}
		if n.IsNamed() {
			switch n.Type(g) {
			case "function_definition", "function_declaration", "method_definition", "arrow_function", "function_expression", "generator_function_declaration":
				info.funcs++
			case "call", "call_expression":
				info.calls++
			}
		}
		binary.LittleEndian.PutUint32(buf[0:], uint32(n.Symbol()))
		binary.LittleEndian.PutUint32(buf[4:], n.StartByte())
		binary.LittleEndian.PutUint32(buf[8:], n.EndByte())
		h.Write(buf[:])
		for i := range n.ChildCount() {
			walk(n.Child(i))
		}
	}
	walk(t.RootNode())
	copy(info.hash[:], h.Sum(nil))
	return info
}

// ScanResult is the result of one parallel parse of many files.
type ScanResult struct {
	Files, ErrorFiles int
	Bytes             int64
	Elapsed           time.Duration
}

// Scan reads and parses the files with the workers. Each worker keeps one parser for each grammar.
func (p *TSProbe) Scan(ctx context.Context, files []string) (*ScanResult, error) {
	workers := max(p.Workers, 1)
	res := &ScanResult{Files: len(files)}
	var mu sync.Mutex
	next := 0
	var firstErr error
	var wg sync.WaitGroup
	start := time.Now()
	for range workers {
		wg.Go(func() {
			parsers := map[string]*gotreesitter.Parser{}
			for {
				mu.Lock()
				i := next
				next++
				mu.Unlock()
				if i >= len(files) || ctx.Err() != nil {
					return
				}
				lang := langOf(files[i])
				src, err := os.ReadFile(files[i])
				if err == nil && lang == "" {
					err = fmt.Errorf("unknown extension: %s", files[i])
				}
				var tree *gotreesitter.Tree
				if err == nil {
					ps := parsers[lang]
					if ps == nil {
						ps = gotreesitter.NewParser(grammar(lang))
						parsers[lang] = ps
					}
					tree, err = ps.Parse(src)
				}
				mu.Lock()
				if err != nil && firstErr == nil {
					firstErr = err
				}
				if tree != nil {
					res.Bytes += int64(len(src))
					if tree.RootNode().HasError() {
						res.ErrorFiles++
					}
				}
				mu.Unlock()
				if tree != nil {
					tree.Release()
				}
			}
		})
	}
	wg.Wait()
	res.Elapsed = time.Since(start)
	return res, firstErr
}
