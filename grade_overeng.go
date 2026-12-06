package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// C8 is over-engineering: code that exists and nobody needs. The tool reads what it already counts (the
// uses of each function and class, the methods, the subclasses) and looks for four signs:
//
//	dead function      a function that nothing refers to
//	dead class         a class without bases that nothing refers to
//	class as function  a class without state (no __init__), without bases or subclasses, with one method
//	deep inheritance   a class with three generations of subclasses or more
//
// A class with bases is left out of the first three: it may be a hook of a framework or the class that a
// saved model needs to be opened. The signs are only a warning: with a few it is a manual review (1 point)
// and with many it is a failure (2 points).
const (
	overFailFrom   = 4 // hits from which C8 is a failure
	overDeepLevels = 3 // generations of subclasses that count as deep
)

// overHit is one sign of over-engineering.
type overHit struct {
	file string
	line int
	kind string
	name string
}

// notDead are the names that something outside the code calls: the entry points and the hooks.
var notDead = map[string]bool{"main": true, "handler": true, "lambda_handler": true, "app": true, "run": true, "setup": true, "teardown": true, "pageFunction": true}

// overEngineeringHits are the signs of over-engineering in the files of the unit (tests, scripts and
// the files that only start the Actor are left out).
func (p *project) overEngineeringHits(unit []fileReport) []overHit {
	var hits []overHit
	for _, r := range unit {
		name := p.name(r.path)
		base := filepath.Base(name)
		if r.facts == nil || isTestPath(r.path) || isClientScript(name) || base == "__init__.py" || base == "__main__.py" {
			continue
		}
		lines := sourceLines(r.path)
		for _, f := range r.facts.Funcs {
			if p.idx.DefCount(f.Name) != 1 || p.idx.UseCount(f.Name) > 0 || notDead[f.Name] ||
				strings.HasPrefix(f.Name, "__") || strings.HasPrefix(f.Name, "test") || exposed(lines, f.Line) {
				continue
			}
			hits = append(hits, overHit{name, f.Line, "dead function", f.Name})
		}
		for _, c := range r.facts.Classes {
			if p.idx.DefCount(c.Name) != 1 {
				continue
			}
			if d := p.idx.DepthBelow(c.Name); d >= overDeepLevels {
				hits = append(hits, overHit{name, c.Line, fmt.Sprintf("inheritance of %d levels", d+1), c.Name})
			}
			if len(c.Bases) > 0 || exposed(lines, c.Line) {
				continue
			}
			if p.idx.UseCount(c.Name) == 0 {
				hits = append(hits, overHit{name, c.Line, "dead class", c.Name})
				continue
			}
			methods, init := 0, false
			for _, m := range c.Methods {
				switch {
				case m == "__init__":
					init = true
				case !strings.HasPrefix(m, "__"):
					methods++
				}
			}
			if methods == 1 && !init && len(p.idx.Children[c.Name]) == 0 {
				hits = append(hits, overHit{name, c.Line, "class without state and with one method (a function is enough)", c.Name})
			}
		}
	}
	return hits
}

// judgeOverEngineering is C8: a manual review with a few signs and a failure with many.
func (p *project) judgeOverEngineering(unit []fileReport) (string, string) {
	hits := p.overEngineeringHits(unit)
	switch {
	case len(hits) == 0:
		return stPass, "no dead code, no stateless one-method classes, no deep inheritance"
	case len(hits) >= overFailFrom:
		h := hits[0]
		return stFail, fmt.Sprintf("%s of over-engineering · first: %s:%d %s %s", plural(len(hits), "sign"), h.file, h.line, h.kind, h.name)
	}
	h := hits[0]
	return stManual, fmt.Sprintf("%s of over-engineering · first: %s:%d %s %s", plural(len(hits), "sign"), h.file, h.line, h.kind, h.name)
}

// sourceLines is the text of a file by line, or nothing if it cannot be read.
func sourceLines(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(string(b), "\n")
}

// exposed tells a definition that something outside the code can reach: a decorated function (a route, a
// fixture) or an export in JavaScript. Line is 1-based.
func exposed(lines []string, line int) bool {
	if line < 1 || line > len(lines) {
		return false
	}
	if strings.Contains(lines[line-1], "export ") {
		return true
	}
	return line >= 2 && strings.HasPrefix(strings.TrimSpace(lines[line-2]), "@")
}
