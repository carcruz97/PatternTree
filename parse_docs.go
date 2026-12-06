package main

import (
	"encoding/json"
	"path/filepath"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// A document is the text an extractor reads. Plain files are one document; a notebook (.ipynb)
// is one document per code cell, so lines and comments behave as in the original code.
type document struct {
	Cell    int // 1-based cell position in a notebook, 0 for plain files
	Text    string
	lines   []string
	cleaned map[string]string

	// Tree-sitter state (see parse_tree.go). lang is "" when the file has no grammar.
	lang        string
	tree        *sitter.Tree
	parsed      []byte // the text that was parsed; same offsets as Text
	parseFailed bool
}

func newDocument(cell int, text, lang string) *document {
	return &document{Cell: cell, Text: text, lines: strings.Split(text, "\n"), cleaned: map[string]string{}, lang: lang}
}

// view returns the text with comments blanked using the given style ("" = untouched).
// Blanked characters become spaces and newlines stay, so line numbers do not change.
func (d *document) view(style string) string {
	if style == "" {
		return d.Text
	}
	if c, ok := d.cleaned[style]; ok {
		return c
	}
	// The syntax tree knows what is a comment; the hand-written scanner is the fallback for
	// files without a grammar or that could not be parsed.
	c, ok := d.tsComments()
	if !ok {
		c = stripComments(d.Text, style)
	}
	d.cleaned[style] = c
	return c
}

// documentsOf splits a file into documents. To read another container format, add a case here.
func documentsOf(path, content string) []*document {
	lang := languageOf(path)
	if strings.ToLower(filepath.Ext(path)) != ".ipynb" {
		return []*document{newDocument(0, content, lang)}
	}
	var nb struct {
		Cells []struct {
			CellType string          `json:"cell_type"`
			Source   json.RawMessage `json:"source"`
		} `json:"cells"`
	}
	if json.Unmarshal([]byte(content), &nb) != nil {
		return nil
	}
	var docs []*document
	for i, c := range nb.Cells {
		if c.CellType == "code" {
			docs = append(docs, newDocument(i+1, cellText(c.Source), lang))
		}
	}
	return docs
}

// cellText handles both notebook source encodings: a string or a list of lines.
func cellText(raw json.RawMessage) string {
	var lines []string
	if json.Unmarshal(raw, &lines) == nil {
		return strings.Join(lines, "")
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// Comment styles accepted by an extractor's "comments" field. "auto" takes the style of each
// document's language: Python for Python and notebooks, slash for the JavaScript family.
const (
	commentsPython = "python" // # comments and docstrings
	commentsSlash  = "slash"  // // and /* */ comments
	commentsAuto   = "auto"
)

// commentStyleFor resolves the comment style of an extractor for one document.
func (e *Extractor) commentStyleFor(d *document) string {
	if e.Comments != commentsAuto {
		return e.Comments
	}
	if d.lang == "python" {
		return commentsPython
	}
	return commentsSlash
}

// stripComments blanks comments with spaces and keeps string literals intact.
// In the python style, a docstring (a triple-quoted string that starts its own line right after
// a ":" or at the top of the file) is blanked too; any other triple-quoted string is kept, so SQL
// assigned to a variable or passed as an argument is still visible.
func stripComments(src, style string) string {
	py := style == commentsPython
	out := []byte(src)
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		switch {
		case py && c == '#', !py && c == '/' && i+1 < n && src[i+1] == '/':
			end := n
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				end = i + j
			}
			blankRange(out, i, end)
			i = end
		case !py && c == '/' && i+1 < n && src[i+1] == '*':
			end := n
			if j := strings.Index(src[i+2:], "*/"); j >= 0 {
				end = i + 2 + j + 2
			}
			blankRange(out, i, end)
			i = end
		case py && (strings.HasPrefix(src[i:], `"""`) || strings.HasPrefix(src[i:], `'''`)):
			q := src[i : i+3]
			end := n
			if j := strings.Index(src[i+3:], q); j >= 0 {
				end = i + 3 + j + 3
			}
			if isDocstringStart(out, i) {
				blankRange(out, i, end)
			}
			i = end
		case c == '"' || c == '\'' || (!py && c == '`'):
			j := i + 1
			for j < n && src[j] != c && (c == '`' || src[j] != '\n') {
				if src[j] == '\\' && j+1 < n {
					j++
				}
				j++
			}
			i = min(j+1, n)
		default:
			i++
		}
	}
	return string(out)
}

// isDocstringStart reports whether the triple quote at i opens its line and follows a ":" or the
// start of the text. It reads the already-blanked output, so comments before it do not count.
func isDocstringStart(out []byte, i int) bool {
	j := i - 1
	for j >= 0 && (out[j] == ' ' || out[j] == '\t') {
		j--
	}
	if j >= 0 && out[j] != '\n' {
		return false // something else precedes it on the same line
	}
	for j >= 0 && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
		j--
	}
	return j < 0 || out[j] == ':'
}
