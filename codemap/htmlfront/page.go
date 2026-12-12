package htmlfront

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"github.com/oversire/arbor/codemap"
)

// pageRun is the result of the scan of one page.
type pageRun struct {
	path        string
	hash        string
	title, desc string
	lines       int
	facts       []codemap.Fact
	srcs        []ref
	scripts     []inline
}

// ref is a local <script src> path and the line of its tag.
type ref struct {
	line   int
	target string
}

// inline is the text of an inline script. line is the page line of its first byte.
type inline struct {
	line int
	src  []byte
}

// callSet merges the calls with the same From and To: the counts add up and the smallest line stays.
type callSet map[[2]string]*codemap.Call

// templateTag matches a template tag: {{ }}, {% %} or <% %>.
var templateTag = regexp.MustCompile(`(?s)\{\{.*?\}\}|\{%.*?%\}|<%.*?%>`)

// jsTypes are the type values of a script that runs as JS. An empty type is JS too.
var jsTypes = map[string]bool{ //nolint:gochecknoglobals // a fixed table
	"": true, "text/javascript": true, "application/javascript": true, "module": true, "text/babel": true, "text/jsx": true,
}

// scanPage reads the tokens of a page. The tokenizer accepts broken markup, so the scan never fails.
// The byte offset of a token is the sum of the Raw lengths before it, so the line of a token is 1 plus the
// newlines of the Raw bytes before it.
func scanPage(p string, src []byte) *pageRun {
	sum := sha256.Sum256(src)
	r := &pageRun{path: p, hash: hex.EncodeToString(sum[:])[:16], lines: lineCount(src)}
	z := html.NewTokenizer(bytes.NewReader(src))
	line, want := 1, ""
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return r
		}
		at := line
		raw := z.Raw()
		line += bytes.Count(raw, []byte{'\n'})
		next := ""
		switch tt {
		case html.TextToken:
			switch {
			case want == "script":
				r.scripts = append(r.scripts, inline{line: at, src: bytes.Clone(raw)})
			case want == "title" && r.title == "":
				r.title = limit(strings.Join(strings.Fields(string(z.Text())), " "), 300)
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			next = r.tag(z, at)
		}
		want = next
	}
}

// tag reads one start tag. It gives "script" or "title" when the next text token is the inline script or the
// title. The calls of TagName and TagAttr can change Raw, so the caller counts the lines first.
func (r *pageRun) tag(z *html.Tokenizer, line int) string {
	name, more := z.TagName()
	tag := string(name)
	attrs := map[string]string{}
	for more {
		var k, v []byte
		k, v, more = z.TagAttr()
		if _, ok := attrs[string(k)]; !ok {
			attrs[string(k)] = string(v)
		}
	}
	switch tag {
	case "title":
		return "title"
	case "script":
		return r.script(attrs, line)
	case "meta":
		if strings.EqualFold(attrs["name"], "description") && r.desc == "" {
			r.desc = firstSentence(attrs["content"])
		}
	case "link":
		rels := strings.Fields(strings.ToLower(attrs["rel"]))
		for _, rel := range []string{"stylesheet", "preload", "modulepreload"} {
			if slices.Contains(rels, rel) {
				r.external("html.link."+rel, attrs["href"], line, nil)
				break
			}
		}
	case "img", "iframe":
		var flags []string
		if !strings.EqualFold(strings.TrimSpace(attrs["loading"]), "lazy") {
			flags = []string{"no-lazy"}
		}
		r.external("html."+tag, attrs["src"], line, flags)
	case "form":
		r.external("html.form", attrs["action"], line, nil)
	}
	return ""
}

// script reads a <script> tag. With src, the text of the tag does not run, as in a browser: an external src gives
// a fact and a local src a call. Without src, it gives "script" when the type is JS.
func (r *pageRun) script(attrs map[string]string, line int) string {
	src, ok := attrs["src"]
	if !ok {
		if jsTypes[strings.ToLower(strings.TrimSpace(attrs["type"]))] {
			return "script"
		}
		return ""
	}
	host, local, ok := classify(src)
	switch {
	case ok && host != "":
		r.out("html.script", host, line, nil)
	case ok:
		r.srcs = append(r.srcs, ref{line: line, target: local})
	}
	return ""
}

// external adds an out fact when the value is an external URL. A local value gives nothing.
func (r *pageRun) external(value, raw string, line int, flags []string) {
	if host, _, ok := classify(raw); ok && host != "" {
		r.out(value, host, line, flags)
	}
}

func (r *pageRun) out(value, host string, line int, flags []string) {
	r.facts = append(r.facts, codemap.Fact{Kind: "out", Value: value, Detail: host, Line: line, Src: "static", Flags: flags})
}

// merge makes the Part of the page from the scan and the Parts of the inline scripts, in page order.
// The top-level code of the scripts is the page symbol. A second symbol with the same ID is dropped with its
// calls and queries: two scripts can declare the same name.
func (r *pageRun) merge(inl []*codemap.Part) *codemap.Part {
	id := r.path + "#__module__"
	page := codemap.Symbol{
		ID: id, Kind: "module", Name: path.Base(r.path), File: r.path, Lines: [2]int{1, r.lines},
		Signature: r.title, Purpose: r.desc, Exported: true, Test: codemap.IsTestPath(r.path), Hash: r.hash,
	}
	part := &codemap.Part{}
	if !page.Test {
		part.Entries = []codemap.Entry{{Symbol: id, Kind: "page", File: r.path, Line: 1}}
	}
	calls := callSet{}
	for _, s := range r.srcs {
		for _, t := range srcTargets(r.path, s.target) {
			calls.add(codemap.Call{From: id, To: t + "#__module__", Line: s.line, Count: 1, Via: "static"})
		}
	}
	facts := slices.Clone(r.facts)
	seen := map[string]bool{id: true}
	var syms []codemap.Symbol
	for _, p := range inl {
		dropped := map[string]bool{}
		for _, s := range p.Symbols {
			switch {
			case s.ID == id:
				facts = append(facts, s.Facts...)
			case seen[s.ID]:
				dropped[s.ID] = true
			default:
				seen[s.ID] = true
				syms = append(syms, s)
			}
		}
		for _, c := range p.Calls {
			if !dropped[c.From] {
				calls.add(c)
			}
		}
		for _, q := range p.Queries {
			if !dropped[q.Symbol] {
				part.Queries = append(part.Queries, q)
			}
		}
		part.Errors = append(part.Errors, p.Errors...)
	}
	page.Facts = codemap.SortFacts(facts)
	part.Symbols = append([]codemap.Symbol{page}, syms...)
	part.Calls = calls.sorted()
	return part
}

func (cs callSet) add(c codemap.Call) {
	key := [2]string{c.From, c.To}
	if old := cs[key]; old != nil {
		old.Count += c.Count
		old.Line = min(old.Line, c.Line)
		return
	}
	cs[key] = &c
}

// sorted gives the calls sorted by From, then To.
func (cs callSet) sorted() []codemap.Call {
	out := make([]codemap.Call, 0, len(cs))
	for _, c := range cs {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b codemap.Call) int {
		return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To))
	})
	return out
}

// classify reads a URL of an attribute. An http, https or // URL gives the host in lower case with the port, and
// no path or query. Another value with no scheme gives the local path without the query and the fragment.
// ok is false for an empty value, a fragment, a template tag, another scheme (data:, javascript:, mailto:, ...)
// or a URL that does not parse.
func classify(raw string) (host, local string, ok bool) {
	v := strings.TrimSpace(raw)
	if slices.ContainsFunc([]string{"{{", "{%", "<%"}, func(m string) bool { return strings.Contains(v, m) }) {
		return "", "", false
	}
	if strings.HasPrefix(v, "//") {
		v = "https:" + v
	}
	if i := strings.IndexAny(v, ":/?#"); i > 0 && v[i] == ':' {
		if scheme := strings.ToLower(v[:i]); scheme != "http" && scheme != "https" {
			return "", "", false
		}
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			return "", "", false
		}
		return strings.ToLower(u.Host), "", true
	}
	if i := strings.IndexAny(v, "?#"); i >= 0 {
		v = v[:i]
	}
	return "", v, v != ""
}

// srcTargets gives the repo paths that a local script path of a page can mean. A root-relative path gives one
// candidate for each folder from the folder of the page up to the root, because the web root is not known.
// dropDangling removes the paths that do not exist. A path that leaves the root is dropped.
func srcTargets(page, local string) []string {
	var out []string
	keep := func(p string) {
		if p != ".." && !strings.HasPrefix(p, "../") && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if !strings.HasPrefix(local, "/") {
		keep(path.Join(path.Dir(page), local))
		return out
	}
	for dir := path.Dir(page); ; dir = path.Dir(dir) {
		keep(path.Join(dir, local))
		if dir == "." {
			return out
		}
	}
}

// blankTemplates gives a copy of src in which each byte of each template tag, except a line break, is a space.
// The length and the lines do not change. With no tag, it gives src.
func blankTemplates(src []byte) []byte {
	locs := templateTag.FindAllIndex(src, -1)
	if locs == nil {
		return src
	}
	out := bytes.Clone(src)
	for _, l := range locs {
		for i := l[0]; i < l[1]; i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
	}
	return out
}

// firstSentence gives the first sentence of a text with the spaces collapsed, at most 200 runes.
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return limit(s, 200)
}

func limit(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// lineCount counts the lines as the builder does, with at least one line.
func lineCount(src []byte) int {
	n := bytes.Count(src, []byte{'\n'})
	if len(src) > 0 && src[len(src)-1] != '\n' {
		n++
	}
	return max(n, 1)
}
