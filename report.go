package main

// Report: the text the program prints, in the reference layout: summary, attention items, data levels,
// file index, detail of each file, data flows, structure tree and legend. Everything is computed from
// the analysis of the whole project, so it is only written once every file has been inspected.

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"patterntree/detector"
)

// stats are the counts of the JSON files, for the summary.
type stats struct {
	jsonFiles, jsonInvalid, jsonKeys int
}

// project is everything the report is made from.
type project struct {
	root     string
	cfg      *Config
	reports  []fileReport // sorted by path
	idx      *detector.Index
	tree     *node
	env      *devEnv
	statuses map[string]string // verification status by Finding.Key()
	scores   []*FileScore      // hardcoded-data levels, worst first
	byFile   map[string]*FileScore
	unit     map[string]bool // paths the report judges (the Actor folder); nil when the whole project is the unit
	showCode bool            // details report (-details): show the selected code portions

	critCache *critReport // the verdicts of R1–R4, judged once
	outside   []string    // code files outside the Actor folder, not read by the criteria

	stackCache []stackFound // the stack, found once
	stackDone  bool
}

const legend = `  Complexity: 🟢 O(1) constant · O(n) linear · 🟠 O(n²) nested loop · 🔴 O(n³) or deeper
  Severity: CRITICAL O(n³) or deeper · Defect O(n²), syntax errors, invalid JSON, heavily hardcoded
            · Risk ambiguous names, unused imports, moderately hardcoded
            · Suggestion unverifiable imports, lightly hardcoded · URL: a URL that did not check as online
  URL status: invalid URL · needs permission · no response · offline · online · rate limited (429) · redirects · server error · timed out · unknown
  Levels: a file's data score is negative for values written into the code (hardcoded) and goes up with
          the files and reads it uses; the levels come from the rules (scoring.labels)
  Data flow: writes and reads of files named in the code; a handoff is a file one step writes and another reads
  Criteria: R1 data through the platform channel · R2 no training · R3 existing, loadable artifact · R4 entry point
            that only orchestrates. Each sub-requirement ends in PASS, FAIL, MANUAL or NA (INDICIO is a clue that
            changes nothing); a criterion takes the worst of its sub-requirements. R1 and R3 are critical: one in
            FAIL makes the verdict FAIL. The thresholds come from the rules (criteria.entryPoint.thresholds)
  Grade: C1–C8 (C1 entry point ← R4 · C2 SDK, no fixed data or intermediate files ← R1 + Actor files · C3 nested loops · C4 no training ← R2 · C5 artifact ← R3.1–R3.5 · C6 secrets
         · C7 tests · C8 over-engineering: dead code, one-method classes without state, deep inheritance). Each costs PASS/NA 0 points, MANUAL half a point, FAIL one. The grade is 8 minus the cost rounded up, from 8 (highest software
         quality, no point lost) to 0 (lowest); C1 in FAIL caps it. The scale and the cap come from the rules (criteria.grade)
  Stack: tools detected by import, URL, file name or text (the name in a README or in a comment of the code, e.g. AppSheet,
         Streamlit, Looker Studio), grouped by category. It only says where each one shows up
         (code: used there · docs: only mentioned · config: a file); it does not judge what the tool does.
         The endpoint check passes with one role (an endpoint of its own, or the platform) and fails (critical) with both or none`

// name is the path shown in the report: relative to the analyzed folder.
func (p *project) name(path string) string { return displayPath(p.root, path) }

// statusOf is the verification status of a URL finding ("unverified" when none applies).
func (p *project) statusOf(f Finding) string {
	if s, ok := p.statuses[f.Key()]; ok {
		return s
	}
	return unverified
}

// shortLabel is the language of a file, as the report names it: the name of its extension (from
// extensions, without the icon), or the extension, or the base name when there is none (Dockerfile).
func shortLabel(path string) string {
	ext := extOf(path)
	if label := extensions[ext].label; label != "" {
		_, name, _ := strings.Cut(label, " ")
		return name
	}
	if ext == "" {
		return filepath.Base(path)
	}
	return strings.TrimPrefix(ext, ".")
}

// isEmpty reports whether the file has no content.
func isEmpty(r fileReport) bool { return r.kind == "📭 Empty" }

// isShown reports whether the file has its own block in the detail: an interesting type, a finding, or a read error.
func isShown(r fileReport) bool {
	return !isEmpty(r) && (isInteresting(r.path) || len(r.findings) > 0 || r.err != nil)
}

// isURL reports whether a finding is a URL to verify (scored findings carry points).
func isURL(f Finding) bool { return f.Ex.Points == 0 }

// urlFindings returns the URLs of a file, in order of appearance.
func urlFindings(r fileReport) []Finding {
	var out []Finding
	for _, f := range r.findings {
		if isURL(f) {
			out = append(out, f)
		}
	}
	return out
}

// maxLoops is the largest complexity among the symbols, -1 when there are none.
func maxLoops(syms []symbol) int {
	worst := -1
	for _, s := range syms {
		worst = max(worst, s.loops)
	}
	return worst
}

// rangesText writes sorted line numbers as ranges: 7, 10–11, 13.
func rangesText(nums []int) string {
	parts := []string{}
	for i := 0; i < len(nums); {
		j := i
		for j+1 < len(nums) && nums[j+1] == nums[j]+1 {
			j++
		}
		if i == j {
			parts = append(parts, fmt.Sprint(nums[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d–%d", nums[i], nums[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// keysByCount returns the keys of m, most frequent first, ties broken by name.
func keysByCount(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

// countsText writes "N key" for each key, most frequent first.
func countsText(m map[string]int) string {
	parts := []string{}
	for _, k := range keysByCount(m) {
		parts = append(parts, fmt.Sprintf("%d %s", m[k], k))
	}
	return strings.Join(parts, " · ")
}

// listNote shows names in parentheses, or nothing when there are none.
func listNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "(" + strings.Join(names, ", ") + ")"
}

// row is one line of the summary: a dotted label, the value, and an optional note.
func row(label, value, note string) string {
	dots := strings.Repeat(".", max(2, 20-len(label)-1))
	line := fmt.Sprintf("  %s %s %s", label, dots, value)
	if note != "" {
		line += "   " + note
	}
	return line
}

// rule is a heading followed by a line of fill characters up to the report width.
func rule(head, fill string) string {
	return head + strings.Repeat(fill, max(3, 66-len([]rune(head))))
}

// section is the title of a report section.
func section(title string) string { return rule("══ "+title+" ", "═") }

// fileRule is the heading of a file's block in the detail.
func fileRule(name string) string { return rule("── "+name+" ", "─") }

// repeatedName is a class or function name that is defined more than once in the project.
type repeatedName struct {
	kind, name string   // "class" or "function"
	locs       []string // file:line of each definition, so duplicates in different files stay distinct
}

// repeatedNames lists the names defined more than once, each one once, by kind and name.
// A name that is both a class and a function is listed as a class.
func (p *project) repeatedNames() []repeatedName {
	var out []repeatedName
	for name, defs := range p.idx.Classes {
		if p.idx.DefCount(name) <= 1 {
			continue
		}
		rn := repeatedName{kind: "class", name: name}
		for _, c := range defs {
			if !isClientScript(p.name(c.File)) { // a script or a test runs apart from the Actor
				rn.locs = append(rn.locs, fmt.Sprintf("%s:%d", p.name(c.File), c.Line))
			}
		}
		if len(rn.locs) < 2 {
			continue
		}
		out = append(out, rn)
	}
	for name, fns := range p.idx.Funcs {
		if _, inClasses := p.idx.Classes[name]; inClasses || p.idx.DefCount(name) <= 1 {
			continue
		}
		rn := repeatedName{kind: "function", name: name}
		for _, fn := range fns {
			if !isClientScript(p.name(fn.File)) {
				rn.locs = append(rn.locs, fmt.Sprintf("%s:%d", p.name(fn.File), fn.Line))
			}
		}
		if len(rn.locs) < 2 {
			continue
		}
		out = append(out, rn)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].kind != out[j].kind {
			return out[i].kind < out[j].kind
		}
		return out[i].name < out[j].name
	})
	return out
}

// summary is the first section: counts of files, imports, classes, functions, URLs and levels.
func (p *project) summary() string {
	var st stats
	var (
		analyzed                            int
		labels                              = map[string]int{}
		broken                              = map[string]int{}
		empty, hidden, failed               []string
		imports, used, unused, unverifiable int
		classes, functions, quadratic       int
		urlTotal, partial                   int
		urlStatuses, urlClasses             = map[string]int{}, map[string]int{}
		scoredCats                          = map[string]int{}
	)
	for _, r := range p.reports {
		name := p.name(r.path)
		switch {
		case r.err != nil:
			failed = append(failed, name)
		case isEmpty(r):
			empty = append(empty, name)
		case !isShown(r):
			hidden = append(hidden, name)
		default:
			analyzed++
			lbl := shortLabel(r.path)
			labels[lbl]++
			if r.facts != nil && r.facts.HasError {
				broken[lbl]++
			}
		}
		if r.err == nil && strings.EqualFold(filepath.Ext(r.path), ".json") && (r.schema != nil || r.schemaErr != nil) {
			st.jsonFiles++
			st.jsonKeys += len(r.schema)
			if r.schemaErr != nil {
				st.jsonInvalid++
			}
		}
		u, n, v := countDeps(r.deps)
		used, unused, unverifiable = used+u, unused+n, unverifiable+v
		imports += len(r.deps)
		if r.facts != nil {
			classes += len(r.facts.Classes)
		}
		for _, s := range functionsOf(r.symbols) {
			functions++
			if s.loops >= 2 {
				quadratic++
			}
		}
		for _, f := range r.findings {
			if !isURL(f) {
				if !p.outsideUnit(r.path) && !notData(f) {
					scoredCats[cmp.Or(f.Ex.Category, f.Ex.Name)]++
				}
				continue
			}
			urlTotal++
			urlStatuses[p.statusOf(f)]++
			if f.Class != "" {
				urlClasses[f.Class]++
			}
			if f.Partial {
				partial++
			}
		}
	}

	var repeated []string
	for _, rn := range p.repeatedNames() {
		repeated = append(repeated, rn.kind+" "+rn.name)
	}

	levelCounts := map[string]int{}
	handoffs := 0
	for _, sc := range p.scores {
		levelCounts[sc.Label]++
		for _, f := range sc.Findings {
			if f.Handoff {
				handoffs++
			}
		}
	}

	var b strings.Builder
	w := func(s string) { fmt.Fprintf(&b, "%s\n", s) }

	brokenNote := countsText(labels)
	if len(broken) > 0 {
		var parts []string
		for lbl := range broken {
			parts = append(parts, fmt.Sprintf("%d %s with syntax errors", broken[lbl], lbl))
		}
		sort.Strings(parts)
		brokenNote += "; " + strings.Join(parts, " · ")
	}
	w(row("Files found", fmt.Sprint(len(p.reports)), ""))
	w(row("Analyzed", fmt.Sprint(analyzed), listNote([]string{brokenNote})))
	w(row("Empty", fmt.Sprint(len(empty)), listNote(empty)))
	w(row("Other", fmt.Sprint(len(hidden)), listNote(hidden)))
	if len(failed) > 0 {
		w(row("Errors", fmt.Sprint(len(failed)), listNote(failed)))
	}
	importNote := ""
	var importParts []string
	for _, part := range []struct {
		n    int
		text string
	}{{used, "used"}, {unused, "unused"}, {unverifiable, "unverifiable"}} {
		if part.n > 0 {
			importParts = append(importParts, fmt.Sprintf("%d %s", part.n, part.text))
		}
	}
	if len(importParts) > 0 {
		importNote = listNote([]string{strings.Join(importParts, " · ")})
	}
	w(row("Imports", fmt.Sprint(imports), importNote))
	if st.jsonFiles > 0 {
		w(row("JSON", st.value(), ""))
	}
	classNote := ""
	if len(repeated) > 0 {
		classNote = listNote([]string{"repeated name: " + strings.Join(repeated, ", ")})
	}
	w(row("Classes", fmt.Sprint(classes), classNote))
	w(row("Functions", fmt.Sprint(functions), fmt.Sprintf("(%d with O(n²) or worse)", quadratic)))
	urlNote := ""
	if urlTotal > 0 {
		urlNote = countsText(urlStatuses)
		if partial > 0 {
			urlNote += fmt.Sprintf(" · %d partial", partial)
		}
		urlNote = listNote([]string{urlNote})
	}
	w(row("URLs", fmt.Sprint(urlTotal), urlNote))
	if len(urlClasses) > 0 {
		w(row("URL classes", fmt.Sprint(urlTotal), countsText(urlClasses)))
	}
	levelNote := ""
	if len(levelCounts) > 0 {
		levelNote = listNote([]string{countsText(levelCounts)})
	}
	w(row("Levels", fmt.Sprintf("%d files", len(p.scores)), levelNote))
	scoredTotal := 0
	for _, n := range scoredCats {
		scoredTotal += n
	}
	dataNote := ""
	if scoredTotal > 0 {
		dataNote = listNote([]string{countsText(scoredCats)}) + fmt.Sprintf("   %d handoffs", handoffs)
	}
	w(row("Data", fmt.Sprintf("%d findings", scoredTotal), dataNote))
	if p.cfg.Criteria != nil {
		w(row("Criteria", p.criteriaSummary(), ""))
		if g := p.criteria().Grade; g != nil {
			w(row("Grade", fmt.Sprintf("%d of %d", g.Grade, g.Scale), "("+plural(g.Lost, "point")+" lost)"))
		}
	}
	if p.cfg.Stack != nil {
		w(row("Stack", p.stackSummary(), ""))
	}
	if n := len(p.reports) - len(p.unitReports()); n > 0 {
		w(row("Outside Actor", plural(n, "file"), "(listed in the index, not judged: only the Actor folder and what it imports are)"))
	}
	if len(p.env.dirs) > 0 {
		var skipped []string
		for _, d := range p.env.dirs {
			skipped = append(skipped, d+"/")
		}
		w(row("Dev folders", fmt.Sprintf("%d folders · %d files", len(p.env.dirs), p.env.files),
			"("+strings.Join(skipped, " · ")+" — skipped)"))
	}
	return strings.TrimRight(b.String(), "\n")
}

// attention is one line of the ATTENTION section.
type attention struct {
	rank                       int
	severity, what, where, msg string
}

// severityRank orders the attention items: the most severe first.
var severityRank = map[string]int{"CRITICAL": 0, "Defect": 1, "Risk": 2, "Suggestion": 3, "URL": 4}

// attention lists what needs a look: complexity, syntax, JSON, names, imports, levels and URLs.
func (p *project) attention() []attention {
	var out []attention
	add := func(sev, what, where, msg string) {
		out = append(out, attention{rank: severityRank[sev], severity: sev, what: what, where: where, msg: msg})
	}

	for _, r := range p.reports {
		if r.err != nil || isEmpty(r) || p.outsideUnit(r.path) {
			continue
		}
		name := p.name(r.path)
		if r.facts != nil && r.facts.HasError {
			add("Defect", "syntax", name, "syntax errors: analysis may be incomplete")
		}
		if r.schemaErr != nil {
			add("Defect", "JSON", name, "invalid JSON: "+r.schemaErr.Error())
		}
		for _, s := range functionsOf(r.symbols) {
			if s.loops < 2 || isTestPath(r.path) { // the loops of a test do not count in C3, so they are not an alert
				continue
			}
			sev := "Defect"
			if s.loops >= 3 {
				sev = "CRITICAL"
			}
			add(sev, bigO(s.loops), fmt.Sprintf("%s:%d", name, s.line),
				fmt.Sprintf("%s — %d nested loops", s.name, s.loops))
		}
		var unusedNames, unverifiableNames []string
		for _, d := range r.deps {
			switch d.state() {
			case "unused":
				unusedNames = append(unusedNames, d.module)
			case "unverifiable":
				unverifiableNames = append(unverifiableNames, d.module)
			}
		}
		if len(unusedNames) > 0 {
			add("Risk", "imports", name, "unused: "+strings.Join(unusedNames, ", "))
		}
		if len(unverifiableNames) > 0 {
			add("Suggestion", "imports", name, "unverifiable: "+strings.Join(unverifiableNames, ", "))
		}
		for _, f := range urlFindings(r) {
			status := p.statusOf(f)
			if status == "online" || status == unverified {
				continue
			}
			value := redact(f.Value)
			if f.Partial {
				value += " (partial)"
			}
			add("URL", status, fmt.Sprintf("%s:%d", name, f.Line), value)
		}
	}

	// Ambiguous names: one line per name, listing every definition.
	for _, rn := range p.repeatedNames() {
		add("Risk", "ambiguous", rn.locs[0], fmt.Sprintf("%s %s defined %d times (%s)", rn.kind, rn.name, len(rn.locs), strings.Join(rn.locs, ", ")))
	}

	// Levels: the worst labels of the rules map to Defect, Risk and Suggestion.
	for _, sc := range p.scores {
		if sc.Score >= 0 || isClientScript(p.name(sc.File)) {
			continue // tests, scripts and notebooks run outside the Actor: LEVELS lists them, ATTENTION does not
		}
		sev := ""
		switch sc.Label {
		case "heavily hardcoded":
			sev = "Defect"
		case "moderately hardcoded":
			sev = "Risk"
		case "lightly hardcoded":
			sev = "Suggestion"
		}
		if sev != "" {
			add(sev, "hardcoded", p.name(sc.File), fmt.Sprintf("%s (score %d)", sc.Label, sc.Score))
		}
	}

	out = append(out, p.criteriaAttention()...)
	out = append(out, p.stackAttention()...)

	sort.SliceStable(out, func(i, j int) bool { return out[i].rank < out[j].rank })
	return out
}

func (p *project) attentionText() string {
	items := p.attention()
	if len(items) == 0 {
		return "  (none)"
	}
	var b strings.Builder
	for _, a := range items {
		fmt.Fprintf(&b, "  %-9s %-12s %-24s %s\n", a.severity, a.what, a.where, a.msg)
	}
	return strings.TrimRight(b.String(), "\n")
}

// findingText is the location, the tag and (in the details report) the code of a finding that
// explains a level. Without showCode the line of code is left out.
func findingText(f Finding, showCode bool) string {
	loc := fmt.Sprintf("L%d", f.Line)
	if f.Cell > 0 {
		loc = fmt.Sprintf("cell %d, L%d", f.Cell, f.Line)
	}
	tag := cmp.Or(f.Ex.Category, f.Ex.Name)
	if f.Handoff {
		tag += "+handoff"
	}
	text := fmt.Sprintf("%s [%s/%s] %s", loc, tag, cmp.Or(f.DataType, "file"), f.Ex.Name)
	if showCode {
		text += ": " + redact(f.Context)
	}
	return text
}

// levelsText lists the files with hardcoded data, worst first, with the findings that explain each score,
// and the total of findings per data type.
func (p *project) levelsText() string {
	if len(p.scores) == 0 {
		return "  (no hardcoded data found)"
	}
	counts := map[string]int{}
	types := map[string]int{}
	for _, sc := range p.scores {
		counts[sc.Label]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  📏 %d files: %s\n", len(p.scores), countsText(counts))
	for _, sc := range p.scores {
		kind := cmp.Or(sc.Kind, "-")
		fmt.Fprintf(&b, "    %s  %s (%s, score %d)\n", sc.Label, p.name(sc.File), kind, sc.Score)
		for _, f := range sc.Findings {
			types[cmp.Or(f.DataType, "file")]++
			fmt.Fprintf(&b, "        %s\n", findingText(f, p.showCode))
		}
	}
	fmt.Fprintf(&b, "    types: %s", countsText(types))
	return b.String()
}

// dataFlowsText lists the handoffs between steps (a file written by one and read by another) and the
// files that are read but never written by the project.
func (p *project) dataFlowsText() string {
	var all []Finding
	for _, sc := range p.scores {
		all = append(all, sc.Findings...)
	}
	written := map[string]bool{}
	var writes, reads []Finding
	for _, f := range all {
		switch {
		case f.Ex.hasTag(tagWrites) && f.Target != "":
			written[f.Target] = true
			writes = append(writes, f)
		case f.Ex.hasTag(tagReads) && f.Target != "":
			reads = append(reads, f)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  %d writes · %d reads\n", len(writes), len(reads))
	lines := 0
	for _, w := range writes {
		if !w.Handoff {
			continue
		}
		var readers []string
		for _, r := range reads {
			if r.Target == w.Target {
				readers = append(readers, fmt.Sprintf("%s L%d", p.name(r.File), r.Line))
			}
		}
		fmt.Fprintf(&b, "  handoff  %s L%d → %s (%s) → read by %s\n",
			p.name(w.File), w.Line, w.Target, cmp.Or(w.DataType, "file"), strings.Join(readers, ", "))
		lines++
	}
	for _, r := range reads {
		if written[r.Target] {
			continue
		}
		fmt.Fprintf(&b, "  input    %s (%s) read by %s L%d\n", r.Target, cmp.Or(r.DataType, "file"), p.name(r.File), r.Line)
		lines++
	}
	if lines == 0 {
		b.WriteString("  (none)")
	}
	return strings.TrimRight(b.String(), "\n")
}

// fileIndex is the table with one row per file.
func (p *project) fileIndex() string {
	var b strings.Builder
	fmt.Fprintf(&b, "  %-24s %-12s %-8s %-7s %s\n", "File", "Language", "Symbols", "Worst", "Notes")
	for _, r := range p.reports {
		if isEmpty(r) || !isShown(r) {
			continue
		}
		symbols, worst := "—", "—"
		if r.analyzed {
			fns := functionsOf(r.symbols)
			symbols = fmt.Sprint(len(fns))
			if w := maxLoops(fns); w >= 0 {
				worst = bigO(w)
			}
		}
		fmt.Fprintf(&b, "  %-24s %-12s %-8s %-7s %s\n", p.name(r.path), shortLabel(r.path), symbols, worst, p.notes(r))
	}
	return strings.TrimRight(b.String(), "\n")
}

// notes is the short description of a file in the index.
func (p *project) notes(r fileReport) string {
	var parts []string
	if r.components != nil {
		routes := 0
		for _, l := range r.components.sdk {
			if l.note == "route" {
				routes++
			}
		}
		if n := len(r.components.sdk); n > 0 {
			parts = append(parts, fmt.Sprintf("%d SDK+API", n))
		}
		if routes > 0 {
			parts = append(parts, fmt.Sprintf("%d route", routes))
		}
		if n := len(r.components.logs); n > 0 {
			parts = append(parts, fmt.Sprintf("%d logs", n))
		}
	}
	if _, _, unverifiable := countDeps(r.deps); unverifiable > 0 {
		parts = append(parts, fmt.Sprintf("%d unverifiable import", unverifiable))
	}
	if urls := len(urlFindings(r)); urls > 0 {
		parts = append(parts, fmt.Sprintf("%d URL", urls))
	}
	if sc := p.byFile[r.path]; sc != nil {
		parts = append(parts, fmt.Sprintf("%s (%d)", sc.Label, sc.Score))
	}
	if c := r.crit; c != nil {
		strongHits := 0
		for _, h := range c.training {
			if h.Strength == strong {
				strongHits++
			}
		}
		if strongHits > 0 {
			parts = append(parts, fmt.Sprintf("%d training", strongHits))
		}
		if n := len(c.loads); n > 0 {
			parts = append(parts, fmt.Sprintf("%d artifact load", n))
		}
		if n := len(c.entries); n > 0 {
			parts = append(parts, fmt.Sprintf("%d entry", n))
		}
	}
	if r.err != nil {
		parts = append(parts, "could not read")
	}
	if r.schemaErr != nil {
		parts = append(parts, "invalid JSON")
	} else if r.schema != nil {
		parts = append(parts, fmt.Sprintf("%d keys", len(r.schema)))
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

// render is the whole report, in the reference layout.
func (p *project) render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "PATTERNTREE · report\nProject: %s\n\n", p.root)

	fmt.Fprintf(&b, "%s\n%s\n\n", section("SUMMARY"), p.summary())
	fmt.Fprintf(&b, "%s\n%s\n\n", section("ATTENTION"), p.attentionText())
	fmt.Fprintf(&b, "%s\n%s\n\n", section("LEVELS"), p.levelsText())
	if p.cfg.Criteria != nil {
		fmt.Fprintf(&b, "%s\n%s\n\n", section("CRITERIA"), p.criteriaText())
	}
	if p.cfg.Stack != nil {
		fmt.Fprintf(&b, "%s\n%s\n\n", section("STACK"), p.stackText())
	}
	fmt.Fprintf(&b, "%s\n%s\n\n", section("FILE INDEX"), p.fileIndex())
	fmt.Fprintf(&b, "%s\n\n%s\n\n", section("DETAIL"), p.details())
	fmt.Fprintf(&b, "%s\n%s\n\n", section("DATA FLOWS"), p.dataFlowsText())
	fmt.Fprintf(&b, "%s\n  ./\n", section("TREE"))
	for _, line := range strings.Split(strings.TrimRight(renderTree(p.tree), "\n"), "\n") {
		if line != "" {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	fmt.Fprintf(&b, "\n%s\n%s\n", section("LEGEND"), legend)
	return b.String()
}

// Detail of each file: structure, imports, classes, functions, components, URLs and levels, then
// the empty, skipped and other files. render joins these blocks with the global sections.

// symbolIndex finds a file's symbols by declaration (kind and line) and gives each class its methods.
type symbolIndex struct {
	byKey   map[string]symbol
	methods map[int][]symbol // class line -> its methods, in order
}

func indexSymbols(syms []symbol) symbolIndex {
	ix := symbolIndex{byKey: map[string]symbol{}, methods: map[int][]symbol{}}
	lastAt := map[int]int{} // depth -> index of the latest symbol at that depth
	for i, s := range syms {
		ix.byKey[fmt.Sprintf("%s:%d", s.kind, s.line)] = s
		if s.kind == "method" {
			if parent, ok := lastAt[s.depth-1]; ok && syms[parent].kind == "class" {
				ix.methods[syms[parent].line] = append(ix.methods[syms[parent].line], s)
			}
		}
		lastAt[s.depth] = i
	}
	return ix
}

// usesOf is the use count of a name for the detail: "not computed" when the name is repeated.
func (p *project) usesOf(name string, isClass bool) string {
	if p.idx.DefCount(name) > 1 {
		return "not computed (repeated name)"
	}
	return p.idx.UsesText(name, isClass)
}

// fixedNote is written under a function whose depth dropped because of a loop over a fixed-size collection.
const fixedNote = "Caso excepcional EDA: a loop over a fixed-size collection (a literal, sys.argv or a value built from them) does not add a level."

// writeSymbol writes a function or a method: its header, what it takes and returns, what its
// complexity means, and the alert when there is one.
func writeSymbol(b *strings.Builder, indent, header string, s symbol) {
	fmt.Fprintf(b, "%s%s\n", indent, header)
	fmt.Fprintf(b, "%s   %s\n", indent, s.describe())
	fmt.Fprintf(b, "%s   %s\n", indent, explain(s.loops))
	if s.fixed {
		fmt.Fprintf(b, "%s   %s\n", indent, fixedNote)
	}
	if a := alert(s.loops); a != "" {
		fmt.Fprintf(b, "%s   %s\n", indent, a)
	}
}

// detail writes the block of one file: structure, imports, classes, functions, components, URLs and levels.
func (p *project) detail(r fileReport) string {
	var b strings.Builder
	fmt.Fprintln(&b, fileRule(p.name(r.path)))
	if r.err != nil {
		fmt.Fprintf(&b, "  ⚠️  Could not read: %v\n\n", r.err)
		return b.String()
	}

	if r.schemaErr != nil {
		fmt.Fprintf(&b, "Structure  ❌ invalid JSON: %v\n", r.schemaErr)
	} else if r.schema != nil {
		fmt.Fprintf(&b, "Structure (%d keys)\n", len(r.schema))
		if len(r.schema) == 0 {
			b.WriteString("  (no keys)\n")
		}
		for _, l := range r.schema {
			fmt.Fprintf(&b, "  %s%s: %s\n", strings.Repeat("  ", l.depth), l.key, l.typ)
		}
	}

	if r.analyzed {
		p.writeImports(&b, r.deps)
		p.writeClassesAndFunctions(&b, r)
		p.writeComponents(&b, r.components)
	}
	p.writeCriteria(&b, r)

	if urls := urlFindings(r); len(urls) > 0 {
		b.WriteString("URLs\n")
		for _, f := range urls {
			partial := ""
			if f.Partial {
				partial = "  (partial: built by concatenation)"
			}
			fmt.Fprintf(&b, "  line %d  [%s]  %s%s\n", f.Line, p.statusOf(f), redact(f.Value), partial)
		}
	}
	if sc := p.byFile[r.path]; sc != nil {
		fmt.Fprintf(&b, "Hardcoded data  %s (score %d, %s): see LEVELS\n", sc.Label, sc.Score, cmp.Or(sc.Kind, "-"))
	}
	b.WriteString("\n")
	return b.String()
}

func (p *project) writeImports(b *strings.Builder, deps []dep) {
	if len(deps) == 0 {
		b.WriteString("Imports (none)\n")
		return
	}
	used, unused, unverifiable := countDeps(deps)
	parts := make([]string, 0, len(deps))
	for _, d := range deps {
		parts = append(parts, d.line())
	}
	count := fmt.Sprintf("%d used", used)
	if unused > 0 {
		count += fmt.Sprintf(" · %d unused", unused)
	}
	if unverifiable > 0 {
		count += fmt.Sprintf(" · %d unverifiable", unverifiable)
	}
	fmt.Fprintf(b, "Imports (%s)\n  %s\n", count, strings.Join(parts, "   "))
}

// writeClassesAndFunctions writes each class with its methods, and each function, with the facts of
// the detector (inheritance, subclasses, uses, types) and the complexity of the symbols.
func (p *project) writeClassesAndFunctions(b *strings.Builder, r fileReport) {
	ix := indexSymbols(r.symbols)
	b.WriteString("Classes\n")
	if r.facts == nil || len(r.facts.Classes) == 0 {
		b.WriteString("  (none)\n")
	}
	if r.facts != nil {
		for _, c := range r.facts.Classes {
			repeated := p.idx.DefCount(c.Name) > 1
			fmt.Fprintf(b, "  🏛️ %s (line %d)\n", c.Name, c.Line)
			if repeated {
				fmt.Fprintf(b, "     ⚠ ambiguous: %d definitions with this name\n", p.idx.DefCount(c.Name))
			}
			fmt.Fprintf(b, "     inherits from: %s\n", detector.Inherits(c))
			if repeated {
				b.WriteString("     subclasses: not computed (repeated name)\n")
			} else {
				fmt.Fprintf(b, "     %s\n", p.idx.SubclassesText(c.Name))
			}
			fmt.Fprintf(b, "     uses: %s\n", p.usesOf(c.Name, true))
			methods := "(none)"
			if len(c.Methods) > 0 {
				methods = strings.Join(c.Methods, ", ")
			}
			fmt.Fprintf(b, "     methods: %s\n", methods)
			fmt.Fprintf(b, "     type: %s\n", detector.ClassType(c))
			for _, m := range ix.methods[c.Line] {
				writeSymbol(b, "     ", "⚙️ "+m.name, m)
			}
		}
	}

	b.WriteString("Functions\n")
	if r.facts == nil || len(r.facts.Funcs) == 0 {
		b.WriteString("  (none)\n")
	}
	if r.facts != nil {
		for _, f := range r.facts.Funcs {
			if s, ok := ix.byKey[fmt.Sprintf("function:%d", f.Line)]; ok {
				writeSymbol(b, "  ", fmt.Sprintf("🔧 %s (line %d) · uses: %s", f.Name, f.Line, p.usesOf(f.Name, false)), s)
			} else {
				fmt.Fprintf(b, "  🔧 %s (line %d) — uses: %s\n", f.Name, f.Line, p.usesOf(f.Name, false))
			}
			fmt.Fprintf(b, "     type: %s\n", detector.FuncType(f))
		}
	}
}

// writeComponents writes the SDK and API lines, the logic lines, and the logs and prints. In the
// details report each block lists its code; otherwise each block writes only its line ranges.
func (p *project) writeComponents(b *strings.Builder, c *components) {
	if c == nil {
		return
	}
	b.WriteString("Components\n")
	writeComponent(b, "🔌 SDK + API", c.sdk, p.showCode)
	writeComponent(b, "🧠 Logic", c.logic, p.showCode)
	writeComponent(b, "🖨️ Logs and prints", c.logs, p.showCode)
}

// details writes the blocks of every shown file, then the empty, skipped and other files.
func (p *project) details() string {
	var b strings.Builder
	for _, r := range p.reports {
		if isShown(r) {
			b.WriteString(p.detail(r))
		}
	}
	var empty, other []string
	for _, r := range p.reports {
		switch {
		case isEmpty(r):
			empty = append(empty, p.name(r.path))
		case !isShown(r):
			other = append(other, p.name(r.path))
		}
	}
	if len(empty) > 0 {
		fmt.Fprintf(&b, "%s\n", fileRule("Empty files"))
		for _, name := range empty {
			fmt.Fprintf(&b, "  %s\n", name)
		}
		b.WriteString("\n")
	}
	if len(p.env.dirs) > 0 {
		fmt.Fprintf(&b, "%s\n", fileRule("Development environments (skipped)"))
		fmt.Fprintf(&b, "  %s\n", strings.Join(p.env.dirs, " · "))
		fmt.Fprintf(&b, "  %d folders · %d files (%s)\n\n", len(p.env.dirs), p.env.files, strings.Join(p.env.extCounts(), ", "))
	}
	if len(other) > 0 {
		fmt.Fprintf(&b, "%s\n", fileRule("Other files (not analyzed)"))
		fmt.Fprintf(&b, "  %s\n\n", strings.Join(other, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

// secretParam matches the value of a query parameter that usually carries a secret.
var secretParam = regexp.MustCompile(`(?i)([?&](?:token|access_token|api_key|apikey|key|secret|password|auth|signature)=)[^&\s"'` + "`" + `]+`)

// makeWebhook matches the hook id of a Make or Integromat webhook URL.
var makeWebhook = regexp.MustCompile(`(?i)(https?://hook\.[a-z0-9.-]*(?:make|integromat)\.com/)[A-Za-z0-9]+`)

// redact hides the secrets of a text before the report shows it: the value of token-like query
// parameters and the id of Make webhooks. The URL is still verified with its real value.
func redact(s string) string {
	s = secretParam.ReplaceAllStringFunc(s, func(m string) string {
		i := strings.IndexByte(m, '=') + 1
		if isPlaceholder(m[i:]) {
			return m // a placeholder is not a secret: keep it visible so the reader can tell
		}
		return m[:i] + "***"
	})
	return makeWebhook.ReplaceAllString(s, "${1}***")
}

// placeholderValue matches the values that stand for a secret without being one: a shell or template
// variable ($APIFY_TOKEN, ${TOKEN}, {{token}}, %TOKEN%), an angle-bracket mark (<TU_TOKEN>) or the
// usual dummy words (YOUR_TOKEN, TU_TOKEN, xxxx, changeme).
var placeholderValue = regexp.MustCompile(`(?i)^(?:\$?\{+[^}]*\}*|\$[A-Za-z_][A-Za-z0-9_]*|%[A-Za-z_][A-Za-z0-9_]*%|<[^>]*>|(?:your|tu|mi|my)[_-][a-z0-9_-]*(?:token|key|secret|password)|x{3,}|\*{3,}|changeme|placeholder|ejemplo|example)$`)

// isPlaceholder reports whether the value of a secret-like parameter is only a placeholder.
func isPlaceholder(v string) bool { return placeholderValue.MatchString(v) }
