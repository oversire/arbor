// Package sqlfront is the front end for .sql files and the query analyzer for all SQL text.
//
// The front end makes one symbol for each .sql file outside a dbt project, with a db fact and a Query for each
// statement. It does not call the library. The analyzer (analyze.go) turns each Query into query facts and tables
// with the polyglot library, and falls back to a tokenizer for the tables when the library is not there.
package sqlfront

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/polyglot"
)

// Version is the version of the output of the front end and of the analyzer rules.
const Version = 1

// Options configures a SQL. A nil Lib means the fallback only. A nil Cache means no disk cache.
// MaxBytes 0 means 256 KiB: a longer SQL text gives no facts and no tables.
type Options struct {
	Lib      *polyglot.Lazy
	Cache    *codemap.DiskCache
	MaxBytes int
}

// SQL is the front end of .sql files and the QueryAnalyzer of all SQL text.
type SQL struct {
	o    Options
	log  *slog.Logger
	mem  *memo
	warn sync.Once
}

// statement is one SQL statement of a file. line is the line of its first character that is not a space or a comment.
type statement struct {
	text string
	line int
}

// memo is an LRU of reduced analyses by cache key, in front of the disk cache.
type memo struct {
	mu    sync.Mutex
	limit int
	order *list.List
	items map[string]*list.Element
}

type memoEntry struct {
	key string
	r   reduced
}

const (
	defaultMaxBytes = 256 << 10
	memoSize        = 4096
	maxSignature    = 300
	dbtProject      = "dbt_project.yml"
)

// New gives a SQL with the options.
func New(o Options) *SQL {
	if o.MaxBytes <= 0 {
		o.MaxBytes = defaultMaxBytes
	}
	return &SQL{o: o, log: slog.Default().With("source", "sqlfront"), mem: newMemo(memoSize)}
}

func (s *SQL) Lang() string { return "sql" }

func (s *SQL) Version() int { return Version }

// MakesQueries is true: each statement of a file is a Query.
func (s *SQL) MakesQueries() bool { return true }

// Owns tells whether a .sql file is outside each dbt folder. It reads only the paths.
func (s *SQL) Owns(files []codemap.TreeFile) bool {
	return len(sqlFiles(files)) > 0
}

// Units gives one unit for each .sql file outside each dbt folder, sorted by ID. It does not read the tree.
func (s *SQL) Units(_ context.Context, _ codemap.Tree, files []codemap.TreeFile) ([]codemap.Unit, error) {
	sqls := sqlFiles(files)
	units := make([]codemap.Unit, len(sqls))
	for i, f := range sqls {
		units[i] = codemap.Unit{ID: f.Path, Files: []string{f.Path}, Key: codemap.UnitKey(f)}
	}
	return units, nil
}

// Global is false: a file depends on no other file.
func (s *SQL) Global(string) bool { return false }

// Index makes one script symbol for each file, with a db fact and a Query for each statement.
// Only a tree error or ctx gives an error.
func (s *SQL) Index(ctx context.Context, t codemap.Tree, _ []codemap.TreeFile, units []string) (*codemap.Part, error) {
	part := &codemap.Part{}
	for _, p := range units {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		src, err := t.Read(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		indexFile(p, src, part)
	}
	return part, nil
}

// indexFile adds the symbol and the queries of one file to part.
func indexFile(p string, src []byte, part *codemap.Part) {
	base := path.Base(p)
	name := base[:len(base)-len(path.Ext(base))]
	sum := sha256.Sum256(src)
	sym := codemap.Symbol{
		ID: p + "#" + name, Kind: "script", Name: name, File: p, Lines: [2]int{1, lineCount(src)},
		Hash: hex.EncodeToString(sum[:])[:16],
	}
	stmts := splitStatements(string(src))
	if len(stmts) > 0 {
		first, _, _ := strings.Cut(stmts[0].text, "\n")
		sym.Signature = limit(strings.TrimSpace(first), maxSignature)
	}
	for _, st := range stmts {
		if value, detail, ok := codemap.SQLFact(st.text); ok {
			sym.Facts = append(sym.Facts, codemap.Fact{Kind: "db", Value: value, Detail: detail, Line: st.line, Src: "static"})
		}
		part.Queries = append(part.Queries, codemap.Query{Symbol: sym.ID, File: p, Line: st.line, Text: st.text})
	}
	part.Symbols = append(part.Symbols, sym)
}

// sqlFiles gives the .sql files (no case) that are not in a dbt folder: a folder that holds a dbt_project.yml,
// or a folder below it. The result is sorted by path.
func sqlFiles(files []codemap.TreeFile) []codemap.TreeFile {
	dbt := map[string]bool{}
	for _, f := range files {
		if path.Base(f.Path) == dbtProject {
			dbt[path.Dir(f.Path)] = true
		}
	}
	var out []codemap.TreeFile
	for _, f := range files {
		if strings.EqualFold(path.Ext(f.Path), ".sql") && !inDbt(dbt, path.Dir(f.Path)) {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b codemap.TreeFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// inDbt tells whether dir or a parent of dir is a dbt folder.
func inDbt(dbt map[string]bool, dir string) bool {
	if len(dbt) == 0 {
		return false
	}
	for d := dir; ; d = path.Dir(d) {
		if dbt[d] {
			return true
		}
		if d == "." || d == "/" {
			return false
		}
	}
}

// splitter is the state of one splitStatements run. start is the offset of the current statement, or -1.
type splitter struct {
	src       string
	out       []statement
	start     int
	startLine int
	line      int
}

// splitStatements splits src at each ";" outside of quotes, comments and dollar bodies ($tag$...$tag$).
// It drops an empty statement. The text of a statement starts at its first character that is not a space or a
// comment, and has no ";".
func splitStatements(src string) []statement {
	sp := &splitter{src: src, start: -1, line: 1}
	for i := 0; i < len(src); {
		i = sp.step(i)
	}
	sp.emit(len(src))
	return sp.out
}

// step reads the token at i and gives the index after it.
func (sp *splitter) step(i int) int {
	switch c := sp.src[i]; c {
	case '\n':
		sp.line++
		return i + 1
	case ' ', '\t', '\r', '\f':
		return i + 1
	case ';':
		sp.emit(i)
		return i + 1
	}
	if next, ok := sp.skipped(i); ok {
		return next
	}
	sp.mark(i)
	return i + 1
}

// skipped reads a comment, a quote or a dollar body at i and gives the index after it. Other tokens give false.
func (sp *splitter) skipped(i int) (int, bool) {
	src, c := sp.src, sp.src[i]
	switch {
	case c == '-' && strings.HasPrefix(src[i:], "--"):
		if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
			return i + j, true // the next step reads the newline and counts it
		}
		return len(src), true
	case c == '/' && strings.HasPrefix(src[i:], "/*"):
		return sp.skip(i+2, "*/"), true
	case c == '\'' || c == '"' || c == '`':
		sp.mark(i)
		return sp.skip(i+1, string(c)), true
	case c == '$':
		if tag := dollarTag(src[i:]); tag != "" {
			sp.mark(i)
			return sp.skip(i+len(tag), tag), true
		}
	}
	return 0, false
}

// mark starts a statement at i when none is open.
func (sp *splitter) mark(i int) {
	if sp.start < 0 {
		sp.start, sp.startLine = i, sp.line
	}
}

// emit ends the open statement at end.
func (sp *splitter) emit(end int) {
	if sp.start >= 0 {
		if text := strings.TrimSpace(sp.src[sp.start:end]); text != "" {
			sp.out = append(sp.out, statement{text: text, line: sp.startLine})
		}
	}
	sp.start = -1
}

// skip gives the index after the first end marker at i or later (the end of src when there is none), and counts
// the lines on the way.
func (sp *splitter) skip(i int, end string) int {
	next := len(sp.src)
	if j := strings.Index(sp.src[i:], end); j >= 0 {
		next = i + j + len(end)
	}
	sp.line += strings.Count(sp.src[i:next], "\n")
	return next
}

// dollarTag gives the tag of a dollar body ($$ or $name$) at the start of s, or "".
func dollarTag(s string) string {
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '$':
			return s[:i+1]
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || (i > 1 && c >= '0' && c <= '9'):
		default:
			return ""
		}
	}
	return ""
}

// lineCount gives the count of lines of src, at least 1.
func lineCount(src []byte) int {
	n := strings.Count(string(src), "\n")
	if len(src) > 0 && src[len(src)-1] != '\n' {
		n++
	}
	return max(n, 1)
}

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

func newMemo(limit int) *memo {
	return &memo{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

func (m *memo) get(key string) (reduced, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.items[key]
	if !ok {
		return reduced{}, false
	}
	m.order.MoveToFront(e)
	return e.Value.(*memoEntry).r, true
}

// put keeps r. It drops the oldest entry when the memo is full.
func (m *memo) put(key string, r reduced) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.items[key]; ok {
		e.Value.(*memoEntry).r = r
		m.order.MoveToFront(e)
		return
	}
	m.items[key] = m.order.PushFront(&memoEntry{key: key, r: r})
	if m.order.Len() > m.limit {
		last := m.order.Back()
		m.order.Remove(last)
		delete(m.items, last.Value.(*memoEntry).key)
	}
}
