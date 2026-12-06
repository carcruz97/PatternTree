package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// gradeItem is one of the eight criteria C1–C8 with its status, its cost and the reason.
type gradeItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Half   int    `json:"half"` // cost in halves of a point: 0, 1 (half a point) or 2 (one point)
	Why    string `json:"why"`
}

// gradeReport is the grade of the unit: the cost per criterion, the grade on the scale and the
// points lost (the scale minus the grade).
type gradeReport struct {
	Items  []gradeItem `json:"items"`
	Lost   int         `json:"lost"`
	Grade  int         `json:"grade"`
	Scale  int         `json:"scale"`
	Capped bool        `json:"capped,omitempty"` // C1 in FAIL lowered the grade to the cap
}

// grade maps what the tool measures to the criteria C1–C8 of the course:
//
//	C1 the entry point only orchestrates  ← R4
//	C2 data through the SDK               ← R1, plus fixed data and intermediate files inside the Actor
//	C3 no nested loops                    ← functions with two loop levels or more (tests left out)
//	C4 no training inside the unit        ← R2
//	C5 verifiable artifact                ← R3.1–R3.5 (R3.6, the match with the training, is out of reach)
//	C6 no exposed secrets                 ← URLs whose token or webhook id had to be hidden
//	C7 tests on real code                 ← tests that import a module of the project
//	C8 no over-engineering                ← dead code, stateless one-method classes, deep inheritance
//
// The fixed-data cut of C2 needs a judgment of the data that the tool does not make: only the cut
// of C1 is applied.
func (p *project) grade(rep *critReport, unit []fileReport) *gradeReport {
	rules := p.cfg.Criteria.Grade
	status := func(id string) string {
		for _, v := range rep.Criteria {
			if v.ID == id {
				return v.Status
			}
		}
		return stNA
	}
	var r3 []string
	for _, v := range rep.Criteria {
		if v.ID == "R3" {
			for _, s := range v.Subs {
				if s.ID != "R3.6" {
					r3 = append(r3, s.Status)
				}
			}
		}
	}
	c2fixed, c2why := p.judgeFixedData(status("R1"))
	c3, why3 := p.judgeNested(unit)
	c6, why6 := p.judgeSecrets()
	c7, why7 := p.judgeTests()
	c8, why8 := p.judgeOverEngineering(unit)
	items := []gradeItem{
		{"C1", rules.titleOf("C1"), status("R4"), 0, "R4: " + status("R4")},
		{"C2", rules.titleOf("C2"), worst(status("R1"), c2fixed), 0, c2why},
		{"C3", rules.titleOf("C3"), c3, 0, why3},
		{"C4", rules.titleOf("C4"), status("R2"), 0, "R2: " + status("R2")},
		{"C5", rules.titleOf("C5"), worst(r3...), 0, "R3.1–R3.5: " + worst(r3...)},
		{"C6", rules.titleOf("C6"), c6, 0, why6},
		{"C7", rules.titleOf("C7"), c7, 0, why7},
		{"C8", rules.titleOf("C8"), c8, 0, why8},
	}
	total := 0
	for i := range items {
		items[i].Half = halvesOf(items[i].Status)
		total += items[i].Half
	}
	grade, capped := rules.gradeFor(total, items[0].Status == stFail)
	return &gradeReport{Items: items, Lost: rules.Scale - grade, Grade: grade, Scale: rules.Scale, Capped: capped}
}

// fixedHit is a piece of fixed data or an intermediate file found inside the Actor.
type fixedHit struct {
	file string
	line int
	kind string // "fixed data" or "intermediate file"
	text string
}

// inMemory tells a finding that does not touch a file: df.to_csv(index=False) returns text, and
// pd.read_csv(io.BytesIO(x)) reads a buffer. They are not hardcoded data nor intermediate files, so they
// take no points in LEVELS, and they are not listed.
func inMemory(f Finding) bool {
	if f.Ex == nil {
		return false
	}
	switch f.Ex.Category {
	case "local", "url", "sql":
		return strings.Contains(f.Context, "BytesIO(") || strings.Contains(f.Context, "StringIO(")
	case "write":
		return !writesToFile(f.Ex.Name, f.Context) || writesToBuffer(f)
	}
	return false
}

// bufferWriter finds the sink of a writer or a dump: csv.writer(buf), csv.DictWriter(buf, ...) or
// json.dump(obj, buf). A name that the same file builds with io.StringIO( or io.BytesIO( is a buffer in
// memory, not a file.
var bufferWriter = regexp.MustCompile(`(?:csv\.(?:writer|DictWriter)\(\s*|(?:json|pickle|joblib)\.dump\([^,()]+,\s*)([A-Za-z_]\w*)\s*[,)]`)

// writesToBuffer tells a write whose destination is a variable that holds a StringIO or a BytesIO.
func writesToBuffer(f Finding) bool {
	m := bufferWriter.FindStringSubmatch(f.Context)
	if m == nil || f.Cell > 0 {
		return false
	}
	b, err := os.ReadFile(f.File)
	if err != nil {
		return false
	}
	assign := regexp.MustCompile(`\b` + regexp.QuoteMeta(m[1]) + `\s*(?::[^=]+)?=\s*(?:io\.)?(?:StringIO|BytesIO)\(`)
	return assign.Match(b)
}

// sdkClient tells a call made through the SDK of the Actor (Actor.apify_client.dataset(...), Actor.call):
// it is the platform channel that the criteria ask for, not data written in the code.
func sdkClient(f Finding) bool {
	if f.Ex == nil || f.Ex.Category != "client" || f.Cell > 0 {
		return false
	}
	b, err := os.ReadFile(f.File)
	if err != nil {
		return false
	}
	lines := strings.Split(string(b), "\n")
	return f.Line >= 1 && f.Line <= len(lines) && strings.Contains(lines[f.Line-1], "Actor.")
}

// notData joins what is not hardcoded data nor an intermediate file: it takes no points in LEVELS and
// it is not counted in the summary.
func notData(f Finding) bool { return inMemory(f) || sdkClient(f) }

// fixedDataHits are the fixed data and the intermediate files of the Actor: reads of local files, URLs
// and SQL written in the code, and writes to a file. Tests, scripts and notebooks are left out (they are
// not the Actor that runs), and so are the reads and writes in memory (io.BytesIO, to_csv() without a path).
func (p *project) fixedDataHits() []fixedHit {
	var hits []fixedHit
	loading := p.modelFunctions()
	for _, sc := range p.scores {
		name := p.name(sc.File)
		if isClientScript(name) {
			continue
		}
		for _, f := range sc.Findings {
			switch f.Ex.Category {
			case "local", "url", "sql":
				if strings.Contains(f.Context, "BytesIO(") || strings.Contains(f.Context, "StringIO(") {
					continue
				}
				if inModelLoad(loading[name], f.Line) && !dataFileLit.MatchString(f.Context) {
					continue // the model and its catalog, shipped in the Actor, are not data
				}
				hits = append(hits, fixedHit{name, f.Line, "fixed data", f.Ex.Name})
			case "write":
				if writesToFile(f.Ex.Name, f.Context) {
					hits = append(hits, fixedHit{name, f.Line, "intermediate file", f.Ex.Name})
				}
			}
		}
	}
	for _, r := range p.codeFiles() {
		name := p.name(r.path)
		if isClientScript(name) || isTestPath(r.path) {
			continue
		}
		for _, t := range r.crit.tables {
			hits = append(hits, fixedHit{name, t.Line, "fixed table", t.Name})
		}
	}
	return hits
}

// dataFileLit is a string that names a data file (csv, excel, parquet, txt): a read of one is data.
var dataFileLit = regexp.MustCompile(`(?i)["'][^"']*\.(?:csv|tsv|xlsx?|parquet|feather|txt)["']`)

// modelFunctions are, per file, the line ranges of the functions that load the model (a load, or the
// read of the bytes an Unpickler loads): what such a function reads from the Actor folder is the model.
func (p *project) modelFunctions() map[string][][2]int {
	out := map[string][][2]int{}
	for _, r := range p.reports {
		if r.crit == nil {
			continue
		}
		name := p.name(r.path)
		for _, h := range append(append([]critHit{}, r.crit.loads...), r.crit.byteReads...) {
			if h.FuncTo > 0 {
				out[name] = append(out[name], [2]int{h.FuncFrom, h.FuncTo})
			}
		}
	}
	return out
}

func inModelLoad(spans [][2]int, line int) bool {
	for _, s := range spans {
		if line >= s[0] && line <= s[1] {
			return true
		}
	}
	return false
}

// writesToFile tells a write to a file from one that returns text: df.to_csv(index=False) gives a string,
// df.to_csv(path, ...) writes a file. The first argument decides; a keyword argument means no path.
func writesToFile(extractor, context string) bool {
	switch extractor {
	case "py-to-csv", "py-to-excel", "py-to-html", "py-to-other":
		call := context
		if i := strings.LastIndex(call, "to_"); i >= 0 {
			call = call[i:]
		}
		open := strings.Index(call, "(")
		if open < 0 {
			return true
		}
		arg := call[open+1:]
		if end := strings.IndexAny(arg, ",)"); end >= 0 {
			arg = arg[:end]
		}
		arg = strings.TrimSpace(arg)
		return arg != "" && !strings.Contains(arg, "=")
	}
	return true
}

// judgeFixedData is the second half of C2: the Actor must not carry fixed data or write intermediate
// files. The tool cannot tell a real file from a path that points to a buffer, so a hit is a MANUAL
// (a person decides), never a FAIL.
func (p *project) judgeFixedData(r1 string) (string, string) {
	hits := p.fixedDataHits()
	if len(hits) == 0 {
		return stPass, "R1: " + r1 + " · no fixed data or intermediate files"
	}
	h := hits[0]
	return stManual, fmt.Sprintf("R1: %s · %s of fixed data or intermediate files (first: %s:%d %s)", r1, plural(len(hits), "finding"), h.file, h.line, h.kind)
}

// judgeNested is C3: FAIL when a function of the unit (not a test) has two loop levels or more.
func (p *project) judgeNested(unit []fileReport) (string, string) {
	total, bad := 0, 0
	first := ""
	for _, r := range unit {
		if isTestPath(r.path) {
			continue
		}
		for _, s := range functionsOf(r.symbols) {
			total++
			if s.loops >= 2 {
				bad++
				if first == "" {
					first = fmt.Sprintf("%s:%d %s", p.name(r.path), s.line, s.name)
				}
			}
		}
	}
	switch {
	case bad > 0:
		return stFail, fmt.Sprintf("%s with nested loops · first: %s", plural(bad, "function"), first)
	case total == 0:
		return stNA, "no functions"
	}
	return stPass, fmt.Sprintf("0 of %d functions with nested loops", total)
}

// judgeSecrets is C6: a URL where the report had to hide the value of a token or the id of a webhook
// is a MANUAL (it may be a real secret); a placeholder such as $TOKEN or <TU_TOKEN> stays visible and passes.
func (p *project) judgeSecrets() (string, string) {
	n := 0
	first := ""
	for _, r := range p.reports {
		for _, f := range urlFindings(r) {
			if redact(f.Value) != f.Value {
				n++
				if first == "" {
					first = fmt.Sprintf("%s:%d", p.name(r.path), f.Line)
				}
			}
		}
	}
	if n > 0 {
		return stManual, fmt.Sprintf("%s with a hidden token or webhook id (first: %s): confirm it is a placeholder", plural(n, "URL"), first)
	}
	return stPass, "no URL hides a token or webhook id"
}

// judgeTests is C7: PASS when a test file imports a module of the project, MANUAL when there are
// tests that import none (only mocks), NA when there are no tests.
func (p *project) judgeTests() (string, string) {
	local := p.localNames()
	tests, real := 0, 0
	for _, r := range p.reports {
		if r.crit == nil || !isTestPath(r.path) {
			continue
		}
		tests++
		if p.importsLocal(r, local) {
			real++
		}
	}
	switch {
	case tests == 0:
		return stNA, "no tests"
	case real == 0:
		return stManual, fmt.Sprintf("%s, none imports a module of the project", plural(tests, "test file"))
	}
	return stPass, fmt.Sprintf("%d of %s import a module of the project", real, plural(tests, "test file"))
}

// gradeText is the GRADE section of the report.
func (p *project) gradeText() string {
	rep := p.criteria()
	if rep == nil || rep.Grade == nil {
		return ""
	}
	g := rep.Grade
	var b strings.Builder
	capped := ""
	if g.Capped {
		capped = " (capped: C1 in FAIL)"
	}
	fmt.Fprintf(&b, "  Grade %d of %d (%d = highest software quality, 0 = lowest) · %s lost%s\n", g.Grade, g.Scale, g.Scale, plural(g.Lost, "point"), capped)
	for _, it := range g.Items {
		fmt.Fprintf(&b, "    %s %s %-6s %-3s %s — %s\n", it.ID, glyphs[it.Status], it.Status, costText(it.Half), it.Title, it.Why)
	}
	return strings.TrimRight(b.String(), "\n")
}
