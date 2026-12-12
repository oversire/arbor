package script

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/oversire/arbor/codemap"
)

// jsChain is the callee of a call as a root name and properties, for example db.users.find.
// ok is false when a part is not a name (a call or a subscript). method is the last name even then.
// member is true for a property access.
type jsChain struct {
	root   string
	rest   []string
	method string
	name   *node
	ok     bool
	member bool
}

// chain reads the callee of a call, a new or a JSX tag.
func (w *jsWalker) chain(fn *node) jsChain {
	r := w.r
	for fn != nil {
		if t := r.typ(fn); t == "parenthesized_expression" || t == "non_null_expression" {
			kids := w.r.children(fn)
			if len(kids) == 0 {
				break
			}
			fn = kids[0]
			continue
		}
		break
	}
	if fn == nil {
		return jsChain{}
	}
	switch r.typ(fn) {
	case "identifier", "this", "super":
		return jsChain{root: r.text(fn), method: r.text(fn), name: fn, ok: true}
	case "member_expression":
		obj, prop := r.field(fn, "object"), r.field(fn, "property")
		if obj == nil || prop == nil {
			return jsChain{}
		}
		name := strings.TrimPrefix(r.text(prop), "#")
		inner := w.chain(obj)
		out := jsChain{method: name, name: prop, member: true, ok: inner.ok && r.typ(prop) != "computed_property_name"}
		if out.ok {
			out.root, out.rest = inner.root, append(slices.Clone(inner.rest), name)
		}
		return out
	}
	return jsChain{}
}

// args gives the arguments of a call or a new. A tagged template has the template as its one argument.
func (w *jsWalker) args(call *node) []*node {
	a := w.r.field(call, "arguments")
	if a == nil {
		return nil
	}
	if w.r.typ(a) != "arguments" {
		return []*node{a}
	}
	return w.r.children(a)
}

// locals gives the names that a function declares: its parameters and the declarations of its body,
// without the nested functions.
func (w *jsWalker) locals(fn *node) map[string]bool {
	r := w.r
	set := map[string]bool{}
	if p := r.field(fn, "parameters"); p != nil {
		for _, c := range w.r.children(p) {
			w.declNames(c, set)
		}
	}
	if p := r.field(fn, "parameter"); p != nil {
		w.declNames(p, set)
	}
	var scan func(n *node)
	scan = func(n *node) {
		switch r.typ(n) {
		case "variable_declarator":
			w.declNames(r.field(n, "name"), set)
		case "function_declaration", "generator_function_declaration", "class_declaration":
			if name := r.field(n, "name"); name != nil {
				set[r.text(name)] = true
			}
			return
		case "function_expression", "arrow_function", "function", "generator_function", "method_definition", "class":
			return
		case "catch_clause":
			w.declNames(r.field(n, "parameter"), set)
		case "for_in_statement":
			if r.field(n, "kind") != nil {
				w.declNames(r.field(n, "left"), set)
			}
		}
		for i := range n.NamedChildCount() {
			scan(n.NamedChild(i))
		}
	}
	if body := r.field(fn, "body"); body != nil {
		scan(body)
	}
	return set
}

// walk walks a body and adds the edges, the facts, the queries and the entries to the symbol of c.
func (w *jsWalker) walk(n *node, c jsCtx) {
	r := w.r
	switch r.typ(n) {
	case "comment":
		return
	case "call_expression":
		w.call(n, c)
		return
	case "new_expression":
		w.newExpr(n, c)
		return
	case "jsx_opening_element", "jsx_self_closing_element":
		w.jsx(n, c)
	case "for_statement", "for_in_statement", "while_statement", "do_statement":
		body := r.field(n, "body")
		for i := range n.NamedChildCount() {
			ch := n.NamedChild(i)
			if body != nil && ch.StartByte() == body.StartByte() && ch.EndByte() == body.EndByte() {
				w.walk(ch, jsCtx{st: c.st, class: c.class, loop: c.loop + 1})
			} else {
				w.walk(ch, c)
			}
		}
		return
	case "function_declaration", "generator_function_declaration", "function_expression", "arrow_function",
		"method_definition", "function", "generator_function":
		r.scopes = append(r.scopes, w.locals(n))
		for i := range n.NamedChildCount() {
			w.walk(n.NamedChild(i), c)
		}
		r.scopes = r.scopes[:len(r.scopes)-1]
		return
	}
	for i := range n.NamedChildCount() {
		w.walk(n.NamedChild(i), c)
	}
}

// call adds the edges and the facts of a call, then walks its parts. A route handler goes to its own symbol, and
// the function argument of a loop method runs in a loop.
func (w *jsWalker) call(n *node, c jsCtx) {
	r := w.r
	if w.requireOf(n) != "" {
		return
	}
	fn := r.field(n, "function")
	ch := w.chain(fn)
	line := r.line(cmp.Or(ch.name, fn))
	c.st.hasCall = true
	w.edges(ch, c, false, line)
	args := w.args(n)
	handler, hs := w.match(ch, args, nil, c, line)
	if fn != nil {
		w.walk(fn, c)
	}
	loop := ch.member && loopMethods[ch.method]
	for i, a := range args {
		switch {
		case i+1 == handler:
			w.walk(a, jsCtx{st: hs, class: c.class})
		case loop && w.isFunc(w.unwrap(a)):
			w.walk(a, jsCtx{st: c.st, class: c.class, loop: c.loop + 1})
		default:
			w.walk(a, c)
		}
	}
}

// newExpr adds the edge to the constructor of a class and the facts of the callee.
func (w *jsWalker) newExpr(n *node, c jsCtx) {
	r := w.r
	fn := r.field(n, "constructor")
	ch := w.chain(fn)
	line := r.line(cmp.Or(ch.name, fn))
	c.st.hasCall = true
	w.edges(ch, c, true, line)
	w.match(ch, w.args(n), n, c, line)
	for i := range n.NamedChildCount() {
		w.walk(n.NamedChild(i), c)
	}
}

// jsx adds the edge of a component tag: a name with an upper case first letter, or a member name.
func (w *jsWalker) jsx(n *node, c jsCtx) {
	name := w.r.field(n, "name")
	if name == nil {
		return
	}
	ch := w.chain(name)
	if !ch.ok || (!ch.member && (ch.root == "" || ch.root[0] < 'A' || ch.root[0] > 'Z')) {
		return
	}
	w.edges(ch, c, false, w.r.line(name))
}

// edges adds an edge from c.st to each target of a callee.
func (w *jsWalker) edges(ch jsChain, c jsCtx, isNew bool, line int) {
	ids, via := w.targets(ch, c, isNew)
	for _, id := range ids {
		w.r.edge(c.st, id, via, line, c.loop)
	}
}

// targets gives the symbol IDs that a callee can be: this.m of the class, a name of an import of the repo
// (one ID for each candidate file), or a top-level symbol of the file. A local name shadows the last two.
func (w *jsWalker) targets(ch jsChain, c jsCtx, isNew bool) ([]string, string) {
	r := w.r
	if !ch.ok {
		return nil, ""
	}
	if ch.root == "this" {
		if len(ch.rest) == 1 && c.class != "" && r.classes[c.class][ch.rest[0]] {
			return []string{r.file + "#" + c.class + "." + ch.rest[0]}, "self"
		}
		return nil, ""
	}
	if r.shadowed(ch.root) {
		return nil, ""
	}
	if b, ok := r.bindings[ch.root]; ok {
		return b.targets(ch.rest, isNew), "static"
	}
	qual, ok := r.top[ch.root]
	if !ok {
		return nil, ""
	}
	switch {
	case len(ch.rest) > 0:
		qual += "." + strings.Join(ch.rest, ".")
	case isNew && r.classes[qual] != nil:
		qual += ".constructor"
	}
	if r.syms[r.file+"#"+qual] == nil {
		return nil, ""
	}
	return []string{r.file + "#" + qual}, "static"
}

// ruleMatch is the catalog rule of one call. creation is the call that made a tracked value, and methods are the
// method names after that value.
type ruleMatch struct {
	rule        *CatalogRule
	value, conf string
	model       string
	creation    *node
	methods     []string
}

// match adds the fact of the first catalog rule of a call. made is the new expression itself, or nil for a call.
// For a route with an anonymous handler, it gives the 1-based position of the handler and its new symbol.
func (w *jsWalker) match(ch jsChain, args []*node, made *node, c jsCtx, line int) (int, *symState) {
	m, ok := w.resolve(ch, made)
	if !ok {
		return 0, nil
	}
	handler := 0
	if m.rule.Entry != "" {
		handler = m.rule.HandlerArg
		if handler < 0 {
			handler += len(args) + 1
		}
		if handler < 1 || handler > len(args) || handler == m.rule.RouteArg {
			return 0, nil
		}
	}
	f, sql, ok := w.fact(m, args, c, line)
	if !ok {
		return 0, nil
	}
	r := w.r
	c.st.facts = append(c.st.facts, f)
	if sql != "" {
		r.part.Queries = append(r.part.Queries, codemap.Query{
			Symbol: c.st.sym.ID, File: r.file, Line: line, Text: sql,
			Dialect: cmp.Or(m.rule.Dialect, r.s.cat.dialectOf(r.modules)), InLoop: c.loop > 0,
		})
	}
	if m.rule.Entry != "http" || r.test {
		return 0, nil
	}
	route, _ := w.stringValue(argAt(args, m.rule.RouteArg))
	if route == "" {
		return 0, nil
	}
	if hs := w.entry(m, args[handler-1], route, c, line); hs != nil {
		return handler, hs
	}
	return 0, nil
}

// resolve finds the rule of a call: a callee through an import or a global name, a method on a tracked value, then
// an any rule.
func (w *jsWalker) resolve(ch jsChain, made *node) (ruleMatch, bool) {
	if m, ok := w.resolveCallee(ch); ok {
		return m, true
	}
	if made != nil {
		return ruleMatch{}, false
	}
	if ch.ok && len(ch.rest) > 0 {
		if m, ok := w.resolveTracked(ch); ok {
			return m, true
		}
	}
	if ch.member {
		if rule := w.r.s.cat.anyMethod(ch.method); rule != nil {
			return ruleMatch{rule: rule, value: ch.method, conf: "name"}, true
		}
	}
	return ruleMatch{}, false
}

// resolveCallee finds the rule of a callee through an import or a global name that no local name hides.
func (w *jsWalker) resolveCallee(ch jsChain) (ruleMatch, bool) {
	r := w.r
	if !ch.ok || ch.root == "this" || r.shadowed(ch.root) {
		return ruleMatch{}, false
	}
	b, bound := r.bindings[ch.root]
	switch {
	case bound && b.module != "":
		callee := strings.Join(append(b.extNames(), ch.rest...), ".")
		if rule := r.s.cat.callee(b.module, callee); rule != nil {
			return ruleMatch{rule: rule, value: strings.Trim(b.module+"."+callee, ".")}, true
		}
	case !bound && !r.names[ch.root]:
		callee := strings.Join(append([]string{ch.root}, ch.rest...), ".")
		if rule := r.s.cat.callee("", callee); rule != nil {
			return ruleMatch{rule: rule, value: callee}, true
		}
	}
	return ruleMatch{}, false
}

// resolveTracked finds the method rule of a call on a tracked value, such as pool.query or this.db.query.
func (w *jsWalker) resolveTracked(ch jsChain) (ruleMatch, bool) {
	key, rest := ch.root, ch.rest
	if ch.root == "this" {
		key, rest = "this."+ch.rest[0], ch.rest[1:]
	}
	tv, ok := w.r.tracked[key]
	if !ok {
		return ruleMatch{}, false
	}
	rule := w.r.s.cat.method(tv.module, tv.callee, rest)
	if rule == nil {
		return ruleMatch{}, false
	}
	parts := []string{tv.module}
	if tv.callee != "" {
		parts = append(parts, tv.callee)
	}
	m := ruleMatch{rule: rule, value: strings.Join(append(parts, rest...), "."), creation: tv.call, methods: rest}
	if len(rest) == 2 {
		m.model = rest[0]
	}
	return m, true
}

// fact makes the fact of a matched call and gives the SQL text of a db rule. A sql rule without SQL text gives no
// fact.
func (w *jsWalker) fact(m ruleMatch, args []*node, c jsCtx, line int) (codemap.Fact, string, bool) {
	rule := m.rule
	f := codemap.Fact{
		Kind: rule.Kind, Value: m.value, Line: line, Src: "static", InLoop: c.loop > 0, Conf: m.conf, Op: rule.Op,
		Flags: slices.Clone(rule.Flags),
	}
	sql := ""
	switch {
	case rule.SQLArg > 0:
		text, ok := w.sqlText(argAt(args, rule.SQLArg))
		if !ok {
			return f, "", false
		}
		v, d, ok := codemap.SQLFact(text)
		if !ok {
			return f, "", false
		}
		f.Value, f.Detail, sql = v, d, text
	case rule.Verb != "":
		f.Value = strings.TrimSpace(rule.Verb + " " + m.model)
	}
	if rule.DetailArg > 0 && f.Detail == "" {
		f.Detail, _ = w.stringValue(argAt(args, rule.DetailArg))
	}
	if rule.Entry != "" {
		route, _ := w.stringValue(argAt(args, rule.RouteArg))
		f.Detail = cmp.Or(f.Detail, route)
	}
	if na := rule.NeedsArg; na != nil {
		target := args
		if rule.Method != "" {
			target = nil
			if m.creation != nil {
				target = w.args(m.creation)
			}
		}
		if w.missing(target, na) && !slices.Contains(f.Flags, na.Flag) {
			f.Flags = append(f.Flags, na.Flag)
		}
	}
	return f, sql, true
}

// entry adds the http entries of a route. An anonymous handler gets its own symbol, and entry gives it.
func (w *jsWalker) entry(m ruleMatch, handler *node, route string, c jsCtx, line int) *symState {
	r := w.r
	method := m.rule.HTTPMethod
	if method == "" {
		last := cmp.Or(m.rule.Method, m.rule.Callee)
		if len(m.methods) > 0 {
			last = m.methods[len(m.methods)-1]
		}
		method = strings.ToUpper(last[strings.LastIndex(last, ".")+1:])
	}
	h := w.unwrap(handler)
	if w.isFunc(h) {
		hs := w.routeSym(method, route, h)
		if hs != nil {
			r.part.Entries = append(r.part.Entries, codemap.Entry{Symbol: hs.sym.ID, Kind: "http", Method: method, Route: route, File: r.file, Line: line})
		}
		return hs
	}
	ids, _ := w.targets(w.chain(h), c, false)
	for _, id := range ids {
		r.part.Entries = append(r.part.Entries, codemap.Entry{Symbol: id, Kind: "http", Method: method, Route: route, File: r.file, Line: line})
	}
	return nil
}

// argAt gives the 1-based argument i, or nil.
func argAt(args []*node, i int) *node {
	if i < 1 || i > len(args) {
		return nil
	}
	return args[i-1]
}

// routeSym makes the symbol of an anonymous route handler: route_<METHOD>_<slug>, with a suffix for a repeat.
func (w *jsWalker) routeSym(method, route string, h *node) *symState {
	r := w.r
	qual := "route_" + strings.Trim(nonWord.ReplaceAllString(strings.ReplaceAll(method, "*", "ALL"), "_"), "_")
	if slug := strings.Trim(nonWord.ReplaceAllString(route, "_"), "_"); slug != "" {
		qual += "_" + slug
	}
	r.routes[qual]++
	if n := r.routes[qual]; n > 1 {
		qual += fmt.Sprintf("_%d", n)
	}
	s := r.newSym(qual, "func", method+" "+route, h, h, r.field(h, "body"))
	return s
}

// missing tells whether the object argument na.Arg lacks the property na.Name. A missing argument lacks it.
// An argument that is not an object literal, or an object with a spread, is not known and gives false.
func (w *jsWalker) missing(args []*node, na *NeedsArg) bool {
	r := w.r
	if na.Arg < 1 {
		return false
	}
	if na.Arg > len(args) {
		return true
	}
	obj := w.unwrap(args[na.Arg-1])
	if r.typ(obj) != "object" {
		return false
	}
	for _, p := range w.r.children(obj) {
		switch r.typ(p) {
		case "spread_element":
			return false
		case "shorthand_property_identifier":
			if r.text(p) == na.Name {
				return false
			}
		case "pair", "method_definition":
			key := cmp.Or(r.field(p, "key"), r.field(p, "name"))
			if key != nil && strings.Trim(r.text(key), `"'`) == na.Name {
				return false
			}
		}
	}
	return true
}

// sqlText gives the SQL text of an argument: a string, a template with "?" for each substitution, a + chain with
// "?" for each part that is not constant, or a top-level const string.
func (w *jsWalker) sqlText(n *node) (string, bool) {
	r := w.r
	if n == nil {
		return "", false
	}
	switch r.typ(n) {
	case "parenthesized_expression":
		kids := w.r.children(n)
		if len(kids) == 1 {
			return w.sqlText(kids[0])
		}
	case "template_string":
		var b strings.Builder
		for i := range n.NamedChildCount() {
			switch c := n.NamedChild(i); r.typ(c) {
			case "template_substitution":
				b.WriteString("?")
			default:
				b.WriteString(r.text(c))
			}
		}
		return b.String(), true
	case "binary_expression":
		op := ""
		for i := range n.ChildCount() {
			if c := n.Child(i); !c.IsNamed() {
				op = r.text(c)
			}
		}
		if op != "+" {
			return "", false
		}
		left, lok := w.sqlText(r.field(n, "left"))
		right, rok := w.sqlText(r.field(n, "right"))
		if !lok && !rok {
			return "", false
		}
		if !lok {
			left = "?"
		}
		if !rok {
			right = "?"
		}
		return left + right, true
	}
	return w.stringValue(n)
}
