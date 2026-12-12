// Package htmlfront is the front end of HTML pages. It reads a page with the tokenizer of golang.org/x/net/html.
//
// A page is an entry and a module symbol. Its external scripts, style sheets, images, frames and form targets are
// out facts with the host. A local <script src> is a call to the module of the file. An inline script goes to the
// JS front end through InlineIndexer. The core package of codemap does not import this package.
package htmlfront

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/oversire/arbor/codemap"
)

// HTMLVersion is the version of the HTML output. A change of the output increases it.
const HTMLVersion = 1

// maxBytes is the size limit of a page. A larger page gives one IndexError and no symbols.
const maxBytes = 1 << 20

// InlineIndexer indexes a script that sits in another file. It must be safe for concurrent use.
type InlineIndexer interface {
	Version() int
	CatalogVersion() int
	IndexInline(ctx context.Context, page string, line int, src []byte) (*codemap.Part, error)
}

// Front is the html front end. It is safe for concurrent use.
type Front struct {
	js InlineIndexer
}

// New makes the html front end. With a nil js, the inline scripts are not indexed.
func New(js InlineIndexer) *Front {
	return &Front{js: js}
}

func (f *Front) Lang() string { return "html" }

// Version adds the version of the JS output, so a new JS version makes the stored HTML output stale.
func (f *Front) Version() int {
	if f.js == nil {
		return HTMLVersion
	}
	return HTMLVersion + f.js.Version()
}

// CatalogVersion gives the version of the JS catalog, or 0 without a JS front end.
func (f *Front) CatalogVersion() int {
	if f.js == nil {
		return 0
	}
	return f.js.CatalogVersion()
}

// Owns tells whether a file list holds a page. It reads only the paths.
func (f *Front) Owns(files []codemap.TreeFile) bool {
	return slices.ContainsFunc(files, func(tf codemap.TreeFile) bool { return claims(tf.Path) })
}

// Units gives one unit for each page, sorted by ID. The Part of a page depends only on its text.
// It does not read the tree.
func (f *Front) Units(_ context.Context, _ codemap.Tree, files []codemap.TreeFile) ([]codemap.Unit, error) {
	var units []codemap.Unit
	for _, tf := range files {
		if claims(tf.Path) {
			units = append(units, codemap.Unit{ID: tf.Path, Files: []string{tf.Path}, Key: codemap.UnitKey(tf)})
		}
	}
	slices.SortFunc(units, func(a, b codemap.Unit) int { return strings.Compare(a.ID, b.ID) })
	return units, nil
}

// Global is always false: no file changes the output of all pages.
func (f *Front) Global(string) bool { return false }

// Index indexes the pages of the units. Broken markup never gives an error.
// Only ctx, a read error that is not ErrNotFound, or an error of the inline indexer gives an error.
func (f *Front) Index(ctx context.Context, t codemap.Tree, _ []codemap.TreeFile, units []string) (*codemap.Part, error) {
	out := &codemap.Part{}
	for _, p := range units {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		src, err := t.Read(ctx, p)
		if errors.Is(err, codemap.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		part, err := f.page(ctx, p, src)
		if err != nil {
			return nil, err
		}
		out.Symbols = append(out.Symbols, part.Symbols...)
		out.Calls = append(out.Calls, part.Calls...)
		out.Errors = append(out.Errors, part.Errors...)
		out.Entries = append(out.Entries, part.Entries...)
		out.Queries = append(out.Queries, part.Queries...)
	}
	return out, nil
}

// page indexes one page and its inline scripts.
func (f *Front) page(ctx context.Context, p string, src []byte) (*codemap.Part, error) {
	if len(src) > maxBytes {
		return &codemap.Part{Errors: []codemap.IndexError{{File: p, Line: 1, Message: "skip: file is larger than 1 MiB"}}}, nil
	}
	r := scanPage(p, src)
	var inl []*codemap.Part
	if f.js != nil {
		for _, s := range r.scripts {
			part, err := f.js.IndexInline(ctx, p, s.line, blankTemplates(s.src))
			if err != nil {
				return nil, fmt.Errorf("inline script of %s: %w", p, err)
			}
			inl = append(inl, part)
		}
	}
	return r.merge(inl), nil
}

// claims tells whether a path is a page: .html or .htm in any case, not in node_modules, vendor or a hidden
// folder. A path with a space or a # cannot give a valid symbol ID, so it is not a page.
func claims(p string) bool {
	if ext := strings.ToLower(path.Ext(p)); ext != ".html" && ext != ".htm" {
		return false
	}
	if strings.ContainsFunc(p, unicode.IsSpace) || strings.Contains(p, "#") {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "node_modules" || seg == "vendor" || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}
