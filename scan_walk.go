package main

// Scanner: one walk of the project. It builds the tree of entries, counts the environment folders
// without analyzing them, and queues the regular files for the workers that analyze them.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const queueSize = 256

type node struct {
	isDir    bool
	skipped  bool // an environment or build folder: listed in the tree, not analyzed
	children map[string]*node
}

// scanProject walks the project, builds the tree, and analyzes the files in parallel.
// It returns the report channel, the tree (complete once walkDone is closed), the environments
// found, and the end-of-walk signal.
func scanProject(root string, cfg *Config) (<-chan fileReport, *node, *devEnv, <-chan struct{}) {
	paths := make(chan string, queueSize)
	reports := make(chan fileReport, queueSize)
	tree := &node{isDir: true, children: map[string]*node{}}
	walkDone := make(chan struct{})
	env := &devEnv{exts: map[string]int{}}

	go func() {
		defer close(walkDone)
		defer close(paths)
		walk(root, cfg, tree, env, paths)
	}()

	var workers sync.WaitGroup
	for range runtime.NumCPU() {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for p := range paths {
				reports <- inspectFile(p, cfg)
			}
		}()
	}
	go func() {
		workers.Wait()
		close(reports)
	}()

	return reports, tree, env, walkDone
}

// walk is the only folder traversal of the project. It records every entry in the tree and queues
// the regular files. Skipped folders are never entered: they are only counted.
func walk(root string, cfg *Config, tree *node, env *devEnv, paths chan<- string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(os.Stderr, "⚠️  %v\n", err)
			return nil
		}
		if p == root {
			return nil
		}
		if d.IsDir() && isDevEnv(p, d.Name(), cfg.omitted) {
			insert(tree, root, p, true).skipped = true
			env.add(root, p)
			return filepath.SkipDir
		}
		insert(tree, root, p, d.IsDir())
		if d.Type().IsRegular() {
			paths <- p
		}
		return nil
	})
}

// devEnvNames are the folders no analysis enters: environments, caches and build output. The rules
// files may name more (omitDirectories); both lists are skipped.
var devEnvNames = map[string]bool{
	"venv": true, ".venv": true, "env": true, ".env": true, "__pypackages__": true,
	"node_modules": true, ".npm": true, ".pnpm": true, ".pnpm-store": true,
	".bun": true, ".uv": true, ".conda": true,
	".git": true, "__pycache__": true, "site-packages": true,
	"dist": true, "build": true, ".next": true, "coverage": true,
}

// isDevEnv reports whether the folder is skipped: by name, or by venv and conda markers.
func isDevEnv(p, name string, omitted map[string]bool) bool {
	if omitted[name] {
		return true
	}
	for _, mark := range []string{"pyvenv.cfg", "conda-meta"} {
		if _, err := os.Stat(filepath.Join(p, mark)); err == nil {
			return true
		}
	}
	return false
}

// devEnv accumulates the skipped folders found and their files by extension.
type devEnv struct {
	dirs  []string
	files int
	exts  map[string]int
}

// add counts the files in the skipped folder without analyzing them.
func (e *devEnv) add(root, dir string) {
	e.dirs = append(e.dirs, displayPath(root, dir))
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		e.files++
		ext := extOf(p)
		if ext == "" {
			ext = "(no extension)"
		}
		e.exts[ext]++
		return nil
	})
}

// extCounts lists the extensions of the skipped files, most frequent first.
func (e *devEnv) extCounts() []string {
	exts := keysByCount(e.exts)
	parts := make([]string, 0, len(exts))
	for _, ext := range exts {
		parts = append(parts, fmt.Sprintf("%s %d", ext, e.exts[ext]))
	}
	return parts
}

// insert adds an entry to the tree, creates any missing intermediate nodes, and returns the entry.
func insert(tree *node, root, p string, isDir bool) *node {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return &node{}
	}
	current := tree
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = current.child(part)
	}
	current.isDir = isDir
	return current
}

// child returns the child with that name, creating it if it does not exist.
func (n *node) child(name string) *node {
	if existing, ok := n.children[name]; ok {
		return existing
	}
	created := &node{children: map[string]*node{}}
	n.children[name] = created
	return created
}

// renderTree returns the tree as text, with branches and folders marked with "/".
func renderTree(n *node) string {
	var b strings.Builder
	writeTree(&b, n, "")
	return b.String()
}

// writeTree writes the children of n to b, sorted by name.
func writeTree(b *strings.Builder, n *node, prefix string) {
	names := make([]string, 0, len(n.children))
	for name := range n.children {
		names = append(names, name)
	}
	sort.Strings(names)

	for i, name := range names {
		child := n.children[name]
		connector, indent := branchFor(i == len(names)-1)
		label := name
		if child.isDir {
			label += "/"
		}
		if child.skipped {
			label += "  (skipped)"
		}
		fmt.Fprintf(b, "%s%s%s\n", prefix, connector, label)
		writeTree(b, child, prefix+indent)
	}
}

// branchFor returns the connector and the indent depending on whether this is the last child.
func branchFor(isLast bool) (connector, indent string) {
	if isLast {
		return "└── ", "    "
	}
	return "├── ", "│   "
}
