package detector

import sitter "github.com/smacker/go-tree-sitter"

func pyClass(n *sitter.Node, src []byte, file string) *ClassInfo {
	nameN := n.ChildByFieldName("name")
	if nameN == nil {
		return nil
	}
	return &ClassInfo{
		Name:    nameN.Content(src),
		File:    file,
		Line:    int(n.StartPoint().Row) + 1,
		Bases:   pyBases(n.ChildByFieldName("superclasses"), src),
		Methods: pyMethods(n.ChildByFieldName("body"), src),
	}
}

// pyFunc reads a function that is not a method: methods belong to their class.
func pyFunc(n *sitter.Node, src []byte, file string) *FuncInfo {
	nameN := n.ChildByFieldName("name")
	if nameN == nil || isPyMethod(n) {
		return nil
	}
	return &FuncInfo{Name: nameN.Content(src), File: file, Line: int(n.StartPoint().Row) + 1}
}

// isPyMethod reports whether the function hangs directly from a class body, decorated or not.
func isPyMethod(n *sitter.Node) bool {
	p := n.Parent()
	if p != nil && p.Type() == "decorated_definition" {
		p = p.Parent()
	}
	if p == nil || p.Type() != "block" {
		return false
	}
	gp := p.Parent()
	return gp != nil && gp.Type() == "class_definition"
}

// pyBases reads the superclass list, dropping keyword args (metaclass=...)
// and unpacking (*args, **kwargs).
func pyBases(args *sitter.Node, src []byte) []baseRef {
	if args == nil {
		return nil
	}
	var out []baseRef
	for i := 0; i < int(args.NamedChildCount()); i++ {
		if b, ok := pyBase(args.NamedChild(i), src); ok {
			out = append(out, b)
		}
	}
	return out
}

func pyBase(n *sitter.Node, src []byte) (baseRef, bool) {
	if n == nil {
		return baseRef{}, false
	}
	switch n.Type() {
	case "keyword_argument", "list_splat", "dictionary_splat":
		return baseRef{}, false
	case "subscript": // Generic[T] -> Generic
		return pyBase(n.ChildByFieldName("value"), src)
	case "attribute": // threading.Thread -> Thread, qualifier "threading"
		return baseRef{
			name: n.ChildByFieldName("attribute").Content(src),
			qual: n.ChildByFieldName("object").Content(src),
		}, true
	}
	return baseRef{name: n.Content(src)}, true
}

// pyMethods includes decorated methods (@property, @validator, @staticmethod...).
func pyMethods(body *sitter.Node, src []byte) []string {
	if body == nil {
		return nil
	}
	var out []string
	for i := 0; i < int(body.NamedChildCount()); i++ {
		m := body.NamedChild(i)
		if m.Type() == "decorated_definition" {
			m = m.ChildByFieldName("definition")
		}
		if m != nil && m.Type() == "function_definition" {
			if nm := m.ChildByFieldName("name"); nm != nil {
				out = append(out, nm.Content(src))
			}
		}
	}
	return out
}

// pyUsage classifies an identifier by its parent node.
func pyUsage(n *sitter.Node, src []byte) string {
	p := n.Parent()
	if p == nil {
		return ""
	}
	switch p.Type() {
	case "call": // Dog() or run()
		if SameStart(p.ChildByFieldName("function"), n) {
			return "call"
		}
	case "attribute": // mod.Dog() or obj.run()
		if pp := p.Parent(); pp != nil && pp.Type() == "call" &&
			SameStart(pp.ChildByFieldName("function"), p) &&
			SameStart(p.ChildByFieldName("attribute"), n) {
			return "call"
		}
	case "argument_list":
		pp := p.Parent()
		if pp == nil {
			return ""
		}
		switch pp.Type() {
		case "class_definition": // class Dog(Animal)
			return "inheritance"
		case "call": // isinstance(x, Dog)
			if fn := pp.ChildByFieldName("function"); fn != nil {
				if s := fn.Content(src); s == "isinstance" || s == "issubclass" {
					return "type check"
				}
			}
		}
	case "type": // x: Dog
		return "annotation"
	}
	return ""
}
