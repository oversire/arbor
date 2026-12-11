package script

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"

	"github.com/oversire/arbor/codemap"
)

type node = gotreesitter.Node

// jsSyntax walks JavaScript, TypeScript, JSX and TSX trees.
type jsSyntax struct{}

// jsBody is a node to walk for a symbol. class is the class qual for this.m.
type jsBody struct {
	st    *symState
	n     *node
	class string
}

// jsCtx is the state of the walk of one body.
type jsCtx struct {
	st    *symState
	class string
	loop  int
}

// loopMethods are the array methods whose function argument runs in a loop.
var loopMethods = map[string]bool{ //nolint:gochecknoglobals // a fixed table
	"forEach": true, "map": true, "filter": true, "reduce": true, "flatMap": true, "some": true, "every": true, "find": true,
}

var nonWord = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// walk runs the four steps: the imports and the names, the tracked values, the symbols, then the bodies.
func (jsSyntax) walk(r *fileRun, root *node) {
	w := &jsWalker{r: r}
	w.scanTop(root)
	w.scanTracked(root)
	bodies, module := w.declare(root)
	for _, b := range bodies {
		w.walk(b.n, jsCtx{st: b.st, class: b.class})
	}
	w.module(module)
	w.pathEntries()
}

// jsWalker walks one file.
type jsWalker struct {
	r         *fileRun
	defaults  map[string]bool // local names that the file exports as its default
	exportsOf map[string]bool // local names in an export list or an exports assignment
}

// children gives the named children of a node that are not comments.
func (w *jsWalker) children(n *node) []*node {
	out := make([]*node, 0, n.NamedChildCount())
	for i := range n.NamedChildCount() {
		if c := n.NamedChild(i); w.r.typ(c) != "comment" {
			out = append(out, c)
		}
	}
	return out
}

// hasToken tells whether a node has a direct unnamed child with the text tok, for example "default" or "type".
func (w *jsWalker) hasToken(n *node, tok string) bool {
	for i := range n.ChildCount() {
		if c := n.Child(i); !c.IsNamed() && w.r.text(c) == tok {
			return true
		}
	}
	return false
}

// unwrap removes parentheses, await, TS non-null and type assertions around an expression.
func (w *jsWalker) unwrap(n *node) *node {
	for n != nil {
		switch w.r.typ(n) {
		case "parenthesized_expression", "await_expression", "non_null_expression", "as_expression", "satisfies_expression":
			kids := w.children(n)
			if len(kids) == 0 {
				return n
			}
			n = kids[0]
		default:
			return n
		}
	}
	return n
}

func (w *jsWalker) isFunc(n *node) bool {
	switch w.r.typ(n) {
	case "function_expression", "arrow_function", "function", "generator_function":
		return true
	}
	return false
}

// stringValue gives the value of a string literal or of a template with no substitution.
func (w *jsWalker) stringValue(n *node) (string, bool) {
	if n == nil {
		return "", false
	}
	switch w.r.typ(n) {
	case "string":
		t := w.r.text(n)
		if len(t) >= 2 {
			return t[1 : len(t)-1], true
		}
	case "template_string":
		for _, c := range w.children(n) {
			if w.r.typ(c) == "template_substitution" {
				return "", false
			}
		}
		t := w.r.text(n)
		return t[1 : len(t)-1], true
	case "identifier":
		v, ok := w.r.consts[w.r.text(n)]
		return v, ok && !w.r.shadowed(w.r.text(n))
	}
	return "", false
}

// requireOf gives the specifier of require('x'), else "".
func (w *jsWalker) requireOf(n *node) string {
	n = w.unwrap(n)
	if n == nil || w.r.typ(n) != "call_expression" {
		return ""
	}
	fn := w.r.field(n, "function")
	if fn == nil || w.r.typ(fn) != "identifier" || w.r.text(fn) != "require" {
		return ""
	}
	args := w.args(n)
	if len(args) != 1 {
		return ""
	}
	spec, _ := w.stringValue(args[0])
	return spec
}

// bind adds a local name of an import.
func (w *jsWalker) bind(local, spec string, names []string) {
	module, repo := w.r.resolveSpec(spec)
	w.r.bindings[local] = binding{module: module, names: names, repo: repo}
	w.r.names[local] = true
}

// scanTop reads the imports, the requires, the default exports, the export lists and the names of the top level.
func (w *jsWalker) scanTop(root *node) {
	w.defaults, w.exportsOf = map[string]bool{}, map[string]bool{}
	r := w.r
	for _, st := range w.children(root) {
		switch r.typ(st) {
		case "import_statement":
			w.scanImport(st)
		case "lexical_declaration", "variable_declaration":
			w.scanVars(st)
		case "export_statement":
			w.scanExport(st)
		case "expression_statement":
			w.scanExportsAssign(st)
		default:
			w.topNames(st)
		}
	}
}

// scanVars reads the requires, the names and the const strings of a top-level declaration.
func (w *jsWalker) scanVars(st *node) {
	r := w.r
	for _, d := range w.children(st) {
		if r.typ(d) != "variable_declarator" {
			continue
		}
		name, value := r.field(d, "name"), r.field(d, "value")
		if spec := w.requireOf(value); spec != "" && name != nil {
			w.bindRequire(name, spec)
			continue
		}
		w.declNames(name, r.names)
		if name != nil && r.typ(name) == "identifier" && w.hasToken(st, "const") {
			if v, ok := w.stringValue(value); ok {
				r.consts[r.text(name)] = v
			}
		}
	}
}

// scanExport reads export default X, the names of an exported declaration and a local export list.
func (w *jsWalker) scanExport(st *node) {
	r := w.r
	if v := r.field(st, "value"); v != nil && r.typ(v) == "identifier" {
		w.defaults[r.text(v)] = true
	}
	if d := r.field(st, "declaration"); d != nil {
		w.topNames(d)
	}
	if r.field(st, "source") != nil {
		return
	}
	for _, c := range w.children(st) {
		if r.typ(c) != "export_clause" {
			continue
		}
		for _, sp := range w.children(c) {
			if n := r.field(sp, "name"); n != nil {
				w.exportsOf[r.text(n)] = true
			}
		}
	}
}

// topNames adds the names that a declaration makes.
func (w *jsWalker) topNames(d *node) {
	switch w.r.typ(d) {
	case "function_declaration", "generator_function_declaration", "class_declaration", "abstract_class_declaration", "enum_declaration":
		if n := w.r.field(d, "name"); n != nil {
			w.r.names[w.r.text(n)] = true
		}
	case "lexical_declaration", "variable_declaration":
		for _, v := range w.children(d) {
			if w.r.typ(v) == "variable_declarator" {
				w.declNames(w.r.field(v, "name"), w.r.names)
			}
		}
	}
}

// scanExportsAssign reads module.exports = X and exports.a = X with an identifier X.
func (w *jsWalker) scanExportsAssign(st *node) {
	r := w.r
	kids := w.children(st)
	if len(kids) != 1 || r.typ(kids[0]) != "assignment_expression" {
		return
	}
	left, right := r.field(kids[0], "left"), w.unwrap(r.field(kids[0], "right"))
	if left == nil || right == nil {
		return
	}
	switch target := r.text(left); {
	case target == "module.exports" && r.typ(right) == "identifier":
		w.defaults[r.text(right)] = true
	case target == "module.exports" && r.typ(right) == "object":
		w.exportObject(right)
	case (strings.HasPrefix(target, "exports.") || strings.HasPrefix(target, "module.exports.")) && r.typ(right) == "identifier":
		w.exportsOf[r.text(right)] = true
	}
}

// exportObject reads module.exports = {a, b: c}.
func (w *jsWalker) exportObject(obj *node) {
	r := w.r
	for _, p := range w.children(obj) {
		switch r.typ(p) {
		case "shorthand_property_identifier":
			w.exportsOf[r.text(p)] = true
		case "pair":
			if v := r.field(p, "value"); v != nil && r.typ(v) == "identifier" {
				w.exportsOf[r.text(v)] = true
			}
		}
	}
}

// scanImport binds the names of an import statement. An import type binds nothing.
func (w *jsWalker) scanImport(st *node) {
	r := w.r
	spec, _ := w.stringValue(r.field(st, "source"))
	if spec == "" {
		return
	}
	module, _ := r.resolveSpec(spec)
	if module != "" {
		r.modules = append(r.modules, module)
	}
	if w.hasToken(st, "type") {
		return
	}
	for _, c := range w.children(st) {
		if r.typ(c) == "import_clause" {
			w.bindClause(c, spec)
		}
	}
}

// bindClause binds the default, namespace and named imports of one import clause.
func (w *jsWalker) bindClause(c *node, spec string) {
	r := w.r
	for _, part := range w.children(c) {
		switch r.typ(part) {
		case "identifier":
			w.bind(r.text(part), spec, []string{"default"})
		case "namespace_import":
			for _, id := range w.children(part) {
				w.bind(r.text(id), spec, nil)
			}
		case "named_imports":
			for _, sp := range w.children(part) {
				name, alias := r.field(sp, "name"), r.field(sp, "alias")
				if r.typ(sp) != "import_specifier" || name == nil || w.hasToken(sp, "type") {
					continue
				}
				w.bind(r.text(cmp.Or(alias, name)), spec, []string{strings.Trim(r.text(name), `"'`)})
			}
		}
	}
}

// bindRequire binds const x = require('m') and const {a, b: c} = require('m').
func (w *jsWalker) bindRequire(name *node, spec string) {
	r := w.r
	if module, _ := r.resolveSpec(spec); module != "" {
		r.modules = append(r.modules, module)
	}
	switch r.typ(name) {
	case "identifier":
		w.bind(r.text(name), spec, nil)
	case "object_pattern":
		for _, p := range w.children(name) {
			switch r.typ(p) {
			case "shorthand_property_identifier_pattern":
				w.bind(r.text(p), spec, []string{r.text(p)})
			case "pair_pattern":
				if k, v := r.field(p, "key"), r.field(p, "value"); k != nil && v != nil && r.typ(v) == "identifier" {
					w.bind(r.text(v), spec, []string{r.text(k)})
				}
			}
		}
	}
}

// declNames adds the identifiers of a binding pattern to set.
func (w *jsWalker) declNames(n *node, set map[string]bool) {
	if n == nil {
		return
	}
	switch w.r.typ(n) {
	case "identifier", "shorthand_property_identifier_pattern":
		set[w.r.text(n)] = true
	case "object_pattern", "array_pattern", "pair_pattern", "rest_pattern", "assignment_pattern",
		"object_assignment_pattern", "required_parameter", "optional_parameter":
		for _, c := range w.children(n) {
			if w.r.typ(c) == "property_identifier" || w.r.typ(c) == "type_annotation" {
				continue
			}
			if w.r.typ(n) == "pair_pattern" && c == w.r.field(n, "key") {
				continue
			}
			if (w.r.typ(n) == "assignment_pattern" || w.r.typ(n) == "object_assignment_pattern") && c == w.r.field(n, "right") {
				continue
			}
			w.declNames(c, set)
		}
	}
}

// scanTracked finds the values that a catalog callee makes: const x = Callee(...), let x = new Callee(...) and
// this.x = ... in a constructor. The last assignment in source order wins.
func (w *jsWalker) scanTracked(n *node) {
	r := w.r
	switch r.typ(n) {
	case "variable_declarator":
		if name := r.field(n, "name"); name != nil && r.typ(name) == "identifier" {
			w.track(r.text(name), r.field(n, "value"))
		}
	case "method_definition":
		if name := r.field(n, "name"); name != nil && r.text(name) == "constructor" {
			w.scanThis(r.field(n, "body"))
		}
	}
	for i := range n.NamedChildCount() {
		w.scanTracked(n.NamedChild(i))
	}
}

// scanThis finds this.x = value in a constructor body.
func (w *jsWalker) scanThis(n *node) {
	if n == nil || w.isFunc(n) {
		return
	}
	if w.r.typ(n) == "assignment_expression" {
		if left := w.r.field(n, "left"); left != nil && w.r.typ(left) == "member_expression" {
			if obj := w.r.field(left, "object"); obj != nil && w.r.typ(obj) == "this" {
				w.track("this."+w.r.text(w.r.field(left, "property")), w.r.field(n, "right"))
			}
		}
	}
	for i := range n.NamedChildCount() {
		w.scanThis(n.NamedChild(i))
	}
}

// track records name when value is a call or a new of a callee through an import of a module.
func (w *jsWalker) track(name string, value *node) {
	value = w.unwrap(value)
	if value == nil {
		return
	}
	var fn *node
	switch w.r.typ(value) {
	case "call_expression":
		fn = w.r.field(value, "function")
	case "new_expression":
		fn = w.r.field(value, "constructor")
	default:
		return
	}
	ch := w.chain(fn)
	b, ok := w.r.bindings[ch.root]
	if !ch.ok || !ok || b.module == "" {
		return
	}
	w.r.tracked[name] = tracked{module: b.module, callee: strings.Join(append(b.extNames(), ch.rest...), "."), call: value}
}

// extNames gives the names of a binding for the catalog: a default import of a module is the module itself.
func (b binding) extNames() []string {
	if len(b.names) > 0 && b.names[0] == "default" {
		return slices.Clone(b.names[1:])
	}
	return slices.Clone(b.names)
}

// targets gives the symbol IDs of a call through the binding, one for each candidate file.
func (b binding) targets(rest []string, isNew bool) []string {
	names := append(slices.Clone(b.names), rest...)
	if len(names) == 0 {
		names = []string{"default"}
	}
	if isNew {
		names = append(names, "constructor")
	}
	qual := strings.Join(names, ".")
	ids := make([]string, len(b.repo))
	for i, f := range b.repo {
		ids[i] = f + "#" + qual
	}
	return ids
}

// declare makes the symbols of the top level. It gives the bodies to walk and the statements of the top-level code.
func (w *jsWalker) declare(root *node) ([]jsBody, []*node) {
	r := w.r
	var bodies []jsBody
	var module []*node
	for _, st := range w.children(root) {
		switch r.typ(st) {
		case "import_statement", "interface_declaration", "type_alias_declaration", "enum_declaration",
			"ambient_declaration", "function_signature", "empty_statement":
			continue
		case "export_statement":
			b, code := w.declareExport(st)
			bodies = append(bodies, b...)
			if code {
				module = append(module, st)
			}
			continue
		}
		b, code := w.declareStmt(st, st, false, false)
		bodies = append(bodies, b...)
		if code {
			module = append(module, st)
		}
	}
	return bodies, module
}

// declareExport makes the symbols of an export statement. code is true when it holds top-level code.
func (w *jsWalker) declareExport(st *node) ([]jsBody, bool) {
	r := w.r
	if d := r.field(st, "declaration"); d != nil {
		return w.declareStmt(d, st, true, w.hasToken(st, "default"))
	}
	if v := r.field(st, "value"); v != nil {
		return w.declareDefault(st, w.unwrap(v))
	}
	if source := r.field(st, "source"); source != nil && !w.hasToken(st, "type") {
		w.declareReexport(st, source)
	}
	return nil, false
}

// declareDefault makes the symbol of export default <function or class>. Other values are top-level code.
func (w *jsWalker) declareDefault(st, v *node) ([]jsBody, bool) {
	r := w.r
	switch r.typ(v) {
	case "function_expression", "arrow_function", "function", "generator_function":
		name := "default"
		if n := r.field(v, "name"); n != nil {
			name = r.text(n)
		}
		if s := w.funcSym("default", name, st, v, true); s != nil {
			return []jsBody{{st: s, n: v}}, false
		}
		return nil, false
	case "class":
		return w.declareClass(v, st, "default", true), false
	case "identifier":
		return nil, false
	}
	return nil, true
}

// declareReexport makes an alias symbol for each name of export { a, b as c } from './m', with an edge to each
// candidate file.
func (w *jsWalker) declareReexport(st, source *node) {
	r := w.r
	spec, _ := w.stringValue(source)
	_, repo := r.resolveSpec(spec)
	if len(repo) == 0 {
		return
	}
	for _, c := range w.children(st) {
		if r.typ(c) != "export_clause" {
			continue
		}
		for _, sp := range w.children(c) {
			name := r.field(sp, "name")
			if name == nil || w.hasToken(sp, "type") {
				continue
			}
			qual := strings.Trim(r.text(cmp.Or(r.field(sp, "alias"), name)), `"'`)
			s := r.newSym(qual, "alias", qual, st, st, nil)
			if s == nil {
				continue
			}
			sum := sha256.Sum256([]byte(r.text(sp) + " from " + spec))
			s.sym.Hash, s.sym.Exported = hex.EncodeToString(sum[:])[:16], true
			for _, f := range repo {
				r.edge(s, f+"#"+strings.Trim(r.text(name), `"'`), "static", r.line(sp), 0)
			}
		}
	}
}

// declareStmt makes the symbols of one declaration. outer is the node of the span (the export statement when
// there is one). code is true when the statement is top-level code.
func (w *jsWalker) declareStmt(d, outer *node, exported, def bool) ([]jsBody, bool) {
	r := w.r
	switch r.typ(d) {
	case "function_declaration", "generator_function_declaration":
		name := r.text(r.field(d, "name"))
		qual, exp := w.qualOf(name, def), exported || def || w.isExport(name)
		s := w.funcSym(qual, name, outer, d, exp)
		if s == nil {
			return nil, false
		}
		r.top[name] = qual
		return []jsBody{{st: s, n: d}}, false
	case "class_declaration", "abstract_class_declaration":
		name := r.text(r.field(d, "name"))
		return w.declareClass(d, outer, w.qualOf(name, def), exported || def || w.isExport(name)), false
	case "lexical_declaration", "variable_declaration":
		return w.declareVars(d, outer, exported)
	case "expression_statement":
		return w.declareAssign(d)
	case "interface_declaration", "type_alias_declaration", "enum_declaration", "ambient_declaration", "function_signature":
		return nil, false
	}
	return nil, true
}

// qualOf gives the qualified name of a top-level declaration: "default" for a default export.
func (w *jsWalker) qualOf(name string, def bool) string {
	if def || w.defaults[name] {
		return "default"
	}
	return name
}

// isExport tells whether a default export or an export list names a top-level name.
func (w *jsWalker) isExport(name string) bool { return w.defaults[name] || w.exportsOf[name] }

// declareVars makes a func symbol for each const f = () => {} or function expression. The other declarators are
// top-level code, except a require.
func (w *jsWalker) declareVars(d, outer *node, exported bool) ([]jsBody, bool) {
	r := w.r
	decls := w.children(d)
	var bodies []jsBody
	code := false
	for _, v := range decls {
		if r.typ(v) != "variable_declarator" {
			continue
		}
		name, value := r.field(v, "name"), w.unwrap(r.field(v, "value"))
		if value == nil || name == nil || r.typ(name) != "identifier" {
			code = code || (value != nil && w.requireOf(value) == "")
			continue
		}
		if w.requireOf(value) != "" {
			continue
		}
		if !w.isFunc(value) {
			code = true
			continue
		}
		local := r.text(name)
		qual := w.qualOf(local, false)
		span := v
		if len(decls) == 1 {
			span = outer
		}
		if s := w.funcSym(qual, local, span, value, exported || w.isExport(local)); s != nil {
			r.top[local] = qual
			bodies = append(bodies, jsBody{st: s, n: value})
		}
	}
	return bodies, code
}

// declareAssign makes the symbols of module.exports = function, exports.f = function and X.y = function.
func (w *jsWalker) declareAssign(st *node) ([]jsBody, bool) {
	r := w.r
	kids := w.children(st)
	if len(kids) != 1 || r.typ(kids[0]) != "assignment_expression" {
		return nil, true
	}
	left, right := r.field(kids[0], "left"), w.unwrap(r.field(kids[0], "right"))
	if left == nil || right == nil || !w.isFunc(right) {
		return nil, true
	}
	ch := w.chain(left)
	if !ch.ok || ch.root == "this" {
		return nil, true
	}
	fname := ""
	if n := r.field(right, "name"); n != nil {
		fname = r.text(n)
	}
	s, ok := w.assignSym(append([]string{ch.root}, ch.rest...), fname, st, right)
	if !ok {
		return nil, true
	}
	if s == nil {
		return nil, false
	}
	return []jsBody{{st: s, n: right}}, false
}

// assignSym makes the symbol of a function that an assignment to the path parts gives. ok is false when the path
// is not module.exports, exports.f, module.exports.f, X.y or X.prototype.y.
func (w *jsWalker) assignSym(parts []string, fname string, st, fn *node) (*symState, bool) {
	last := parts[len(parts)-1]
	switch {
	case len(parts) == 2 && parts[0] == "module" && parts[1] == "exports":
		return w.funcSym("default", cmp.Or(fname, "default"), st, fn, true), true
	case len(parts) == 2 && parts[0] == "exports", len(parts) == 3 && parts[0] == "module" && parts[1] == "exports":
		return w.funcSym(last, last, st, fn, true), true
	case len(parts) == 2, len(parts) == 3 && parts[1] == "prototype":
		s := w.funcSym(parts[0]+"."+last, last, st, fn, false)
		if s != nil {
			s.sym.Kind, s.sym.Recv = "method", parts[0]
		}
		return s, true
	}
	return nil, false
}

// funcSym makes a func symbol. span is the node of the lines and the hash, fn the function with the body.
func (w *jsWalker) funcSym(qual, name string, span, fn *node, exported bool) *symState {
	s := w.r.newSym(qual, "func", name, span, span, w.r.field(fn, "body"))
	if s != nil {
		s.sym.Exported = exported
	}
	return s
}

// declareClass makes the type symbol of a class and a method symbol for each method and each function field.
func (w *jsWalker) declareClass(d, outer *node, qual string, exported bool) []jsBody {
	r := w.r
	name := qual
	if n := r.field(d, "name"); n != nil {
		name = r.text(n)
	}
	body := r.field(d, "body")
	cs := r.newSym(qual, "type", name, outer, outer, body)
	if cs == nil {
		return nil
	}
	cs.sym.Exported = exported
	r.top[name] = qual
	methods := map[string]bool{}
	r.classes[qual] = methods
	if body == nil {
		return nil
	}
	var bodies []jsBody
	for _, m := range w.children(body) {
		bodies = append(bodies, w.classMember(m, cs, qual, exported, methods)...)
	}
	return bodies
}

// classMember makes the method symbol of a method or a function field. The value of another field and a static
// block run under the class symbol cs.
func (w *jsWalker) classMember(m *node, cs *symState, qual string, exported bool, methods map[string]bool) []jsBody {
	r := w.r
	var mname, fn *node
	switch r.typ(m) {
	case "method_definition":
		mname, fn = r.field(m, "name"), m
	case "field_definition", "public_field_definition":
		mname = cmp.Or(r.field(m, "property"), r.field(m, "name"))
		v := w.unwrap(r.field(m, "value"))
		if v != nil && !w.isFunc(v) {
			return []jsBody{{st: cs, n: v, class: qual}}
		}
		fn = v
	case "class_static_block":
		return []jsBody{{st: cs, n: m, class: qual}}
	}
	if mname == nil || fn == nil {
		return nil
	}
	key := strings.TrimPrefix(r.text(mname), "#")
	private := r.typ(mname) == "private_property_identifier"
	for _, c := range w.children(m) {
		if r.typ(c) == "accessibility_modifier" && r.text(c) == "private" {
			private = true
		}
	}
	methods[key] = true
	s := r.newSym(qual+"."+key, "method", key, m, m, r.field(fn, "body"))
	if s == nil {
		return nil
	}
	s.sym.Recv, s.sym.Exported = qual, exported && !private
	return []jsBody{{st: s, n: fn, class: qual}}
}

// module makes the __module__ symbol of the top-level code. It exists when the code has a call, a fact or an
// entry, or when the file is a test file.
func (w *jsWalker) module(stmts []*node) {
	r := w.r
	st := &symState{sym: codemap.Symbol{
		ID: r.file + "#__module__", Kind: "module", Name: "__module__", File: r.file,
		Lines: [2]int{r.lineBase + 1, r.lineBase + lineCount(r.src)}, Exported: false, Test: r.test,
	}, calls: map[string]*codemap.Call{}}
	entries := len(r.part.Entries)
	h := sha256.New()
	for _, s := range stmts {
		h.Write(r.src[r.docStart(s):s.EndByte()])
		h.Write([]byte{'\n'})
		for _, part := range w.moduleParts(s) {
			w.walk(part, jsCtx{st: st})
		}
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

// moduleParts gives the nodes of a top-level statement that run as top-level code. A declarator with a function
// or a require value is not top-level code.
func (w *jsWalker) moduleParts(st *node) []*node {
	r := w.r
	d := st
	if r.typ(st) == "export_statement" {
		if v := r.field(st, "value"); v != nil {
			return []*node{v}
		}
		if d = r.field(st, "declaration"); d == nil {
			return nil
		}
	}
	if t := r.typ(d); t != "lexical_declaration" && t != "variable_declaration" {
		return []*node{st}
	}
	var out []*node
	for _, v := range w.children(d) {
		value := r.field(v, "value")
		if r.typ(v) == "variable_declarator" && value != nil && !w.isFunc(w.unwrap(value)) && w.requireOf(value) == "" {
			out = append(out, value)
		}
	}
	return out
}

// lineCount counts the lines as the builder does.
func lineCount(src []byte) int {
	n := strings.Count(string(src), "\n")
	if len(src) > 0 && src[len(src)-1] != '\n' {
		n++
	}
	return max(n, 1)
}

// pathEntries adds the entries of the files that a catalog path glob matches, for example a Next.js route.
func (w *jsWalker) pathEntries() {
	r := w.r
	if !r.paths || r.test {
		return
	}
	pe, ok := r.s.cat.pathEntry(r.file)
	if !ok {
		return
	}
	route := routeOf(r.file)
	for _, name := range pe.Exports {
		st := r.syms[r.file+"#"+name]
		if st == nil || !st.sym.Exported {
			continue
		}
		method := ""
		if pe.Kind == "http" {
			method = name
			if name == "default" {
				method = "*"
			}
		}
		r.part.Entries = append(r.part.Entries, codemap.Entry{
			Symbol: st.sym.ID, Kind: pe.Kind, Method: method, Route: route, File: r.file, Line: st.sym.Lines[0],
		})
	}
}

// routeOf gives the route of a file under app/ or pages/ (with an optional src/ before). For pages, the file name
// is part of the route, except index.
func routeOf(p string) string {
	segs := strings.Split(p, "/")
	if len(segs) > 0 && segs[0] == "src" {
		segs = segs[1:]
	}
	if len(segs) < 2 {
		return "/"
	}
	rest := segs[1 : len(segs)-1]
	if segs[0] == "pages" {
		base := segs[len(segs)-1]
		if stem := strings.TrimSuffix(base, path.Ext(base)); stem != "index" {
			rest = append(rest, stem)
		}
	}
	return "/" + strings.Join(rest, "/")
}
