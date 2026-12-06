package main

// Tree-sitter parsing. Two things depend on the structure of the code rather than on the text
// of a line, so they are parsed instead of matched with regular expressions:
//
//   - comments and docstrings, which are blanked before the regex extractors read the text;
//   - the shared tree that imports, symbols, complexity, components and the rules queries read
//     (the queries themselves live in rules.go).
//
// Requires cgo (the grammars are C code).

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
	"github.com/smacker/go-tree-sitter/javascript"
	"github.com/smacker/go-tree-sitter/python"
	"github.com/smacker/go-tree-sitter/typescript/tsx"
	"github.com/smacker/go-tree-sitter/typescript/typescript"

	"patterntree/detector"
)

// grammars are created once: every GetLanguage call returns a new pointer, so languages are
// identified by name everywhere else.
var grammars = map[string]*sitter.Language{
	"python":     python.GetLanguage(),
	"javascript": javascript.GetLanguage(),
	"typescript": typescript.GetLanguage(),
	"tsx":        tsx.GetLanguage(),
}

// grammarOf returns the tree-sitter grammar for an extension, or "". The extensions table
// (see scan_file.go) is the single source of truth: to support another language, add its grammar
// above and its entry there.
func grammarOf(ext string) string {
	return extensions[strings.ToLower(ext)].grammar
}

// languageOf returns the grammar name for a path, or "" when there is none.
func languageOf(path string) string {
	return grammarOf(filepath.Ext(path))
}

// extOf is the extension of a path, lowercased: every lookup in the extensions table uses this form.
func extOf(path string) string { return strings.ToLower(filepath.Ext(path)) }

// parse builds (once) the syntax tree of the document. It returns nil when the language has no
// grammar or parsing failed; callers then fall back to the text-based reading.
func (d *document) parse() *sitter.Tree {
	if d.tree != nil || d.lang == "" || d.parseFailed {
		return d.tree
	}
	src := []byte(d.Text)
	if d.lang == "python" && d.Cell > 0 {
		src = maskMagics(src)
	}
	p := sitter.NewParser()
	defer p.Close()
	p.SetLanguage(grammars[d.lang])
	tree, err := p.ParseCtx(context.Background(), nil, src)
	if err != nil || tree == nil {
		d.parseFailed = true
		return nil
	}
	d.tree, d.parsed = tree, src
	return tree
}

// close releases the tree. Call it when the document is no longer needed.
func (d *document) close() {
	if d.tree != nil {
		d.tree.Close()
		d.tree = nil
	}
}

// maskMagics blanks IPython magic and shell lines (%sql, !wget ...) in the copy that is parsed,
// so they do not derail the Python grammar. Byte offsets stay the same, so positions found in
// the tree are valid in the original text, which the regex extractors still read as it is.
func maskMagics(src []byte) []byte {
	out := append([]byte(nil), src...)
	for start := 0; start < len(out); {
		end := start
		for end < len(out) && out[end] != '\n' {
			end++
		}
		first := start
		for first < end && (out[first] == ' ' || out[first] == '\t') {
			first++
		}
		if first < end && (out[first] == '%' || out[first] == '!') {
			for k := start; k < end; k++ {
				out[k] = ' '
			}
		}
		start = end + 1
	}
	return out
}

// tsComments returns the text with comments (and Python docstrings) blanked, like the legacy
// stripComments: blanked characters become spaces and newlines stay, so line numbers do not
// change. ok is false when the document could not be parsed.
func (d *document) tsComments() (string, bool) {
	tree := d.parse()
	if tree == nil {
		return "", false
	}
	out := []byte(d.Text)
	preorder(tree.RootNode(), func(n *sitter.Node) bool {
		if n.Type() == "comment" || (d.lang == "python" && isDocstring(n, d.parsed, true)) {
			blankRange(out, int(n.StartByte()), int(n.EndByte()))
			return false
		}
		return true
	})
	return string(out), true
}

// blankRange writes spaces over out[from:to], keeping the newlines so that line numbers do not change.
func blankRange(out []byte, from, to int) {
	for k := from; k < to && k < len(out); k++ {
		if out[k] != '\n' {
			out[k] = ' '
		}
	}
}

// isDocstring reports whether n is a string statement that is the first statement of a module,
// function or class. With triplesOnly, only triple-quoted strings count: any other string is kept,
// so SQL assigned to a variable or passed as an argument is still visible to the extractors.
func isDocstring(n *sitter.Node, src []byte, triplesOnly bool) bool {
	if n.Type() != "expression_statement" || n.NamedChildCount() != 1 {
		return false
	}
	s := n.NamedChild(0)
	if s.Type() != "string" {
		return false
	}
	if triplesOnly {
		text := strings.TrimLeft(s.Content(src), "rRbBuUfF")
		if !strings.HasPrefix(text, `"""`) && !strings.HasPrefix(text, `'''`) {
			return false
		}
	}
	for prev := n.PrevNamedSibling(); prev != nil; prev = prev.PrevNamedSibling() {
		if prev.Type() != "comment" {
			return false
		}
	}
	parent := n.Parent()
	if parent == nil {
		return false
	}
	switch parent.Type() {
	case "module":
		return true
	case "block":
		if gp := parent.Parent(); gp != nil {
			return gp.Type() == "function_definition" || gp.Type() == "class_definition"
		}
	}
	return false
}

// ---- Parsing: each file is parsed once; every analysis reads that same tree. ----
// AST: each file is parsed only once with tree-sitter, and all analyses
// (imports, symbols, complexity, components, classes and the rules' queries) read that same tree.
// The grammars are defined above, in this file, the same table the queries use.

// parsed is an already parsed file. lang arrives as "python" or "js", as in the
// rest of the project. lines and imports are computed once here and shared by
// every analysis, so no feature splits the source or walks the imports again.
type parsed struct {
	lang    string
	src     []byte
	lines   []string
	imports []importItem
	tree    *sitter.Tree
	root    *sitter.Node
	bind    *bindingInfo // Python only, built on first use by fixedIterable
}

var utf8BOM = []byte("\xef\xbb\xbf")

// parseSource parses src with the grammar for the extension. It strips the BOM and the "\r" first,
// so that node positions match the lines that are printed.
// The parser is created and closed here: each call uses its own, so the workers
// do not share state.
func parseSource(ext, lang string, src []byte) (*parsed, error) {
	grammar := grammars[grammarOf(ext)]
	if grammar == nil {
		return nil, fmt.Errorf("no grammar for %q", ext)
	}
	clean := bytes.ReplaceAll(bytes.TrimPrefix(src, utf8BOM), []byte("\r"), nil)

	parser := sitter.NewParser()
	defer parser.Close()
	parser.SetLanguage(grammar)
	tree, err := parser.ParseCtx(context.Background(), nil, clean)
	if err != nil {
		return nil, err
	}
	p := &parsed{lang: lang, src: clean, tree: tree, root: tree.RootNode()}
	p.lines = strings.Split(string(clean), "\n")
	p.imports = importsOf(p)
	return p, nil
}

// Close frees the tree, which lives in C memory.
func (p *parsed) Close() { p.tree.Close() }

func (p *parsed) isPy() bool { return p.lang == "python" }

// text returns the text of the node; empty if the node is nil.
func (p *parsed) text(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	return n.Content(p.src)
}

func namedChildren(n *sitter.Node) []*sitter.Node {
	out := make([]*sitter.Node, 0, int(n.NamedChildCount()))
	for i := 0; i < int(n.NamedChildCount()); i++ {
		out = append(out, n.NamedChild(i))
	}
	return out
}

// preorder walks the tree in order of appearance. If visit returns false, it does not enter the children.
func preorder(n *sitter.Node, visit func(*sitter.Node) bool) {
	if !visit(n) {
		return
	}
	for i := 0; i < int(n.NamedChildCount()); i++ {
		preorder(n.NamedChild(i), visit)
	}
}

// isAttrName reports whether the identifier is the name after a dot (`np.array` → array),
// which is not a reference to a variable.
func isAttrName(n *sitter.Node) bool {
	parent := n.Parent()
	return parent != nil && parent.Type() == "attribute" && detector.SameStart(parent.ChildByFieldName("attribute"), n)
}

// identTypes are the nodes that name a variable, function or type.
var identTypes = map[string]bool{
	"identifier": true, "shorthand_property_identifier": true, "type_identifier": true,
}

func isIdent(n *sitter.Node) bool {
	return identTypes[n.Type()] && !isAttrName(n)
}

// importTypes are the import nodes: they do not count as code or as usage.
var importTypes = map[string]bool{
	"import_statement": true, "import_from_statement": true, "future_import_statement": true,
}

func unquote(s string) string { return strings.Trim(s, "'\"`") }
