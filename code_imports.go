package main

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"patterntree/detector"
)

// importItem is an imported name. module is the origin ("numpy" or "pandas.DataFrame"),
// name the local name (empty or "*" if it cannot be verified), and pkg the root package,
// which code_components.go compares with the SDK lists and the HTTP libraries.
type importItem struct {
	module, name, pkg string
	line              int // line of the statement, from 1
}

// importsOf returns the file's imports in order of appearance. In JS/TS it also
// counts `const x = require("m")`.
func importsOf(p *parsed) []importItem {
	var items []importItem
	add := func(n *sitter.Node, its []importItem) {
		for i := range its {
			its[i].line = int(n.StartPoint().Row) + 1
		}
		items = append(items, its...)
	}
	preorder(p.root, func(n *sitter.Node) bool {
		switch {
		case p.isPy() && n.Type() == "import_statement":
			add(n, p.pyImport(n))
			return false
		case p.isPy() && n.Type() == "future_import_statement":
			return false // `from __future__ import x` is a compiler directive, not a name the code uses
		case p.isPy() && n.Type() == "import_from_statement":
			add(n, p.pyFrom(n))
			return false
		case !p.isPy() && n.Type() == "import_statement":
			add(n, p.jsImport(n))
			return false
		case !p.isPy() && n.Type() == "variable_declarator":
			if its, ok := p.jsRequire(n); ok {
				add(n, its)
				return false
			}
		}
		return true
	})
	return items
}

// pyImport: `import a.b`, `import a as x`, `import a, b`.
func (p *parsed) pyImport(n *sitter.Node) []importItem {
	var items []importItem
	for _, c := range namedChildren(n) {
		switch c.Type() {
		case "dotted_name":
			mod := p.text(c)
			items = append(items, importItem{module: mod, name: detector.FirstSegment(mod), pkg: detector.FirstSegment(mod)})
		case "aliased_import":
			mod := p.text(c.ChildByFieldName("name"))
			items = append(items, importItem{module: mod, name: p.text(c.ChildByFieldName("alias")), pkg: detector.FirstSegment(mod)})
		}
	}
	return items
}

// pyFrom: `from m import a, b as c`, with or without parentheses, and `from m import *`.
func (p *parsed) pyFrom(n *sitter.Node) []importItem {
	modNode := n.ChildByFieldName("module_name")
	mod := "__future__"
	if modNode != nil {
		mod = p.text(modNode)
	}
	var items []importItem
	for _, c := range namedChildren(n) {
		if detector.SameStart(c, modNode) {
			continue
		}
		var imported, local string
		switch c.Type() {
		case "dotted_name":
			imported = p.text(c)
			local = imported
		case "aliased_import":
			imported = p.text(c.ChildByFieldName("name"))
			local = p.text(c.ChildByFieldName("alias"))
		case "wildcard_import":
			imported, local = "*", "*"
		default:
			continue
		}
		items = append(items, importItem{module: mod + "." + imported, name: local, pkg: detector.FirstSegment(mod)})
	}
	return items
}

// jsImport: default, `* as ns`, `{ a, b as c }` and side-effect imports (no names).
func (p *parsed) jsImport(n *sitter.Node) []importItem {
	module := unquote(p.text(n.ChildByFieldName("source")))
	var names []string
	for _, c := range namedChildren(n) {
		if c.Type() != "import_clause" {
			continue
		}
		for _, part := range namedChildren(c) {
			switch part.Type() {
			case "identifier":
				names = append(names, p.text(part))
			case "namespace_import":
				for _, id := range namedChildren(part) {
					names = append(names, p.text(id))
				}
			case "named_imports":
				for _, spec := range namedChildren(part) {
					if spec.Type() != "import_specifier" {
						continue
					}
					local := spec.ChildByFieldName("alias")
					if local == nil {
						local = spec.ChildByFieldName("name")
					}
					names = append(names, p.text(local))
				}
			}
		}
	}
	return namesToItems(module, names)
}

// jsRequire recognizes `const x = require("m")` and `const { a, b: c } = require("m")`.
func (p *parsed) jsRequire(decl *sitter.Node) ([]importItem, bool) {
	call := decl.ChildByFieldName("value")
	if call == nil || call.Type() != "call_expression" || p.text(call.ChildByFieldName("function")) != "require" {
		return nil, false
	}
	args := call.ChildByFieldName("arguments")
	if args == nil || args.NamedChildCount() == 0 || args.NamedChild(0).Type() != "string" {
		return nil, false
	}
	module := unquote(p.text(args.NamedChild(0)))
	return namesToItems(module, p.boundNames(decl.ChildByFieldName("name"))), true
}

// boundNames returns the names declared by the left side of a const/let/var: an identifier, or the
// keys of an object pattern (`{ a, b: c, ...rest }` gives a, c and rest).
func (p *parsed) boundNames(target *sitter.Node) []string {
	switch {
	case target == nil:
		return nil
	case target.Type() == "identifier":
		return []string{p.text(target)}
	case target.Type() != "object_pattern":
		return nil
	}
	var names []string
	for _, c := range namedChildren(target) {
		switch c.Type() {
		case "shorthand_property_identifier_pattern":
			names = append(names, p.text(c))
		case "pair_pattern":
			if v := c.ChildByFieldName("value"); v != nil && v.Type() == "identifier" {
				names = append(names, p.text(v))
			}
		case "rest_pattern":
			for _, id := range namedChildren(c) {
				names = append(names, p.text(id))
			}
		}
	}
	return names
}

func namesToItems(module string, names []string) []importItem {
	if len(names) == 0 {
		return []importItem{{module: module, pkg: module}}
	}
	items := make([]importItem, 0, len(names))
	for _, n := range names {
		items = append(items, importItem{module: module, name: n, pkg: module})
	}
	return items
}

// importMap maps each local name an import binds to its root package, for the class and
// function detector. Relative imports and names that cannot be verified are left out.
func (p *parsed) importMap() map[string]string {
	m := make(map[string]string, len(p.imports))
	for _, it := range p.imports {
		if it.name != "" && it.name != "*" && it.pkg != "" {
			m[it.name] = it.pkg
		}
	}
	return m
}

// exportList adds to used the names listed in a module-level statement whose value is a list, tuple
// or set made only of strings: `__all__ = [...]`, `PUBLIC_API = (...)`, `__all__ += [...]`.
// It goes by the shape, not by the variable's name. A module that lists a name this way
// re-exports it: other files import it from there, so it does not count as unused.
// A collection that mixes strings with anything else is not an export list.
func (p *parsed) exportList(stmt *sitter.Node, used map[string]bool) {
	parent := stmt.Parent()
	if parent == nil || parent.Type() != "module" || stmt.NamedChildCount() != 1 {
		return
	}
	assign := stmt.NamedChild(0)
	if assign.Type() != "assignment" && assign.Type() != "augmented_assignment" {
		return
	}
	list := assign.ChildByFieldName("right")
	if list == nil || (list.Type() != "list" && list.Type() != "tuple" && list.Type() != "set") {
		return
	}
	var names []string
	for _, s := range namedChildren(list) {
		switch s.Type() {
		case "comment":
		case "string":
			names = append(names, unquote(strings.TrimLeft(p.text(s), "rRuU")))
		default:
			return
		}
	}
	for _, n := range names {
		used[n] = true
	}
}

// identSet gathers the identifiers the code uses, not counting the imports or the requires.
// Comments and strings are their own nodes, so a name that only appears there no longer counts as used,
// except the names a Python module lists in a module-level collection of strings (see exportList).
func identSet(p *parsed) map[string]bool {
	used := map[string]bool{}
	preorder(p.root, func(n *sitter.Node) bool {
		switch {
		case importTypes[n.Type()]:
			return false
		case p.isPy() && n.Type() == "expression_statement":
			p.exportList(n, used)
		case n.Type() == "variable_declarator":
			if _, ok := p.jsRequire(n); ok {
				return false
			}
		case isIdent(n):
			used[p.text(n)] = true
		}
		return true
	})
	return used
}
