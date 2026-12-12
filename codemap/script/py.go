package script

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/oversire/arbor/codemap"
)

// pySyntax walks Python trees.
type pySyntax struct{}

// pyImport is a local name of an import. module is the dotted module of an absolute import. base is the repo path of
// a relative module. name is the name after "import" in "from m import name". subs holds the dotted modules of
// "import a.b" under the root name a.
type pyImport struct {
	module string
	base   string
	rel    bool
	name   string
	subs   []string
}

// pyBody is a definition to walk for a symbol: a function, or the other statements of a class body.
// self is the name of the first parameter of a method, class the qual of its class.
type pyBody struct {
	st         *symState
	nodes      []*node
	decorators []*node
	class      string
	self       string
}

// pyCtx is the state of the walk of one body.
type pyCtx struct {
	st    *symState
	class string
	self  string
	loop  int
}

// pyChain is the callee of a call as a root name and attributes. recv is a call at the root, as in Path(p).open.
// ok is false when a part is not a name. method is the last name even then.
type pyChain struct {
	root   string
	rest   []string
	method string
	name   *node
	recv   *node
	ok     bool
	member bool
}

// pyArgs are the arguments of a call. splat is true when the call has a **kwargs argument.
type pyArgs struct {
	pos   []*node
	kw    map[string]*node
	splat bool
}

var (
	printfVerb  = regexp.MustCompile(`%(\([^)]*\))?[-#0 +]*\d*(\.\d+)?[sdifrxXeEgGc]`)
	formatField = regexp.MustCompile(`\{[^{}]*\}`)
)

// walk runs the four steps: the imports and the names, the tracked values, the symbols, then the bodies.
func (pySyntax) walk(r *fileRun, root *node) {
	w := &pyWalker{r: r, imports: map[string]pyImport{}, values: map[string][]string{}}
	w.scanTop(root)
	w.scanValues(root)
	bodies, module := w.declare(root)
	for _, b := range bodies {
		w.body(b)
	}
	w.module(module)
}

// pyWalker walks one file. values maps a name, or self.name, to the dotted path of the catalog callee that made it.
type pyWalker struct {
	r       *fileRun
	imports map[string]pyImport
	values  map[string][]string
}

// fields gives all children of n with the field name.
func (w *pyWalker) fields(n *node, name string) []*node {
	var out []*node
	for i := range n.ChildCount() {
		if n.FieldNameForChild(i, w.r.lang) == name {
			out = append(out, n.Child(i))
		}
	}
	return out
}

// decorators gives the decorator children of a decorated definition.
func (w *pyWalker) decorators(n *node) []*node {
	return slices.DeleteFunc(w.r.children(n), func(c *node) bool { return w.r.typ(c) != "decorator" })
}

// topStatements gives the statements of the module, also inside top-level if, try and with blocks.
func (w *pyWalker) topStatements(n *node) []*node {
	var out []*node
	for _, c := range w.r.children(n) {
		switch w.r.typ(c) {
		case "if_statement", "try_statement", "with_statement", "elif_clause", "else_clause", "except_clause",
			"finally_clause", "block":
			out = append(out, w.topStatements(c)...)
		default:
			out = append(out, c)
		}
	}
	return out
}

// scanTop reads the imports, the top-level names and the constant strings.
func (w *pyWalker) scanTop(root *node) {
	r := w.r
	for _, st := range w.topStatements(root) {
		switch r.typ(st) {
		case "import_statement":
			w.scanImport(st)
		case "import_from_statement":
			w.scanFrom(st)
		case "function_definition", "class_definition":
			r.names[r.text(r.field(st, "name"))] = true
		case "decorated_definition":
			if d := r.field(st, "definition"); d != nil {
				r.names[r.text(r.field(d, "name"))] = true
			}
		case "assignment":
			left := r.field(st, "left")
			w.targetNames(left, r.names)
			if left != nil && r.typ(left) == "identifier" {
				if v, ok := w.stringValue(r.field(st, "right")); ok {
					r.consts[r.text(left)] = v
				}
			}
		}
	}
}

// addModule records an imported module for the dialect: the module and its first segment.
func (w *pyWalker) addModule(module string) {
	w.r.modules = append(w.r.modules, module, rootOf(module))
}

// scanImport binds the names of import a.b and import a.b as m.
func (w *pyWalker) scanImport(st *node) {
	r := w.r
	for _, n := range w.fields(st, "name") {
		switch r.typ(n) {
		case "dotted_name":
			module := r.text(n)
			w.addModule(module)
			local := rootOf(module)
			imp := w.imports[local]
			if imp.module != local || imp.name != "" || imp.rel {
				imp = pyImport{module: local}
			}
			if module != local {
				imp.subs = append(imp.subs, module)
			}
			w.imports[local] = imp
			r.names[local] = true
		case "aliased_import":
			module, alias := r.text(r.field(n, "name")), r.text(r.field(n, "alias"))
			w.addModule(module)
			w.imports[alias] = pyImport{module: module}
			r.names[alias] = true
		}
	}
}

// scanFrom binds the names of from m import a, b as c. A relative module gets its path in the repo.
func (w *pyWalker) scanFrom(st *node) {
	r := w.r
	mod := r.field(st, "module_name")
	if mod == nil {
		return
	}
	imp := pyImport{}
	if r.typ(mod) == "relative_import" {
		base, ok := w.relativeBase(mod)
		if !ok {
			return
		}
		imp.base, imp.rel = base, true
	} else {
		imp.module = r.text(mod)
		w.addModule(imp.module)
	}
	for _, n := range w.fields(st, "name") {
		name, local := n, n
		if r.typ(n) == "aliased_import" {
			name, local = r.field(n, "name"), r.field(n, "alias")
		}
		if name == nil || local == nil {
			continue
		}
		one := imp
		one.name = r.text(name)
		w.imports[r.text(local)] = one
		r.names[r.text(local)] = true
	}
}

// relativeBase gives the repo path of a relative module: one dot is the folder of the file, each more dot is one
// folder up. ok is false when the path leaves the repo.
func (w *pyWalker) relativeBase(mod *node) (string, bool) {
	r := w.r
	dir, rest := r.dir, ""
	for _, c := range r.children(mod) {
		switch r.typ(c) {
		case "import_prefix":
			for range strings.Count(r.text(c), ".") - 1 {
				if dir == "." {
					return "", false
				}
				dir = path.Dir(dir)
			}
		case "dotted_name":
			rest = strings.ReplaceAll(r.text(c), ".", "/")
		}
	}
	return path.Join(dir, rest), true
}

// targetNames adds the names that an assignment target binds.
func (w *pyWalker) targetNames(n *node, set map[string]bool) {
	if n == nil {
		return
	}
	switch w.r.typ(n) {
	case "identifier":
		set[w.r.text(n)] = true
	case "pattern_list", "tuple_pattern", "list_pattern", "list_splat_pattern", "tuple", "list",
		"parenthesized_expression", "as_pattern_target":
		for _, c := range w.r.children(n) {
			w.targetNames(c, set)
		}
	}
}

// scanValues finds the values that a catalog callee makes: x = Callee(...), self.x = Callee(...) and
// with Callee(...) as x. The last assignment in source order wins.
func (w *pyWalker) scanValues(n *node) {
	r := w.r
	switch r.typ(n) {
	case "assignment":
		w.track(r.field(n, "left"), r.field(n, "right"))
	case "as_pattern":
		if alias := r.field(n, "alias"); alias != nil {
			if kids := r.children(n); len(kids) > 0 {
				if ids := r.children(alias); len(ids) == 1 {
					w.track(ids[0], kids[0])
				}
			}
		}
	}
	for i := range n.NamedChildCount() {
		w.scanValues(n.NamedChild(i))
	}
}

// track records the target when value is a call of a callee through an absolute import.
func (w *pyWalker) track(target, value *node) {
	r := w.r
	value = w.unwrap(value)
	if target == nil || value == nil || r.typ(value) != "call" {
		return
	}
	key := ""
	switch r.typ(target) {
	case "identifier":
		key = r.text(target)
	case "attribute":
		if obj := r.field(target, "object"); obj != nil && r.typ(obj) == "identifier" && r.text(obj) == "self" {
			key = "self." + r.text(r.field(target, "attribute"))
		}
	}
	if key == "" {
		return
	}
	if parts := w.callParts(value); parts != nil {
		w.values[key] = parts
	}
}

// callParts gives the dotted path of the callee of a call through an absolute import, else nil.
func (w *pyWalker) callParts(call *node) []string {
	ch := w.chain(w.r.field(call, "function"))
	if !ch.ok {
		return nil
	}
	if imp, ok := w.imports[ch.root]; ok && !imp.rel {
		return imp.dotted(ch.rest)
	}
	return nil
}

// dotted gives the module, the imported name and the rest as one dotted path.
func (imp pyImport) dotted(rest []string) []string {
	parts := strings.Split(imp.module, ".")
	if imp.name != "" {
		parts = append(parts, imp.name)
	}
	return append(parts, rest...)
}

// unwrap removes parentheses and await around an expression.
func (w *pyWalker) unwrap(n *node) *node {
	for n != nil {
		switch w.r.typ(n) {
		case "parenthesized_expression", "await":
			kids := w.r.children(n)
			if len(kids) != 1 {
				return n
			}
			n = kids[0]
		default:
			return n
		}
	}
	return n
}

// chain reads the callee of a call.
func (w *pyWalker) chain(fn *node) pyChain {
	r := w.r
	fn = w.unwrap(fn)
	if fn == nil {
		return pyChain{}
	}
	switch r.typ(fn) {
	case "identifier":
		return pyChain{root: r.text(fn), method: r.text(fn), name: fn, ok: true}
	case "attribute":
		obj, attr := w.unwrap(r.field(fn, "object")), r.field(fn, "attribute")
		if obj == nil || attr == nil {
			return pyChain{}
		}
		name := r.text(attr)
		out := pyChain{method: name, name: attr, member: true}
		if r.typ(obj) == "call" {
			out.recv, out.rest = obj, []string{name}
			return out
		}
		inner := w.chain(obj)
		switch {
		case inner.ok:
			out.ok, out.root, out.rest = true, inner.root, append(slices.Clone(inner.rest), name)
		case inner.recv != nil:
			out.recv, out.rest = inner.recv, append(slices.Clone(inner.rest), name)
		}
		return out
	}
	return pyChain{}
}

// args splits the arguments of a call into positional and keyword arguments.
func (w *pyWalker) args(call *node) pyArgs {
	r := w.r
	out := pyArgs{kw: map[string]*node{}}
	a := r.field(call, "arguments")
	if a == nil {
		return out
	}
	if r.typ(a) != "argument_list" {
		out.pos = []*node{a}
		return out
	}
	for _, c := range r.children(a) {
		switch r.typ(c) {
		case "keyword_argument":
			if name := r.field(c, "name"); name != nil {
				out.kw[r.text(name)] = r.field(c, "value")
			}
		case "dictionary_splat":
			out.splat = true
		default:
			out.pos = append(out.pos, c)
		}
	}
	return out
}

// declare makes the symbols of the top level. It gives the bodies to walk and the statements of the top-level code.
func (w *pyWalker) declare(root *node) ([]pyBody, []*node) {
	r := w.r
	var bodies []pyBody
	var module []*node
	for _, st := range r.children(root) {
		def, decorators := st, []*node(nil)
		if r.typ(st) == "decorated_definition" {
			def, decorators = r.field(st, "definition"), w.decorators(st)
			if def == nil {
				continue
			}
		}
		switch r.typ(def) {
		case "import_statement", "import_from_statement", "future_import_statement":
		case "function_definition":
			name := r.text(r.field(def, "name"))
			if s := w.funcSym(name, name, "func", st, def); s != nil {
				s.sym.Exported = !strings.HasPrefix(name, "_")
				r.top[name] = name
				bodies = append(bodies, pyBody{st: s, nodes: []*node{def}, decorators: decorators})
			}
		case "class_definition":
			bodies = append(bodies, w.declareClass(st, def, decorators)...)
		default:
			module = append(module, st)
		}
	}
	return bodies, module
}

// funcSym makes the symbol of a function. span is the node of the lines and the hash (with the decorators).
func (w *pyWalker) funcSym(qual, name, kind string, span, def *node) *symState {
	r := w.r
	body := r.field(def, "body")
	s := r.newSym(qual, kind, name, span, span, body)
	if s == nil {
		return nil
	}
	s.sym.Signature = strings.TrimSuffix(r.signature(def, body), ":")
	s.sym.Purpose = w.docstring(body)
	s.sym.Test = r.test && strings.HasPrefix(name, "test_")
	return s
}

// declareClass makes the type symbol of a class and a method symbol for each function of its body. The other
// statements of the body run under the class symbol.
func (w *pyWalker) declareClass(span, def *node, decorators []*node) []pyBody {
	r := w.r
	name := r.text(r.field(def, "name"))
	body := r.field(def, "body")
	cs := w.funcSym(name, name, "type", span, def)
	if cs == nil {
		return nil
	}
	cs.sym.Test = false
	cs.sym.Exported = !strings.HasPrefix(name, "_")
	r.top[name] = name
	methods := map[string]bool{}
	r.classes[name] = methods
	rest := pyBody{st: cs, decorators: decorators, class: name}
	if body == nil {
		return []pyBody{rest}
	}
	var bodies []pyBody
	for _, m := range r.children(body) {
		fn, decs := m, []*node(nil)
		if r.typ(m) == "decorated_definition" {
			fn, decs = r.field(m, "definition"), w.decorators(m)
		}
		if fn == nil || r.typ(fn) != "function_definition" {
			rest.nodes = append(rest.nodes, m)
			continue
		}
		mname := r.text(r.field(fn, "name"))
		methods[mname] = true
		s := w.funcSym(name+"."+mname, mname, "method", m, fn)
		if s == nil {
			continue
		}
		s.sym.Recv, s.sym.Exported = name, cs.sym.Exported && !strings.HasPrefix(mname, "_")
		bodies = append(bodies, pyBody{st: s, nodes: []*node{fn}, decorators: decs, class: name, self: w.selfName(fn, decs)})
	}
	return append([]pyBody{rest}, bodies...)
}

// selfName gives the name of the first parameter of a method, or "" for a static method.
func (w *pyWalker) selfName(fn *node, decorators []*node) string {
	r := w.r
	for _, d := range decorators {
		if strings.TrimSpace(strings.TrimPrefix(r.text(d), "@")) == "staticmethod" {
			return ""
		}
	}
	params := r.field(fn, "parameters")
	if params == nil {
		return ""
	}
	kids := r.children(params)
	if len(kids) == 0 {
		return ""
	}
	switch p := kids[0]; r.typ(p) {
	case "identifier":
		return r.text(p)
	case "typed_parameter":
		if ids := r.children(p); len(ids) > 0 && r.typ(ids[0]) == "identifier" {
			return r.text(ids[0])
		}
	}
	return ""
}

// docstring gives the first sentence of the docstring of a body, at most 200 runes.
func (w *pyWalker) docstring(body *node) string {
	r := w.r
	if body == nil {
		return ""
	}
	kids := r.children(body)
	if len(kids) == 0 {
		return ""
	}
	first := kids[0]
	if r.typ(first) == "expression_statement" {
		if k := r.children(first); len(k) == 1 {
			first = k[0]
		}
	}
	text, ok := w.stringValue(first)
	if !ok {
		return ""
	}
	var para []string
	for l := range strings.SplitSeq(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" && len(para) > 0 {
			break
		}
		if l != "" {
			para = append(para, l)
		}
	}
	s := strings.Join(strings.Fields(strings.Join(para, " ")), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return limit(s, 200)
}

// body walks the decorators and the nodes of a symbol.
func (w *pyWalker) body(b pyBody) {
	r := w.r
	c := pyCtx{st: b.st}
	for _, d := range b.decorators {
		kids := r.children(d)
		if len(kids) != 1 {
			continue
		}
		expr := kids[0]
		if r.typ(expr) == "call" {
			w.call(expr, c, b.st)
			continue
		}
		ch := w.chain(expr)
		ids, via := w.targets(ch, c)
		for _, id := range ids {
			r.edge(b.st, id, via, r.line(expr), 0)
		}
	}
	c.class, c.self = b.class, b.self
	for _, n := range b.nodes {
		w.walk(n, c)
	}
}

// module makes the __module__ symbol of the top-level code. It exists when the code has a call, a fact or an
// entry, or when the file is a test file. if __name__ == "__main__" gives a main entry.
func (w *pyWalker) module(stmts []*node) {
	r := w.r
	st := &symState{sym: codemap.Symbol{
		ID: r.file + "#__module__", Kind: "module", Name: "__module__", File: r.file,
		Lines: [2]int{r.lineBase + 1, r.lineBase + lineCount(r.src)}, Test: r.test,
	}, calls: map[string]*codemap.Call{}}
	entries := len(r.part.Entries)
	h := sha256.New()
	for _, s := range stmts {
		h.Write(r.src[r.docStart(s):s.EndByte()])
		h.Write([]byte{'\n'})
		if !r.test && w.mainGuard(s) {
			r.part.Entries = append(r.part.Entries, codemap.Entry{Symbol: st.sym.ID, Kind: "main", File: r.file, Line: r.line(s)})
		}
		w.walk(s, pyCtx{st: st})
	}
	if !st.hasCall && len(st.facts) == 0 && len(st.calls) == 0 && len(r.part.Entries) == entries && !r.test {
		return
	}
	if r.syms[st.sym.ID] != nil {
		return
	}
	st.sym.Hash = hex.EncodeToString(h.Sum(nil))[:16]
	r.syms[st.sym.ID] = st
	r.order = append(r.order, st)
}

// mainGuard tells whether a statement is if __name__ == "__main__".
func (w *pyWalker) mainGuard(s *node) bool {
	r := w.r
	if r.typ(s) != "if_statement" {
		return false
	}
	cond := w.unwrap(r.field(s, "condition"))
	if cond == nil || r.typ(cond) != "comparison_operator" {
		return false
	}
	kids := r.children(cond)
	if len(kids) != 2 || !strings.Contains(r.text(cond), "==") {
		return false
	}
	name, value := kids[0], kids[1]
	if r.typ(name) != "identifier" {
		name, value = value, name
	}
	v, ok := w.stringValue(value)
	return r.typ(name) == "identifier" && r.text(name) == "__name__" && ok && v == "__main__"
}

// walk walks a node and adds the edges, the facts, the queries and the entries to the symbol of c.
func (w *pyWalker) walk(n *node, c pyCtx) {
	r := w.r
	switch r.typ(n) {
	case "comment":
		return
	case "call":
		w.call(n, c, nil)
		return
	case "for_statement", "while_statement":
		body := r.field(n, "body")
		for _, ch := range r.children(n) {
			if body != nil && ch.StartByte() == body.StartByte() && ch.EndByte() == body.EndByte() {
				w.walk(ch, pyCtx{st: c.st, class: c.class, self: c.self, loop: c.loop + 1})
			} else {
				w.walk(ch, c)
			}
		}
		return
	case "list_comprehension", "set_comprehension", "dictionary_comprehension", "generator_expression":
		w.comprehension(n, c)
		return
	case "function_definition", "lambda":
		r.scopes = append(r.scopes, w.locals(n))
		for _, ch := range r.children(n) {
			w.walk(ch, c)
		}
		r.scopes = r.scopes[:len(r.scopes)-1]
		return
	case "class_definition":
		for _, ch := range r.children(n) {
			w.walk(ch, pyCtx{st: c.st, loop: c.loop})
		}
		return
	}
	for _, ch := range r.children(n) {
		w.walk(ch, c)
	}
}

// comprehension walks a comprehension. The iterable of the first for clause runs one time. The other parts run
// in a loop. The names of the for clauses are local.
func (w *pyWalker) comprehension(n *node, c pyCtx) {
	r := w.r
	loop := pyCtx{st: c.st, class: c.class, self: c.self, loop: c.loop + 1}
	scope := map[string]bool{}
	for _, ch := range r.children(n) {
		if r.typ(ch) == "for_in_clause" {
			w.targetNames(r.field(ch, "left"), scope)
		}
	}
	kids := r.children(n)
	first := slices.IndexFunc(kids, func(k *node) bool { return r.typ(k) == "for_in_clause" })
	if first >= 0 {
		if right := r.field(kids[first], "right"); right != nil {
			w.walk(right, c)
		}
	}
	r.scopes = append(r.scopes, scope)
	for i, ch := range kids {
		if i != first {
			w.walk(ch, loop)
		}
	}
	r.scopes = r.scopes[:len(r.scopes)-1]
}

// locals gives the names that a function or a lambda declares: its parameters and the bindings of its body,
// without the nested functions and classes.
func (w *pyWalker) locals(fn *node) map[string]bool {
	r := w.r
	set := map[string]bool{}
	if p := r.field(fn, "parameters"); p != nil {
		for _, c := range r.children(p) {
			w.paramNames(c, set)
		}
	}
	var scan func(n *node)
	scan = func(n *node) {
		switch r.typ(n) {
		case "assignment", "augmented_assignment", "for_statement":
			w.targetNames(r.field(n, "left"), set)
		case "as_pattern_target":
			w.targetNames(n, set)
		case "named_expression":
			w.targetNames(r.field(n, "name"), set)
		case "import_statement", "import_from_statement":
			for _, name := range w.fields(n, "name") {
				local := name
				if r.typ(name) == "aliased_import" {
					local = r.field(name, "alias")
				}
				if local != nil {
					set[rootOf(r.text(local))] = true
				}
			}
			return
		case "function_definition", "class_definition":
			if name := r.field(n, "name"); name != nil {
				set[r.text(name)] = true
			}
			return
		case "lambda", "list_comprehension", "set_comprehension", "dictionary_comprehension", "generator_expression":
			return
		}
		for _, c := range r.children(n) {
			scan(c)
		}
	}
	if body := r.field(fn, "body"); body != nil {
		scan(body)
	}
	return set
}

// paramNames adds the name of one parameter.
func (w *pyWalker) paramNames(p *node, set map[string]bool) {
	r := w.r
	switch r.typ(p) {
	case "identifier":
		set[r.text(p)] = true
	case "default_parameter", "typed_default_parameter":
		w.paramNames(r.field(p, "name"), set)
	case "typed_parameter", "list_splat_pattern", "dictionary_splat_pattern":
		if kids := r.children(p); len(kids) > 0 {
			w.paramNames(kids[0], set)
		}
	}
}

// call adds the edges and the facts of a call, then walks its parts. decorated is the symbol of the definition
// when the call is a decorator.
func (w *pyWalker) call(n *node, c pyCtx, decorated *symState) {
	r := w.r
	fn := r.field(n, "function")
	ch := w.chain(fn)
	line := r.line(cmp.Or(ch.name, fn))
	c.st.hasCall = true
	ids, via := w.targets(ch, c)
	for _, id := range ids {
		r.edge(c.st, id, via, line, c.loop)
	}
	w.match(ch, w.args(n), c, line, decorated)
	if fn != nil {
		w.walk(fn, c)
	}
	if a := r.field(n, "arguments"); a != nil {
		w.walk(a, c)
	}
}

// targets gives the symbol IDs that a callee can be: self.m of the class, a name of an import (one ID for each
// candidate file), or a top-level symbol of the file. A local name shadows the last two.
func (w *pyWalker) targets(ch pyChain, c pyCtx) ([]string, string) {
	r := w.r
	if !ch.ok {
		return nil, ""
	}
	if c.self != "" && ch.root == c.self {
		if len(ch.rest) == 1 && r.classes[c.class][ch.rest[0]] {
			return []string{r.file + "#" + c.class + "." + ch.rest[0]}, "self"
		}
		return nil, ""
	}
	if r.shadowed(ch.root) {
		return nil, ""
	}
	if imp, ok := w.imports[ch.root]; ok {
		return w.importTargets(imp, ch.rest), "static"
	}
	qual, ok := r.top[ch.root]
	if !ok {
		return nil, ""
	}
	switch {
	case len(ch.rest) > 0:
		qual += "." + strings.Join(ch.rest, ".")
	case r.classes[qual] != nil:
		qual += ".__init__"
	}
	if r.syms[r.file+"#"+qual] == nil {
		return nil, ""
	}
	return []string{r.file + "#" + qual}, "static"
}

// importTargets gives the symbol IDs of a call through an import, one for each candidate file. A call of a name
// with an upper case first letter is a class: its target is __init__.
func (w *pyWalker) importTargets(imp pyImport, rest []string) []string {
	type read struct {
		module string // dotted, or a repo path for a relative import
		qual   []string
	}
	var reads []read
	switch {
	case imp.name != "":
		reads = append(reads, read{imp.module, append([]string{imp.name}, rest...)})
		if len(rest) > 0 {
			sub := imp.module + "." + imp.name
			if imp.rel {
				sub = path.Join(imp.base, imp.name)
			}
			reads = append(reads, read{sub, rest})
		}
	default:
		module, qual := imp.module, rest
		full := strings.Join(append([]string{imp.module}, rest...), ".")
		for _, sub := range imp.subs {
			if strings.HasPrefix(full, sub+".") && len(sub) > len(module) {
				module, qual = sub, strings.Split(strings.TrimPrefix(full, sub+"."), ".")
			}
		}
		reads = append(reads, read{module, qual})
	}
	var ids []string
	for _, rd := range reads {
		if len(rd.qual) == 0 {
			continue
		}
		q := strings.Join(rd.qual, ".")
		if last := rd.qual[len(rd.qual)-1]; last[0] >= 'A' && last[0] <= 'Z' {
			q += ".__init__"
		}
		var files []string
		if imp.rel {
			files = pyModuleFiles(cmp.Or(rd.module, imp.base))
		} else {
			files = w.absoluteFiles(rd.module)
		}
		for _, f := range files {
			ids = append(ids, f+"#"+q)
		}
	}
	return ids
}

// pyModuleFiles gives the two files of a module path: mod.py and mod/__init__.py.
func pyModuleFiles(base string) []string {
	if base == "." {
		return []string{"__init__.py"}
	}
	return []string{base + ".py", path.Join(base, "__init__.py")}
}

// absoluteFiles gives the candidate files of an absolute module: relative to each folder above the file, and to
// the src folder of each. A module that the catalog knows is a library and has no files.
func (w *pyWalker) absoluteFiles(module string) []string {
	if module == "" || w.r.s.cat.knows(module) {
		return nil
	}
	rel := strings.ReplaceAll(module, ".", "/")
	var out []string
	for dir := w.r.dir; ; dir = path.Dir(dir) {
		out = append(out, pyModuleFiles(path.Join(dir, rel))...)
		out = append(out, pyModuleFiles(path.Join(dir, "src", rel))...)
		if dir == "." {
			break
		}
	}
	return out
}

// match adds the fact of the first catalog rule of a call, its query and the entries of a route decorator.
func (w *pyWalker) match(ch pyChain, args pyArgs, c pyCtx, line int, decorated *symState) {
	r := w.r
	m, ok := w.resolve(ch, c)
	if !ok {
		return
	}
	f, sql, ok := w.fact(m, args, c, line)
	if !ok {
		return
	}
	c.st.facts = append(c.st.facts, f)
	if sql != "" {
		r.part.Queries = append(r.part.Queries, codemap.Query{
			Symbol: c.st.sym.ID, File: r.file, Line: line, Text: sql,
			Dialect: cmp.Or(m.rule.Dialect, r.s.cat.dialectOf(r.modules)), InLoop: c.loop > 0,
		})
	}
	if m.rule.Entry != "http" || decorated == nil || r.test {
		return
	}
	route, _ := w.stringValue(argAt(args.pos, m.rule.RouteArg))
	if route == "" {
		return
	}
	for _, method := range w.httpMethods(m, args) {
		r.part.Entries = append(r.part.Entries, codemap.Entry{
			Symbol: decorated.sym.ID, Kind: "http", Method: method, Route: route, File: r.file, Line: line,
		})
	}
}

// httpMethods gives the methods of a route: the constant strings of the methods keyword, else the fixed method of
// the rule, else the upper case of the method name.
func (w *pyWalker) httpMethods(m ruleMatch, args pyArgs) []string {
	r := w.r
	var out []string
	if kw := args.kw[m.rule.MethodsKw]; m.rule.MethodsKw != "" && kw != nil {
		for _, c := range r.children(kw) {
			if v, ok := w.stringValue(c); ok && !slices.Contains(out, strings.ToUpper(v)) {
				out = append(out, strings.ToUpper(v))
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	if m.rule.HTTPMethod != "" {
		return []string{m.rule.HTTPMethod}
	}
	return []string{strings.ToUpper(cmp.Or(m.rule.Method, m.rule.Callee))}
}

// resolve finds the rule of a call: a callee through an import or a global name, a method on a tracked value or on
// a call, then an any rule.
func (w *pyWalker) resolve(ch pyChain, c pyCtx) (ruleMatch, bool) {
	r := w.r
	cat := r.s.cat
	if ch.ok && ch.root != c.self && !r.shadowed(ch.root) {
		imp, bound := w.imports[ch.root]
		switch {
		case bound && !imp.rel:
			parts := imp.dotted(ch.rest)
			for i := len(parts) - 1; i >= 1; i-- {
				if rule := cat.callee(strings.Join(parts[:i], "."), strings.Join(parts[i:], ".")); rule != nil {
					return ruleMatch{rule: rule, value: strings.Join(parts, ".")}, true
				}
			}
		case !bound && !r.names[ch.root]:
			callee := strings.Join(append([]string{ch.root}, ch.rest...), ".")
			if rule := cat.callee("", callee); rule != nil {
				return ruleMatch{rule: rule, value: callee}, true
			}
		}
	}
	if m, ok := w.resolveValue(ch, c); ok {
		return m, true
	}
	if ch.member {
		if rule := cat.anyMethod(ch.method); rule != nil {
			return ruleMatch{rule: rule, value: ch.method, conf: "name"}, true
		}
	}
	return ruleMatch{}, false
}

// resolveValue finds the method rule of a call on a tracked value (s.get, self.db.execute) or on a call
// (Path(p).read_text).
func (w *pyWalker) resolveValue(ch pyChain, c pyCtx) (ruleMatch, bool) {
	var parts, rest []string
	switch {
	case ch.recv != nil:
		parts, rest = w.callParts(ch.recv), ch.rest
	case ch.ok && ch.root == c.self && c.self != "" && len(ch.rest) > 1:
		parts, rest = w.values["self."+ch.rest[0]], ch.rest[1:]
	case ch.ok && len(ch.rest) > 0:
		parts, rest = w.values[ch.root], ch.rest
	}
	if len(parts) == 0 || len(rest) == 0 {
		return ruleMatch{}, false
	}
	for i := len(parts) - 1; i >= 1; i-- {
		if rule := w.r.s.cat.method(strings.Join(parts[:i], "."), strings.Join(parts[i:], "."), rest); rule != nil {
			return ruleMatch{rule: rule, value: strings.Join(append(slices.Clone(parts), rest...), "."), methods: rest}, true
		}
	}
	return ruleMatch{}, false
}

// fact makes the fact of a matched call and gives the SQL text of a db rule. A sql rule without SQL text gives no
// fact.
func (w *pyWalker) fact(m ruleMatch, args pyArgs, c pyCtx, line int) (codemap.Fact, string, bool) {
	rule := m.rule
	f := codemap.Fact{
		Kind: rule.Kind, Value: m.value, Line: line, Src: "static", InLoop: c.loop > 0, Conf: m.conf, Op: rule.Op,
		Flags: slices.Clone(rule.Flags),
	}
	sql := ""
	if rule.SQLArg > 0 {
		text, ok := w.sqlText(argAt(args.pos, rule.SQLArg))
		if !ok {
			return f, "", false
		}
		v, d, ok := codemap.SQLFact(text)
		if !ok {
			return f, "", false
		}
		f.Value, f.Detail, sql = v, d, text
	}
	if rule.DetailArg > 0 && f.Detail == "" {
		f.Detail, _ = w.stringValue(argAt(args.pos, rule.DetailArg))
	}
	if rule.Entry != "" {
		route, _ := w.stringValue(argAt(args.pos, rule.RouteArg))
		f.Detail = cmp.Or(f.Detail, route)
	}
	if rule.ModeArg > 0 {
		mode := cmp.Or(argAt(args.pos, rule.ModeArg), args.kw["mode"])
		if v, ok := w.stringValue(mode); ok && strings.ContainsAny(v, "wax+") {
			f.Op = "W"
		}
	}
	if na := rule.NeedsArg; na != nil && args.missing(na) && !slices.Contains(f.Flags, na.Flag) {
		f.Flags = append(f.Flags, na.Flag)
	}
	return f, sql, true
}

// missing tells whether the call has no keyword na.Name (and fewer than na.Arg positional arguments when Arg is
// set). A call with **kwargs is not known and gives false.
func (a pyArgs) missing(na *NeedsArg) bool {
	if a.splat || a.kw[na.Name] != nil {
		return false
	}
	return na.Arg == 0 || len(a.pos) < na.Arg
}

// stringValue gives the value of a string with no interpolation, of adjacent strings, or of a top-level const.
func (w *pyWalker) stringValue(n *node) (string, bool) {
	r := w.r
	n = w.unwrap(n)
	if n == nil {
		return "", false
	}
	switch r.typ(n) {
	case "string":
		var b strings.Builder
		for _, c := range r.children(n) {
			switch r.typ(c) {
			case "interpolation":
				return "", false
			case "string_start", "string_end":
			default:
				b.WriteString(r.text(c))
			}
		}
		return b.String(), true
	case "concatenated_string":
		var b strings.Builder
		for _, c := range r.children(n) {
			v, ok := w.stringValue(c)
			if !ok {
				return "", false
			}
			b.WriteString(v)
		}
		return b.String(), true
	case "identifier":
		v, ok := r.consts[r.text(n)]
		return v, ok && !r.shadowed(r.text(n))
	}
	return "", false
}

// sqlText gives the SQL text of an argument: a string, an f-string with "?" for each field, a + chain with "?" for
// each part that is not constant, the left side of %, or the receiver of .format. A field of % or .format gives "?".
func (w *pyWalker) sqlText(n *node) (string, bool) {
	r := w.r
	n = w.unwrap(n)
	if n == nil {
		return "", false
	}
	switch r.typ(n) {
	case "string":
		var b strings.Builder
		for _, c := range r.children(n) {
			switch r.typ(c) {
			case "interpolation":
				b.WriteString("?")
			case "string_start", "string_end":
			default:
				b.WriteString(r.text(c))
			}
		}
		return b.String(), true
	case "concatenated_string":
		var b strings.Builder
		for _, c := range r.children(n) {
			v, ok := w.sqlText(c)
			if !ok {
				return "", false
			}
			b.WriteString(v)
		}
		return b.String(), true
	case "binary_operator":
		return w.sqlOperator(n)
	case "call":
		fn := r.field(n, "function")
		if fn != nil && r.typ(fn) == "attribute" && r.text(r.field(fn, "attribute")) == "format" {
			recv, ok := w.sqlText(r.field(fn, "object"))
			return formatField.ReplaceAllString(recv, "?"), ok
		}
	}
	return w.stringValue(n)
}

// sqlOperator gives the SQL text of a + chain or of the left side of %.
func (w *pyWalker) sqlOperator(n *node) (string, bool) {
	r := w.r
	switch r.text(r.field(n, "operator")) {
	case "%":
		left, ok := w.sqlText(r.field(n, "left"))
		return strings.ReplaceAll(printfVerb.ReplaceAllString(left, "?"), "%%", "%"), ok
	case "+":
		left, lok := w.sqlText(r.field(n, "left"))
		right, rok := w.sqlText(r.field(n, "right"))
		if !lok && !rok {
			return "", false
		}
		return cmp.Or(left, "?") + cmp.Or(right, "?"), true
	}
	return "", false
}
