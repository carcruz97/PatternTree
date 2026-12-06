package main

// Report of the stack: the STACK section, its summary row and the machine-readable form
// The detection comes from score_stack.go.

import (
	"fmt"
	"strings"
)

// maxStackEvidence caps the evidence lines of one tool in the text report; -details shows them all.
const maxStackEvidence = 4

// stackText is the STACK section: the tools grouped by category, each with where it shows up.
func (p *project) stackText() string {
	found := p.stack()
	var b strings.Builder
	if c := p.stackCheck(); c != nil {
		fmt.Fprintf(&b, "  Check %s %s · %s\n", glyphs[c.Status], c.Status, c.Summary)
	}
	if len(found) == 0 {
		b.WriteString("  (no tool of the table was detected)")
		return b.String()
	}
	last := ""
	for _, t := range found {
		if t.Category != last {
			fmt.Fprintf(&b, "\n  %s\n", t.Category)
			last = t.Category
		}
		fmt.Fprintf(&b, "    %s\n", t.Name)
		shown := t.Evidence
		if !p.showCode && len(shown) > maxStackEvidence {
			shown = shown[:maxStackEvidence]
		}
		for _, e := range shown {
			fmt.Fprintf(&b, "      %-6s %-28s %s\n", e.Kind, e.where(), e.note())
		}
		if len(shown) < len(t.Evidence) {
			fmt.Fprintf(&b, "      … and %d more (-details shows them all)\n", len(t.Evidence)-len(shown))
		}
	}
	return b.String()
}

// where is the place of the evidence: file and line.
func (e stackEvidence) where() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d", e.File, e.Line)
	}
	return e.File
}

// note is what the evidence says besides its place: the module or URL, its state and its origin.
func (e stackEvidence) note() string {
	var parts []string
	if e.Kind != evFile {
		parts = append(parts, e.Detail)
	}
	if e.State != "" {
		parts = append(parts, "("+e.State+")")
	}
	return strings.Join(append(parts, "· "+e.Origin), " ")
}

// stackSummary is the summary row: the tools found and how many categories they cover.
func (p *project) stackSummary() string {
	found := p.stack()
	if len(found) == 0 {
		return "none detected"
	}
	check := ""
	if c := p.stackCheck(); c != nil {
		check = " · check " + c.Status
	}
	cats := map[string]bool{}
	for _, t := range found {
		cats[t.Category] = true
	}
	names := found
	categories := "1 category"
	if len(cats) != 1 {
		categories = fmt.Sprintf("%d categories", len(cats))
	}
	return fmt.Sprintf("%s · %s", plural(len(names), "tool"), categories+check)
}

// stackAttention reports a failed endpoint check (two roles at once, or none). It is critical: it
// also makes the verdict of the criteria FAIL (score_criteria.go).
func (p *project) stackAttention() []attention {
	c := p.stackCheck()
	if c == nil || c.Status != stFail {
		return nil
	}
	return []attention{{rank: severityRank["Defect"], severity: "Defect", what: "STACK", where: "project", msg: c.Summary}}
}
