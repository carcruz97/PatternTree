package main

// Inspection of one file: its type, its JSON structure, and, for code, its imports, symbols,
// components and classes, all from one parse. The extractors of the rules read the same tree.

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"patterntree/detector"
)

const headerBytes = 512

// extInfo is everything the program knows about a file extension: how the report labels it,
// whether it is read as code (imports, symbols, components) and the tree-sitter grammar that
// parses it. It is the single source of truth for extensions: adding a language means one entry here.
type extInfo struct {
	label   string // label shown in the report; "" when the extension has none
	code    string // "python" or "js" when the extension is read as code; "" otherwise
	grammar string // tree-sitter grammar; "" when there is none
}

var extensions = map[string]extInfo{
	".csv":    {label: "📊 CSV"},
	".py":     {label: "🐍 Python", code: "python", grammar: "python"},
	".pkl":    {label: "🥒 Pickle"},
	".pickle": {label: "🥒 Pickle"},
	".joblib": {label: "📦 Joblib"},
	".ts":     {label: "🔷 TypeScript", code: "js", grammar: "typescript"},
	".json":   {label: "🧾 JSON"},
	".md":     {label: "📝 Markdown"},
	".js":     {label: "📜 JavaScript", code: "js", grammar: "javascript"},
	".mjs":    {label: "📜 JavaScript", code: "js", grammar: "javascript"},
	".cjs":    {label: "📜 JavaScript", code: "js", grammar: "javascript"},
	".jsx":    {label: "⚛️ JSX", code: "js", grammar: "javascript"},
	".tsx":    {label: "⚛️ TSX", code: "js", grammar: "tsx"},
	// Parsed for the extractors only, not read as code: notebooks are read cell by cell, and
	// .mts/.cts have a grammar but no code analysis.
	".ipynb": {grammar: "python"},
	".mts":   {grammar: "typescript"},
	".cts":   {grammar: "typescript"},
}

// importLangOf returns the language the code analysis uses for an extension: "python", "js", or ""
// when the extension is not read as code.
func importLangOf(ext string) string {
	return extensions[strings.ToLower(ext)].code
}

// countDeps counts the imports of a file by state: used, unused and unverifiable.
func countDeps(deps []dep) (used, unused, unverifiable int) {
	for _, d := range deps {
		switch d.state() {
		case "used":
			used++
		case "unused":
			unused++
		default:
			unverifiable++
		}
	}
	return used, unused, unverifiable
}

// dep is a name that a file imports.
type dep struct {
	module string // source module, for example "numpy" or "pandas.DataFrame"
	atLine int    // line of the import statement
	name   string // name the file uses it by; empty or "*" if it cannot be verified
	used   bool
}

// String shows the module and, if the local alias differs, the local name.
func (d dep) String() string {
	if d.name == "" || d.name == "*" {
		return d.module // a star import is shown as its module: helpers.*
	}
	if d.module == d.name || strings.HasSuffix(d.module, "."+d.name) {
		return d.module
	}
	return d.module + " → " + d.name
}

// state returns the import's state: unverifiable, used, or unused.
func (d dep) state() string {
	switch {
	case d.name == "" || d.name == "*":
		return "unverifiable"
	case d.used:
		return "used"
	default:
		return "unused"
	}
}

// line builds the report line with the state of the import.
func (d dep) line() string {
	switch d.state() {
	case "unverifiable":
		return "❔ " + d.String()
	case "used":
		return "✅ " + d.String()
	default:
		return "❌ " + d.String() + " (unused)"
	}
}

// fileReport is everything the report knows about one file.
type fileReport struct {
	path       string
	kind       string
	analyzed   bool
	deps       []dep
	symbols    []symbol
	components *components
	facts      *detector.Facts // classes and functions found; nil if the file is not code
	findings   []Finding       // what the rules found in the file: values to verify and scored findings
	crit       *fileCriteria   // evidence for the criteria R1–R4; nil if the file is not code (notebooks are out of scope)
	schema     []schemaLine
	schemaErr  error
	err        error
}

// isInteresting reports whether the extension is one the report shows in detail.
func isInteresting(p string) bool {
	info := extensions[extOf(p)]
	return info.label != "" || info.code != ""
}

// displayPath shows the path relative to the analyzed folder, which is easier to read.
func displayPath(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return rel
}

// newDocumentFromTree wraps a file the analysis has already parsed, so the extractors read the same
// syntax tree. The tree belongs to the parsed file, so the document must not close it.
func newDocumentFromTree(src []byte, lang string, tree *sitter.Tree) *document {
	d := newDocument(0, string(src), lang)
	d.tree, d.parsed = tree, src
	return d
}

// inspectFile opens the file, gets its type and what its content gives: JSON structure, or for code
// the imports, symbols, components and classes, plus what the rules find. It reads the file once,
// parses it once, and always closes it.
func inspectFile(p string, cfg *Config) (r fileReport) {
	r.path = p
	exs := applicable(cfg, p)
	if !isInteresting(p) && len(exs) == 0 {
		return r // not opened: only grouped by extension
	}

	f, err := os.Open(p)
	if err != nil {
		r.err = err
		return r
	}
	defer func() { r.err = errors.Join(r.err, f.Close()) }()

	reader := bufio.NewReader(f)
	head, peekErr := reader.Peek(headerBytes)
	if !isReadOK(peekErr) {
		r.err = peekErr
		return r
	}
	r.kind = classify(head, p)

	ext := extOf(p)
	lang := importLangOf(ext)
	isCode := lang != ""
	isJSON := ext == ".json"
	if !isJSON && !isCode && len(exs) == 0 {
		return r // the type is all that is shown: the rest of the file is not read
	}
	src, err := io.ReadAll(reader)
	if err != nil {
		r.err = err
		return r
	}

	if isJSON {
		r.schema, r.schemaErr = jsonSchema(src)
	}
	var docs []*document
	if isCode {
		tree, err := parseSource(ext, lang, src)
		if err != nil {
			r.err = err
			return r
		}
		defer tree.Close()
		r.analyzed = true
		r.deps = analyzeImports(tree)
		r.symbols = analyzeSymbols(tree)
		r.components = componentsOf(tree)
		r.facts = detector.Extract(lang, p, tree.root, tree.src, tree.importMap())
		r.crit = criteriaOf(cfg.Criteria, tree, r.symbols, r.components)
		if len(exs) > 0 {
			docs = []*document{newDocumentFromTree(tree.src, languageOf(p), tree.tree)}
		}
	}
	if len(exs) == 0 {
		return r
	}
	if docs == nil {
		docs = documentsOf(p, string(src)) // notebooks (one document per cell), and text files
	}
	kind := cfg.Scoring.kindOf(p, string(src))
	for _, e := range exs {
		for _, fd := range e.extract(p, docs) {
			fd.Kind = kind
			r.findings = append(r.findings, fd)
		}
	}
	if !isCode {
		for _, d := range docs {
			d.close()
		}
	}
	return r
}

// isReadOK accepts nil and end-of-file, which is normal for files shorter than the header.
func isReadOK(err error) bool {
	return err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// classify decides the type from the extension only; there is no content or binary detection.
func classify(head []byte, p string) string {
	if len(head) == 0 {
		return "📭 Empty"
	}
	if info := extensions[extOf(p)]; info.label != "" {
		return info.label
	}
	if ext := filepath.Ext(p); ext != "" {
		return "❓ " + ext
	}
	return "❓ " + filepath.Base(p) // no extension, e.g. Dockerfile
}

// analyzeImports lists the imports of the parsed file and marks which ones appear used in the rest of the file.
func analyzeImports(p *parsed) []dep {
	deps := make([]dep, 0, len(p.imports))
	for _, it := range p.imports {
		deps = append(deps, dep{module: it.module, name: it.name, atLine: it.line})
	}
	used := identSet(p)
	for i := range deps {
		deps[i].used = used[deps[i].name]
	}
	return deps
}
