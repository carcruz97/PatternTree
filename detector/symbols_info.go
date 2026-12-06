// Package detector finds classes and functions in already parsed files and classifies them:
// inheritance, subclasses, uses, and a type tag (validation or process).
// Extract reads one file with no shared state; Index.Merge joins the results of all files.
package detector

import (
	"fmt"
	"sort"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// baseRef is a base class as it appears in the code.
type baseRef struct {
	name string // unqualified name: "Base" in mod.Base
	qual string // qualifier: "mod" in mod.Base, or "" if none
}

// local is the name the base is bound to in the file: the qualifier when there is one, else the name.
func (b baseRef) local() string {
	if b.qual != "" {
		return b.qual
	}
	return b.name
}

type ClassInfo struct {
	Name, File string
	Line       int
	Bases      []baseRef
	Methods    []string
	imports    map[string]string // local name -> root package, for the whole file
}

type FuncInfo struct {
	Name, File string
	Line       int
	refs       []string // root packages of the imported names the body uses
}

// counts are the mention and use tallies. They have the same shape for one file (Facts) and for
// the whole project (Index), so the fields live in one place instead of being repeated.
type counts struct {
	Mentions map[string]int            // identifiers with that name, definitions included
	Uses     map[string]map[string]int // name -> kind of use -> count
}

func newCounts() counts {
	return counts{Mentions: map[string]int{}, Uses: map[string]map[string]int{}}
}

// Facts is what one file contributes to the index.
type Facts struct {
	Classes  []*ClassInfo
	Funcs    []*FuncInfo
	HasError bool // the tree has syntax errors: the analysis may be incomplete
	counts
}

// Extract walks the tree once and reads the classes, functions, mentions and uses of the file.
// lang is "python" or "js"; imports maps each local name an import binds to its root package.
// It touches no shared state, so workers can call it in parallel. It returns nil for another language.
func Extract(lang, file string, root *sitter.Node, src []byte, imports map[string]string) *Facts {
	lg := languages[lang]
	if lg == nil {
		return nil
	}
	f := &Facts{counts: newCounts(), HasError: root.HasError()}
	idents := map[*FuncInfo]map[string]bool{} // names each function uses, to resolve its imports at the end

	// cur is the innermost function that contains n; a class resets it, since its methods are not functions here.
	var visit func(n *sitter.Node, cur *FuncInfo)
	visit = func(n *sitter.Node, cur *FuncInfo) {
		t := n.Type()
		switch {
		case lg.isClass[t]:
			if c := lg.class(n, src, file); c != nil {
				c.imports = imports
				f.Classes = append(f.Classes, c)
			}
			cur = nil
		case lg.isFunc[t]:
			if fn := lg.function(n, src, file); fn != nil {
				f.Funcs = append(f.Funcs, fn)
				idents[fn] = map[string]bool{}
				cur = fn
			}
		case lg.isIdent[t]:
			name := n.Content(src)
			f.Mentions[name]++
			if kind := lg.usage(n, src); kind != "" {
				if f.Uses[name] == nil {
					f.Uses[name] = map[string]int{}
				}
				f.Uses[name][kind]++
			}
			if cur != nil {
				idents[cur][name] = true
			}
		}
		for i := 0; i < int(n.ChildCount()); i++ {
			visit(n.Child(i), cur)
		}
	}
	visit(root, nil)

	for fn, names := range idents {
		seen := map[string]bool{}
		for name := range names {
			if pkg, ok := imports[name]; ok && !seen[pkg] {
				seen[pkg] = true
				fn.refs = append(fn.refs, pkg)
			}
		}
		sort.Strings(fn.refs)
	}
	return f
}

// Index joins the facts of all the files, which is what the subclass and use counts need.
type Index struct {
	Classes  map[string][]*ClassInfo // name -> class definitions (there can be several)
	Funcs    map[string][]*FuncInfo  // name -> function definitions
	Children map[string][]*ClassInfo // base name -> direct subclasses
	counts
}

func NewIndex() *Index {
	return &Index{
		Classes:  map[string][]*ClassInfo{},
		Funcs:    map[string][]*FuncInfo{},
		Children: map[string][]*ClassInfo{},
		counts:   newCounts(),
	}
}

// Merge adds the facts of one file. It is not safe for concurrent use: call it from one goroutine.
func (idx *Index) Merge(f *Facts) {
	if f == nil {
		return
	}
	for _, c := range f.Classes {
		idx.Classes[c.Name] = append(idx.Classes[c.Name], c)
		for _, b := range c.Bases {
			idx.Children[b.name] = append(idx.Children[b.name], c)
		}
	}
	for _, fn := range f.Funcs {
		idx.Funcs[fn.Name] = append(idx.Funcs[fn.Name], fn)
	}
	for name, n := range f.Mentions {
		idx.Mentions[name] += n
	}
	for name, kinds := range f.Uses {
		if idx.Uses[name] == nil {
			idx.Uses[name] = map[string]int{}
		}
		for kind, n := range kinds {
			idx.Uses[name][kind] += n
		}
	}
}

// allSubclasses returns every subclass, direct and indirect.
// A <- B <- C returns [B, C]. The visited set avoids cycles.
func (idx *Index) allSubclasses(name string) []*ClassInfo {
	seen := map[*ClassInfo]bool{}
	var out []*ClassInfo
	var visit func(string)
	visit = func(n string) {
		for _, s := range idx.Children[n] {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
				visit(s.Name)
			}
		}
	}
	visit(name)
	return out
}

// DefCount is the number of definitions, classes and functions, that share this name. With more
// than one, subclasses and uses would mix different things, so they are not computed.
func (idx *Index) DefCount(name string) int {
	return len(idx.Classes[name]) + len(idx.Funcs[name])
}

// Inherits describes the bases of a class, with the package each one comes from.
func Inherits(c *ClassInfo) string {
	if len(c.Bases) == 0 {
		return "(none)"
	}
	parts := make([]string, 0, len(c.Bases))
	for _, b := range c.Bases {
		name := b.name
		if b.qual != "" {
			name = b.qual + "." + b.name
		}
		if pkg, ok := c.imports[FirstSegment(b.local())]; ok {
			name += " (from " + pkg + ")"
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, ", ")
}

// SubclassesText returns "subclasses: N (direct: M) names": every subclass, direct and indirect.
func (idx *Index) SubclassesText(name string) string {
	subs := idx.allSubclasses(name)
	out := fmt.Sprintf("subclasses: %d (direct: %d)", len(subs), len(idx.Children[name]))
	if len(subs) > 0 {
		names := make([]string, len(subs))
		for i, s := range subs {
			names[i] = s.Name
		}
		out += " " + strings.Join(names, ", ")
	}
	return out
}

// UsesText counts the uses of a name by kind, and the mentions that are neither a definition nor a
// classified use. On a class, a Python call is an instantiation. It returns "0" when there is none.
func (idx *Index) UsesText(name string, isClass bool) string {
	counts := map[string]int{}
	total := 0
	for kind, n := range idx.Uses[name] {
		if isClass && kind == "call" {
			kind = "instantiation"
		}
		counts[kind] += n
		total += n
	}
	kinds := make([]string, 0, len(counts))
	for k := range counts {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)

	parts := make([]string, 0, len(kinds)+1)
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%s %d", k, counts[k]))
	}
	if other := idx.Mentions[name] - idx.DefCount(name) - total; other > 0 {
		parts = append(parts, fmt.Sprintf("other mentions %d", other))
	}
	if len(parts) == 0 {
		return "0"
	}
	return strings.Join(parts, ", ")
}

// UseCount is how many times the code uses a name besides defining it: the uses that were classified
// (call, annotation, instantiation...) plus the other mentions. 0 means that nothing refers to it.
func (idx *Index) UseCount(name string) int {
	total := 0
	for _, n := range idx.Uses[name] {
		total += n
	}
	if other := idx.Mentions[name] - idx.DefCount(name) - total; other > 0 {
		total += other
	}
	return total
}

// DepthBelow is the number of generations of subclasses under a class: 0 without subclasses, 1 with
// children, 2 with grandchildren. A name that repeats in a cycle stops the count.
func (idx *Index) DepthBelow(name string) int {
	return idx.depthBelow(name, map[string]bool{})
}

func (idx *Index) depthBelow(name string, seen map[string]bool) int {
	if seen[name] {
		return 0
	}
	seen[name] = true
	deepest := 0
	for _, c := range idx.Children[name] {
		deepest = max(deepest, 1+idx.depthBelow(c.Name, seen))
	}
	return deepest
}
