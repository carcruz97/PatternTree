// PatternTree (merged with urlscan): one report of a project. For each file it shows the type, the
// JSON structure, the imports, the classes, functions and loops, the components (SDK and API, logic,
// logs), the URLs it uses (each one checked), and the data it loads and writes (scored as hardcoded or
// read from data). Code is parsed once with tree-sitter; the rules files say what the extractors look for.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"patterntree/detector"
)

func main() {
	details := flag.Bool("details", false, "details report: show the selected code portions, every PASS of the criteria and every piece of evidence of the stack")
	help := flag.Bool("help", false, "show this help")
	var rubric optionalDir
	flag.Var(&rubric, "rubric", "write reporte.txt, reporte_detalles.txt and rubrica/ (one CSV per criterion C1–C8) instead of printing; -rubric=dir picks the folder (default "+defaultOutDir+")")
	flag.Usage = func() {
		out := flag.CommandLine.Output()
		fmt.Fprintln(out, "PatternTree inspects an ETL project (Python, JS/TS) and writes one report: hardcoded data, structure,")
		fmt.Fprintln(out, "criteria R1–R4, stack and endpoint check, URLs, data flows.")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Usage:")
		fmt.Fprintln(out, "  patterntree --help               This help.")
		fmt.Fprintln(out, "  patterntree [folder]            The report, by line number.")
		fmt.Fprintln(out, "  patterntree -details [folder]    The same, with the matching code and all the evidence.")
		fmt.Fprintln(out, "  patterntree -rubric [folder]     Writes reporte.txt, reporte_detalles.txt and rubrica/ (a CSV per criterion C1–C8)")
		fmt.Fprintln(out, "                                   into ./"+defaultOutDir+". The output folder is optional: -rubric=dir writes into dir instead.")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Exit code: 0 normally, 1 on an error, 2 when the verdict of the criteria is FAIL.")
		fmt.Fprintln(out, "Scans the current directory when no folder is given.")
	}
	flag.Parse()
	if *help {
		flag.Usage()
		return
	}

	root := "."
	if flag.NArg() > 0 {
		root = flag.Arg(0)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		fail(err)
	}
	if _, err := os.Stat(root); err != nil {
		fail(err)
	}

	cfg, err := loadConfig(nil)
	if err != nil {
		fail(err)
	}

	p := analyze(root, cfg)
	p.showCode = *details
	if rubric.set {
		written, err := p.writeOutputs(rubric.dir)
		if err != nil {
			fail(err)
		}
		for _, w := range written {
			fmt.Println("wrote", w)
		}
	} else {
		fmt.Print(p.render())
	}
	if rep := p.criteria(); rep != nil && rep.Verdict == stFail {
		os.Exit(exitFail)
	}
}

// defaultOutDir is where -rubric writes when no folder is given.
const defaultOutDir = "salida"

// optionalDir is the -rubric flag. It is a boolean flag whose value may be a folder, so that
// "-rubric" alone uses the default folder and "-rubric=dir" picks one ("-rubric=false" turns it off).
type optionalDir struct {
	set bool
	dir string
}

func (o *optionalDir) String() string { return o.dir }

func (o *optionalDir) IsBoolFlag() bool { return true }

func (o *optionalDir) Set(v string) error {
	switch v {
	case "false":
		o.set, o.dir = false, ""
	case "true", "":
		o.set, o.dir = true, defaultOutDir
	default:
		o.set, o.dir = true, v
	}
	return nil
}

// exitFail is the exit code when the criteria verdict is FAIL (a critical criterion or the endpoint
// check), so a CI job or a pre-commit hook can stop on it. 0 is any other verdict; 1 is an error.
const exitFail = 2

// analyze scans the project and gathers what the report needs. Classes, subclasses, URL statuses and
// data handoffs need every file, so the files are inspected first and judged afterwards.
func analyze(root string, cfg *Config) *project {
	reports, tree, env, walkDone := scanProject(root, cfg)
	p := &project{root: root, cfg: cfg, idx: detector.NewIndex(), tree: tree, env: env}
	for r := range reports {
		p.reports = append(p.reports, r)
	}
	<-walkDone
	sort.Slice(p.reports, func(i, j int) bool { return p.reports[i].path < p.reports[j].path })
	p.unit = p.unitPathSet() // only the Actor folder is judged; the rest is listed but not scored

	var listed, scored []Finding
	for _, r := range p.reports {
		if p.outsideUnit(r.path) {
			continue
		}
		p.idx.Merge(r.facts)
		for _, f := range r.findings {
			if notData(f) {
				continue
			}
			if f.Ex.Points > 0 {
				scored = append(scored, f)
			} else {
				listed = append(listed, f)
			}
		}
	}
	p.statuses = verifyAll(cfg, listed)
	p.scores = score(cfg, scored)
	sort.SliceStable(p.scores, func(i, j int) bool {
		if p.scores[i].Score != p.scores[j].Score {
			return p.scores[i].Score < p.scores[j].Score
		}
		return p.scores[i].File < p.scores[j].File
	})
	p.byFile = make(map[string]*FileScore, len(p.scores))
	for _, sc := range p.scores {
		p.byFile[sc.File] = sc
	}
	return p
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "❌", err)
	os.Exit(1)
}
