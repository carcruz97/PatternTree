package main

import (
	"fmt"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// Components: splits the code lines of a Python or JS file into
// SDK + API, logic, and prints/logs. scan_file.go calls it from inspectFile
// with the tree already parsed, so it does not read or parse the file again.

// ccSDKPackages are the Apify SDK packages. Crawlee is not here: it is a separate library.
var ccSDKPackages = map[string]map[string]bool{
	"python":     {"apify": true, "apify_client": true},
	"javascript": {"apify": true, "apify-client": true},
}

// ccAPILibPackages are the libraries that make HTTP/API calls; their block goes together with the SDK.
var ccAPILibPackages = map[string]map[string]bool{
	"python":     {"httpx": true, "httpx2": true, "requests": true, "aiohttp": true, "fastapi": true},
	"javascript": {"axios": true, "got": true, "node-fetch": true},
}

var (
	// ccLogIdents are the names that give away a logger; they take priority over the SDK.
	ccLogIdents = map[string]map[string]bool{
		"python":     {"logging": true, "logger": true},
		"javascript": {"logger": true},
	}
	// ccLogMethods are the Python logging methods: x.info(...), x.error(...).
	ccLogMethods = map[string]bool{
		"debug": true, "info": true, "warning": true, "warn": true,
		"error": true, "exception": true, "critical": true,
	}
	// ccHTTPVerbs are the endpoint and HTTP call methods.
	ccHTTPVerbs = map[string]bool{"get": true, "post": true, "put": true, "delete": true}
)

// ccLine is a line of code with its original number.
type ccLine struct {
	no   int
	text string
	note string // "route" for an endpoint declared with a decorator (@app.get("/x"))
}

// components groups a file's lines by type.
type components struct {
	sdk, logic, logs []ccLine
	// deleg are the lines of logic that only call a function of an imported module (x = modulo.f(y)):
	// orchestration, not logic of the file. They stay in logic; R4.1 does not count the ones that call a
	// module of the project (the judge knows which modules are the project's).
	deleg []delegLine
}

// delegLine is a line of a statement that only delegates to an imported module.
type delegLine struct {
	ccLine
	module string // the module that the called name binds, as it is written in the import
}

// rowSets marks the rows (from 0) of each category.
type rowSets struct {
	skip, logs, sdk, route map[int]bool
}

// componentsOf classifies the code lines. Priority: logs, then SDK + API, then logic.
// Empty lines, imports, comments and docstrings are left out.
func componentsOf(p *parsed) *components {
	lang := p.lang
	if lang == "js" {
		lang = "javascript"
	}

	known := map[string]bool{}
	for _, it := range p.imports {
		if it.name != "" && it.name != "*" && (ccSDKPackages[lang][it.pkg] || ccAPILibPackages[lang][it.pkg]) {
			known[it.name] = true
		}
	}
	ccExpandKnown(p, known)
	rows := ccClassify(p, lang, known)

	out := &components{}
	deleg := ccDelegations(p, rows)
	for i, l := range p.lines {
		if strings.TrimSpace(l) == "" || rows.skip[i] {
			continue
		}
		item := ccLine{no: i + 1, text: strings.TrimRight(l, " \t")}
		if rows.route[i] {
			item.note = "route"
		}
		switch {
		case rows.logs[i]:
			out.logs = append(out.logs, item)
		case rows.sdk[i]:
			out.sdk = append(out.sdk, item)
		default:
			out.logic = append(out.logic, item)
			if mod, ok := deleg[i]; ok {
				out.deleg = append(out.deleg, delegLine{ccLine: item, module: mod})
			}
		}
	}
	return out
}

// ccStatement returns the simple statement that holds a node (an expression, an assignment, a return, a
// declaration), or nil if the node sits in the header of a compound one (if, with, for...).
func ccStatement(n *sitter.Node) *sitter.Node {
	for cur := n; cur != nil; cur = cur.Parent() {
		switch cur.Type() {
		case "expression_statement", "return_statement", "lexical_declaration", "variable_declaration":
			return cur
		case "module", "program", "block", "statement_block", "if_statement", "elif_clause", "else_clause",
			"for_statement", "while_statement", "with_statement", "try_statement", "function_definition",
			"class_definition", "function_declaration", "class_declaration", "with_clause", "decorated_definition":
			return nil
		}
	}
	return nil
}

// ccDelegations finds the statements that only call a function of an imported name: `x = modulo.f(y)`,
// `x += modulo.f(y)`, `await modulo.f(y)`, `const x = modulo.f(y)`. It returns the row (from 0) of each line
// of the statement that is neither a log nor SDK, with the module that the name binds.
func ccDelegations(p *parsed, rows rowSets) map[int]string {
	mods := map[string]string{}
	for _, it := range p.imports {
		if it.name != "" && it.name != "*" {
			mods[it.name] = it.module
		}
	}
	out := map[int]string{}
	if len(mods) == 0 {
		return out
	}
	preorder(p.root, func(n *sitter.Node) bool {
		var value *sitter.Node
		switch n.Type() {
		case "expression_statement":
			if n.NamedChildCount() == 0 {
				return true
			}
			value = n.NamedChild(0)
			switch value.Type() {
			case "assignment", "augmented_assignment", "assignment_expression", "augmented_assignment_expression":
				value = value.ChildByFieldName("right")
			}
		case "lexical_declaration", "variable_declaration":
			if n.NamedChildCount() == 0 || n.NamedChild(0).Type() != "variable_declarator" {
				return true
			}
			value = n.NamedChild(0).ChildByFieldName("value")
		default:
			return true
		}
		root := ccCalledRoot(p, value)
		mod, ok := mods[root]
		if !ok {
			return true
		}
		from, to := rowsOf(n)
		for r := from; r <= to; r++ {
			if !rows.logs[r] && !rows.sdk[r] && !rows.skip[r] {
				out[r] = mod
			}
		}
		return false
	})
	return out
}

// ccCalledRoot gives the first name of a call chain: modulo.f(x) -> "modulo", await a.b.c(x) -> "a".
// It gives "" if the value is not a call.
func ccCalledRoot(p *parsed, value *sitter.Node) string {
	for value != nil {
		switch value.Type() {
		case "await", "await_expression", "parenthesized_expression":
			if value.NamedChildCount() == 0 {
				return ""
			}
			value = value.NamedChild(0)
			continue
		}
		break
	}
	if value == nil || (value.Type() != "call" && value.Type() != "call_expression") {
		return ""
	}
	cur := value.ChildByFieldName("function")
	for cur != nil {
		switch cur.Type() {
		case "attribute", "member_expression":
			cur = cur.ChildByFieldName("object")
		case "call", "call_expression":
			cur = cur.ChildByFieldName("function")
		case "identifier":
			return p.text(cur)
		default:
			return ""
		}
	}
	return ""
}

// writeComponent writes a block of components. With showCode it lists each line with its number and
// text (a route line carries its note); without it, it writes the title and the line ranges.
func writeComponent(b *strings.Builder, title string, lines []ccLine, showCode bool) {
	if showCode {
		fmt.Fprintf(b, "  %s (%d)\n", title, len(lines))
		for _, l := range lines {
			suffix := ""
			if l.note != "" {
				suffix = "  ← " + l.note
			}
			fmt.Fprintf(b, "      %2d  %s%s\n", l.no, redact(l.text), suffix)
		}
		return
	}
	if len(lines) == 0 {
		fmt.Fprintf(b, "  %s (0 lines)\n", title)
		return
	}
	fmt.Fprintf(b, "  %s (%d lines): %s\n", title, len(lines), rangesText(lineNumbers(lines)))
}

// lineNumbers returns the numbers of the lines, in order.
func lineNumbers(lines []ccLine) []int {
	nums := make([]int, 0, len(lines))
	for _, l := range lines {
		nums = append(nums, l.no)
	}
	return nums
}

func markRows(m map[int]bool, from, to int) {
	for r := from; r <= to; r++ {
		m[r] = true
	}
}

func rowsOf(n *sitter.Node) (int, int) { return int(n.StartPoint().Row), int(n.EndPoint().Row) }

// ccClassify walks the tree once and marks the rows of each category.
func ccClassify(p *parsed, lang string, known map[string]bool) rowSets {
	rs := rowSets{skip: map[int]bool{}, logs: map[int]bool{}, sdk: map[int]bool{}, route: map[int]bool{}}
	lines := p.lines

	preorder(p.root, func(n *sitter.Node) bool {
		from, to := rowsOf(n)
		switch t := n.Type(); {
		case importTypes[t]:
			markRows(rs.skip, from, to)
			return false
		case t == "comment":
			// A comment at the end of a line of code does not hide that line.
			col := min(int(n.StartPoint().Column), len(lines[from]))
			if strings.TrimSpace(lines[from][:col]) == "" {
				rs.skip[from] = true
			}
			markRows(rs.skip, from+1, to)
			return false
		case p.isPy() && isDocstring(n, p.src, false):
			markRows(rs.skip, from, to)
			return false
		case t == "decorator":
			// @app.get("/route"): the endpoint goes with SDK + API.
			for _, c := range namedChildren(n) {
				if c.Type() == "call" && ccHTTPVerbs[p.methodName(c)] {
					rs.sdk[from] = true
					rs.route[from] = true
				}
			}
		case t == "call" || t == "call_expression":
			if p.isLogCall(n) {
				markRows(rs.logs, from, to)
			} else if p.isHTTPCall(n) {
				rs.sdk[from] = true
			}
		case isIdent(n):
			if name := p.text(n); ccLogIdents[lang][name] {
				rs.logs[from] = true
			} else if known[name] {
				rs.sdk[from] = true
				if st := ccStatement(n); st != nil { // a statement of several lines is SDK in all of them
					a, b := rowsOf(st)
					markRows(rs.sdk, a, b)
				}
			}
		}
		return true
	})
	return rs
}

// methodName returns the method of a call `obj.method(...)`, or "" if it is not one.
func (p *parsed) methodName(call *sitter.Node) string {
	fn := call.ChildByFieldName("function")
	if fn == nil {
		return ""
	}
	switch fn.Type() {
	case "attribute":
		return p.text(fn.ChildByFieldName("attribute"))
	case "member_expression":
		return p.text(fn.ChildByFieldName("property"))
	}
	return ""
}

// isLogCall detects print(...) and x.info(...) in Python, and console.x(...) in JS.
func (p *parsed) isLogCall(call *sitter.Node) bool {
	fn := call.ChildByFieldName("function")
	if fn == nil {
		return false
	}
	if p.isPy() {
		return (fn.Type() == "identifier" && p.text(fn) == "print") || ccLogMethods[p.methodName(call)]
	}
	if fn.Type() != "member_expression" {
		return false
	}
	obj := fn.ChildByFieldName("object")
	return obj != nil && obj.Type() == "identifier" && p.text(obj) == "console"
}

// isHTTPCall detects fetch(...) and the get/post/put/delete calls with a literal route or URL,
// in any framework (app.post('/x'), client.get("https://...")). It requires the literal route or URL,
// so dict.get("key") does not count.
func (p *parsed) isHTTPCall(call *sitter.Node) bool {
	fn := call.ChildByFieldName("function")
	if fn != nil && fn.Type() == "identifier" && p.text(fn) == "fetch" {
		return true
	}
	if !ccHTTPVerbs[p.methodName(call)] {
		return false
	}
	args := call.ChildByFieldName("arguments")
	if args == nil || args.NamedChildCount() == 0 {
		return false
	}
	return p.isRouteLiteral(args.NamedChild(0))
}

// isRouteLiteral reports whether the node is a string starting with "/", "http://" or "https://".
// It accepts f-strings and backtick templates.
func (p *parsed) isRouteLiteral(n *sitter.Node) bool {
	if n.Type() != "string" && n.Type() != "template_string" {
		return false
	}
	s := strings.TrimLeft(p.text(n), "fFrRbBuU") // Python prefixes
	s = unquote(s)
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// ccExpandKnown adds to known the names assigned from expressions that use names
// from the imports (one hop only). It does not follow the chain: `response` derived from
// `client`, or `url` derived from `actor_input`, are left out.
func ccExpandKnown(p *parsed, known map[string]bool) {
	level0 := make(map[string]bool, len(known)) // snapshot of the level-0 names
	for n := range known {
		level0[n] = true
	}
	add := func(rhs *sitter.Node, names ...string) {
		if rhs == nil || !usesAny(p, rhs, level0) {
			return
		}
		for _, n := range names {
			if n != "" {
				known[n] = true
			}
		}
	}

	preorder(p.root, func(n *sitter.Node) bool {
		switch n.Type() {
		case "assignment": // x = expr
			if left := n.ChildByFieldName("left"); left != nil && left.Type() == "identifier" {
				add(n.ChildByFieldName("right"), p.text(left))
			}
		case "as_pattern": // with expr as x:
			if parent := n.Parent(); parent != nil && parent.Type() == "with_item" && n.NamedChildCount() > 0 {
				add(n.NamedChild(0), p.text(n.ChildByFieldName("alias")))
			}
		case "variable_declarator": // const x = expr / const { a, b } = expr
			add(n.ChildByFieldName("value"), p.boundNames(n.ChildByFieldName("name"))...)
		}
		return true
	})
}

// usesAny reports whether any identifier under n is in names.
func usesAny(p *parsed, n *sitter.Node, names map[string]bool) bool {
	found := false
	preorder(n, func(c *sitter.Node) bool {
		if found {
			return false
		}
		if isIdent(c) && names[p.text(c)] {
			found = true
		}
		return !found
	})
	return found
}
