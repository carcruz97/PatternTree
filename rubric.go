package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// The -rubric folder: the three outputs of one run.
//
//	reporte.txt            the report without details
//	reporte_detalles.txt   the report with the matching code and all the evidence (-details)
//	rubrica/               the rubric: 00_resumen.csv and one CSV per criterion C1–C8
//
// Each criterion CSV has the rule in words, the table of allowed and forbidden things (rubric_rules.go),
// the sub-requirements that were checked and the findings that came out, and the result with its points.
// The CSV is UTF-8 with a byte order mark so that Excel shows the accents.

// rubricFileNames are the names of the CSV files, one per criterion.
var rubricFileNames = map[string]string{
	"C1": "C1_punto_de_entrada", "C2": "C2_datos_por_sdk", "C3": "C3_sin_bucles_anidados", "C4": "C4_sin_entrenamiento",
	"C5": "C5_artefacto", "C6": "C6_secretos", "C7": "C7_tests", "C8": "C8_sin_sobreingenieria",
}

// rubricSource is the measure of the tool each criterion comes from, when it is one of R1–R4.
var rubricSource = map[string]string{"C1": "R4", "C2": "R1", "C4": "R2", "C5": "R3"}

// statusES is how a status reads in the rubric.
var statusES = map[string]string{
	stPass: "cumple", stFail: "no cumple", stManual: "revisar a mano", stNA: "no aplica", stClue: "indicio (no suma)",
}

var rubricHeader = []string{"criterio", "titulo", "tipo", "regla", "estado", "puntos", "archivo", "linea", "detalle"}

// rubricRow is one line of a criterion CSV. kind is REGLA, PERMITIDO, PROHIBIDO, REQUISITO, HALLAZGO or RESULTADO.
type rubricRow struct {
	kind, rule, status, file, detail string
	points                           string
	line                             int
}

// writeOutputs writes the three outputs into dir and returns the files written, in order.
func (p *project) writeOutputs(dir string) ([]string, error) {
	rep := p.criteria()
	if rep == nil || rep.Grade == nil {
		return nil, fmt.Errorf("the rules define no criteria: there is nothing to write")
	}
	if err := os.MkdirAll(filepath.Join(dir, "rubrica"), 0o755); err != nil {
		return nil, err
	}
	var written []string
	save := func(name, content string) error {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
		written = append(written, path)
		return nil
	}
	saved := p.showCode
	defer func() { p.showCode = saved }()
	p.showCode = false
	if err := save("reporte.txt", p.render()); err != nil {
		return written, err
	}
	p.showCode = true
	if err := save("reporte_detalles.txt", p.render()); err != nil {
		return written, err
	}
	p.showCode = saved

	files, err := p.rubricFiles(rep)
	if err != nil {
		return written, err
	}
	for _, f := range files {
		path := filepath.Join(dir, "rubrica", f.name)
		if err := os.WriteFile(path, f.data, 0o644); err != nil {
			return written, err
		}
		written = append(written, path)
	}
	return written, nil
}

type rubricFile struct {
	name string
	data []byte
}

// rubricFiles builds the summary and the eight criterion files.
func (p *project) rubricFiles(rep *critReport) ([]rubricFile, error) {
	rules := p.cfg.Criteria
	unit := p.codeFiles()
	var out []rubricFile

	sum := [][]string{{"criterio", "titulo", "estado", "puntos", "motivo"}}
	for _, it := range rep.Grade.Items {
		sum = append(sum, []string{it.ID, p.rubricTitle(it.ID), statusES[it.Status], costText(it.Half), it.Why})
	}
	capped := ""
	if rep.Grade.Capped {
		capped = " (con tope: C1 no cumple)"
	}
	sum = append(sum, []string{"TOTAL", "puntos perdidos", "", strconv.Itoa(rep.Grade.Lost),
		fmt.Sprintf("Nota %d de %d (%d = máxima calidad de software, 0 = mínima)%s", rep.Grade.Grade, rep.Grade.Scale, rep.Grade.Scale, capped)})
	data, err := csvBytes(sum)
	if err != nil {
		return nil, err
	}
	out = append(out, rubricFile{"00_resumen.csv", data})

	for _, gi := range rules.Grade.Criteria {
		var table [][]string
		table = append(table, rubricHeader)
		title := p.rubricTitle(gi.ID)
		for _, r := range p.rubricRows(gi.ID, rep, unit) {
			points := r.points
			line := ""
			if r.line > 0 {
				line = strconv.Itoa(r.line)
			}
			status := ""
			if r.status != "" {
				status = statusES[r.status]
			}
			table = append(table, []string{gi.ID, title, r.kind, r.rule, status, points, r.file, line, r.detail})
		}
		data, err := csvBytes(table)
		if err != nil {
			return nil, err
		}
		out = append(out, rubricFile{rubricFileNames[gi.ID] + ".csv", data})
	}
	return out, nil
}

// rubricTitle is the title of a criterion in Spanish, or the one of the grade rules without a rubric.
func (p *project) rubricTitle(id string) string {
	if c, ok := p.cfg.Criteria.Rubric.of(id); ok && c.Title != "" {
		return c.Title
	}
	return p.cfg.Criteria.Grade.titleOf(id)
}

// rubricRows are the lines of one criterion: its rule, the allowed and forbidden things, the
// sub-requirements, the findings and the result.
func (p *project) rubricRows(id string, rep *critReport, unit []fileReport) []rubricRow {
	rub := p.cfg.Criteria.Rubric
	var rows []rubricRow
	if c, ok := rub.of(id); ok {
		rows = append(rows, rubricRow{kind: "REGLA", detail: c.Rule})
		for _, a := range c.Allowed {
			rows = append(rows, rubricRow{kind: "PERMITIDO", detail: a})
		}
		for _, f := range c.Forbidden {
			rows = append(rows, rubricRow{kind: "PROHIBIDO", detail: f})
		}
	}
	switch id {
	case "C2":
		rows = append(rows, p.sourceRows(rep, "R1")...)
		rows = append(rows, p.fixedRows()...)
	case "C3":
		rows = append(rows, p.nestedRows(unit)...)
	case "C6":
		rows = append(rows, p.secretRows()...)
	case "C7":
		rows = append(rows, p.testRows()...)
	case "C8":
		rows = append(rows, p.overRows(unit)...)
	default:
		rows = append(rows, p.sourceRows(rep, rubricSource[id])...)
	}
	for _, it := range rep.Grade.Items {
		if it.ID == id {
			rows = append(rows, rubricRow{kind: "RESULTADO", status: it.Status, points: costText(it.Half), detail: it.Why})
		}
	}
	return rows
}

// sourceRows are the sub-requirements and the findings of one measure R1–R4.
func (p *project) sourceRows(rep *critReport, source string) []rubricRow {
	rub := p.cfg.Criteria.Rubric
	var rows []rubricRow
	for _, v := range rep.Criteria {
		if v.ID != source {
			continue
		}
		for _, s := range v.Subs {
			rows = append(rows, rubricRow{kind: "REQUISITO", rule: s.ID, status: s.Status, detail: rub.requirement(s.ID, s.Title) + " — " + s.Summary})
			for _, it := range s.Items {
				if it.Status == stPass {
					continue
				}
				rows = append(rows, rubricRow{kind: "HALLAZGO", rule: s.ID, status: it.Status, file: it.File, line: it.Line, detail: it.Text})
			}
		}
	}
	return rows
}

// fixedRows are the fixed data and the intermediate files of the Actor (second half of C2).
func (p *project) fixedRows() []rubricRow {
	kinds := map[string]string{"fixed data": "dato fijo en el código", "fixed table": "tabla de datos fija en el código", "intermediate file": "archivo intermedio"}
	rows := []rubricRow{{kind: "REQUISITO", rule: "C2", status: stPass, detail: p.cfg.Criteria.Rubric.requirement("C2.datos", "Sin datos fijos ni archivos intermedios en el Actor")}}
	hits := p.fixedDataHits()
	if len(hits) > 0 {
		rows[0].status = stManual
	}
	for _, h := range hits {
		rows = append(rows, rubricRow{kind: "HALLAZGO", rule: "C2", status: stManual, file: h.file, line: h.line, detail: kinds[h.kind] + " (" + h.text + "): revisar a mano"})
	}
	return rows
}

// nestedRows are the functions of the unit with two loop levels or more (C3); the tests are left out.
func (p *project) nestedRows(unit []fileReport) []rubricRow {
	var rows []rubricRow
	for _, r := range unit {
		if isTestPath(r.path) {
			continue
		}
		for _, s := range functionsOf(r.symbols) {
			if s.loops >= 2 {
				rows = append(rows, rubricRow{kind: "HALLAZGO", rule: "C3", status: stFail, file: p.name(r.path), line: s.line,
					detail: fmt.Sprintf("la función %s tiene %d niveles de bucles", s.name, s.loops)})
			}
		}
	}
	return rows
}

// secretRows are the URLs where the report had to hide a token or a webhook id (C6).
func (p *project) secretRows() []rubricRow {
	var rows []rubricRow
	for _, r := range p.reports {
		for _, f := range urlFindings(r) {
			if shown := redact(f.Value); shown != f.Value {
				rows = append(rows, rubricRow{kind: "HALLAZGO", rule: "C6", status: stManual, file: p.name(r.path), line: f.Line,
					detail: "URL con un token o un id de webhook oculto (confirmar que sea un marcador de posición): " + shown})
			}
		}
	}
	return rows
}

// testRows are the test files and whether each one imports a module of the project (C7).
func (p *project) testRows() []rubricRow {
	var rows []rubricRow
	local := p.localNames()
	for _, r := range p.reports {
		if r.crit == nil || !isTestPath(r.path) {
			continue
		}
		if p.importsLocal(r, local) {
			rows = append(rows, rubricRow{kind: "HALLAZGO", rule: "C7", status: stPass, file: p.name(r.path), detail: "importa un módulo del proyecto"})
		} else {
			rows = append(rows, rubricRow{kind: "HALLAZGO", rule: "C7", status: stManual, file: p.name(r.path), detail: "no importa ningún módulo del proyecto"})
		}
	}
	return rows
}

// csvBytes writes the table as CSV with a UTF-8 byte order mark.
func csvBytes(table [][]string) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(table); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// overRows are the signs of over-engineering of the unit (C8).
func (p *project) overRows(unit []fileReport) []rubricRow {
	var rows []rubricRow
	for _, h := range p.overEngineeringHits(unit) {
		rows = append(rows, rubricRow{kind: "HALLAZGO", rule: "C8", status: stManual, file: h.file, line: h.line, detail: h.kind + " (" + h.name + "): revisar a mano"})
	}
	return rows
}
