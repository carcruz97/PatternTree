package main

// Rules: the JSON files that say what to look for, and the engine that runs them. The three
// default files (URLs, data loads, intermediate files and criteria) are built into the binary; -rules
// replaces them with other files, which are combined on load. Extractors, verifiers and scoring
// all come from these files. An extractor with "engine": "treesitter" runs a query on the syntax
// tree (the grammars and the parsing come from parse_tree.go); the rest use a regex.

import (
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// rulesFS holds the default rules files.
//
//go:embed rules/*.json
var rulesFS embed.FS

// defaultRuleFiles are loaded when no -rules flag is given.
var defaultRuleFiles = []string{"rules/urls.json", "rules/etl.json", "rules/middle_files.json", "rules/criteria.json", "rules/stack.json"}

// Config is the combined content of the rules files.
// "scoring", "handoff", "criteria" and "stack" may be defined in only one file; extractor and verifier names must be
// unique across all of them.
type Config struct {
	Concurrency int                        `json:"concurrency"`
	OmitDirs    []string                   `json:"omitDirectories"`
	Extractors  []Extractor                `json:"extractors"`
	Verifiers   map[string]json.RawMessage `json:"verifiers"`
	Scoring     *Scoring                   `json:"scoring"`
	Handoff     *Handoff                   `json:"handoff"`
	Criteria    *CriteriaRules             `json:"criteria"`
	Stack       *StackRules                `json:"stack"`

	omitted map[string]bool
}

// ruleFile is the name and the raw content of one rules file.
type ruleFile struct {
	name string
	raw  []byte
}

// loadConfig reads and combines the rules files. With no paths it uses the built-in defaults.
func loadConfig(paths []string) (*Config, error) {
	var files []ruleFile
	if len(paths) == 0 {
		for _, name := range defaultRuleFiles {
			raw, err := rulesFS.ReadFile(name)
			if err != nil {
				return nil, err
			}
			files = append(files, ruleFile{name, raw})
		}
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		files = append(files, ruleFile{p, raw})
	}

	cfg := &Config{Verifiers: map[string]json.RawMessage{}}
	for _, f := range files {
		part, err := readConfig(f.name, f.raw)
		if err != nil {
			return nil, err
		}
		cfg.Concurrency = cmp.Or(cfg.Concurrency, part.Concurrency)
		cfg.OmitDirs = append(cfg.OmitDirs, part.OmitDirs...)
		cfg.Extractors = append(cfg.Extractors, part.Extractors...)
		for name, raw := range part.Verifiers {
			if _, dup := cfg.Verifiers[name]; dup {
				return nil, fmt.Errorf("%s: verifier %q is already defined in another rules file", f.name, name)
			}
			cfg.Verifiers[name] = raw
		}
		if part.Scoring != nil {
			if cfg.Scoring != nil {
				return nil, fmt.Errorf("%s: \"scoring\" is already defined in another rules file", f.name)
			}
			cfg.Scoring = part.Scoring
		}
		if part.Handoff != nil {
			if cfg.Handoff != nil {
				return nil, fmt.Errorf("%s: \"handoff\" is already defined in another rules file", f.name)
			}
			cfg.Handoff = part.Handoff
		}
		if part.Criteria != nil {
			if cfg.Criteria != nil {
				return nil, fmt.Errorf("%s: \"criteria\" is already defined in another rules file", f.name)
			}
			cfg.Criteria = part.Criteria
		}
		if part.Stack != nil {
			if cfg.Stack != nil {
				return nil, fmt.Errorf("%s: \"stack\" is already defined in another rules file", f.name)
			}
			cfg.Stack = part.Stack
		}
	}

	// The omitted folders are the ones the rules name plus the environments the scanner knows.
	cfg.omitted = toSet(cfg.OmitDirs)
	for name := range devEnvNames {
		cfg.omitted[name] = true
	}
	cfg.Concurrency = cmp.Or(cfg.Concurrency, 8)
	if cfg.Concurrency < 1 {
		return nil, fmt.Errorf("concurrency must be at least 1, got %d", cfg.Concurrency)
	}
	if err := cfg.Scoring.compile(); err != nil {
		return nil, err
	}
	if err := cfg.Criteria.compile(); err != nil {
		return nil, err
	}
	if err := cfg.Stack.compile(); err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(cfg.Extractors))
	for i := range cfg.Extractors {
		e := &cfg.Extractors[i]
		if e.Name == "" {
			return nil, errors.New("an extractor has no name")
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("extractor %q is repeated: names must be unique", e.Name)
		}
		seen[e.Name] = true
		if err := e.compile(cfg.Verifiers); err != nil {
			return nil, err
		}
		if e.ByKind && cfg.Scoring == nil {
			return nil, fmt.Errorf("extractor %q is byKind but no rules file defines \"scoring\"", e.Name)
		}
	}
	return cfg, nil
}

// readConfig parses one rules file.
func readConfig(name string, raw []byte) (*Config, error) {
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &cfg, nil
}

func toSet(xs []string) map[string]bool {
	s := make(map[string]bool, len(xs))
	for _, x := range xs {
		s[x] = true
	}
	return s
}

// Extractors: what the rules look for. An extractor says which files it covers, the pattern (or the
// tree-sitter query) that finds a value, the verifier that checks the value, and, for the scored
// ones, the points and the tags. The URL checks and the data-load scoring both use this engine.

// Extractor describes what to search for: file types, pattern, group to capture, and an optional verifier.
type Extractor struct {
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
	ExactNames []string `json:"exactNames"`
	Pattern    string   `json:"pattern"`
	Group      int      `json:"group"`
	Trim       string   `json:"trim"`
	Verifier   string   `json:"verifier"`

	// Classes sort each value into the first class whose pattern matches it (an empty pattern
	// matches everything, so put it last). A class may use its own verifier, or none.
	Classes []Class `json:"classes"`

	// Reading (all optional).
	Comments  string `json:"comments"`  // "", "python", "slash" or "auto": comments are blanked before matching
	Unless    string `json:"unless"`    // a line that also matches this is skipped
	Multiline bool   `json:"multiline"` // match the whole text, for values that span lines

	// Scoring (all optional). Points == 0 means the extractor only lists its matches.
	Category  string   `json:"category"`  // label for the report
	Points    int      `json:"points"`    // weight of one finding
	ByKind    bool     `json:"byKind"`    // the sign comes from the kind of file (scoring.kinds)
	Sign      *int     `json:"sign"`      // fixed sign (-1 or 1) when not byKind
	DataType  string   `json:"dataType"`  // csv, pdf, sql... replaced by the extension of the file literal
	FixedType bool     `json:"fixedType"` // keep DataType even if there is a file literal
	Tags      []string `json:"tags"`      // "reads" / "writes" link steps through the files they share

	// Engine is "regex" (default, uses Pattern) or "treesitter" (uses Query on the syntax tree;
	// see the tree-sitter engine below and parse_tree.go). A tree-sitter query captures the call as @call and, optionally, the
	// place to report as @name. Check names an extra condition on the matched call.
	Engine string `json:"engine"`
	Query  string `json:"query"`
	Check  string `json:"check"`

	re       *regexp.Regexp
	unlessRe *regexp.Regexp
	exts     map[string]bool
	names    map[string]bool
	verify   verifier
	queries  map[string]*sitter.Query // by grammar name
	check    nodeCheck
}

// Class is one bucket of an extractor's values, matched against the extracted value.
type Class struct {
	Name     string  `json:"name"`
	Pattern  string  `json:"pattern"`  // empty = matches every value
	Verifier *string `json:"verifier"` // absent = the extractor's verifier; "" = do not verify

	re     *regexp.Regexp
	verify verifier
}

// Finding is a value found, with its extractor, location, and the full line as context.
type Finding struct {
	Ex      *Extractor
	Value   string
	File    string
	Line    int
	Context string
	Class   string   // name of the matching class, "" when the extractor has none
	Partial bool     // a URL literal that is only the start of a longer one built in code ("https://x/" + id)
	check   verifier // the verifier that applies to this value (class-specific or the extractor's)

	// Set for scoring extractors.
	Kind     *Kind
	Cell     int // notebook cell (Line is then relative to the cell); 0 otherwise
	Target   string
	DataType string
	Handoff  bool
}

// Key identifies a value within an extractor, so it is verified only once.
// Extractor names are unique (checked in load), so the key is unambiguous.
func (f Finding) Key() string { return f.Ex.Name + "\x00" + f.Value }

// concatenated matches the text right after a literal that continues with "+": the quote closing
// the literal, then a plus sign.
var concatenated = regexp.MustCompile("^[\"'`]\\s*\\+")

// compile validates the pattern, group and scoring fields, and resolves the verifier.
func (e *Extractor) compile(verifiers map[string]json.RawMessage) error {
	re, err := regexp.Compile(e.Pattern)
	if err != nil {
		return fmt.Errorf("extractor %q: %w", e.Name, err)
	}
	if e.Group < 0 || e.Group > re.NumSubexp() {
		return fmt.Errorf("extractor %q: group %d does not exist in the pattern", e.Name, e.Group)
	}
	if e.Unless != "" {
		if e.unlessRe, err = regexp.Compile(e.Unless); err != nil {
			return fmt.Errorf("extractor %q: unless: %w", e.Name, err)
		}
	}
	if !slices.Contains([]string{"", commentsPython, commentsSlash, commentsAuto}, e.Comments) {
		return fmt.Errorf("extractor %q: unknown comments style %q", e.Name, e.Comments)
	}
	switch {
	case e.Points < 0:
		return fmt.Errorf("extractor %q: points cannot be negative", e.Name)
	case e.Points > 0 && e.ByKind == (e.Sign != nil):
		return fmt.Errorf("extractor %q: a scored extractor needs exactly one of byKind or sign", e.Name)
	case e.Sign != nil && *e.Sign != 1 && *e.Sign != -1:
		return fmt.Errorf("extractor %q: sign must be -1 or 1", e.Name)
	}
	v, err := build(e.Verifier, verifiers[e.Verifier])
	if err != nil {
		return fmt.Errorf("extractor %q: %w", e.Name, err)
	}
	e.re, e.verify = re, v
	e.exts, e.names = toSet(e.Extensions), toSet(e.ExactNames)
	if err := e.compileTS(); err != nil {
		return err
	}

	classNames := map[string]bool{}
	for i := range e.Classes {
		c := &e.Classes[i]
		if c.Name == "" || classNames[c.Name] {
			return fmt.Errorf("extractor %q: class names must be set and unique (%q)", e.Name, c.Name)
		}
		classNames[c.Name] = true
		if c.Pattern != "" {
			if c.re, err = regexp.Compile(c.Pattern); err != nil {
				return fmt.Errorf("extractor %q: class %q: %w", e.Name, c.Name, err)
			}
		}
		c.verify = v
		if c.Verifier != nil {
			if c.verify, err = build(*c.Verifier, verifiers[*c.Verifier]); err != nil {
				return fmt.Errorf("extractor %q: class %q: %w", e.Name, c.Name, err)
			}
		}
	}
	return nil
}

// classify returns the class of a value and the verifier that applies to it.
func (e *Extractor) classify(value string) (string, verifier) {
	for _, c := range e.Classes {
		if c.re == nil || c.re.MatchString(value) {
			return c.Name, c.verify
		}
	}
	return "", e.verify
}

// extract returns every match of the extractor in the documents, with its line and context.
func (e *Extractor) extract(file string, docs []*document) []Finding {
	if e.Engine == engineTreeSitter {
		return e.extractTS(file, docs)
	}
	var out []Finding
	add := func(d *document, i int, value string, partial bool) {
		f := Finding{
			Ex:      e,
			Value:   strings.TrimRight(value, e.Trim),
			File:    file,
			Line:    i + 1,
			Cell:    d.Cell,
			Context: strings.TrimSpace(d.lines[i]),
			Partial: partial,
		}
		f.Class, f.check = e.classify(f.Value)
		out = append(out, f)
	}
	for _, d := range docs {
		text := d.view(e.commentStyleFor(d))
		if e.Multiline {
			for _, m := range e.re.FindAllStringSubmatchIndex(text, -1) {
				if m[2*e.Group] >= 0 {
					add(d, strings.Count(text[:m[0]], "\n"), text[m[2*e.Group]:m[2*e.Group+1]], false)
				}
			}
			continue
		}
		for i, line := range strings.Split(text, "\n") {
			if e.unlessRe != nil && e.unlessRe.MatchString(line) {
				continue
			}
			for _, m := range e.re.FindAllStringSubmatchIndex(line, -1) {
				start, end := m[2*e.Group], m[2*e.Group+1]
				if start < 0 {
					continue
				}
				add(d, i, line[start:end], concatenated.MatchString(line[end:]))
			}
		}
	}
	return out
}

// applicable returns the extractors that cover a file, by extension or exact name.
func applicable(cfg *Config, path string) []*Extractor {
	var out []*Extractor
	for i := range cfg.Extractors {
		e := &cfg.Extractors[i]
		if e.exts[strings.ToLower(filepath.Ext(path))] || e.names[filepath.Base(path)] {
			out = append(out, e)
		}
	}
	return out
}

// Tree-sitter engine: extractors with "engine": "treesitter" run a query on the syntax tree, so a
// call whose arguments span several lines (open(\n "a.csv",\n "w")) is seen as one call. The
// grammars and the parsing come from parse_tree.go.

// engineTreeSitter is the value of an extractor's "engine" field that selects its "query".
const engineTreeSitter = "treesitter"

// compileTS validates the engine fields of an extractor and compiles its query once per
// language of the files it covers.
func (e *Extractor) compileTS() error {
	switch e.Engine {
	case "", "regex":
		if e.Query != "" || e.Check != "" {
			return fmt.Errorf("extractor %q: \"query\" and \"check\" need \"engine\": %q", e.Name, engineTreeSitter)
		}
		return nil
	case engineTreeSitter:
	default:
		return fmt.Errorf("extractor %q: unknown engine %q", e.Name, e.Engine)
	}
	if e.Query == "" {
		return fmt.Errorf("extractor %q: engine %q needs a \"query\"", e.Name, engineTreeSitter)
	}
	if len(e.ExactNames) > 0 {
		return fmt.Errorf("extractor %q: engine %q works by extension, not by exactNames", e.Name, engineTreeSitter)
	}
	if e.Check != "" {
		c, ok := nodeChecks[e.Check]
		if !ok {
			return fmt.Errorf("extractor %q: unknown check %q", e.Name, e.Check)
		}
		e.check = c
	}
	e.queries = map[string]*sitter.Query{}
	for _, ext := range e.Extensions {
		grammar := grammarOf(ext)
		if grammar == "" {
			return fmt.Errorf("extractor %q: no grammar for extension %q", e.Name, ext)
		}
		if e.queries[grammar] != nil {
			continue
		}
		q, err := sitter.NewQuery([]byte(e.Query), grammars[grammar])
		if err != nil {
			return fmt.Errorf("extractor %q: query for %s: %w", e.Name, grammar, err)
		}
		e.queries[grammar] = q
	}
	return nil
}

// extractTS runs the extractor's query on every document. A match must capture the whole call
// as @call; an optional @name marks the part where the finding is located (the method name of
// `df.to_csv(...)`), so the reported line is the one with the name and the context runs from
// there to the end of the call, collapsed to one line. That context is what the scoring reads
// to find the file literal, so a file name on a later line of the call is still found.
func (e *Extractor) extractTS(file string, docs []*document) []Finding {
	var out []Finding
	for _, d := range docs {
		tree := d.parse()
		q := e.queries[d.lang]
		if tree == nil || q == nil {
			continue
		}
		qc := sitter.NewQueryCursor()
		qc.Exec(q, tree.RootNode())
		seen := map[uint32]bool{}
		for {
			m, ok := qc.NextMatch()
			if !ok {
				break
			}
			if m = qc.FilterPredicates(m, d.parsed); m == nil {
				continue
			}
			var call, name *sitter.Node
			for _, c := range m.Captures {
				switch q.CaptureNameForId(c.Index) {
				case "call":
					call = c.Node
				case "name":
					name = c.Node
				}
			}
			if call == nil || seen[call.StartByte()] {
				continue
			}
			if e.check != nil && !e.check(call, d.parsed) {
				continue
			}
			seen[call.StartByte()] = true
			at := call
			if name != nil {
				at = name
			}
			text := collapse(d.Text[at.StartByte():call.EndByte()])
			f := Finding{
				Ex:      e,
				Value:   text,
				File:    file,
				Line:    int(at.StartPoint().Row) + 1,
				Cell:    d.Cell,
				Context: text,
			}
			f.Class, f.check = e.classify(f.Value)
			out = append(out, f)
		}
		qc.Close()
	}
	return out
}

var spaces = regexp.MustCompile(`\s+`)

// collapse puts a piece of code on one line and caps its length.
func collapse(s string) string {
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// nodeCheck filters the matches of a query with a condition a query cannot express.
type nodeCheck func(call *sitter.Node, src []byte) bool

// nodeChecks are the names accepted by an extractor's "check" field.
var nodeChecks = map[string]nodeCheck{
	"has-args":    hasArgs,
	"open-writes": openWrites,
	"open-reads":  func(call *sitter.Node, src []byte) bool { return !openWrites(call, src) },
}

// hasArgs is true when the call has at least one argument: df.to_csv() returns a string and
// writes nothing.
func hasArgs(call *sitter.Node, _ []byte) bool {
	args := call.ChildByFieldName("arguments")
	if args == nil {
		return false
	}
	for i := 0; i < int(args.NamedChildCount()); i++ {
		if args.NamedChild(i).Type() != "comment" {
			return true
		}
	}
	return false
}

var writeMode = regexp.MustCompile(`^[rbt+]*[wax][rbt+]*$`)

// openWrites reports whether a Python open(...) call has a literal mode that writes, given as
// the second positional argument or as mode=.
func openWrites(call *sitter.Node, src []byte) bool {
	args := call.ChildByFieldName("arguments")
	if args == nil {
		return false
	}
	positional := 0
	for i := 0; i < int(args.NamedChildCount()); i++ {
		a := args.NamedChild(i)
		switch a.Type() {
		case "comment":
		case "keyword_argument":
			if n := a.ChildByFieldName("name"); n != nil && n.Content(src) == "mode" {
				return isWriteMode(a.ChildByFieldName("value"), src)
			}
		default:
			if positional == 1 {
				return isWriteMode(a, src)
			}
			positional++
		}
	}
	return false
}

func isWriteMode(n *sitter.Node, src []byte) bool {
	if n == nil || n.Type() != "string" {
		return false
	}
	text := strings.Trim(strings.TrimLeft(n.Content(src), "rRbBuUfF"), `"'`)
	return writeMode.MatchString(text)
}
