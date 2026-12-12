package script

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Catalog holds the cost rules of one language. A change of the rules increases Version.
type Catalog struct {
	Version  int               `json:"version"`
	Lang     string            `json:"lang"`
	Dialects map[string]string `json:"dialects,omitempty"`
	Paths    []PathEntry       `json:"paths,omitempty"`
	Rules    []CatalogRule     `json:"rules"`

	byCallee map[string]*CatalogRule // module, callee: the rules with no method
	byMethod map[string]*CatalogRule // module, callee, method
	byAny    map[string]*CatalogRule // method: the any rules
	globs    []*regexp.Regexp        // one for each path entry
	roots    map[string]bool         // the first segment of each module of a rule or a dialect
}

// CatalogRule matches one call. Module is the import specifier without the "node:" prefix, or "" for a global name.
// Callee is the dotted path after the binding. Method is a method on a value that Callee makes ("*.m" has one
// property between). The other fields give the fact, the entry and the query of a match.
type CatalogRule struct {
	Module     string    `json:"module"`
	Callee     string    `json:"callee"`
	Method     string    `json:"method,omitempty"`
	Any        bool      `json:"any,omitempty"`
	Kind       string    `json:"kind"`
	Op         string    `json:"op,omitempty"`
	Verb       string    `json:"verb,omitempty"`
	Entry      string    `json:"entry,omitempty"`
	HTTPMethod string    `json:"http_method,omitempty"`
	MethodsKw  string    `json:"methods_kw,omitempty"`
	RouteArg   int       `json:"route_arg,omitempty"`
	HandlerArg int       `json:"handler_arg,omitempty"`
	SQLArg     int       `json:"sql_arg,omitempty"`
	DetailArg  int       `json:"detail_arg,omitempty"`
	ModeArg    int       `json:"mode_arg,omitempty"`
	Dialect    string    `json:"dialect,omitempty"`
	Flags      []string  `json:"flags,omitempty"`
	NeedsArg   *NeedsArg `json:"needs_arg,omitempty"`
}

// NeedsArg names an argument whose absence gives Flag. For JS, Arg is the 1-based position of an object that
// must have the property Name. For Python, Arg 0 means the keyword Name.
type NeedsArg struct {
	Name string `json:"name"`
	Arg  int    `json:"arg,omitempty"`
	Flag string `json:"flag"`
}

// PathEntry makes entries from the exports of the files that match Glob, a slash glob with "**" and "{a,b}".
// Kind is http or page. "default" in Exports names the default export.
type PathEntry struct {
	Glob    string   `json:"glob"`
	Kind    string   `json:"kind"`
	Exports []string `json:"exports"`
}

// ErrCatalog means that a catalog is not valid or not known.
var ErrCatalog = errors.New("script: invalid catalog")

//go:embed catalog/*.json
var catalogFS embed.FS

// LoadCatalog decodes and checks a catalog and builds its match index.
func LoadCatalog(b []byte) (*Catalog, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Catalog
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalog, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: data after the catalog", ErrCatalog)
	}
	if c.Version < 1 {
		return nil, fmt.Errorf("%w: version %d", ErrCatalog, c.Version)
	}
	if c.Lang != "js" && c.Lang != "py" {
		return nil, fmt.Errorf("%w: lang %q", ErrCatalog, c.Lang)
	}
	c.byCallee, c.byMethod, c.byAny = map[string]*CatalogRule{}, map[string]*CatalogRule{}, map[string]*CatalogRule{}
	c.roots = map[string]bool{}
	for m := range c.Dialects {
		c.roots[rootOf(m)] = true
	}
	for i := range c.Rules {
		if err := c.add(&c.Rules[i]); err != nil {
			return nil, fmt.Errorf("%w: rule %d: %w", ErrCatalog, i+1, err)
		}
	}
	for _, p := range c.Paths {
		re, err := globRegexp(p.Glob)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrCatalog, err)
		}
		c.globs = append(c.globs, re)
	}
	return &c, nil
}

// EmbeddedCatalog loads the catalog of a language from the binary: js or py.
func EmbeddedCatalog(lang string) (*Catalog, error) {
	b, err := catalogFS.ReadFile("catalog/" + lang + ".json")
	if err != nil {
		return nil, fmt.Errorf("%w: no catalog for %q", ErrCatalog, lang)
	}
	return LoadCatalog(b)
}

// add checks one rule and puts it in the index.
func (c *Catalog) add(r *CatalogRule) error {
	switch r.Kind {
	case "db", "disk", "in", "out", "proc", "wait", "conc", "cpu":
	default:
		return fmt.Errorf("kind %q", r.Kind)
	}
	if r.Op != "" && (len(r.Op) != 1 || !strings.Contains("RWDCSX", r.Op)) {
		return fmt.Errorf("op %q", r.Op)
	}
	if r.Entry != "" && r.RouteArg == 0 {
		return errors.New("entry without route_arg")
	}
	if r.Any && r.Method == "" {
		return errors.New("any without method")
	}
	if r.Verb != "" && r.Kind != "db" {
		return fmt.Errorf("verb on kind %s", r.Kind)
	}
	k := ruleKey(r.Module, r.Callee, r.Method)
	if r.Any {
		k = r.Method
	}
	idx := c.byCallee
	switch {
	case r.Any:
		idx = c.byAny
	case r.Method != "":
		idx = c.byMethod
	}
	if _, dup := idx[k]; dup {
		return fmt.Errorf("duplicate rule %s %s %s", r.Module, r.Callee, r.Method)
	}
	idx[k] = r
	c.roots[rootOf(r.Module)] = true
	return nil
}

// rootOf gives the first segment of a module: the part before the first "." or "/".
func rootOf(module string) string {
	if i := strings.IndexAny(module, "./"); i >= 0 {
		return module[:i]
	}
	return module
}

// knows tells whether a rule or a dialect names a module with the same first segment. Such a module is a library,
// not a path in the repo.
func (c *Catalog) knows(module string) bool {
	return c.roots[rootOf(module)]
}

func ruleKey(module, callee, method string) string {
	return module + "\x00" + callee + "\x00" + method
}

// callee gives the rule of a call of module.callee with no method.
func (c *Catalog) callee(module, callee string) *CatalogRule {
	return c.byCallee[ruleKey(module, callee, "")]
}

// method gives the rule of a method call on a value that module.callee makes. rest holds the properties after the
// value: one for "m", two for "*.m".
func (c *Catalog) method(module, callee string, rest []string) *CatalogRule {
	switch len(rest) {
	case 1:
		return c.byMethod[ruleKey(module, callee, rest[0])]
	case 2:
		return c.byMethod[ruleKey(module, callee, "*."+rest[1])]
	}
	return nil
}

// anyMethod gives the any rule of a method name.
func (c *Catalog) anyMethod(name string) *CatalogRule {
	return c.byAny[name]
}

// pathEntry gives the first path entry whose glob matches p.
func (c *Catalog) pathEntry(p string) (PathEntry, bool) {
	for i, re := range c.globs {
		if re.MatchString(p) {
			return c.Paths[i], true
		}
	}
	return PathEntry{}, false
}

// globRegexp turns a slash glob into a regexp: "**/" is zero or more folders, "**" is any text, "*" and "?" stay in
// one segment, and "{a,b}" is one of the words.
func globRegexp(g string) (*regexp.Regexp, error) {
	if g == "" {
		return nil, errors.New("empty glob")
	}
	var b strings.Builder
	b.WriteString("^")
	depth := 0
	for i := 0; i < len(g); i++ {
		switch ch := g[i]; {
		case strings.HasPrefix(g[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(g[i:], "**"):
			b.WriteString(".*")
			i++
		case ch == '*':
			b.WriteString("[^/]*")
		case ch == '?':
			b.WriteString("[^/]")
		case ch == '{':
			depth++
			b.WriteString("(?:")
		case ch == '}':
			if depth == 0 {
				return nil, fmt.Errorf("glob %q: } without {", g)
			}
			depth--
			b.WriteString(")")
		case ch == ',' && depth > 0:
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("glob %q: { without }", g)
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// dialectOf gives the dialect of the first import of modules that the catalog knows.
func (c *Catalog) dialectOf(modules []string) string {
	i := slices.IndexFunc(modules, func(m string) bool { return c.Dialects[m] != "" })
	if i < 0 {
		return ""
	}
	return c.Dialects[modules[i]]
}
