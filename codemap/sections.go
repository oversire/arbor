package codemap

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Lens groups the files of a repo into sections.
// Assign returns the sections with their file and line totals, and the files with Section set.
// The builder adds the symbol totals.
type Lens interface {
	Name() string
	Assign(files []File) ([]Section, []File)
}

// FolderLens makes one section for each folder that holds a file, plus its parents.
// Root is the name of the section ".".
type FolderLens struct{ Root string }

// Area is one entry of .atlas/areas.yaml.
type Area struct {
	Name, Kind string
	Paths      []string
}

// AreaLens groups files by the first area with a matching glob.
type AreaLens struct {
	areas []Area
	root  string
}

const areasPath = ".atlas/areas.yaml"

const unassigned = "_unassigned"

func (f FolderLens) Name() string { return "folder" }

func (f FolderLens) Assign(files []File) ([]Section, []File) {
	sc := newSectionSet(f.Root)
	out := slices.Clone(files)
	for i := range out {
		id := path.Dir(out[i].Path)
		out[i].Section = id
		sc.ensure(id, folderParent)
		sc.add(id, out[i].Lines, folderParent)
	}
	return sc.sections(), out
}

func NewAreaLens(root string, areas []Area) *AreaLens {
	return &AreaLens{areas: areas, root: root}
}

func (l *AreaLens) Name() string { return "area" }

func (l *AreaLens) Assign(files []File) ([]Section, []File) {
	sc := newSectionSet(l.root)
	kinds := map[string]string{}
	for _, a := range l.areas {
		kinds[a.Name] = a.Kind
	}
	out := slices.Clone(files)
	for i := range out {
		id := l.match(out[i].Path)
		out[i].Section = id
		sc.ensure(id, areaParent)
		sc.add(id, out[i].Lines, areaParent)
	}
	for id, kind := range kinds {
		if _, ok := sc.byID[id]; ok {
			sc.byID[id].Kind = kind
		}
	}
	return sc.sections(), out
}

func (l *AreaLens) match(file string) string {
	for _, a := range l.areas {
		for _, p := range a.Paths {
			if matchGlob(p, file) {
				return a.Name
			}
		}
	}
	return unassigned
}

// LensFor gives an AreaLens when the tree holds .atlas/areas.yaml, else a FolderLens.
func LensFor(ctx context.Context, t Tree, root string) (Lens, error) {
	b, err := t.Read(ctx, areasPath)
	if errors.Is(err, ErrNotFound) {
		return FolderLens{Root: root}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", areasPath, err)
	}
	areas, err := ParseAreas(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", areasPath, err)
	}
	return NewAreaLens(root, areas), nil
}

// sectionSet collects sections while a lens assigns files.
type sectionSet struct {
	root *Section
	byID map[string]*Section
}

// ensure makes the section and its parents.
func (s *sectionSet) ensure(id string, parentOf func(string) string) {
	for id != "." && id != "" {
		if _, ok := s.byID[id]; ok {
			return
		}
		name := id
		if i := strings.LastIndex(id, "/"); i >= 0 {
			name = id[i+1:]
		}
		parent := parentOf(id)
		if id == unassigned {
			name = "No area"
		}
		s.byID[id] = &Section{ID: id, Parent: parent, Name: name}
		id = parent
	}
}

// add counts a file in the section and in all its parents.
func (s *sectionSet) add(id string, lines int, parentOf func(string) string) {
	for id != "" {
		sec := s.byID[id]
		sec.Files++
		sec.Lines += lines
		if id == "." {
			return
		}
		id = parentOf(id)
	}
}

func (s *sectionSet) sections() []Section {
	out := make([]Section, 0, len(s.byID))
	for _, sec := range s.byID {
		out = append(out, *sec)
	}
	slices.SortFunc(out, func(a, b Section) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// ParseAreas reads the YAML subset of .atlas/areas.yaml: comments, "version: 1" and
// "areas:" with a list of maps. Each map has name, kind and paths (a block list or a flow list).
// Any other YAML gives ErrInvalid with the line number.
func ParseAreas(b []byte) ([]Area, error) {
	p := &areaParser{}
	for i, raw := range strings.Split(string(b), "\n") {
		p.n = i + 1
		if err := p.line(strings.TrimRight(raw, "\r")); err != nil {
			return nil, fmt.Errorf("%w: line %d: %s", ErrInvalid, p.n, err)
		}
	}
	if err := p.finish(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	return p.areas, nil
}

// areaParser holds the state of ParseAreas, line by line.
type areaParser struct {
	n          int
	version    bool
	inAreas    bool
	sawAreas   bool
	itemIndent int // column of "-" of the first item, -1 before it
	keyIndent  int // column of the keys of an item
	areas      []Area
	cur        *Area
	keys       map[string]bool
	inPaths    bool
	names      map[string]bool
}

func (p *areaParser) line(raw string) error {
	text := stripComment(raw)
	body := strings.TrimLeft(text, " ")
	if strings.TrimSpace(body) == "" {
		return nil
	}
	if strings.HasPrefix(body, "\t") {
		return errors.New("tab in the indent")
	}
	indent := len(text) - len(body)
	body = strings.TrimRight(body, " ")
	if indent == 0 && (!p.inAreas || !strings.HasPrefix(body, "-")) {
		return p.top(body)
	}
	if !p.inAreas {
		return errors.New("indented line outside areas")
	}
	return p.inside(indent, body)
}

func (p *areaParser) top(body string) error {
	p.inAreas, p.inPaths = false, false
	key, val, err := splitKey(body)
	if err != nil {
		return err
	}
	switch key {
	case "version":
		if p.version {
			return errors.New(`duplicate key "version"`)
		}
		if val != "1" {
			return fmt.Errorf("version must be 1, got %q", val)
		}
		p.version = true
	case "areas":
		if p.sawAreas {
			return errors.New(`duplicate key "areas"`)
		}
		if val != "" {
			return errors.New(`"areas" takes a list on the next lines`)
		}
		p.sawAreas, p.inAreas, p.itemIndent = true, true, -1
		p.names = map[string]bool{}
	default:
		return fmt.Errorf("unknown key %q", key)
	}
	return nil
}

func (p *areaParser) inside(indent int, body string) error {
	if strings.HasPrefix(body, "- ") || body == "-" {
		switch {
		case p.itemIndent < 0 || indent == p.itemIndent:
			p.itemIndent = indent
			return p.newItem(indent, strings.TrimSpace(body[1:]))
		case p.inPaths && indent > p.itemIndent:
			return p.addPath(strings.TrimSpace(body[1:]))
		default:
			return errors.New("unexpected list item")
		}
	}
	if p.cur == nil || indent != p.keyIndent {
		return errors.New("unexpected indent")
	}
	return p.key(body)
}

func (p *areaParser) newItem(indent int, rest string) error {
	if err := p.closeItem(); err != nil {
		return err
	}
	p.areas = append(p.areas, Area{})
	p.cur = &p.areas[len(p.areas)-1]
	p.keys = map[string]bool{}
	p.inPaths = false
	p.keyIndent = indent + 2
	if rest == "" {
		return errors.New("empty list item")
	}
	return p.key(rest)
}

func (p *areaParser) key(body string) error {
	key, val, err := splitKey(body)
	if err != nil {
		return err
	}
	if p.keys[key] {
		return fmt.Errorf("duplicate key %q", key)
	}
	p.keys[key] = true
	p.inPaths = false
	switch key {
	case "name":
		s, err := scalar(val)
		if err != nil || s == "" {
			return fmt.Errorf("bad name %q", val)
		}
		p.cur.Name = s
	case "kind":
		s, err := scalar(val)
		if err != nil || (s != "core" && s != "feature") {
			return fmt.Errorf("kind must be core or feature, got %q", val)
		}
		p.cur.Kind = s
	case "paths":
		return p.pathsValue(val)
	default:
		return fmt.Errorf("unknown key %q", key)
	}
	return nil
}

func (p *areaParser) pathsValue(val string) error {
	if val == "" {
		p.inPaths = true
		return nil
	}
	if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
		return errors.New("paths must be a list")
	}
	items, err := splitFlow(val[1 : len(val)-1])
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := p.addPath(it); err != nil {
			return err
		}
	}
	return nil
}

func (p *areaParser) addPath(val string) error {
	s, err := scalar(val)
	if err != nil {
		return err
	}
	if err := checkGlob(s); err != nil {
		return err
	}
	p.cur.Paths = append(p.cur.Paths, s)
	return nil
}

func (p *areaParser) closeItem() error {
	if p.cur == nil {
		return nil
	}
	a := p.cur
	switch {
	case a.Name == "":
		return errors.New("area has no name")
	case len(a.Paths) == 0:
		return fmt.Errorf("area %q has no paths", a.Name)
	case p.names[a.Name]:
		return fmt.Errorf("duplicate area %q", a.Name)
	}
	for seg := range strings.SplitSeq(a.Name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("bad area name %q", a.Name)
		}
	}
	if a.Name == unassigned {
		return fmt.Errorf("area name %q is reserved", a.Name)
	}
	p.names[a.Name] = true
	p.cur = nil
	return nil
}

func (p *areaParser) finish() error {
	if err := p.closeItem(); err != nil {
		return fmt.Errorf("line %d: %w", p.n, err)
	}
	if !p.version {
		return errors.New(`missing "version: 1"`)
	}
	if !p.sawAreas {
		return errors.New(`missing "areas:"`)
	}
	return nil
}

// stripComment removes a "#" comment that is not inside quotes.
func stripComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && (i == 0 || s[i-1] == ' '):
			return s[:i]
		}
	}
	return s
}

func splitKey(body string) (key, val string, err error) {
	i := strings.Index(body, ":")
	if i <= 0 || (i+1 < len(body) && body[i+1] != ' ') {
		return "", "", errors.New(`expected "key: value"`)
	}
	return body[:i], strings.TrimSpace(body[i+1:]), nil
}

// scalar reads a plain, "double quoted" or 'single quoted' string.
func scalar(v string) (string, error) {
	if v == "" {
		return "", errors.New("empty value")
	}
	switch v[0] {
	case '"':
		s, err := strconv.Unquote(v)
		if err != nil {
			return "", fmt.Errorf("bad quoted string %s", v)
		}
		return s, nil
	case '\'':
		if len(v) < 2 || v[len(v)-1] != '\'' {
			return "", fmt.Errorf("bad quoted string %s", v)
		}
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'"), nil
	case '&', '*', '!', '|', '>', '%', '@', '`', '{', '[':
		return "", fmt.Errorf("unsupported YAML %q: anchors, aliases, tags and block scalars are not allowed", v)
	}
	if strings.Contains(v, ": ") {
		return "", fmt.Errorf("unsupported YAML %q", v)
	}
	return v, nil
}

// splitFlow splits the inside of a flow list at the commas that are not in quotes.
func splitFlow(s string) ([]string, error) {
	var parts []string
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			return nil, errors.New("nested flow collections are not supported")
		case c == ',':
			parts = append(parts, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	if last := len(parts) - 1; parts[last] == "" {
		parts = parts[:last]
	}
	if slices.Contains(parts, "") {
		return nil, errors.New("empty list item")
	}
	return parts, nil
}

func checkGlob(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "[]{}\\") {
		return fmt.Errorf("bad glob %q: no braces, no character classes, no leading slash", p)
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || (strings.Contains(seg, "**") && seg != "**") {
			return fmt.Errorf("bad glob %q: ** must be a whole segment", p)
		}
	}
	return nil
}

// matchGlob matches a slash path. "*" and "?" stay inside one segment. "**" matches zero or more segments.
func matchGlob(pattern, p string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchSegments(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for len(pat) > 1 && pat[1] == "**" {
				pat = pat[1:]
			}
			for i := 0; i <= len(segs); i++ {
				if matchSegments(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 || !matchSegment(pat[0], segs[0]) {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

func matchSegment(pat, s string) bool {
	px, sx := 0, 0
	star, mark := -1, 0
	for sx < len(s) {
		switch {
		case px < len(pat) && (pat[px] == '?' || pat[px] == s[sx]) && pat[px] != '*':
			px++
			sx++
		case px < len(pat) && pat[px] == '*':
			star, mark = px, sx
			px++
		case star >= 0:
			px = star + 1
			mark++
			sx = mark
		default:
			return false
		}
	}
	for px < len(pat) && pat[px] == '*' {
		px++
	}
	return px == len(pat)
}

func newSectionSet(rootName string) *sectionSet {
	root := &Section{ID: ".", Name: rootName}
	return &sectionSet{root: root, byID: map[string]*Section{".": root}}
}

func folderParent(id string) string { return path.Dir(id) }

func areaParent(id string) string {
	if id == unassigned {
		return "."
	}
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[:i]
	}
	return "."
}
