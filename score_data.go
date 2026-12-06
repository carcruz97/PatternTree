package main

// Scoring of the findings of extractors that have "points". Nothing here knows a library, a
// language or a data type: it all comes from the rules files.
//
//	byKind extractors  the sign comes from the kind of the file (scoring.kinds): -1 in scripts,
//	                   +1 in Colab, 0 in plain notebooks. Their sum per file is capped (scoring.cap).
//	sign extractors    a fixed sign, e.g. -1 for intermediate files.
//	tags reads/writes  a "writes" finding whose target file is also the target of a "reads"
//	                   finding anywhere in the scan is a handoff between steps and costs the
//	                   handoff bonus in addition.

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	tagReads  = "reads"
	tagWrites = "writes"
)

// Scoring is the "scoring" section. It may appear in only one rules file.
type Scoring struct {
	Cap             int               `json:"cap"`             // max byKind points counted per file; 0 = no cap
	Target          string            `json:"target"`          // group 1 = file literal of a line
	TypeByExtension map[string]string `json:"typeByExtension"` // extension without dot -> data type
	Kinds           []Kind            `json:"kinds"`
	Labels          []Label           `json:"labels"` // qualitative level of a file, from its score

	targetRe *regexp.Regexp
}

// Label is one qualitative level. A file gets the first label, in order, whose Max is not
// below its score; a label without Max matches every score, so it goes last.
type Label struct {
	Name string `json:"name"`
	Max  *int   `json:"max"`
}

// defaultLabels apply when the rules file defines none.
var defaultLabels = func() []Label {
	high, medium, low := -20, -8, -1
	return []Label{{"heavily hardcoded", &high}, {"moderately hardcoded", &medium}, {"lightly hardcoded", &low}, {"no hardcoded data", nil}}
}()

// label returns the qualitative level of a score. Safe on a nil Scoring.
func (s *Scoring) label(score int) string {
	labels := defaultLabels
	if s != nil && len(s.Labels) > 0 {
		labels = s.Labels
	}
	for _, l := range labels {
		if l.Max == nil || score <= *l.Max {
			return l.Name
		}
	}
	return ""
}

// Kind classifies a file for the sign of its byKind points. The first kind that matches wins.
type Kind struct {
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
	Contains   []string `json:"contains"` // optional: any of these in the file content
	Factor     int      `json:"factor"`
}

// Handoff is the "handoff" section. It may appear in only one rules file.
type Handoff struct {
	Bonus int `json:"bonus"`
}

func (s *Scoring) compile() error {
	if s == nil {
		return nil
	}
	if s.Target != "" {
		re, err := regexp.Compile(s.Target)
		if err != nil {
			return fmt.Errorf("scoring.target: %w", err)
		}
		if re.NumSubexp() < 1 {
			return fmt.Errorf("scoring.target needs a capture group for the file name")
		}
		s.targetRe = re
	}
	if s.Cap < 0 {
		return fmt.Errorf("scoring.cap cannot be negative")
	}
	names := map[string]bool{}
	for i, l := range s.Labels {
		switch {
		case l.Name == "" || names[l.Name]:
			return fmt.Errorf("scoring.labels: names must be set and unique (%q)", l.Name)
		case l.Max == nil && i != len(s.Labels)-1:
			return fmt.Errorf("scoring.labels: %q has no max, so it must be the last one", l.Name)
		case i == len(s.Labels)-1 && l.Max != nil:
			return fmt.Errorf("scoring.labels: the last label (%q) must have no max, to cover every score", l.Name)
		case i > 0 && l.Max != nil && s.Labels[i-1].Max != nil && *l.Max <= *s.Labels[i-1].Max:
			return fmt.Errorf("scoring.labels: %q must have a higher max than the label before it", l.Name)
		}
		names[l.Name] = true
	}
	for i := range s.Kinds {
		for j, e := range s.Kinds[i].Extensions {
			s.Kinds[i].Extensions[j] = strings.ToLower(e)
		}
	}
	return nil
}

// kindOf returns the first kind that matches the file, or nil. Safe on a nil Scoring.
func (s *Scoring) kindOf(path, content string) *Kind {
	if s == nil {
		return nil
	}
	ext := extOf(path)
	for i := range s.Kinds {
		k := &s.Kinds[i]
		if !slices.Contains(k.Extensions, ext) {
			continue
		}
		if len(k.Contains) == 0 || slices.ContainsFunc(k.Contains, func(c string) bool { return strings.Contains(content, c) }) {
			return k
		}
	}
	return nil
}

// target returns the lowercase base name of the first file literal on a line, or "".
func (s *Scoring) target(line string) string {
	if s == nil || s.targetRe == nil {
		return ""
	}
	m := s.targetRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return strings.ToLower(filepath.Base(strings.ReplaceAll(m[1], `\`, "/")))
}

// dataType prefers the extension of the target file, then the extractor's own type.
func (s *Scoring) dataType(e *Extractor, target string) string {
	if s != nil && !e.FixedType {
		if t, ok := s.TypeByExtension[strings.TrimPrefix(filepath.Ext(target), ".")]; ok {
			return t
		}
	}
	return cmp.Or(e.DataType, "file")
}

func (e *Extractor) hasTag(tag string) bool { return slices.Contains(e.Tags, tag) }

// FileScore is the score of one file with the findings that explain it.
type FileScore struct {
	File     string
	Kind     string
	Score    int    // only used to order files; the report shows Label
	Label    string // qualitative level, see Scoring.label
	Findings []Finding
}

// score turns the findings of scoring extractors into one score per file.
func score(cfg *Config, findings []Finding) []*FileScore {
	// One finding per line: the heaviest one, the first rule winning ties.
	type lineKey struct {
		file       string
		cell, line int
	}
	index := map[lineKey]int{}
	var picked []Finding
	for _, f := range findings {
		k := lineKey{f.File, f.Cell, f.Line}
		if i, ok := index[k]; ok {
			if f.Ex.Points > picked[i].Ex.Points {
				picked[i] = f
			}
			continue
		}
		index[k] = len(picked)
		picked = append(picked, f)
	}

	// Fill target and type.
	reads := map[string]bool{}
	var kept []Finding
	for _, f := range picked {
		f.Target = cfg.Scoring.target(f.Context)
		f.DataType = cfg.Scoring.dataType(f.Ex, f.Target)
		if f.Ex.hasTag(tagReads) && f.Target != "" {
			reads[f.Target] = true
		}
		kept = append(kept, f)
	}

	bonus := 0
	if cfg.Handoff != nil {
		bonus = cfg.Handoff.Bonus
	}
	byFile := map[string]*FileScore{}
	var order []*FileScore
	for _, f := range kept {
		if f.Ex.hasTag(tagWrites) && f.Target != "" && reads[f.Target] {
			f.Handoff = true
		}
		fs := byFile[f.File]
		if fs == nil {
			fs = &FileScore{File: f.File}
			if f.Kind != nil {
				fs.Kind = f.Kind.Name
			}
			byFile[f.File] = fs
			order = append(order, fs)
		}
		fs.Findings = append(fs.Findings, f)
	}

	for _, fs := range order {
		byKind, fixed, factor := 0, 0, 0
		if k := fs.Findings[0].Kind; k != nil {
			factor = k.Factor
		}
		for _, f := range fs.Findings {
			pts := f.Ex.Points
			if f.Handoff {
				pts += bonus
			}
			if f.Ex.ByKind {
				byKind += pts
			} else {
				fixed += pts * *f.Ex.Sign
			}
		}
		if cfg.Scoring != nil && cfg.Scoring.Cap > 0 {
			byKind = min(byKind, cfg.Scoring.Cap)
		}
		fs.Score = factor*byKind + fixed
		fs.Label = cfg.Scoring.label(fs.Score)
	}
	return order
}
