package detector

import (
	"fmt"
	"strings"
	"unicode"
)

// tag is a classification with its evidence.
type tag struct {
	kind   string // "validation" or "process"
	source string // "import" (high confidence) or "name" (heuristic)
	detail string // module or word that gave the hint
}

var (
	validationModules = set("pydantic", "marshmallow", "attr", "attrs", "enum",
		"zod", "yup", "joi", "class-validator", "ajv", "cerberus")
	processModules = set("threading", "multiprocessing", "concurrent", "asyncio",
		"worker_threads", "child_process", "cluster")

	// Known bases even when the import is not resolved (e.g. inheriting from a file not indexed).
	knownBases = map[string]string{
		"BaseModel": "validation", "Enum": "validation", "IntEnum": "validation", "StrEnum": "validation",
		"Thread": "process", "Process": "process",
	}

	// Hints by whole word, not by substring.
	validationHints = set("validate", "validator", "validators", "schema", "valid", "check", "clean", "enum")
	processHints    = set("run", "execute", "handle", "start", "thread", "process", "worker", "task")
)

// topModule: "pydantic.v1" -> "pydantic", "zod/v4" -> "zod", relative paths ("./x", ".x") -> "".
func topModule(mod string) string {
	if strings.HasPrefix(mod, ".") {
		return ""
	}
	parts := strings.FieldsFunc(mod, func(r rune) bool { return r == '.' || r == '/' })
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

// tokens splits a name into words: "BaseModel" -> [base model], "is_valid" -> [is valid].
func tokens(s string) []string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if i > 0 && unicode.IsUpper(r) && unicode.IsLower(rs[i-1]) {
			b.WriteRune(' ')
		}
		if unicode.IsLetter(r) {
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(' ')
		}
	}
	return strings.Fields(b.String())
}

// tagSet collects at most one tag per kind: the first evidence wins.
type tagSet struct {
	out  []tag
	seen map[string]bool
}

func (s *tagSet) add(t tag) {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	if !s.seen[t.kind] {
		s.seen[t.kind] = true
		s.out = append(s.out, t)
	}
}

// byImport tags by a resolved import (high confidence).
func (s *tagSet) byImport(mod string) {
	switch top := topModule(mod); {
	case validationModules[top]:
		s.add(tag{"validation", "import", mod})
	case processModules[top]:
		s.add(tag{"process", "import", mod})
	}
}

// byNames tags by the words in the names (heuristic).
func (s *tagSet) byNames(names ...string) {
	for _, n := range names {
		for _, tok := range tokens(n) {
			if validationHints[tok] {
				s.add(tag{"validation", "name", tok})
			}
			if processHints[tok] {
				s.add(tag{"process", "name", tok})
			}
		}
	}
}

// describeTags writes each tag with its evidence, or "none".
func describeTags(ts []tag) string {
	if len(ts) == 0 {
		return "none"
	}
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = fmt.Sprintf("%s (%s: %s)", t.kind, t.source, t.detail)
	}
	return strings.Join(parts, ", ")
}

// ClassType returns the type tags of a class, with the evidence of each one.
func ClassType(c *ClassInfo) string {
	return describeTags(classTags(c))
}

// FuncType returns the type tags of a function, with the evidence of each one.
func FuncType(f *FuncInfo) string {
	return describeTags(funcTags(f))
}

// classTags gives priority to resolved imports and uses names only as a fallback.
func classTags(c *ClassInfo) []tag {
	var s tagSet
	var names []string
	for _, b := range c.Bases {
		if mod, ok := c.imports[FirstSegment(b.local())]; ok {
			s.byImport(mod)
		}
		if k, ok := knownBases[b.name]; ok {
			s.add(tag{k, "name", b.name})
		}
		names = append(names, b.name)
	}
	s.byNames(append(names, c.Methods...)...)
	return s.out
}

// funcTags is the same for a function: the imports its body uses, then its name.
func funcTags(f *FuncInfo) []tag {
	var s tagSet
	for _, pkg := range f.refs {
		s.byImport(pkg)
	}
	s.byNames(f.Name)
	return s.out
}

// FirstSegment returns the root of a dotted name: "pandas" for "pandas.DataFrame".
func FirstSegment(s string) string {
	return strings.SplitN(s, ".", 2)[0]
}
