package main

// Verdicts of the criteria R1–R4 (diagnostico_unificado.md, Part II), judged over the analyzed
// folder, which is the unit. Every sub-requirement ends in PASS, FAIL, MANUAL or NA and each
// criterion takes the worst of its sub-requirements: FAIL, then MANUAL, then NA when all are NA,
// otherwise PASS. R1 and R3 are critical: one of them in FAIL makes the verdict FAIL.
//
// Only a proof (file, line, text) sustains a FAIL; a clue (an unused import) never changes a status,
// and a PASS that rests on finding nothing lists what was scanned.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Statuses of a sub-requirement. INDICIO marks an item that is only a clue and never changes a status.
const (
	stPass   = "PASS"
	stFail   = "FAIL"
	stManual = "MANUAL"
	stNA     = "NA"
	stClue   = "INDICIO"
)

// critItem is one piece of evidence of a sub-requirement.
type critItem struct {
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Status string `json:"status"`
	Text   string `json:"text"`
	Code   string `json:"code,omitempty"`

	brief string // shorter text for the ATTENTION table; Text when empty
}

// subReq is one sub-requirement (R1.1, R3.2...) with its status and evidence.
type subReq struct {
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	Status  string     `json:"status"`
	Summary string     `json:"summary"`
	Items   []critItem `json:"items"`
	Scanned []string   `json:"scanned,omitempty"` // files read, for a PASS that rests on finding nothing
}

// critVerdict is one criterion.
type critVerdict struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Critical bool     `json:"critical"`
	Status   string   `json:"status"`
	Subs     []subReq `json:"subs"`
}

// critReport is the judgment of the folder.
type critReport struct {
	Verdict    string        `json:"verdict"`
	Deductions int           `json:"nonCriticalFails"` // R2 or R4 in FAIL: they subtract but do not block
	Criteria   []critVerdict `json:"criteria"`
	Endpoint   *stackCheck   `json:"endpoint,omitempty"` // exactly one endpoint role (critical): see score_stack.go
	Grade      *gradeReport  `json:"grade,omitempty"`    // C1–C8 and the grade on the scale of the rules: see grade.go
}

// worst is the status of a group: FAIL, then MANUAL, then NA if every one is NA, otherwise PASS.
func worst(statuses ...string) string {
	manual, pass := false, false
	for _, s := range statuses {
		switch s {
		case stFail:
			return stFail
		case stManual:
			manual = true
		case stPass:
			pass = true
		}
	}
	switch {
	case manual:
		return stManual
	case pass:
		return stPass
	}
	return stNA
}

// criteria judges the four criteria once. It returns nil when the rules define none.
func (p *project) criteria() *critReport {
	if p.cfg.Criteria == nil {
		return nil
	}
	if p.critCache != nil {
		return p.critCache
	}
	files := p.codeFiles()
	rep := &critReport{Criteria: []critVerdict{p.judgeR1(files), p.judgeR2(files), p.judgeR3(files), p.judgeR4(files)}}
	manual, pass := false, false
	for i := range rep.Criteria {
		c := &rep.Criteria[i]
		c.Critical = c.ID == "R1" || c.ID == "R3"
		subs := make([]string, 0, len(c.Subs))
		for _, s := range c.Subs {
			subs = append(subs, s.Status)
		}
		c.Status = worst(subs...)
		switch {
		case c.Critical && c.Status == stFail:
			rep.Verdict = stFail
		case c.Status == stFail:
			rep.Deductions++
			pass = true
		case c.Status == stManual:
			manual = true
		case c.Status == stPass:
			pass = true
		}
	}
	if ep := p.stackCheck(); ep != nil {
		rep.Endpoint = ep
		if ep.Status == stFail {
			rep.Verdict = stFail
		}
	}
	switch {
	case rep.Verdict != "": // a critical criterion or the endpoint check failed
	case manual:
		rep.Verdict = stManual
	case pass:
		rep.Verdict = stPass
	default:
		rep.Verdict = stNA
	}
	rep.Grade = p.grade(rep, files)
	p.critCache = rep
	return rep
}

// codeFiles are the executable files the criteria read: code with a syntax tree, inside the Actor
// folder or imported by it. Notebooks, the training environment and binaries are out of scope.
func (p *project) codeFiles() []fileReport {
	var out []fileReport
	for _, r := range p.reports {
		if r.crit != nil {
			out = append(out, r)
		}
	}
	kept, left := p.unitFiles(out) // the unit is the Actor folder (see unit_scope.go)
	p.outside = p.names(left)
	return kept
}

func (p *project) names(files []fileReport) []string {
	out := make([]string, 0, len(files))
	for _, r := range files {
		out = append(out, p.name(r.path))
	}
	return out
}

// item is a hit with its location and the line of code it came from.
func (p *project) item(r fileReport, h critHit, status, text string) critItem {
	return critItem{File: p.name(r.path), Line: h.Line, Status: status, Text: text, Code: redact(h.Context)}
}

func plural(n int, one string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// inFunc says where a hit is: the function that contains it, or the module.
func inFunc(h critHit) string {
	if h.Func == "" {
		return "at module level"
	}
	return "in " + h.Func + "()"
}

// sub builds a sub-requirement: its status is the worst of its items (clues do not count) and, with
// no item that counts, a PASS that lists what was scanned.
func sub(id, title string, items []critItem, scanned []string, found string) subReq {
	s := subReq{ID: id, Title: title, Items: items}
	var statuses []string
	for _, it := range items {
		if it.Status != stClue {
			statuses = append(statuses, it.Status)
		}
	}
	if len(statuses) == 0 {
		s.Status = stPass
		s.Scanned = scanned
		s.Summary = fmt.Sprintf("nothing found in %s", plural(len(scanned), "file"))
		if len(items) > 0 {
			s.Summary += fmt.Sprintf(" · %s", plural(len(items), "clue"))
		}
		return s
	}
	s.Status = worst(statuses...)
	s.Summary = found
	return s
}

// naSubs makes the sub-requirements of a criterion that does not apply.
func naSubs(why string, subs ...[2]string) []subReq {
	out := make([]subReq, 0, len(subs))
	for _, s := range subs {
		out = append(out, subReq{ID: s[0], Title: s[1], Status: stNA, Summary: why})
	}
	return out
}

// judgeR1: the data enters through the platform channel, the code downloads nothing by itself.
func (p *project) judgeR1(files []fileReport) critVerdict {
	v := critVerdict{ID: "R1", Title: "data through the platform channel"}
	if len(files) == 0 {
		v.Subs = naSubs("no executable code", [2]string{"R1.1", "no generic network library used"}, [2]string{"R1.2", "no unused network imports"},
			[2]string{"R1.3", "no external address in a call"}, [2]string{"R1.4", "the input goes through the SDK"}, [2]string{"R1.5", "no platform client next to the SDK"},
			[2]string{"R1.6", "no credential of an outside service in the input"})
		return v
	}
	scanned := p.names(files)
	var used, unused, external, sdk, client []critItem
	nCalls := 0
	for _, r := range files {
		name := p.name(r.path)
		for _, h := range r.crit.netCalls {
			nCalls++
			used = append(used, p.item(r, h, stFail, fmt.Sprintf("network call %s %s", h.Callee, inFunc(h))))
			if urlLiteral.MatchString(h.Context) {
				external = append(external, p.item(r, h, stFail, fmt.Sprintf("external address in %s %s", h.Callee, inFunc(h))))
			}
		}
		if !isClientScript(name) && !isTestPath(r.path) {
			for _, ni := range r.crit.dataImports {
				if ni.State == "used" {
					nCalls++
					used = append(used, critItem{File: name, Status: stFail, Text: "library that brings data from an outside service (it skips the validation of the SDK): " + ni.Module})
				}
			}
		}
		if len(r.crit.netCalls) == 0 {
			for _, ni := range r.crit.netImports {
				if ni.State == "used" {
					used = append(used, critItem{File: name, Status: stManual, Text: "network library used but no call to the network seen: " + ni.Module})
				}
			}
		}
		for _, ni := range r.crit.netImports {
			if ni.State != "used" {
				unused = append(unused, critItem{File: name, Status: stClue, Text: "network import never used: " + ni.Module})
			}
		}
		for _, ni := range r.crit.clientImports {
			if ni.State != "used" {
				continue
			}
			if isClientScript(name) { // a test, a script or a notebook that calls the Actor from outside is the normal use of the client
				client = append(client, critItem{File: name, Status: stClue, Text: "platform client in a test or script, not counted: " + ni.Module})
			} else {
				client = append(client, critItem{File: name, Status: stFail, Text: "platform client inside the Actor (use the SDK: Actor.apify_client): " + ni.Module})
			}
		}
		for _, ni := range r.crit.sdkImports {
			if ni.State == "used" {
				sdk = append(sdk, critItem{File: name, Status: stPass, Text: "platform SDK used: " + ni.Module})
			}
		}
	}
	r11 := sub("R1.1", "no generic network library used", used, scanned, plural(nCalls, "network call")+" with a generic library")
	r12 := sub("R1.2", "no unused network imports", unused, scanned, "")
	r12.Status = stPass // a clue: reported, never changes the status
	r12.Summary = plural(len(unused), "clue") + " (imports of network libraries that the code never uses)"
	if len(unused) == 0 {
		r12.Summary = fmt.Sprintf("nothing found in %s", plural(len(scanned), "file"))
		r12.Scanned = scanned
	}
	r13 := sub("R1.3", "no external address in a call", external, scanned, plural(len(external), "call")+" with a literal http(s):// address")
	r14 := subReq{ID: "R1.4", Title: "the input goes through the platform channel (SDK or own endpoint)", Items: sdk}
	if len(sdk) > 0 {
		r14.Status, r14.Summary = stPass, plural(len(sdk), "use")+" of the platform SDK"
	} else if own := p.endpointTools(); len(own) > 0 {
		r14.Status, r14.Summary = stPass, "the input arrives through the project's own endpoint ("+strings.Join(own, ", ")+")"
	} else {
		r14.Status, r14.Summary = stManual, "no use of the platform SDK found (only the Apify SDK is known): review where the input comes from"
	}
	r15 := sub("R1.5", "no platform client next to the SDK", client, scanned, plural(countStatus(client, stFail), "use")+" of ApifyClient inside the Actor")
	outside := countStatus(used, stFail) > 0 || len(external) > 0
	var creds []critItem
	for _, r := range files {
		if isClientScript(p.name(r.path)) || isTestPath(r.path) {
			continue
		}
		for _, h := range r.crit.inputKeys {
			if outside {
				creds = append(creds, p.item(r, h, stFail, fmt.Sprintf("the input brings the credential %q for a service outside Apify and the code calls outside (see R1.1): the data does not go through the SDK", h.Callee)))
			} else {
				creds = append(creds, p.item(r, h, stManual, fmt.Sprintf("the input brings the credential %q: check what service it is for", h.Callee)))
			}
		}
	}
	r16 := sub("R1.6", "no credential of an outside service in the input", creds, scanned, plural(len(creds), "credential")+" for an outside service in the input")
	v.Subs = []subReq{r11, r12, r13, r14, r15, r16}
	return v
}

// judgeR2: the unit only infers, it does not train.
func (p *project) judgeR2(files []fileReport) critVerdict {
	v := critVerdict{ID: "R2", Title: "no training inside the unit"}
	if len(files) == 0 {
		v.Subs = naSubs("no executable code", [2]string{"R2.1", "no training calls"}, [2]string{"R2.2", "training libraries"})
		return v
	}
	scanned := p.names(files)
	var proofs, clues []critItem
	weak, fixtures := 0, 0
	for _, r := range files {
		name := p.name(r.path)
		for _, h := range r.crit.training {
			if h.Strength != strong {
				weak++
				continue
			}
			if isTestPath(r.path) { // a fixture that trains a toy model to test the code is not the unit training
				fixtures++
				clues = append(clues, p.item(r, h, stClue, fmt.Sprintf("training call in a test fixture, not counted: %s %s", h.Callee, inFunc(h))))
				continue
			}
			if h.Func == "fit" || h.Func == "partial_fit" { // the estimator API (sklearn): the method trains if someone calls it, and a call to it is a hit of its own
				proofs = append(proofs, p.item(r, h, stManual, fmt.Sprintf("%s: %s %s · method of the estimator API; no call to it in the unit counts as training, remove or block it", h.Rule, h.Callee, inFunc(h))))
				continue
			}
			proofs = append(proofs, p.item(r, h, stFail, fmt.Sprintf("%s: %s %s", h.Rule, h.Callee, inFunc(h))))
		}
		if mods := p.trainModules(r); len(mods) > 0 {
			clues = append(clues, critItem{File: name, Status: stClue, Text: "training libraries used: " + strings.Join(mods, ", ")})
		}
		for _, h := range r.crit.heavyML {
			clues = append(clues, p.item(r, h, stManual, fmt.Sprintf("%d nested loops in %s() next to a training library", strings.Count(h.Callee, "loop"), h.Func)))
		}
	}
	r21 := sub("R2.1", "no training calls", proofs, scanned, plural(len(proofs), "training call"))
	if weak > 0 && r21.Status == stPass {
		r21.Summary += fmt.Sprintf(" · %d weak signals not counted (preprocessor fit, train_test_split...)", weak)
	}
	if len(p.outside) > 0 && r21.Status == stPass {
		r21.Summary += fmt.Sprintf(" · %s outside the Actor folder not read", plural(len(p.outside), "file"))
	}
	if fixtures > 0 && r21.Status == stPass {
		r21.Summary += fmt.Sprintf(" · %d in test fixtures, not counted", fixtures)
	}
	r22 := sub("R2.2", "training libraries", clues, scanned, "nested loops next to a training library")
	v.Subs = []subReq{r21, r22}
	return v
}

// mlModules lists the machine learning or calculation libraries a file imports and uses.
func (p *project) mlModules(r fileReport) []string {
	return p.usedModules(r, p.cfg.Criteria.mlLibs)
}

// trainModules lists the training libraries a file imports and uses (no pandas or numpy).
func (p *project) trainModules(r fileReport) []string {
	return p.usedModules(r, p.cfg.Criteria.trainLibs)
}

func (p *project) usedModules(r fileReport, libs map[string]*regexp.Regexp) []string {
	re := libs[importLangOf(extOf(r.path))]
	if re == nil {
		return nil
	}
	var out []string
	for _, ni := range r.crit.imports {
		if ni.State == "used" && re.MatchString(ni.Module) && !slices.Contains(out, ni.Module) {
			out = append(out, ni.Module)
		}
	}
	return out
}

// exists reports whether a path written in a file points to a file: next to it, or in a folder above
// it up to the root of the project. An absolute path is looked up as it is.
func (p *project) exists(from, lit string) bool {
	if filepath.IsAbs(lit) {
		_, err := os.Stat(lit)
		return err == nil
	}
	lit = filepath.FromSlash(strings.TrimPrefix(lit, "./"))
	for dir := filepath.Dir(from); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, lit)); err == nil {
			return true
		}
		if dir == p.root || dir == filepath.Dir(dir) {
			return false
		}
	}
}

// judgeR3: the artifact exists, is loaded from a path anchored to the unit, fails if missing, has no
// URL, is pickle or joblib and comes from the repository.
func (p *project) judgeR3(files []fileReport) critVerdict {
	v := critVerdict{ID: "R3", Title: "existing, loadable and verifiable artifact"}
	titles := [][2]string{{"R3.1", "the artifact exists"}, {"R3.2", "path anchored to the unit"}, {"R3.3", "fails explicitly if missing"},
		{"R3.4", "no default URL"}, {"R3.5", "admitted format and trusted origin"}, {"R3.6", "coherent with the training"}}
	subs := make([]subReq, len(titles))
	for i, t := range titles {
		subs[i] = subReq{ID: t[0], Title: t[1]}
	}
	var items [6][]critItem
	loads := 0
	formats := p.cfg.Criteria.Artifact.formats
	for _, r := range files {
		for _, h := range r.crit.loads {
			loads++
			if h.Rule == "pickle-unpickler" { // the bytes come from a read of the file: that read has the path
				if rr, hr, ok := p.bytesRead(files, formats); ok {
					r, h = rr, hr
					h.Rule, h.Admitted = "pickle-unpickler", true
				}
			}
			add := func(i int, status, text string) { items[i] = append(items[i], p.item(r, h, status, text)) }
			where := fmt.Sprintf("%s [%s] %s", h.Rule, h.Class, h.Path)

			// R3.1
			switch {
			case len(h.Lits) == 0 && h.Guard && h.Class == "anchored" && len(p.shipsArtifact(r.path, formats)) > 0:
				add(0, stPass, "the name comes from a variable, the code checks that the file exists and the Actor folder ships: "+
					strings.Join(p.shipsArtifact(r.path, formats), ", ")+": "+where)
			case len(h.Lits) == 0 && h.Guard:
				add(0, stManual, "the file name is not a literal in the path (the code checks that it exists): "+where)
			case len(h.Lits) == 0:
				add(0, stManual, "no file name in the path, existence not checked: "+where)
			case slices.ContainsFunc(h.Lits, func(l string) bool { return p.exists(r.path, l) }):
				add(0, stPass, "file found: "+strings.Join(h.Lits, ", "))
			default:
				add(0, stFail, "file not found: "+strings.Join(h.Lits, ", "))
			}
			// R3.2
			switch h.Class {
			case "anchored":
				add(1, stPass, "anchored to the file: "+where)
			case "absolute", "url":
				add(1, stFail, h.Class+" path: "+where)
			default:
				add(1, stManual, h.Class+" path: "+where)
			}
			// R3.3
			switch {
			case h.Alt:
				add(2, stFail, "the same scope downloads or writes a file instead: "+where)
			case h.Guard:
				add(2, stPass, "the scope checks that the file exists or raises: "+where)
			case h.Class == "anchored" && len(h.Lits) > 0 && slices.ContainsFunc(h.Lits, func(l string) bool { return p.exists(r.path, l) }):
				add(2, stPass, "local file that ships with the Actor, anchored to it: the load itself fails if it is missing: "+where)
			default:
				add(2, stManual, "no existence check or raise around the load: "+where)
			}
			// R3.4
			if len(h.URLs) > 0 {
				add(3, stFail, "URL literal in the scope of the load: "+strings.Join(h.URLs, ", "))
			} else {
				add(3, stPass, "no URL literal in the scope: "+where)
			}
			// R3.5: (a) format, (b) origin
			format := stPass
			why := "pickle/joblib from the repository"
			if !h.Admitted {
				format, why = stFail, "format not admitted: "+h.Rule
			} else if len(h.Lits) > 0 && !slices.ContainsFunc(h.Lits, func(l string) bool { return formats[strings.ToLower(filepath.Ext(l))] }) {
				format, why = stFail, "extension not admitted: "+strings.Join(h.Lits, ", ")
			}
			origin := stPass
			switch h.Class {
			case "url", "absolute":
				origin = stFail
				why += "; the file does not come from the repository (" + h.Class + ")"
			case "dynamic", "config", "hub":
				origin = stManual
				why += "; origin of the file not verifiable (" + h.Class + ")"
			}
			add(4, worst(format, origin), why)
			// R3.6
			add(5, stManual, "needs the artifact that the training environment saves (out of scope): "+where)
		}
	}
	if loads == 0 {
		for i := range subs {
			subs[i].Status, subs[i].Summary = stNA, "the unit loads no artifact"
		}
		v.Subs = subs
		return v
	}
	for i := range subs {
		s := sub(subs[i].ID, subs[i].Title, items[i], p.names(files), "")
		counts := map[string]int{}
		for _, it := range items[i] {
			counts[it.Status]++
		}
		s.Summary = fmt.Sprintf("%d of %s", counts[stPass], plural(len(items[i]), "load"))
		if n := counts[stFail]; n > 0 {
			s.Summary += fmt.Sprintf(" · %d FAIL", n)
		}
		if n := counts[stManual]; n > 0 {
			s.Summary += fmt.Sprintf(" · %d MANUAL", n)
		}
		subs[i] = s
	}
	v.Subs = subs
	return v
}

// bytesRead finds the read of the file whose bytes an Unpickler loads (path.read_bytes()): the one that names
// a pickle or joblib file, or whose name comes from a variable and the Actor folder ships an artifact.
func (p *project) bytesRead(files []fileReport, formats map[string]bool) (fileReport, critHit, bool) {
	for _, r := range files {
		if isClientScript(p.name(r.path)) || isTestPath(r.path) {
			continue
		}
		for _, h := range r.crit.byteReads {
			named := slices.ContainsFunc(h.Lits, func(l string) bool { return formats[strings.ToLower(filepath.Ext(l))] })
			variable := len(h.Lits) == 0 && len(p.shipsArtifact(r.path, formats)) > 0
			if named || variable {
				return r, h, true
			}
		}
	}
	return fileReport{}, critHit{}, false
}

// localNames are the names a local module can have: folders and files of the project, without extension.
func (p *project) localNames() map[string]bool {
	out := map[string]bool{}
	for _, r := range p.reports {
		rel := filepath.ToSlash(p.name(r.path))
		for _, part := range strings.Split(rel, "/") {
			out[strings.TrimSuffix(part, filepath.Ext(part))] = true
		}
	}
	return out
}

// importsLocal reports whether the file imports and uses a module of the project.
func (p *project) importsLocal(r fileReport, local map[string]bool) bool {
	self := strings.TrimSuffix(filepath.Base(r.path), filepath.Ext(r.path))
	for _, ni := range r.crit.imports {
		if ni.State != "used" {
			continue
		}
		m := ni.Module
		if strings.HasPrefix(m, ".") || strings.HasPrefix(m, "/") {
			return true
		}
		first := strings.FieldsFunc(m, func(c rune) bool { return c == '.' || c == '/' })
		if len(first) > 0 && first[0] != self && local[first[0]] {
			return true
		}
	}
	return false
}

// delegatedToProject counts the lines of the file that only call a function of a module of the project:
// a relative import, or an absolute one whose first name is a file or folder of the project.
func (p *project) delegatedToProject(r fileReport, local map[string]bool) int {
	self := strings.TrimSuffix(filepath.Base(r.path), filepath.Ext(r.path))
	n := 0
	for _, d := range r.crit.deleg {
		m := d.module
		if strings.HasPrefix(m, ".") || strings.HasPrefix(m, "/") {
			n++
			continue
		}
		first := strings.FieldsFunc(m, func(c rune) bool { return c == '.' || c == '/' })
		if len(first) > 0 && first[0] != self && local[first[0]] {
			n++
		}
	}
	return n
}

// judgeR4: the entry point only orchestrates. The entry files are the ones that hold the best kind of
// entry point found (routes, then handlers, then __main__); each is judged and the worst result prevails.
func (p *project) judgeR4(files []fileReport) critVerdict {
	files = p.entryCandidates(files)
	v := critVerdict{ID: "R4", Title: "the entry point only orchestrates"}
	titles := [][2]string{{"R4.1", "little logic of its own"}, {"R4.2", "few functions of its own"}, {"R4.3", "no data processing"},
		{"R4.4", "the logic lives in modules"}, {"R4.5", "no direct calculation"}}
	best := -1
	for _, r := range files {
		for _, e := range r.crit.entries {
			if best < 0 || entryRank[e.Kind] < best {
				best = entryRank[e.Kind]
			}
		}
	}
	if best < 0 {
		for _, t := range titles {
			v.Subs = append(v.Subs, subReq{ID: t[0], Title: t[1], Status: stManual,
				Summary: "no route, handler, __main__ block or server start found: the entry point cannot be determined"})
		}
		return v
	}
	t := p.cfg.Criteria.EntryPoint.Thresholds
	local := p.localNames()
	var items [5][]critItem
	var entryFiles []string
	for _, r := range files {
		var mine []entryPoint
		for _, e := range r.crit.entries {
			if entryRank[e.Kind] == best {
				mine = append(mine, e)
			}
		}
		if len(mine) == 0 {
			continue
		}
		name := p.name(r.path)
		entryFiles = append(entryFiles, name)
		own := r.crit.functions
		var kinds []string
		for _, e := range r.crit.entries { // the entry functions are the orchestration, not "own" functions
			if e.Func {
				own--
			}
		}
		for _, e := range mine {
			kinds = append(kinds, e.Kind+" "+e.Name)
		}
		own = max(own, 0)
		at := critItem{File: name, Line: mine[0].Line}
		add := func(i int, status, text string) {
			it := at
			it.Status, it.Text = status, text
			items[i] = append(items[i], it)
		}
		verdict := func(n, limit int) string {
			if n > limit {
				return stFail
			}
			return stPass
		}
		delegated := p.delegatedToProject(r, local)
		logicOwn := r.crit.logic - delegated // the lines that call a module of the project are orchestration
		note := ""
		if delegated > 0 {
			note = fmt.Sprintf(" (+%d lines that call modules of the project, not counted)", delegated)
		}
		add(0, verdict(logicOwn, t.E5LogicLines), fmt.Sprintf("%d logic lines (limit %d)%s · entry: %s", logicOwn, t.E5LogicLines, note, strings.Join(kinds, ", ")))
		add(1, verdict(own, t.OwnFunctions), fmt.Sprintf("%s of its own besides the entry functions (limit %d)", plural(own, "function"), t.OwnFunctions))
		add(2, verdict(r.crit.loops, t.E4LoopDepth), fmt.Sprintf("loop depth %d (limit %d)", r.crit.loops, t.E4LoopDepth))
		switch {
		case r.crit.logic == 0 || p.importsLocal(r, local):
			add(3, stPass, "imports and uses a local module, or has no logic")
		default:
			add(3, stFail, fmt.Sprintf("%d logic lines and no local module imported", r.crit.logic))
		}
		if mods := p.mlModules(r); len(mods) > 0 {
			add(4, stManual, "calculation or machine learning libraries in the entry file: "+strings.Join(mods, ", "))
		} else {
			add(4, stPass, "no calculation or machine learning library")
		}
	}
	for i, tt := range titles {
		s := sub(tt[0], tt[1], items[i], entryFiles, "")
		counts := map[string]int{}
		for _, it := range items[i] {
			counts[it.Status]++
		}
		s.Summary = fmt.Sprintf("%d of %s within the limit", counts[stPass], plural(len(items[i]), "entry file"))
		s.Scanned = nil
		v.Subs = append(v.Subs, s)
	}
	return v
}

// entryCandidates are the files that can be the entry point of the Actor. A script that runs outside the
// Actor (scripts/, pruebas, notebooks, tests) is not one: its __main__ block is a command line tool.
// If every file is such a script, they are all kept.
func (p *project) entryCandidates(files []fileReport) []fileReport {
	var out []fileReport
	for _, r := range files {
		if !isClientScript(p.name(r.path)) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return files
	}
	return out
}

// shipsArtifact lists the files with an admitted artifact format in the folder of the Actor that holds a
// file (the nearest folder with .actor, or the root of the project), at most three names.
func (p *project) shipsArtifact(from string, formats map[string]bool) []string {
	top := p.root
	for dir := filepath.Dir(from); strings.HasPrefix(dir, p.root); dir = filepath.Dir(dir) {
		if st, err := os.Stat(filepath.Join(dir, ".actor")); err == nil && st.IsDir() {
			top = dir
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	var found []string
	_ = filepath.WalkDir(top, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() && formats[strings.ToLower(filepath.Ext(path))] && len(found) < 3 {
			found = append(found, filepath.Base(path))
		}
		return nil
	})
	return found
}

// isTestPath reports whether a file is part of the tests of the project: a tests/ or test/ folder,
// test_*.py, *_test.py, conftest.py, or *.test.* and *.spec.* for JS and TS.
// isClientScript tells the files that call an Actor from outside: tests, pruebas, scripts, examples and notebooks.
// There ApifyClient is the right tool, so it does not count against the Actor (R1.5).
func isClientScript(path string) bool {
	if isTestPath(path) {
		return true
	}
	slash := strings.ToLower(filepath.ToSlash(path))
	for _, seg := range strings.Split(filepath.Dir(slash), "/") {
		switch seg {
		case "scripts", "script", "examples", "ejemplos", "notebooks", "pruebas", "demo", "demos":
			return true
		}
	}
	base := filepath.Base(slash)
	for _, pre := range []string{"prueba", "test", "demo", "example", "ejemplo"} {
		if strings.HasPrefix(base, pre) {
			return true
		}
	}
	return strings.HasSuffix(base, ".ipynb")
}

// countStatus counts the items with a status.
func countStatus(items []critItem, status string) int {
	n := 0
	for _, it := range items {
		if it.Status == status {
			n++
		}
	}
	return n
}

func isTestPath(path string) bool {
	slash := filepath.ToSlash(path)
	for _, seg := range strings.Split(filepath.Dir(slash), "/") {
		if seg == "tests" || seg == "test" || seg == "__tests__" {
			return true
		}
	}
	base := filepath.Base(slash)
	return base == "conftest.py" || strings.HasPrefix(base, "test_") || strings.HasSuffix(strings.TrimSuffix(base, filepath.Ext(base)), "_test") ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}
