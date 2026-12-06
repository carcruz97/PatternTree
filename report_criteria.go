package main

// Report of the criteria R1–R4: the CRITERIA section, its attention items, its summary row, the
// block of each file. The verdicts come from score_criteria.go.

import (
	"fmt"
	"strings"
)

// maxCriteriaItems caps the evidence lines of one sub-requirement in the text report.
const maxCriteriaItems = 12

// maxScanned caps the files listed in a PASS that rests on finding nothing; -details lists them all.
const maxScanned = 8

var glyphs = map[string]string{stPass: "✅", stFail: "❌", stManual: "⚠️ ", stNA: "—", stClue: "·"}

// criteriaText is the CRITERIA section: the verdict, then each criterion with its sub-requirements
// and their evidence. The line of code behind each piece of evidence is shown only in the details report.
func (p *project) criteriaText() string {
	rep := p.criteria()
	if rep == nil {
		return "  (the rules define no criteria)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  Verdict %s %s · %s\n", glyphs[rep.Verdict], rep.Verdict, p.criteriaSummary())
	if ep := rep.Endpoint; ep != nil {
		fmt.Fprintf(&b, "  Endpoint %s %s (critical) · %s\n", glyphs[ep.Status], ep.Status, ep.Summary)
	}
	if rep.Deductions > 0 {
		noun := "criteria"
		if rep.Deductions == 1 {
			noun = "criterion"
		}
		fmt.Fprintf(&b, "  %d %s in FAIL, not blocking (only R1 and R3 block the verdict; they lower the grade, see GRADE)\n", rep.Deductions, noun)
	}
	if p.cfg.Criteria != nil {
		t := p.cfg.Criteria.EntryPoint.Thresholds
		fmt.Fprintf(&b, "  Thresholds: entry file ≤ %d logic lines (R4.1) · ≤ %d own functions (R4.2) · loop depth ≤ %d (R4.3) · loops next to a training library from depth %d (R2.2)\n",
			t.E5LogicLines, t.OwnFunctions, t.E4LoopDepth, t.MLLoopDepth)
	}
	for _, v := range rep.Criteria {
		critical := ""
		if v.Critical {
			critical = " (critical)"
		}
		fmt.Fprintf(&b, "\n  %s %s %s  %s%s\n", v.ID, glyphs[v.Status], v.Status, v.Title, critical)
		for _, s := range v.Subs {
			fmt.Fprintf(&b, "    %-5s %s %-6s %s — %s\n", s.ID, glyphs[s.Status], s.Status, s.Title, s.Summary)
			if len(s.Scanned) > 0 {
				shown := s.Scanned
				if !p.showCode {
					shown = shown[:min(len(shown), maxScanned)]
				}
				more := ""
				if len(s.Scanned) > len(shown) {
					more = fmt.Sprintf(" … +%d", len(s.Scanned)-len(shown))
				}
				fmt.Fprintf(&b, "            scanned: %s%s\n", strings.Join(shown, ", "), more)
			}
			shown := 0
			for _, it := range s.Items {
				if it.Status == stPass && !p.showCode { // the passing evidence is in the summary and in -details
					continue
				}
				if shown == maxCriteriaItems && !p.showCode {
					fmt.Fprintf(&b, "            … more (-details shows them all)\n")
					break
				}
				shown++
				fmt.Fprintf(&b, "      %s %-6s %-26s %s\n", glyphs[it.Status], it.Status, itemWhere(it), it.Text)
				if p.showCode && it.Code != "" {
					fmt.Fprintf(&b, "                 %s\n", it.Code)
				}
			}
		}
	}
	if g := p.gradeText(); g != "" {
		b.WriteString("\n" + g + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// itemWhere is "file:line".
func itemWhere(it critItem) string {
	if it.Line > 0 {
		return fmt.Sprintf("%s:%d", it.File, it.Line)
	}
	return it.File
}

// criteriaSummary is the value of the Criteria row of the summary: each criterion with its status.
func (p *project) criteriaSummary() string {
	rep := p.criteria()
	if rep == nil {
		return ""
	}
	parts := make([]string, 0, len(rep.Criteria))
	for _, v := range rep.Criteria {
		parts = append(parts, v.ID+" "+v.Status)
	}
	return strings.Join(parts, " · ")
}

// criteriaAttention gives one attention line per sub-requirement and file with a FAIL or a MANUAL
// item. A FAIL of a critical criterion is a Defect, one of R2 or R4 a Risk, and a MANUAL a Suggestion.
func (p *project) criteriaAttention() []attention {
	rep := p.criteria()
	if rep == nil {
		return nil
	}
	var out []attention
	for _, v := range rep.Criteria {
		for _, s := range v.Subs {
			byFile := map[string][]critItem{}
			var order []string
			for _, it := range s.Items {
				if it.Status != stFail && it.Status != stManual {
					continue
				}
				if _, ok := byFile[it.File]; !ok {
					order = append(order, it.File)
				}
				byFile[it.File] = append(byFile[it.File], it)
			}
			for _, file := range order {
				items := byFile[file]
				sev := "Suggestion"
				if items[0].Status == stFail {
					sev = "Risk"
					if v.Critical {
						sev = "Defect"
					}
				}
				msg := items[0].Text
				if len(items) > 1 {
					msg += fmt.Sprintf(" (+%d more)", len(items)-1)
				}
				out = append(out, attention{rank: severityRank[sev], severity: sev, what: s.ID, where: itemWhere(items[0]), msg: msg})
			}
		}
	}
	return out
}

// hitLoc is the location of a hit inside its file.
func hitLoc(h critHit) string { return fmt.Sprintf("L%d", h.Line) }

// hitsText writes "rule L1, L2" for each rule of the hits, in order of appearance.
func hitsText(hits []critHit, label func(critHit) string) string {
	var order []string
	locs := map[string][]string{}
	for _, h := range hits {
		key := label(h)
		if _, ok := locs[key]; !ok {
			order = append(order, key)
		}
		locs[key] = append(locs[key], hitLoc(h))
	}
	parts := make([]string, 0, len(order))
	for _, key := range order {
		parts = append(parts, key+" "+strings.Join(locs[key], ", "))
	}
	return strings.Join(parts, " · ")
}

// writeCriteria is the block of one file in the detail: what each criterion found in it.
func (p *project) writeCriteria(b *strings.Builder, r fileReport) {
	c := r.crit
	if c == nil || (len(c.netImports) == 0 && len(c.netCalls) == 0 && len(c.training) == 0 &&
		len(c.loads) == 0 && len(c.saves) == 0 && len(c.entries) == 0) {
		return
	}
	b.WriteString("Criteria\n")
	byRule := func(h critHit) string { return h.Rule }
	if len(c.netCalls) > 0 || len(c.netImports) > 0 {
		unused := 0
		for _, ni := range c.netImports {
			if ni.State != "used" {
				unused++
			}
		}
		line := fmt.Sprintf("%d network imports (%d unused)", len(c.netImports), unused)
		if len(c.netCalls) > 0 {
			line += " · calls " + hitsText(c.netCalls, func(h critHit) string { return h.Callee })
		}
		fmt.Fprintf(b, "  R1  %s\n", line)
	}
	if len(c.training) > 0 {
		fmt.Fprintf(b, "  R2  %s\n", hitsText(c.training, func(h critHit) string { return h.Strength + ":" + h.Rule }))
	}
	if len(c.loads) > 0 || len(c.saves) > 0 {
		var parts []string
		if len(c.loads) > 0 {
			parts = append(parts, "loads "+hitsText(c.loads, func(h critHit) string { return h.Rule + "[" + h.Class + "]" }))
		}
		if len(c.saves) > 0 {
			parts = append(parts, "saves "+hitsText(c.saves, byRule))
		}
		fmt.Fprintf(b, "  R3  %s\n", strings.Join(parts, " · "))
	}
	for _, e := range c.entries {
		fmt.Fprintf(b, "  R4  %s %s L%d\n", e.Kind, e.Name, e.Line)
	}
	if len(c.entries) > 0 {
		fmt.Fprintf(b, "      %d logic lines · loop depth %d · %s in the file\n", c.logic, c.loops, plural(c.functions, "function"))
	}
}
