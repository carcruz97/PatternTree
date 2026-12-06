package detector

import sitter "github.com/smacker/go-tree-sitter"

// Works for JavaScript, TypeScript and TSX.
func jsClass(n *sitter.Node, src []byte, file string) *ClassInfo {
	nameN := n.ChildByFieldName("name")
	if nameN == nil {
		return nil
	}
	return &ClassInfo{
		Name:    nameN.Content(src),
		File:    file,
		Line:    int(n.StartPoint().Row) + 1,
		Bases:   jsBases(n, src),
		Methods: jsMethods(n.ChildByFieldName("body"), src),
	}
}

// jsFunc reads `function f() {}`, `function* f() {}` and `const f = () => ...` / `const f = function () {}`.
// Any other variable_declarator is not a function: it returns nil. Methods are not here: they
// are method_definition nodes, which belong to their class.
func jsFunc(n *sitter.Node, src []byte, file string) *FuncInfo {
	nameN := n.ChildByFieldName("name")
	if nameN == nil {
		return nil
	}
	if n.Type() == "variable_declarator" {
		v := n.ChildByFieldName("value")
		if v == nil || nameN.Type() != "identifier" {
			return nil
		}
		switch v.Type() {
		case "arrow_function", "function_expression", "function":
		default:
			return nil
		}
	}
	return &FuncInfo{Name: nameN.Content(src), File: file, Line: int(n.StartPoint().Row) + 1}
}

// jsBases reads class_heritage. In TS, implements is not class inheritance.
func jsBases(class *sitter.Node, src []byte) []baseRef {
	var out []baseRef
	for i := 0; i < int(class.NamedChildCount()); i++ {
		h := class.NamedChild(i)
		if h.Type() != "class_heritage" {
			continue
		}
		for j := 0; j < int(h.NamedChildCount()); j++ {
			c := h.NamedChild(j)
			switch c.Type() {
			case "implements_clause":
				// interfaces, not base classes
			case "extends_clause": // TS
				v := c.ChildByFieldName("value")
				if v == nil && c.NamedChildCount() > 0 {
					v = c.NamedChild(0)
				}
				if v != nil {
					out = append(out, jsBase(v, src))
				}
			default: // JS: the expression comes directly
				out = append(out, jsBase(c, src))
			}
		}
	}
	return out
}

func jsBase(n *sitter.Node, src []byte) baseRef {
	if n.Type() == "member_expression" { // mod.Base
		return baseRef{
			name: n.ChildByFieldName("property").Content(src),
			qual: n.ChildByFieldName("object").Content(src),
		}
	}
	return baseRef{name: n.Content(src)}
}

func jsMethods(body *sitter.Node, src []byte) []string {
	if body == nil {
		return nil
	}
	var out []string
	for i := 0; i < int(body.NamedChildCount()); i++ {
		m := body.NamedChild(i)
		if m.Type() != "method_definition" && m.Type() != "method_signature" {
			continue
		}
		if nm := m.ChildByFieldName("name"); nm != nil {
			out = append(out, nm.Content(src))
		}
	}
	return out
}

// jsUsage classifies an identifier by its parent node.
func jsUsage(n *sitter.Node, src []byte) string {
	p := n.Parent()
	if p == nil {
		return ""
	}
	switch p.Type() {
	case "new_expression": // new Dog()
		if SameStart(p.ChildByFieldName("constructor"), n) {
			return "instantiation"
		}
	case "call_expression": // run()
		if SameStart(p.ChildByFieldName("function"), n) {
			return "call"
		}
	case "class_heritage", "extends_clause": // class Dog extends Animal
		return "inheritance"
	case "type_annotation", "generic_type": // x: Dog (TS), List<Dog>
		return "annotation"
	case "binary_expression": // x instanceof Dog
		if op := p.ChildByFieldName("operator"); op != nil && op.Type() == "instanceof" &&
			SameStart(p.ChildByFieldName("right"), n) {
			return "type check"
		}
	}
	return ""
}
