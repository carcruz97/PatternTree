package main

// Evidence of one file for the criteria R1–R4, read from the syntax tree that inspectFile already
// parsed. The rules say what to look for (rules/criteria.json); this file walks the tree and keeps
// the hits, with the function that contains each one. score_criteria.go judges them over the project.
// Notebooks are not read: the training environment is out of the scope of the criteria.

import (
	"regexp"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// Kinds of entry point, best first. A route is how an inference API receives its requests.
const (
	entryRoute   = "route"
	entryHandler = "handler"
	entryMain    = "main"
	entryCLI     = "cli"
	entryNamed   = "named"
	entryServer  = "server-start"
)

var entryRank = map[string]int{entryRoute: 0, entryHandler: 1, entryMain: 2, entryCLI: 3, entryNamed: 4, entryServer: 5}

var (
	urlLiteral = regexp.MustCompile(`https?://`)
	stringLit  = regexp.MustCompile("[\"'`]([^\"'`\\n]{1,200})[\"'`]")
	hasExt     = regexp.MustCompile(`\.[A-Za-z0-9]{1,8}$`)

	// pd.read_csv("https://...") brings data from outside without a network library.
	readsFile = regexp.MustCompile(`(?:^|\.)read_(?:csv|excel|json|html|parquet|table|xml|feather|fwf|stata|sas|pickle)$`)
	// a credential: the name of an input key that holds an api key, a token or a password
	secretName = regexp.MustCompile(`(?i)api[_-]?key|apikey|secret|token|passw|credential|access[_-]?key|private[_-]?key`)
	// names that look like a credential and are not: the Apify token itself, a limit of tokens of a language model
	notSecret = regexp.MustCompile(`(?i)apify|max_?tokens|num_?tokens|n_?tokens|token_?(?:limit|count|budget)|tokenizer`)
	// a value that comes from the input of the Actor
	inputRef = regexp.MustCompile(`(?i)get_?input`)
)

// critHit is one place where a rule matched.
type critHit struct {
	Rule     string // name of the rule
	Strength string // training: "strong" or "weak"
	Class    string // artifact: class of the path ("anchored", "relative", "url"...)
	Callee   string // the called name, without arguments
	Func     string // the function that contains the hit; "" at module level
	FuncFrom int    // first and last line of that function (0 at module level)
	FuncTo   int
	Path     string // artifact: the path as the code writes it, shortened
	Line     int
	Context  string
	Note     string

	// Artifact loads.
	Admitted bool     // the load function is one of the admitted formats
	Lits     []string // string literals of the path, once its names are resolved
	Guard    bool     // the scope checks that the file exists or raises
	Alt      bool     // the scope downloads or writes something
	URLs     []string // URL literals in the scope of the load
}

// tableHit is a literal table (dict, list, tuple or set) of many lines that the code defines at the top level.
type tableHit struct {
	Name  string
	Line  int
	Lines int
}

// netImport is an import with whether the file uses it.
type netImport struct {
	Module string
	State  string // "used", "unused" or "unverifiable"
}

// entryPoint is a place where the project starts to serve or run.
type entryPoint struct {
	Name   string
	Kind   string
	Detail string
	Line   int
	Func   bool // the entry point is a function (not a __main__ block or a server start)
}

// fileCriteria is the evidence of one file.
type fileCriteria struct {
	imports       []netImport // every import with its state, for the local modules (R4.4) and the ML libraries (R2.2, R4.5)
	netImports    []netImport // imports of generic network libraries (R1.1, R1.2)
	dataImports   []netImport // imports of libraries that bring data from an outside service (R1.1)
	inputKeys     []critHit   // credentials read from the Actor input: api keys, tokens (R1.6)
	sdkImports    []netImport // imports of the platform SDK (R1.4)
	clientImports []netImport // imports of the platform client, ApifyClient (R1.5)
	netCalls      []critHit
	training      []critHit
	loads         []critHit
	byteReads     []critHit // reads of the bytes of a file (path.read_bytes()): the path of an Unpickler load
	saves         []critHit
	tables        []tableHit // big literal tables written in the code (fixed data)
	heavyML       []critHit  // functions with nested loops that use an ML library (R2.2)
	entries       []entryPoint
	functions     int         // functions and methods of the file
	logic         int         // lines of logic (E5)
	deleg         []delegLine // lines of logic that only call an imported module (not counted if it is the project's)
	loops         int         // deepest loop nesting of any function (E4)
}

// critCtx is what the walks over one parsed file share.
type critCtx struct {
	cr     *CriteriaRules
	p      *parsed
	lang   string
	mods   map[string]string // local name -> module it binds
	direct map[string]bool   // names bound by a network import
	known  map[string]bool   // direct names plus the names derived from them (one hop)
	defs   map[string][]*sitter.Node
	funcs  map[string]*sitter.Node // functions by name: the first definition wins
}

// criteriaOf reads the evidence of one parsed file. syms and comps give the metrics of the entry file.
func criteriaOf(cr *CriteriaRules, p *parsed, syms []symbol, comps *components) *fileCriteria {
	if cr == nil {
		return nil
	}
	c := &critCtx{cr: cr, p: p, lang: "js",
		mods: map[string]string{}, direct: map[string]bool{}, known: map[string]bool{},
		defs: map[string][]*sitter.Node{}, funcs: map[string]*sitter.Node{}}
	if p.isPy() {
		c.lang = "python"
	}
	out := &fileCriteria{}
	c.collect()
	c.readImports(out)
	c.walkCalls(out)
	c.walkFunctions(out)
	c.walkTables(out)
	c.walkInputKeys(out)
	out.functions = len(functionsOf(syms))
	out.loops = max(0, maxLoops(functionsOf(syms)))
	if comps != nil {
		out.logic = len(comps.logic)
		out.deleg = comps.deleg
	}
	out.entries = c.entryPoints()
	return out
}

// collect reads the imports, the assignments (to resolve a name to the value it holds) and the
// functions of the file.
func (c *critCtx) collect() {
	p := c.p
	for _, it := range p.imports {
		if it.name != "" && it.name != "*" {
			c.mods[it.name] = it.module
		}
	}
	preorder(p.root, func(n *sitter.Node) bool {
		switch n.Type() {
		case "assignment": // x = value
			l, r := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if l != nil && r != nil && l.Type() == "identifier" {
				c.defs[p.text(l)] = append(c.defs[p.text(l)], r)
			}
		case "default_parameter", "typed_default_parameter": // def f(carpeta=CARPETA): the default is a value of the name
			name, v := n.ChildByFieldName("name"), n.ChildByFieldName("value")
			if name != nil && v != nil && name.Type() == "identifier" {
				c.defs[p.text(name)] = append(c.defs[p.text(name)], v)
			}
		case "as_pattern": // with open(path) as f
			if parent := n.Parent(); parent != nil && parent.Type() == "with_item" && n.NamedChildCount() > 0 {
				if alias := n.ChildByFieldName("alias"); alias != nil {
					c.defs[p.text(alias)] = append(c.defs[p.text(alias)], n.NamedChild(0))
				}
			}
		case "variable_declarator": // const x = value
			id, v := n.ChildByFieldName("name"), n.ChildByFieldName("value")
			if id != nil && v != nil && id.Type() == "identifier" {
				name := p.text(id)
				c.defs[name] = append(c.defs[name], v)
				if isJSFunc(v) && c.funcs[name] == nil {
					c.funcs[name] = v
				}
			}
		case "function_definition", "function_declaration", "generator_function_declaration":
			if name := p.text(n.ChildByFieldName("name")); name != "" && c.funcs[name] == nil {
				c.funcs[name] = n
			}
		}
		return true
	})
}

func isJSFunc(n *sitter.Node) bool {
	switch n.Type() {
	case "arrow_function", "function_expression", "function":
		return true
	}
	return false
}

// isFuncNode reports whether the node defines a function or a method.
func isFuncNode(n *sitter.Node) bool {
	switch n.Type() {
	case "function_definition", "function_declaration", "generator_function_declaration", "method_definition":
		return true
	}
	return isJSFunc(n)
}

// readImports lists every import with its state and sorts out the network libraries and the SDK. It
// also fills the sets of names that stand for a network library.
func (c *critCtx) readImports(out *fileCriteria) {
	used := identSet(c.p)
	net, sdk, client := c.cr.netImports[c.lang], c.cr.sdkImports[c.lang], c.cr.clientImports[c.lang]
	for _, it := range c.p.imports {
		state := "unverifiable"
		switch {
		case it.name == "" || it.name == "*":
		case used[it.name]:
			state = "used"
		default:
			state = "unused"
		}
		ni := netImport{Module: it.module, State: state}
		out.imports = append(out.imports, ni)
		if sdk != nil && sdk.MatchString(it.module) {
			out.sdkImports = append(out.sdkImports, ni)
		}
		if client != nil && client.MatchString(it.module) {
			out.clientImports = append(out.clientImports, ni)
		}
		if ds := c.cr.dataSources[c.lang]; ds != nil && ds.MatchString(it.module) {
			out.dataImports = append(out.dataImports, ni)
		}
		if net != nil && net.MatchString(it.module) {
			out.netImports = append(out.netImports, ni)
			if it.name != "" && it.name != "*" {
				c.direct[it.name] = true
				c.known[it.name] = true
			}
		}
	}
	if len(c.known) > 0 {
		ccExpandKnown(c.p, c.known)
	}
}

// walkCalls visits every call once and tests it against the network, training and artifact rules.
func (c *critCtx) walkCalls(out *fileCriteria) {
	p := c.p
	preorder(p.root, func(n *sitter.Node) bool {
		fn := calleeOf(n)
		if fn == nil {
			return true
		}
		raw := c.calleeText(fn)
		names := c.namesOf(raw, n.StartByte())
		args := n.ChildByFieldName("arguments")
		fnNode, scope := c.scopeOf(n)
		hit := critHit{Callee: raw, Func: c.funcName(fnNode), Line: int(n.StartPoint().Row) + 1, Context: collapse(p.text(n))}
		if fnNode != nil {
			hit.FuncFrom, hit.FuncTo = int(fnNode.StartPoint().Row)+1, int(fnNode.EndPoint().Row)+1
		}

		if c.isNetworkCall(fn, raw, names) || (readsFile.MatchString(raw) && urlLiteral.MatchString(p.text(n))) {
			h := hit
			h.Rule = "net-call"
			out.netCalls = append(out.netCalls, h)
		}
		if r := firstMatch(c.cr.Training, argCount(args), names...); r != nil {
			h := hit
			h.Rule, h.Strength, h.Note = r.Name, r.Strength, r.Note
			out.training = append(out.training, h)
		}
		if r := firstMatch(c.cr.Artifact.Loads, argCount(args), names...); r != nil {
			h := c.artifactHit(hit, r, args, 0)
			h.Admitted = r.Admitted
			h.Guard, h.Alt, h.URLs = c.scanScope(scope)
			out.loads = append(out.loads, h)
		}
		if r := firstMatch(c.cr.Artifact.Reads, argCount(args), names...); r != nil && r.Receiver {
			if obj := fn.ChildByFieldName("object"); obj != nil {
				h := c.artifactPath(hit, r, obj)
				h.Guard, h.Alt, h.URLs = c.scanScope(scope)
				out.byteReads = append(out.byteReads, h)
			}
		}
		if r := firstMatch(c.cr.Artifact.Saves, argCount(args), names...); r != nil {
			out.saves = append(out.saves, c.artifactHit(hit, r, args, r.ArgIndex))
		}
		return true
	})
}

// walkInputKeys finds the credentials that the code reads from the input of the Actor: input.get("google_maps_api_key"),
// input["token"], input.apiKey, const { apiKey } = await Actor.getInput(). The Apify token itself is not one.
func (c *critCtx) walkInputKeys(out *fileCriteria) {
	fromInput := func(obj *sitter.Node) bool {
		return obj != nil && inputRef.MatchString(c.expand(obj, 3, map[string]bool{}))
	}
	add := func(n *sitter.Node, key string) {
		if key == "" || !secretName.MatchString(key) || notSecret.MatchString(key) {
			return
		}
		fnNode, _ := c.scopeOf(n)
		out.inputKeys = append(out.inputKeys, critHit{Rule: "input-credential", Callee: key, Func: c.funcName(fnNode),
			Line: int(n.StartPoint().Row) + 1, Context: collapse(c.p.text(n))})
	}
	first := func(n *sitter.Node) string {
		if n == nil {
			return ""
		}
		if m := stringLit.FindStringSubmatch(c.p.text(n)); m != nil {
			return m[1]
		}
		return ""
	}
	preorder(c.p.root, func(n *sitter.Node) bool {
		switch n.Type() {
		case "call": // input.get("key")
			fn := n.ChildByFieldName("function")
			if fn != nil && fn.Type() == "attribute" && c.p.text(fn.ChildByFieldName("attribute")) == "get" && fromInput(fn.ChildByFieldName("object")) {
				add(n, first(n.ChildByFieldName("arguments")))
			}
		case "subscript": // input["key"]
			if fromInput(n.ChildByFieldName("value")) {
				add(n, first(n.ChildByFieldName("subscript")))
			}
		case "subscript_expression": // input["key"] in JavaScript
			if fromInput(n.ChildByFieldName("object")) {
				add(n, first(n.ChildByFieldName("index")))
			}
		case "member_expression": // input.apiKey
			if prop := n.ChildByFieldName("property"); prop != nil && fromInput(n.ChildByFieldName("object")) {
				add(n, c.p.text(prop))
			}
		case "variable_declarator": // const { apiKey } = await Actor.getInput()
			name, val := n.ChildByFieldName("name"), n.ChildByFieldName("value")
			if name != nil && name.Type() == "object_pattern" && fromInput(val) {
				for _, k := range namedChildren(name) {
					add(n, strings.TrimSpace(strings.SplitN(c.p.text(k), ":", 2)[0]))
				}
			}
		}
		return true
	})
}

// A table is fixed data when it is a literal of many lines that holds many numbers (coordinates, prices):
// lists of words and rules are configuration and do not count.
const (
	tableMinLines   = 15
	tableMinNumbers = 20
)

// walkTables finds the literal tables (dict, list, tuple, set, object, array) that the file defines at the top level.
func (c *critCtx) walkTables(out *fileCriteria) {
	root := c.p.root
	for i := 0; i < int(root.NamedChildCount()); i++ {
		n := root.NamedChild(i)
		var pairs [][2]*sitter.Node
		switch n.Type() {
		case "expression_statement":
			if a := n.NamedChild(0); a != nil && a.Type() == "assignment" {
				pairs = append(pairs, [2]*sitter.Node{a.ChildByFieldName("left"), a.ChildByFieldName("right")})
			}
		case "lexical_declaration", "variable_declaration":
			for _, d := range namedChildren(n) {
				if d.Type() == "variable_declarator" {
					pairs = append(pairs, [2]*sitter.Node{d.ChildByFieldName("name"), d.ChildByFieldName("value")})
				}
			}
		}
		for _, pr := range pairs {
			name, val := pr[0], pr[1]
			if name == nil || val == nil {
				continue
			}
			switch val.Type() {
			case "dictionary", "list", "tuple", "set", "object", "array":
			default:
				continue
			}
			lines := int(val.EndPoint().Row-val.StartPoint().Row) + 1
			nums := 0
			preorder(val, func(x *sitter.Node) bool {
				switch x.Type() {
				case "integer", "float", "number":
					nums++
				}
				return true
			})
			if lines >= tableMinLines && nums >= tableMinNumbers {
				out.tables = append(out.tables, tableHit{Name: c.p.text(name), Line: int(val.StartPoint().Row) + 1, Lines: lines})
			}
		}
	}
}

// walkFunctions finds the functions that have nested loops and use a training library (R2.2). pandas and
// numpy are calculation libraries, not training ones: they do not count here.
func (c *critCtx) walkFunctions(out *fileCriteria) {
	re := c.cr.trainLibs[c.lang]
	if re == nil {
		return
	}
	ml := map[string]bool{}
	for _, it := range c.p.imports {
		if it.name != "" && it.name != "*" && re.MatchString(it.module) {
			ml[it.name] = true
		}
	}
	if len(ml) == 0 {
		return
	}
	limit := c.cr.EntryPoint.Thresholds.MLLoopDepth
	preorder(c.p.root, func(n *sitter.Node) bool {
		if !isFuncNode(n) {
			return true
		}
		body := n.ChildByFieldName("body")
		if loops, _ := complexityOf(c.p, body); body != nil && loops >= limit && usesAny(c.p, n, ml) {
			out.heavyML = append(out.heavyML, critHit{Rule: "ml-nested-loops", Func: c.funcName(n),
				Callee: strings.Repeat("loop ", loops), Line: int(n.StartPoint().Row) + 1})
		}
		return true
	})
}

// scopeOf returns the function that contains a node and the scope the checks around it read: that
// function, or, at module level, the statement the node belongs to.
func (c *critCtx) scopeOf(n *sitter.Node) (fn, scope *sitter.Node) {
	for a := n.Parent(); a != nil; a = a.Parent() {
		if isFuncNode(a) {
			return a, a
		}
		if par := a.Parent(); par != nil && (par.Type() == "module" || par.Type() == "program") {
			return nil, a
		}
	}
	return nil, n
}

// funcName is the name of a function, or of the variable that holds it.
func (c *critCtx) funcName(fn *sitter.Node) string {
	if fn == nil {
		return ""
	}
	if nm := fn.ChildByFieldName("name"); nm != nil {
		return c.p.text(nm)
	}
	if par := fn.Parent(); par != nil && par.Type() == "variable_declarator" {
		return c.p.text(par.ChildByFieldName("name"))
	}
	return "<anonymous>"
}

// scanScope reads what surrounds a load: whether the scope checks that the file exists or raises
// (R3.3), whether it downloads or writes something instead (R3.3), and its URL literals (R3.4).
func (c *critCtx) scanScope(scope *sitter.Node) (guard, alt bool, urls []string) {
	if scope == nil {
		return false, false, nil
	}
	preorder(scope, func(x *sitter.Node) bool {
		switch x.Type() {
		case "raise_statement", "throw_statement":
			guard = true
		case "string", "template_string":
			if t := c.p.text(x); urlLiteral.MatchString(t) {
				urls = append(urls, redact(trimTo(strings.Join(strings.Fields(t), " "), 80)))
			}
		case "call", "call_expression", "new_expression":
			fn := calleeOf(x)
			if fn == nil {
				return true
			}
			raw := c.calleeText(fn)
			names := c.namesOf(raw, x.StartByte())
			for _, nm := range names {
				if g := c.cr.Artifact.guard; g != nil && g.MatchString(nm) {
					guard = true
				}
			}
			if c.isNetworkCall(fn, raw, names) || firstMatch(c.cr.Artifact.Saves, argCount(x.ChildByFieldName("arguments")), names...) != nil {
				alt = true
			}
		}
		return true
	})
	return guard, alt, urls
}

// calleeText is the callee as written, on one line and without the arguments of its inner calls.
func (c *critCtx) calleeText(fn *sitter.Node) string {
	return stripArgs(strings.Join(strings.Fields(c.p.text(fn)), " "))
}

// namesOf returns the names a callee can be matched by: as written, with its root resolved to the
// module it was imported from (np.load → numpy.load), and with a variable receiver replaced by the
// constructor it holds (sc.fit → StandardScaler().fit).
func (c *critCtx) namesOf(raw string, at uint32) []string {
	names := []string{raw}
	root, rest := raw, ""
	if i := strings.IndexAny(raw, ".("); i >= 0 {
		root, rest = raw[:i], raw[i:]
	}
	if mod, ok := c.mods[root]; ok && mod != root && !strings.HasPrefix(mod, root+".") {
		names = append(names, mod+rest)
	}
	if rest != "" {
		for _, d := range c.defsAt(root, at) {
			if fn := calleeOf(d); fn != nil {
				names = append(names, c.calleeText(fn)+"()"+rest)
				break
			}
		}
	}
	return names
}

// defsAt returns the value a name holds where it is used: the latest assignment before the use, or
// the first one when the use comes first (a function that reads a constant defined below it).
func (c *critCtx) defsAt(name string, at uint32) []*sitter.Node {
	defs := c.defs[name]
	var last *sitter.Node
	for _, d := range defs {
		if d.StartByte() < at {
			last = d
		}
	}
	if last != nil {
		return []*sitter.Node{last}
	}
	return defs[:min(len(defs), 1)]
}

// calleeOf is the callee of a call (Python call, JS call_expression or new_expression), nil for any other node.
func calleeOf(n *sitter.Node) *sitter.Node {
	switch n.Type() {
	case "call", "call_expression":
		return n.ChildByFieldName("function")
	case "new_expression":
		return n.ChildByFieldName("constructor")
	}
	return nil
}

// isNetworkCall: a call on a network library (requests.get), a request method on an object made from
// one (client.get), or a bare call the rules name (fetch, urlopen).
func (c *critCtx) isNetworkCall(fn *sitter.Node, raw string, names []string) bool {
	root := c.rootIdent(fn)
	last := raw[strings.LastIndexByte(raw, '.')+1:]
	switch {
	case root != "" && c.direct[root]:
		return true
	case root != "" && c.known[root] && c.cr.Network.verbs[last]:
		return true
	}
	if re := c.cr.netCalls[c.lang]; re != nil {
		for _, n := range names {
			if re.MatchString(n) {
				return true
			}
		}
	}
	return false
}

// rootIdent is the leftmost name of a callee: the `requests` of requests.get(...).json.
func (c *critCtx) rootIdent(n *sitter.Node) string {
	for n != nil {
		switch n.Type() {
		case "identifier":
			return c.p.text(n)
		case "attribute", "member_expression":
			n = n.ChildByFieldName("object")
		case "call", "call_expression":
			n = n.ChildByFieldName("function")
		case "subscript":
			n = n.ChildByFieldName("value")
		case "subscript_expression":
			n = n.ChildByFieldName("object")
		case "await_expression", "parenthesized_expression":
			if n.NamedChildCount() == 0 {
				return ""
			}
			n = n.NamedChild(0)
		default:
			return ""
		}
	}
	return ""
}

// artifactHit fills the path of a load or a save: the argument is resolved through the assignments
// of the file, and its class (url, anchored, config, absolute, hub, relative, dynamic) comes from the rules.
func (c *critCtx) artifactHit(h critHit, r *CallRule, args *sitter.Node, idx int) critHit {
	h.Rule, h.Note = r.Name, r.Note
	arg := c.pathArg(args, idx)
	if arg == nil {
		h.Class = "dynamic"
		return h
	}
	return c.artifactPath(h, r, arg)
}

// artifactPath classifies the node that names the file (an argument, or the object of path.read_bytes()).
func (c *critCtx) artifactPath(h critHit, r *CallRule, arg *sitter.Node) critHit {
	h.Rule, h.Note = r.Name, r.Note
	h.Path = c.p.text(arg)
	if arg.Type() == "identifier" { // show the value the name holds: MODEL_PATH → BASE_DIR / "model.joblib"
		if defs := c.defsAt(h.Path, arg.StartByte()); len(defs) > 0 {
			h.Path += " → " + c.p.text(defs[0])
		}
	}
	h.Path = redact(trimTo(strings.Join(strings.Fields(h.Path), " "), 90))
	expanded := c.expand(arg, 3, map[string]bool{})
	h.Class = c.cr.Artifact.classOf(r.Name, expanded)
	for _, m := range stringLit.FindAllStringSubmatch(expanded, -1) {
		if hasExt.MatchString(m[1]) && !urlLiteral.MatchString(m[1]) {
			h.Lits = append(h.Lits, m[1])
		}
	}
	return h
}

// pathArg is the argument that names the file: the keyword that does (path=, model_file=), or the
// positional argument at idx.
func (c *critCtx) pathArg(args *sitter.Node, idx int) *sitter.Node {
	if args == nil {
		return nil
	}
	var positional *sitter.Node
	pos := 0
	for _, a := range namedChildren(args) {
		switch a.Type() {
		case "comment":
		case "keyword_argument":
			if name := c.p.text(a.ChildByFieldName("name")); c.cr.Artifact.kw[name] {
				return a.ChildByFieldName("value")
			}
		default:
			if pos == idx {
				positional = a
			}
			pos++
		}
	}
	return positional
}

// expand is the text of a node plus, for each name in it that the file assigns, the text of its
// value (up to depth steps): a path held in MODEL_PATH is read as the value it was given.
func (c *critCtx) expand(n *sitter.Node, depth int, seen map[string]bool) string {
	var b strings.Builder
	b.WriteString(c.p.text(n))
	if depth == 0 {
		return b.String()
	}
	preorder(n, func(x *sitter.Node) bool {
		if x.Type() != "identifier" || isAttrName(x) {
			return true
		}
		name := c.p.text(x)
		if seen[name] {
			return true
		}
		defs := c.defsAt(name, x.StartByte())
		if len(defs) == 0 {
			return true
		}
		seen[name] = true
		for _, d := range defs {
			b.WriteByte(' ')
			b.WriteString(c.expand(d, depth-1, seen))
		}
		return true
	})
	if b.Len() > 2000 {
		return b.String()[:2000]
	}
	return b.String()
}

// argCount is the number of arguments of a call, not counting comments.
func argCount(args *sitter.Node) int {
	if args == nil {
		return 0
	}
	n := 0
	for _, a := range namedChildren(args) {
		if a.Type() != "comment" {
			n++
		}
	}
	return n
}

// stripArgs empties the parentheses of a callee: StandardScaler(with_mean=False).fit → StandardScaler().fit.
func stripArgs(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '(':
			if depth == 0 {
				b.WriteString("()")
			}
			depth++
		case r == ')':
			depth = max(0, depth-1)
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---- R4: entry points ----

// entryPoints finds where the code starts to serve or run.
func (c *critCtx) entryPoints() []entryPoint {
	var out []entryPoint
	seen := map[uint32]bool{}
	byTarget := map[uint32]int{} // a function reached by two ways (route and name) is one entry point: the best kind stays
	add := func(at *sitter.Node, target *sitter.Node, name, kind, detail string) {
		if seen[at.StartByte()] {
			return
		}
		seen[at.StartByte()] = true
		e := entryPoint{Name: name, Kind: kind, Detail: detail, Line: int(at.StartPoint().Row) + 1}
		if target != nil {
			e.Func = isFuncNode(target)
			if i, dup := byTarget[target.StartByte()]; dup {
				if entryRank[kind] < entryRank[out[i].Kind] {
					out[i] = e
				}
				return
			}
			byTarget[target.StartByte()] = len(out)
		}
		out = append(out, e)
	}
	ep := &c.cr.EntryPoint

	preorder(c.p.root, func(n *sitter.Node) bool {
		switch n.Type() {
		case "decorated_definition": // @app.post("/predict") def predict(...)
			def := n.ChildByFieldName("definition")
			for _, d := range namedChildren(n) {
				if d.Type() != "decorator" || def == nil {
					continue
				}
				text := strings.Join(strings.Fields(c.p.text(d)), " ")
				switch {
				case ep.route != nil && ep.route.MatchString(text):
					add(def, def, c.p.text(def.ChildByFieldName("name")), entryRoute, trimTo(text, 60))
				case ep.cli != nil && ep.cli.MatchString(text):
					add(def, def, c.p.text(def.ChildByFieldName("name")), entryCLI, trimTo(text, 60))
				}
			}
		case "if_statement": // if __name__ == "__main__":
			if cond := n.ChildByFieldName("condition"); c.p.isPy() && cond != nil {
				if t := c.p.text(cond); strings.Contains(t, "__name__") && strings.Contains(t, "__main__") {
					c.mainGuard(n, add)
				}
			}
		case "function_definition", "function_declaration", "generator_function_declaration":
			c.namedEntry(n, n, c.p.text(n.ChildByFieldName("name")), add)
		case "variable_declarator":
			if v := n.ChildByFieldName("value"); v != nil && isJSFunc(v) {
				c.namedEntry(n, v, c.p.text(n.ChildByFieldName("name")), add)
			}
		case "assignment_expression": // exports.handler = async (event) => {...}
			if l, r := n.ChildByFieldName("left"), n.ChildByFieldName("right"); l != nil && r != nil && isJSFunc(r) && l.Type() == "member_expression" {
				if obj := c.p.text(l.ChildByFieldName("object")); obj == "exports" || obj == "module.exports" {
					c.namedEntry(n, r, c.p.text(l.ChildByFieldName("property")), add)
				}
			}
		case "call", "call_expression":
			c.callEntry(n, add)
		}
		return true
	})
	return out
}

type addEntry = func(at, target *sitter.Node, name, kind, detail string)

// namedEntry registers a top-level function whose name says it is the handler (lambda_handler,
// main, predict...). A function nested in another one is not an entry point.
func (c *critCtx) namedEntry(at, fn *sitter.Node, name string, add addEntry) {
	ep := &c.cr.EntryPoint
	if name == "" || ep.handlers == nil || !ep.handlers.MatchString(name) || !c.isTopLevel(at) {
		return
	}
	kind := entryNamed
	if ep.cloud != nil && ep.cloud.MatchString(name) {
		kind = entryHandler
	}
	add(at, fn, name, kind, "")
}

// isTopLevel reports whether the node sits at module level (or directly under an export).
func (c *critCtx) isTopLevel(n *sitter.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.Type() {
		case "module", "program":
			return true
		case "export_statement", "lexical_declaration", "variable_declaration", "expression_statement", "decorated_definition":
		default:
			return false
		}
	}
	return false
}

// mainGuard registers the `if __name__ == "__main__"` block. When it only calls one local function
// (main()), that function is the entry point and the block is its dispatcher.
func (c *critCtx) mainGuard(n *sitter.Node, add addEntry) {
	block := n.ChildByFieldName("consequence")
	if block == nil {
		return
	}
	var called []string
	statements := 0
	for _, s := range namedChildren(block) {
		if s.Type() != "comment" {
			statements++
		}
	}
	preorder(block, func(x *sitter.Node) bool {
		if x.Type() == "call" {
			if fn := x.ChildByFieldName("function"); fn != nil && fn.Type() == "identifier" && c.funcs[c.p.text(fn)] != nil {
				called = append(called, c.p.text(fn))
			}
		}
		return true
	})
	if len(called) == 1 && statements <= 2 {
		add(n, c.funcs[called[0]], called[0]+" (called from __main__)", entryMain, "")
		return
	}
	add(n, block, "__main__ block", entryMain, "")
}

// callEntry registers server starts (uvicorn.run, app.listen) and, in JS, the routes declared with a
// call: app.post("/predict", handler).
func (c *critCtx) callEntry(n *sitter.Node, add addEntry) {
	ep := &c.cr.EntryPoint
	fn := calleeOf(n)
	if fn == nil {
		return
	}
	raw := c.calleeText(fn)
	names := c.namesOf(raw, n.StartByte())
	if argNode := n.ChildByFieldName("arguments"); !c.p.isPy() && argNode != nil && ep.routeCall != nil && ep.routeCall.MatchString(raw) {
		args := namedChildren(argNode)
		if len(args) >= 2 && c.p.isRouteLiteral(args[0]) {
			var target *sitter.Node
			switch last := args[len(args)-1]; {
			case isJSFunc(last):
				target = last
			case last.Type() == "identifier":
				target = c.funcs[c.p.text(last)]
			}
			method := strings.ToUpper(raw[strings.LastIndexByte(raw, '.')+1:])
			add(n, target, method+" "+unquote(c.p.text(args[0])), entryRoute, "")
			return
		}
	}
	if ep.server != nil {
		for _, name := range names {
			if ep.server.MatchString(name) {
				add(n, nil, raw, entryServer, "")
				return
			}
		}
	}
}

func trimTo(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
