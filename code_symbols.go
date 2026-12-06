package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// param is a parameter of a function or method, with its type if it declares one.
type param struct {
	name string
	typ  string
}

// symbol is a function, method or class found in the file.
type symbol struct {
	depth  int // nesting level: 0 at the top level, 1 inside a class, etc.
	kind   string
	name   string
	line   int // line where it is declared (1-based), to match it with the detector's facts
	params []param
	ret    string
	loops  int  // maximum loop depth; for classes, that of the most expensive method
	fixed  bool // a loop over a fixed-size collection was discounted from the depth
}

// symInfo is what is read from a node that declares a symbol.
type symInfo struct {
	kind, name string
	params     *sitter.Node // parameter list, or the single parameter of `x => ...`
	ret        string
	body       *sitter.Node
}

var (
	pySkip = map[string]bool{"self": true, "cls": true}
	jsSkip = map[string]bool{"this": true}
)

// functionsOf returns the functions and methods of a file: its classes are left out.
func functionsOf(syms []symbol) []symbol {
	var out []symbol
	for _, s := range syms {
		if s.kind != "class" {
			out = append(out, s)
		}
	}
	return out
}

// analyzeSymbols returns the functions, classes and methods in the file, with their nesting level.
// It walks the tree in order: each symbol opens a level for everything it contains.
func analyzeSymbols(p *parsed) []symbol {
	var out []symbol
	var visit func(n *sitter.Node, depth int, inClass bool)
	visit = func(n *sitter.Node, depth int, inClass bool) {
		if s, ok := p.symbolAt(n, inClass); ok {
			kind := s.kind
			if kind == "function" && inClass {
				kind = "method"
			}
			loops, fixed := 0, false
			if kind != "class" {
				loops, fixed = complexityOf(p, s.body)
			}
			out = append(out, symbol{depth: depth, kind: kind, name: s.name, line: int(n.StartPoint().Row) + 1,
				params: p.paramList(s.params), ret: s.ret, loops: loops, fixed: fixed})
			depth++
			inClass = kind == "class"
		}
		for _, c := range namedChildren(n) {
			visit(c, depth, inClass)
		}
	}
	visit(p.root, 0, false)
	rollUpLoops(out)
	return out
}

// rollUpLoops sets each class's loops to the maximum over all of its descendants, in one pass.
// syms are in order of appearance (preorder), so the descendants of a symbol are the entries
// that follow it until one with the same or a lower depth appears. A stack keeps the open
// ancestors; when one closes, its maximum passes to the ancestor below it.
func rollUpLoops(syms []symbol) {
	type frame struct {
		idx, depth int
		sub        int // maximum loops among the descendants seen so far
	}
	var stack []frame
	closeTop := func() {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		s := &syms[f.idx]
		if s.kind == "class" {
			s.loops = f.sub
		}
		if len(stack) > 0 {
			parent := &stack[len(stack)-1]
			parent.sub = max(parent.sub, s.loops, f.sub)
		}
	}

	for i := range syms {
		for len(stack) > 0 && stack[len(stack)-1].depth >= syms[i].depth {
			closeTop()
		}
		stack = append(stack, frame{idx: i, depth: syms[i].depth})
	}
	for len(stack) > 0 {
		closeTop()
	}
}

// symbolAt reports whether the node declares a class, function or method, and reads its data.
// inClass indicates that the node hangs directly from a class: only there is a
// method_definition a method (in an object literal it is not listed).
func (p *parsed) symbolAt(n *sitter.Node, inClass bool) (symInfo, bool) {
	name := func() string { return p.text(n.ChildByFieldName("name")) }
	if p.isPy() {
		switch n.Type() {
		case "function_definition":
			return symInfo{kind: "function", name: name(), params: n.ChildByFieldName("parameters"),
				ret: strings.TrimSpace(p.text(n.ChildByFieldName("return_type"))), body: n.ChildByFieldName("body")}, true
		case "class_definition":
			return symInfo{kind: "class", name: name()}, true
		}
		return symInfo{}, false
	}

	switch n.Type() {
	case "function_declaration", "generator_function_declaration":
		return symInfo{kind: "function", name: name(), params: n.ChildByFieldName("parameters"),
			ret: p.jsReturn(n), body: n.ChildByFieldName("body")}, true
	case "method_definition":
		if !inClass {
			return symInfo{}, false
		}
		return symInfo{kind: "method", name: name(), params: n.ChildByFieldName("parameters"),
			ret: p.jsReturn(n), body: n.ChildByFieldName("body")}, true
	case "class_declaration", "abstract_class_declaration":
		return symInfo{kind: "class", name: name()}, true
	case "variable_declarator":
		// const f = (a, b) => ... or const f = function () {...}
		fn := n.ChildByFieldName("value")
		id := n.ChildByFieldName("name")
		if fn == nil || id == nil || id.Type() != "identifier" {
			return symInfo{}, false
		}
		switch fn.Type() {
		case "arrow_function", "function_expression", "function":
		default:
			return symInfo{}, false
		}
		params := fn.ChildByFieldName("parameters")
		if params == nil {
			params = fn.ChildByFieldName("parameter")
		}
		return symInfo{kind: "function", name: p.text(id), params: params, ret: p.jsReturn(fn), body: fn.ChildByFieldName("body")}, true
	}
	return symInfo{}, false
}

// jsReturn reads the TypeScript return type without the colon; empty in JS.
func (p *parsed) jsReturn(n *sitter.Node) string {
	t := strings.TrimSpace(p.text(n.ChildByFieldName("return_type")))
	return strings.TrimSpace(strings.TrimPrefix(t, ":"))
}

// paramList reads the parameters, ignoring the ones that don't count (self, this, * and /).
func (p *parsed) paramList(params *sitter.Node) []param {
	if params == nil {
		return nil
	}
	skip := jsSkip
	if p.isPy() {
		skip = pySkip
	}
	// `x => ...`: the single parameter does not come in a list.
	nodes := []*sitter.Node{params}
	if params.Type() != "identifier" {
		nodes = namedChildren(params)
	}

	var out []param
	for _, c := range nodes {
		if c.Type() == "comment" {
			continue
		}
		pr := parseParam(p.text(c))
		if pr.name == "" || skip[pr.name] || pr.name == "*" || pr.name == "/" {
			continue
		}
		out = append(out, pr)
	}
	return out
}

// parseParam extracts name and type from "name: type = value"; without a type it is marked "untyped".
func parseParam(s string) param {
	s = strings.TrimSpace(s)
	if i := topLevel(s, '='); i >= 0 {
		s = s[:i]
	}
	typ := "untyped"
	if i := topLevel(s, ':'); i >= 0 {
		if t := strings.TrimSpace(s[i+1:]); t != "" {
			typ = t
		}
		s = s[:i]
	}
	name := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "?"))
	for _, mod := range []string{"private ", "public ", "protected ", "readonly "} {
		name = strings.TrimPrefix(name, mod)
	}
	return param{name: name, typ: typ}
}

// topLevel returns the position of c outside (), [] and {}, or -1. It ignores the "=" of "=>".
func topLevel(s string, c byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		default:
			if s[i] == c && depth == 0 && !(c == '=' && i+1 < len(s) && s[i+1] == '>') {
				return i
			}
		}
	}
	return -1
}

// describe says what a function takes and returns: "2 parameters: a: int, b: str · returns: bool".
func (s symbol) describe() string {
	parts := make([]string, 0, len(s.params))
	for _, p := range s.params {
		parts = append(parts, p.name+": "+p.typ)
	}
	text := countText(len(s.params))
	if len(parts) > 0 {
		text += ": " + strings.Join(parts, ", ")
	}
	return text + " · returns: " + cmp.Or(s.ret, "untyped")
}

func countText(n int) string {
	if n == 1 {
		return "1 parameter"
	}
	return fmt.Sprintf("%d parameters", n)
}

// Complexity: estimates the depth of nested loops in a function body. analyzeSymbols calls
// complexityOf with the body node, and the report uses explain and alert. The language arrives
// as "python" or "js", as in the rest of the project.

// Nodes that are a loop in each language.
var (
	pyLoopTypes = map[string]bool{
		"for_statement": true, "while_statement": true,
		"list_comprehension": true, "set_comprehension": true,
		"dictionary_comprehension": true, "generator_expression": true,
	}
	jsLoopTypes = map[string]bool{
		"for_statement": true, "for_in_statement": true,
		"while_statement": true, "do_statement": true,
	}
	// Functional calls that iterate: items.map(...), items.forEach(...).
	jsIterMethods = map[string]bool{"forEach": true, "map": true, "filter": true, "reduce": true}

	// Nested definitions: they have their own symbol and their own complexity.
	pyNestedDefs = map[string]bool{"function_definition": true, "class_definition": true}
	jsNestedDefs = map[string]bool{
		"function_declaration": true, "generator_function_declaration": true,
		"method_definition": true, "class_declaration": true, "abstract_class_declaration": true,
	}
)

// complexityOf returns the maximum depth of nested loops inside body. fixed is true when a loop over
// a fixed-size collection was discounted while counting, so the report can explain the lower level.
func complexityOf(p *parsed, body *sitter.Node) (loops int, fixed bool) {
	if body == nil {
		return 0, false
	}
	loops = loopDepth(p, body, nil, &fixed)
	return loops, fixed
}

// loopDepth counts the loop levels under n. vars are the variables of the open for...of
// loops: a for...of that iterates over one of them does not add a level. fixed is set when a
// Python loop over a fixed-size collection is discounted, so the body is walked only once.
func loopDepth(p *parsed, n *sitter.Node, vars []string, fixed *bool) int {
	own := loopsAt(p, n, fixed)
	if own > 0 {
		if v, isOf := forOfVar(p, n); isOf {
			if iteratesElementOf(p, n, vars) {
				own = 0
			} else {
				vars = append(slices.Clone(vars), v)
			}
		}
	}

	best := 0
	for _, c := range namedChildren(n) {
		if isNestedDef(p, c) {
			continue
		}
		best = max(best, loopDepth(p, c, vars, fixed))
	}
	return own + best
}

// loopsAt says how many levels the node itself adds: 0 if it is not a loop. A comprehension
// with several `for` clauses (`[x for r in rows for x in r]`) adds one level for each.
func loopsAt(p *parsed, n *sitter.Node, fixed *bool) int {
	t := n.Type()
	if p.isPy() {
		if !pyLoopTypes[t] {
			return 0
		}
		if t == "for_statement" {
			if p.fixedIterable(n.ChildByFieldName("right")) {
				*fixed = true
				return 0
			}
			return 1
		}
		// A comprehension adds one level per clause whose iterable is not fixed.
		levels := 0
		for _, c := range namedChildren(n) {
			if c.Type() != "for_in_clause" {
				continue
			}
			if p.fixedIterable(c.ChildByFieldName("right")) {
				*fixed = true
				continue
			}
			levels++
		}
		return levels
	}
	if jsLoopTypes[t] {
		return 1
	}
	if t == "call_expression" {
		fn := n.ChildByFieldName("function")
		if fn != nil && fn.Type() == "member_expression" && jsIterMethods[p.text(fn.ChildByFieldName("property"))] {
			return 1
		}
	}
	return 0
}

// bindingInfo says which names of a Python file are bound to a value whose size the code fixes.
type bindingInfo struct {
	count map[string]int  // bindings of each name, in any scope of the file
	fixed map[string]bool // names with a single binding, to a fixed-size value
}

// bindings counts the bindings of every name in the file. A name counts as bound once when it is
// the target of an assignment or a loop, a parameter, or a function or class name. Other binding
// forms (with ... as, import) are not counted, so a name bound only that way looks like a single
// binding; these are rare enough that the rule accepts it.
func (p *parsed) bindings() *bindingInfo {
	if p.bind != nil {
		return p.bind
	}
	bi := &bindingInfo{count: map[string]int{}, fixed: map[string]bool{}}
	value := map[string]*sitter.Node{} // right side of each plain assignment
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		switch n.Type() {
		case "assignment", "augmented_assignment":
			left := n.ChildByFieldName("left")
			switch {
			case left == nil:
			case left.Type() == "identifier":
				bi.count[p.text(left)]++
				if n.Type() == "assignment" {
					value[p.text(left)] = n.ChildByFieldName("right")
				}
			default: // a, b = ...  or  obj.x = ...
				p.countTargets(left, bi)
			}
		case "for_statement", "for_in_clause":
			p.countTargets(n.ChildByFieldName("left"), bi)
		case "parameters":
			for _, id := range descendantsOfType(n, "identifier") {
				bi.count[p.text(id)]++
			}
		case "function_definition", "class_definition":
			if name := n.ChildByFieldName("name"); name != nil {
				bi.count[p.text(name)]++
			}
		}
		for _, c := range namedChildren(n) {
			walk(c)
		}
	}
	walk(p.root)

	// A name is fixed when its one binding is a fixed-size value. That value may use other fixed
	// names (args = sys.argv[1:], both = A + B), so the set grows until a pass adds nothing. Each
	// pass that changes the set adds at least one name, so the loop ends.
	for changed := true; changed; {
		changed = false
		for name, rhs := range value {
			if bi.fixed[name] || bi.count[name] != 1 || rhs == nil {
				continue
			}
			if p.fixedExpr(rhs, bi.fixed) {
				bi.fixed[name] = true
				changed = true
			}
		}
	}
	p.bind = bi
	return bi
}

// countTargets counts the names a loop or comprehension binds: `x` or `a, b`.
func (p *parsed) countTargets(left *sitter.Node, bi *bindingInfo) {
	if left == nil {
		return
	}
	if left.Type() == "identifier" {
		bi.count[p.text(left)]++
		return
	}
	for _, id := range descendantsOfType(left, "identifier") {
		bi.count[p.text(id)]++
	}
}

// descendantsOfType returns the nodes of a type under n, n included.
func descendantsOfType(n *sitter.Node, typ string) []*sitter.Node {
	var out []*sitter.Node
	preorder(n, func(c *sitter.Node) bool {
		if c.Type() == typ {
			out = append(out, c)
		}
		return true
	})
	return out
}

// isLiteral reports whether a node is a literal value: numbers, strings, booleans, None, and
// lists, tuples, sets and dicts made only of literals. Its size is fixed by the code.
func (p *parsed) isLiteral(n *sitter.Node) bool {
	switch n.Type() {
	case "integer", "float", "string", "concatenated_string", "true", "false", "none":
		return true
	case "list", "tuple", "set", "dictionary", "pair":
		for _, c := range namedChildren(n) {
			if !p.isLiteral(c) {
				return false
			}
		}
		return true
	}
	return false
}

// isSysArgv reports whether the node is `sys.argv`: the command line, whose size is not data.
func (p *parsed) isSysArgv(n *sitter.Node) bool {
	return n.Type() == "attribute" && p.text(n) == "sys.argv"
}

// fixedExpr reports whether a value has a size that the code fixes: a literal, sys.argv, a name
// in fixed, or a value built only from those. Function parameters are never in fixed, because
// their values are data.
func (p *parsed) fixedExpr(n *sitter.Node, fixed map[string]bool) bool {
	if n == nil {
		return false
	}
	if p.isLiteral(n) {
		return true
	}
	switch n.Type() {
	case "identifier":
		return fixed[p.text(n)]
	case "attribute":
		return p.isSysArgv(n)
	case "subscript": // a slice or an item of a fixed value
		return p.fixedExpr(n.ChildByFieldName("value"), fixed)
	case "binary_operator": // a concatenation of fixed lists: [1, 2] + COLS
		op := n.ChildByFieldName("operator")
		return op != nil && p.text(op) == "+" &&
			p.fixedExpr(n.ChildByFieldName("left"), fixed) && p.fixedExpr(n.ChildByFieldName("right"), fixed)
	case "call":
		return p.fixedCall(n, fixed)
	}
	return false
}

// fixedCall reports whether a call returns a value of fixed size: the command line read by
// argparse, a split of a fixed value, a copy of one, or a range over fixed sizes.
func (p *parsed) fixedCall(n *sitter.Node, fixed map[string]bool) bool {
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return false
	}
	args := namedChildren(n.ChildByFieldName("arguments"))
	name := p.text(fn)
	if fn.Type() == "attribute" {
		name = p.text(fn.ChildByFieldName("attribute"))
	}
	switch {
	case name == "parse_args" || name == "parse_known_args":
		// argparse reads sys.argv: its size is the command line, not data.
		return true
	case fn.Type() == "attribute" && name == "split":
		return p.fixedExpr(fn.ChildByFieldName("object"), fixed)
	case fn.Type() == "identifier" && len(args) > 0 &&
		(name == "list" || name == "tuple" || name == "sorted" || name == "reversed"):
		return p.fixedExpr(args[0], fixed)
	case fn.Type() == "identifier" && name == "range" && len(args) > 0:
		for _, a := range args {
			if !p.fixedSize(a, fixed) {
				return false
			}
		}
		return true
	}
	return false
}

// fixedSize is fixedExpr for an argument of range: len(X) of a fixed X is a fixed size too.
func (p *parsed) fixedSize(n *sitter.Node, fixed map[string]bool) bool {
	if n.Type() == "call" && p.text(n.ChildByFieldName("function")) == "len" {
		inner := namedChildren(n.ChildByFieldName("arguments"))
		return len(inner) == 1 && p.fixedExpr(inner[0], fixed)
	}
	return p.fixedExpr(n, fixed)
}

// fixedIterable reports whether a Python loop iterates over a collection whose size the code
// fixes. Such a loop does not add a complexity level; loopsAt records the discount in the
// complexityOf fixed flag, so the body is walked only once.
func (p *parsed) fixedIterable(n *sitter.Node) bool {
	return p.fixedExpr(n, p.bindings().fixed)
}

func isNestedDef(p *parsed, n *sitter.Node) bool {
	if p.isPy() {
		return pyNestedDefs[n.Type()]
	}
	return jsNestedDefs[n.Type()]
}

// forOfVar returns the variable of a `for (const x of y)`; isOf is false if the node is not
// a for...of. The variable is "" if it is destructured.
func forOfVar(p *parsed, n *sitter.Node) (v string, isOf bool) {
	if p.isPy() || n.Type() != "for_in_statement" {
		return "", false
	}
	for i := 0; i < int(n.ChildCount()); i++ {
		if n.Child(i).Type() == "of" {
			isOf = true
		}
	}
	if left := n.ChildByFieldName("left"); isOf && left != nil && left.Type() == "identifier" {
		v = p.text(left)
	}
	return v, isOf
}

// iteratesElementOf reports whether the for...of iterates over the variable of a loop that is
// already open (e.g. `for (const v of row)` inside `for (const row of rows)`).
// That loop walks the elements of a row, whose size does not depend on how many rows
// there are, so it does not add a complexity level.
func iteratesElementOf(p *parsed, n *sitter.Node, vars []string) bool {
	right := n.ChildByFieldName("right")
	return right != nil && right.Type() == "identifier" && slices.Contains(vars, p.text(right))
}

// bigO names a complexity by its number of nested loops.
func bigO(loops int) string {
	switch loops {
	case 0:
		return "O(1)"
	case 1:
		return "O(n)"
	case 2:
		return "O(n²)"
	case 3:
		return "O(n³)"
	}
	return fmt.Sprintf("O(n^%d)", loops)
}

// badgeOf is the complexity with its color: green for linear or less, orange for quadratic, red beyond.
func badgeOf(loops int) string {
	switch {
	case loops <= 1:
		return "🟢 " + bigO(loops)
	case loops == 2:
		return "🟠 " + bigO(loops)
	}
	return "🔴 " + bigO(loops)
}

// growthOf says what happens to the time when the data grows ten times.
func growthOf(loops int) string {
	switch loops {
	case 0:
		return "constant: does not depend on how much data there is"
	case 1:
		return "linear: with 10 times more data, it takes about 10 times as long"
	case 2:
		return "quadratic: with 10 times more data, it takes about 100 times as long"
	case 3:
		return "cubic: with 10 times more data, it takes about 1000 times as long"
	}
	return fmt.Sprintf("with 10 times more data, it takes about 10^%d times as long", loops)
}

// explain is the line the report shows under a function: its colored complexity and what it means.
func explain(loops int) string {
	return badgeOf(loops) + " " + growthOf(loops) + "."
}

// alert returns an alert with a suggestion for nested loops; empty if none is needed.
func alert(loops int) string {
	switch {
	case loops == 2:
		return "⚠️ Alert: there is a loop inside another loop. Try a map or a set so you don't scan everything again."
	case loops >= 3:
		return "🚨 Alert: very deeply nested loops. With a lot of data this will be very slow; consider reducing one level."
	}
	return ""
}
