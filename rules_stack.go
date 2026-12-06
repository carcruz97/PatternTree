package main

// Rules of the stack (rules/stack.json): a table of tools. Each tool has a category and says how it
// is recognized: by an import, by a URL, by the name of a file or by a line of text. The file only says what to look
// for; score_stack.go finds it in the project. The section may appear in only one rules file.

import (
	"fmt"
	"regexp"
	"strings"
)

// StackRules is the "stack" section of a rules file.
type StackRules struct {
	// Exclusive lists roles of which a project must show exactly one: an endpoint of its own, or the
	// platform that provides it. Only the tools that name a role take part in that check.
	Exclusive []string    `json:"exclusive"`
	Tools     []StackTool `json:"tools"`
}

// StackTool is one tool and the ways to recognize it. A tool needs at least one way.
type StackTool struct {
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Imports  []string `json:"imports"` // module (or package) names; "a" also matches "a.b" and "a/b"
	URLs     string   `json:"urls"`    // regex for a URL value
	Files    []string `json:"files"`   // base names of files, compared without case
	Text     string   `json:"text"`    // regex for a line of a text file (README, Dockerfile, scripts)
	Role     string   `json:"role"`    // optional: what the tool is for in the exclusive check

	urlRe  *regexp.Regexp
	textRe *regexp.Regexp
	files  map[string]bool
}

// compile checks the table and prepares the patterns. A nil section is valid: there is no stack.
func (s *StackRules) compile() error {
	if s == nil {
		return nil
	}
	seen := map[string]bool{}
	for i := range s.Tools {
		t := &s.Tools[i]
		if t.Name == "" || t.Category == "" {
			return fmt.Errorf("stack: a tool needs a name and a category")
		}
		if seen[t.Name] {
			return fmt.Errorf("stack: tool %q is repeated", t.Name)
		}
		seen[t.Name] = true
		if len(t.Imports) == 0 && t.URLs == "" && len(t.Files) == 0 && t.Text == "" {
			return fmt.Errorf("stack: tool %q has no imports, urls, files or text", t.Name)
		}
		if t.URLs != "" {
			re, err := regexp.Compile(t.URLs)
			if err != nil {
				return fmt.Errorf("stack: tool %q: urls: %w", t.Name, err)
			}
			t.urlRe = re
		}
		if t.Text != "" {
			re, err := regexp.Compile(t.Text)
			if err != nil {
				return fmt.Errorf("stack: tool %q: text: %w", t.Name, err)
			}
			t.textRe = re
		}
		t.files = map[string]bool{}
		for _, f := range t.Files {
			t.files[strings.ToLower(f)] = true
		}
	}
	roles := map[string]bool{}
	for _, t := range s.Tools {
		roles[t.Role] = true
	}
	for _, role := range s.Exclusive {
		if !roles[role] {
			return fmt.Errorf("stack: no tool has the role %q", role)
		}
	}
	return nil
}
