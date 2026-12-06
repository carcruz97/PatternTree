package main

// Stack: which tools of the table (rules/stack.json) the project shows, and where. This only detects:
// it says that a tool is present and where its evidence is, not whether the tool does a job in the
// product. The evidence comes from what the scan already has: the imports of each code file, the
// URLs the extractor found (with the status the HTTP check gave them) and the names of the files.

import (
	"bufio"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Kinds of evidence.
const (
	evImport = "import"
	evURL    = "url"
	evFile   = "file"
	evText   = "text"
)

// stackEvidence is one place where a tool shows up. Origin says what kind of file it is in: "code"
// (the tool is used there), "docs" (it is only mentioned: .md, .txt, .rst) or "config" (any other file).
type stackEvidence struct {
	Kind   string `json:"kind"`
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Detail string `json:"detail"`          // the module, the URL (redacted) or the file name
	State  string `json:"state,omitempty"` // import: used or unused; URL: the HTTP status
	Origin string `json:"origin"`
	// Outside marks a mention in a README or text file that sits outside the Actor folder: it is listed
	// but it does not count for the endpoint check.
	Outside bool `json:"outside,omitempty"`
}

// stackFound is a tool of the table with its evidence.
type stackFound struct {
	Name     string          `json:"name"`
	Category string          `json:"category"`
	Role     string          `json:"role,omitempty"`
	Evidence []stackEvidence `json:"evidence"`
}

// originOf says what kind of file a path is.
func originOf(path string) string {
	switch ext := extOf(path); {
	case importLangOf(ext) != "":
		return "code"
	case ext == ".md" || ext == ".txt" || ext == ".rst":
		return "docs"
	}
	return "config"
}

// importMatches reports whether an imported module is the one a rule names, or a part of it.
func importMatches(module, rule string) bool {
	return module == rule || strings.HasPrefix(module, rule+".") || strings.HasPrefix(module, rule+"/")
}

// stack returns the tools the project shows, by category and name. A project with no stack rules has none.
func (p *project) stack() []stackFound {
	if p.cfg.Stack == nil {
		return nil
	}
	if !p.stackDone {
		p.stackCache, p.stackDone = p.findStack(), true
	}
	return p.stackCache
}

// unitReports are the files the report judges: the same unit as the criteria (see unit_scope.go). With an Actor
// folder, code outside it (a dashboard, a test script) does not show a role, unless an Actor imports it;
// the other files (actor.json, vercel.json, README) count when they sit inside an Actor folder.
// Without an Actor folder every file counts.
func (p *project) unitReports() []fileReport {
	var code []fileReport
	for _, r := range p.reports {
		if r.crit != nil {
			code = append(code, r)
		}
	}
	roots := p.actorRoots(code)
	if len(roots) == 0 {
		return p.reports
	}
	kept, _ := p.unitFiles(code)
	keep := map[string]bool{}
	for _, r := range kept {
		keep[r.path] = true
	}
	var out []fileReport
	for _, r := range p.reports {
		if r.crit != nil {
			if keep[r.path] {
				out = append(out, r)
			}
		} else if inside(r.path, roots) {
			out = append(out, r)
		}
	}
	return out
}

func (p *project) findStack() []stackFound {
	var out []stackFound
	unit := map[string]bool{}
	for _, r := range p.unitReports() {
		unit[r.path] = true
	}
	for i := range p.cfg.Stack.Tools {
		t := &p.cfg.Stack.Tools[i]
		var ev []stackEvidence
		for _, r := range p.reports {
			name := p.name(r.path)
			origin := originOf(r.path)
			inside := unit[r.path]
			if !inside && origin != "docs" {
				continue // a README outside the Actor still shows the stack; other files do not
			}
			start := len(ev)
			var imp []stackEvidence
			if inside {
				imp = importEvidence(t, r, name, origin)
				ev = append(ev, imp...)
			}
			if t.urlRe != nil {
				for _, f := range urlFindings(r) {
					if t.urlRe.MatchString(f.Value) {
						ev = append(ev, stackEvidence{Kind: evURL, File: name, Line: f.Line, Detail: redact(f.Value), State: p.statusOf(f), Origin: origin})
					}
				}
			}
			if t.textRe != nil && (origin != "code" || len(imp) == 0) {
				ev = append(ev, textEvidence(t, r.path, name, origin)...)
			}
			if inside && t.files[strings.ToLower(filepath.Base(r.path))] {
				ev = append(ev, stackEvidence{Kind: evFile, File: name, Detail: filepath.Base(r.path), Origin: origin})
			}
			if !inside {
				for j := start; j < len(ev); j++ {
					ev[j].Outside = true
				}
			}
		}
		if len(ev) == 0 {
			continue
		}
		slices.SortStableFunc(ev, func(a, b stackEvidence) int {
			return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind))
		})
		out = append(out, stackFound{Name: t.Name, Category: t.Category, Role: t.Role, Evidence: ev})
	}
	slices.SortStableFunc(out, func(a, b stackFound) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// importEvidence lists the imports of a file that belong to a tool. Several names imported on one line
// from the same module count once, as used if any of them is used.
func importEvidence(t *StackTool, r fileReport, name, origin string) []stackEvidence {
	var ev []stackEvidence
	type spot struct {
		line int
		rule string
	}
	at := map[spot]int{} // line and rule -> position in ev
	rank := map[string]int{"unused": 0, "unverifiable": 1, "used": 2}
	for _, d := range r.deps {
		for _, rule := range t.Imports {
			if !importMatches(d.module, rule) {
				continue
			}
			k := spot{d.atLine, rule}
			i, seen := at[k]
			if !seen {
				i = len(ev)
				at[k] = i
				ev = append(ev, stackEvidence{Kind: evImport, File: name, Line: d.atLine, Detail: rule, State: d.state(), Origin: origin})
			} else if rank[d.state()] > rank[ev[i].State] {
				ev[i].State = d.state()
			}
			break
		}
	}
	return ev
}

// textExts are the files whose lines the "text" rules read, besides Dockerfile and Makefile.
var textExts = map[string]bool{".md": true, ".txt": true, ".rst": true, ".sh": true, ".yml": true, ".yaml": true, ".toml": true}

// maxTextBytes is the largest file the "text" rules read.
const maxTextBytes = 1 << 20

// textEvidence lists the lines that match a tool's text rule: the Apify CLI in a Dockerfile, a README or
// a script, or the name of a tool (AppSheet, Looker Studio, Streamlit...) in a README or in the code.
func textEvidence(t *StackTool, path, name, origin string) []stackEvidence {
	base := strings.ToLower(filepath.Base(path))
	// Code is read too, but only for tools with no role in the endpoint check, and only when the file
	// does not already import them: a mention in a comment or a string ("uploaded to Streamlit Cloud").
	code := importLangOf(extOf(path)) != ""
	if !textExts[extOf(path)] && base != "dockerfile" && base != "makefile" && !(code && t.Role == "") {
		return nil
	}
	if info, err := os.Stat(path); err != nil || info.Size() > maxTextBytes {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var ev []stackEvidence
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxTextBytes)
	for line := 1; sc.Scan(); line++ {
		if m := t.textRe.FindString(sc.Text()); m != "" {
			ev = append(ev, stackEvidence{Kind: evText, File: name, Line: line, Detail: strings.ToLower(m), Origin: origin})
		}
	}
	return ev
}

// stackCheck is the result of the exclusive check: a project shows exactly one role.
type stackCheck struct {
	Status  string              `json:"status"` // PASS or FAIL
	Summary string              `json:"summary"`
	Roles   map[string][]string `json:"roles"` // role -> tools that show it
}

// check judges the roles. A tool shows its role by an import, a file or a line of text; a URL only
// mentions it, so it does not count. PASS: one role. FAIL: two or more, or none.
// It returns nil when the rules define no exclusive roles or the project has no executable code.
func (p *project) stackCheck() *stackCheck {
	if p.cfg.Stack == nil || len(p.cfg.Stack.Exclusive) == 0 || len(p.codeFiles()) == 0 {
		return nil
	}
	exclusive := map[string]bool{}
	for _, role := range p.cfg.Stack.Exclusive {
		exclusive[role] = true
	}
	roles := map[string][]string{}
	for _, t := range p.stack() {
		if !exclusive[t.Role] {
			continue
		}
		if slices.ContainsFunc(t.Evidence, func(e stackEvidence) bool { return e.Kind != evURL && !e.Outside }) {
			roles[t.Role] = append(roles[t.Role], t.Name)
		}
	}
	var present []string
	for _, role := range p.cfg.Stack.Exclusive {
		if len(roles[role]) > 0 {
			present = append(present, role+" ("+strings.Join(roles[role], ", ")+")")
		}
	}
	switch len(present) {
	case 0:
		var known []string
		for _, t := range p.cfg.Stack.Tools {
			if exclusive[t.Role] {
				known = append(known, t.Name)
			}
		}
		return &stackCheck{stFail, "no endpoint tool detected (" + strings.Join(known, ", ") + ")", roles}
	case 1:
		return &stackCheck{stPass, present[0], roles}
	}
	return &stackCheck{stFail, strings.Join(present, " and ") + " at the same time", roles}
}

// endpointTools are the tools of the own-endpoint role the project shows (FastAPI, Express).
func (p *project) endpointTools() []string {
	if ep := p.stackCheck(); ep != nil {
		return ep.Roles["own-endpoint"]
	}
	return nil
}

// unitPathSet is the set of paths in the unit, or nil when the whole project is the unit.
func (p *project) unitPathSet() map[string]bool {
	rs := p.unitReports()
	if len(rs) == len(p.reports) {
		return nil
	}
	set := make(map[string]bool, len(rs))
	for _, r := range rs {
		set[r.path] = true
	}
	return set
}

// outsideUnit reports whether a file is outside the Actor: a dashboard, an ETL or a test script that no
// Actor imports. The report lists it but does not judge it: only the Actor must be free of hardcoded
// data and of intermediate files.
func (p *project) outsideUnit(path string) bool {
	return p.unit != nil && !p.unit[path]
}
