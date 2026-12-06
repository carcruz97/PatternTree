package main

import (
	"os"
	"path/filepath"
	"strings"
)

// The unit the criteria judge is the Actor, not the whole repository. An Actor is a folder that has
// the default Actor structure: a .actor/ folder next to its code (src/, main.py, the training that
// lives inside it). Whatever sits outside every Actor folder is not read, unless the code of an Actor
// imports it: then it is part of what the Actor runs, and the class and import index of the project
// (the same one that finds the local modules) is what proves the dependency.
//
// A project with no .actor/ folder has no Actor to delimit, so every file stays in scope.

// actorRoots are the folders of the project that hold a .actor/ folder, found from the code files.
func (p *project) actorRoots(files []fileReport) []string {
	seen := map[string]bool{}
	var roots []string
	for _, r := range files {
		for dir := filepath.Dir(r.path); strings.HasPrefix(dir, p.root); dir = filepath.Dir(dir) {
			if !seen[dir] {
				seen[dir] = true
				if st, err := os.Stat(filepath.Join(dir, ".actor")); err == nil && st.IsDir() {
					roots = append(roots, dir)
				}
			}
			if dir == p.root || dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return roots
}

// inside reports whether a path is inside one of the folders.
func inside(path string, roots []string) bool {
	for _, root := range roots {
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// unitFiles keeps the files of the Actor folders plus the files outside them that an Actor imports
// (directly or through other imported files). It also returns the files left out.
func (p *project) unitFiles(files []fileReport) (kept, left []fileReport) {
	roots := p.actorRoots(files)
	if len(roots) == 0 {
		return files, nil
	}
	in := make([]bool, len(files))
	for i, r := range files {
		in[i] = inside(r.path, roots)
	}
	for changed := true; changed; {
		changed = false
		for i, r := range files {
			if in[i] {
				continue
			}
			for j, s := range files {
				if in[j] && importsFile(s, r, p.root) {
					in[i], changed = true, true
					break
				}
			}
		}
	}
	for i, r := range files {
		if in[i] {
			kept = append(kept, r)
		} else {
			left = append(left, r)
		}
	}
	return kept, left
}

// importsFile reports whether the file `from` imports (and uses) the file `to`: the module path of the
// import is the path of `to` without extension, or ends with it, as in `entrenamiento.comparar_modelos`.
func importsFile(from, to fileReport, root string) bool {
	rel, err := filepath.Rel(root, to.path)
	if err != nil {
		return false
	}
	target := strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel))
	target = strings.TrimSuffix(target, "/__init__")
	for _, ni := range from.crit.imports {
		if ni.State != "used" || strings.HasPrefix(ni.Module, ".") {
			continue // a relative import stays in its own folder
		}
		mod := strings.Trim(strings.ReplaceAll(ni.Module, ".", "/"), "/")
		if mod != "" && (target == mod || strings.HasSuffix(target, "/"+mod)) {
			return true
		}
	}
	return false
}
