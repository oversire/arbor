package codemap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"
)

// Frontend indexes one language. The builder gives each file to the first front end that claims it.
type Frontend interface {
	// Lang gives the language name: "go", later "dbt", "sql", "js", "py", "html".
	Lang() string
	// Version gives the version of the output. A change of the output increases it.
	Version() int
	// Owns reads only the paths. It is true when Units gives at least one unit.
	Owns(files []TreeFile) bool
	// Units gives the units of the files that the front end claims, sorted by ID.
	// files is the file list of the tree without the files that an earlier front end claims.
	// Only a tree error or ctx gives an error.
	Units(ctx context.Context, t Tree, files []TreeFile) ([]Unit, error)
	// Global tells whether a change of the file makes all units of the front end stale.
	Global(path string) bool
	// Index indexes the units with the given IDs. A parse error goes in Part.Errors.
	// Only a tree error or ctx gives an error.
	Index(ctx context.Context, t Tree, files []TreeFile, units []string) (*Part, error)
}

// CatalogVersioned is a front end with a cost catalog. An index with an older catalog version is stale.
type CatalogVersioned interface {
	CatalogVersion() int
}

// QueryAnalyzer turns the SQL text of a Query into query facts and tables. The builder is its consumer.
type QueryAnalyzer interface {
	// Analyzer names the analyzer and its version, for example "polyglot/0.14.5+lite.1", or "none" for the fallback.
	// It does no I/O.
	Analyzer() string
	// Analyze gives the facts and tables of q. Only ctx.Err() gives an error.
	Analyze(ctx context.Context, q Query) ([]Fact, []Table, error)
}

// QuerySource is a front end whose Parts can hold Queries. The builder records the analyzer in its IndexerInfo.
type QuerySource interface {
	MakesQueries() bool
}

// DialectSource is a front end whose SQL has a dialect. The builder records it in the IndexerInfo of the front end.
// from is manifest, profiles or default. Only a tree error or ctx gives an error.
type DialectSource interface {
	Dialect(ctx context.Context, t Tree, files []TreeFile) (dialect, from string, err error)
}

// Outside reads files of the worktree folder that are not in the tree, for example dbt_packages/.
// A front end gets it with a type assertion on its Tree.
type Outside interface {
	// ReadOutside reads a file under the worktree folder. A missing file or a path that leaves the folder gives ErrNotFound.
	ReadOutside(ctx context.Context, path string) ([]byte, error)
	// ListOutside lists the files under dir, relative to the worktree folder, sorted. Hash is a stamp of the size
	// and the modification time ("<size>-<unix nanoseconds>"), not a blob hash. A missing folder gives no files.
	ListOutside(ctx context.Context, dir string) ([]TreeFile, error)
}

// Unit is the part of the tree that one Index call can index alone.
// ID is the Go package folder, or the file path for the other front ends. Files holds the claimed files, sorted.
// Key covers the files of the unit and the Global files that the Part depends on. An empty Key means "do not cache".
type Unit struct {
	ID    string
	Files []string
	Key   string
}

// Part is the result of a front end run. The builder fills tests and test_count.
type Part struct {
	Symbols []Symbol
	Calls   []Call
	Errors  []IndexError
	Entries []Entry // routes, main, exposures, pages
	Tables  []Table // tables, views, models
	Queries []Query // SQL text in code. The index does not keep it.
}

// clone gives a deep copy.
func (p *Part) clone() *Part {
	return &Part{
		Symbols: cloneSymbols(p.Symbols), Calls: slices.Clone(p.Calls), Errors: slices.Clone(p.Errors),
		Entries: slices.Clone(p.Entries), Tables: cloneTables(p.Tables), Queries: slices.Clone(p.Queries),
	}
}

// Query is an SQL text that a symbol runs.
type Query struct {
	Symbol, File string
	Line         int
	Text         string
	Dialect      string
	InLoop       bool
}

// UnitKey gives the hex SHA-256 of the lines "path:hash", in the given order.
// Give it the files of the unit and the Global files that the Part depends on.
func UnitKey(files ...TreeFile) string {
	h := sha256.New()
	for _, f := range files {
		h.Write([]byte(f.Path + ":" + f.Hash + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// IsTestPath tells whether a file holds test code by its path.
// For Go, only a _test.go file is a test file. The other rules apply to the other languages.
func IsTestPath(p string) bool {
	base := path.Base(p)
	ext := path.Ext(base)
	if ext == ".go" {
		return strings.HasSuffix(base, "_test.go")
	}
	stem := strings.TrimSuffix(base, ext)
	if strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") {
		return true
	}
	if ext == ".py" && (strings.HasPrefix(base, "test_") || strings.HasSuffix(stem, "_test")) {
		return true
	}
	for dir := range strings.SplitSeq(path.Dir(p), "/") {
		if dir == "__tests__" || (dir == "tests" && (ext == ".py" || ext == ".sql")) {
			return true
		}
	}
	return false
}
