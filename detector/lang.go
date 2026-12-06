package detector

import sitter "github.com/smacker/go-tree-sitter"

// language describes what changes between languages: the node types that matter and how to
// read classes, functions and usages. Everything else (walk, index, inheritance, report) is shared.
// The tree comes already parsed by the main package, so no grammar is loaded here.
type language struct {
	isClass map[string]bool // nodes that define a class
	isFunc  map[string]bool // nodes that may define a function (function reads them; nil if not one)
	isIdent map[string]bool // nodes that name something (reference or definition)

	class    func(n *sitter.Node, src []byte, file string) *ClassInfo
	function func(n *sitter.Node, src []byte, file string) *FuncInfo
	usage    func(n *sitter.Node, src []byte) string // "" if the identifier is not a classifiable use
}

// SameStart reports whether two nodes begin at the same byte. It is the one node comparison the
// package and the main program share: the main program imports it from here.
func SameStart(f, n *sitter.Node) bool {
	return f != nil && n != nil && f.StartByte() == n.StartByte()
}

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// languages is keyed by the language name the main package uses: "python" or "js"
// (JavaScript, TypeScript and TSX share their node names for what is read here).
var languages = map[string]*language{"python": pythonLang, "js": jsLang}

var pythonLang = &language{
	isClass:  set("class_definition"),
	isFunc:   set("function_definition"),
	isIdent:  set("identifier"),
	class:    pyClass,
	function: pyFunc,
	usage:    pyUsage,
}

var jsLang = &language{
	isClass:  set("class_declaration", "abstract_class_declaration"),
	isFunc:   set("function_declaration", "generator_function_declaration", "variable_declarator"),
	isIdent:  set("identifier", "type_identifier"),
	class:    jsClass,
	function: jsFunc,
	usage:    jsUsage,
}
