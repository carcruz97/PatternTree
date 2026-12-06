package main

import (
	"fmt"
	"strconv"
)

// The grade is one number on a scale of 0 to 8: 8 is the highest software quality (no point lost)
// and 0 the lowest. Each of the eight criteria C1–C8 costs 0 points (PASS or NA), half a point
// (MANUAL) or one point (FAIL). The grade is 8 minus the total cost rounded up, so the points lost
// are always 8 minus the grade. A project whose entry point does not orchestrate (C1 in FAIL) cannot
// go above the cap of the rules (criteria.grade).
//
// Costs are kept in halves (0, 1 or 2 per criterion) so that the sum stays an integer.

// GradeRules is the "grade" section of the criteria rules.
type GradeRules struct {
	Scale    int              `json:"scale"`    // highest grade (best quality); the lowest is always 0
	Cap      GradeCap         `json:"cap"`      // cuts: grades that a failing criterion does not let pass
	Criteria []GradeCriterion `json:"criteria"` // the eight criteria C1–C8 with their title and the measure they come from
}

// GradeCap limits the grade when a cutting criterion fails. A grade of 0 is a real cap, so the
// absence of a cap is a missing value (nil), not a 0.
type GradeCap struct {
	WhenC1Fail *int `json:"whenC1Fail"`
}

// GradeCriterion is one of the criteria C1–C8: its title and the measure of the tool it comes from.
type GradeCriterion struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	From  string `json:"from"`
}

// gradeCriteriaIDs are the eight criteria, in order.
var gradeCriteriaIDs = []string{"C1", "C2", "C3", "C4", "C5", "C6", "C7", "C8"}

// defaultCriteria are the criteria C1–C8 used when the rules define none.
func defaultCriteria() []GradeCriterion {
	return []GradeCriterion{
		{"C1", "the entry point only orchestrates", "R4"},
		{"C2", "data through the SDK, no fixed data or intermediate files", "R1"},
		{"C3", "no nested loops", "functions with two loop levels or more (tests left out)"},
		{"C4", "no training inside the unit", "R2"},
		{"C5", "artifact present and verifiable", "R3.1–R3.5"},
		{"C6", "no exposed secrets", "URLs whose token or webhook id had to be hidden"},
		{"C7", "tests on real code", "test files that import a module of the project"},
		{"C8", "no over-engineering", "dead code, stateless one-method classes and deep inheritance"},
	}
}

// defaultGrade is the scale of 0 to 8 used when the rules define none.
func defaultGrade() GradeRules {
	three := 3
	return GradeRules{
		Scale:    8,
		Cap:      GradeCap{WhenC1Fail: &three},
		Criteria: defaultCriteria(),
	}
}

// fill completes what the rules left out: the criteria C1–C8 and, without a scale, the whole section.
func (g *GradeRules) fill() {
	if g.Scale == 0 {
		*g = defaultGrade()
		return
	}
	if len(g.Criteria) == 0 {
		g.Criteria = defaultCriteria()
	}
}

// check validates the scale: a cap inside it and the eight criteria C1–C8 in order.
func (g GradeRules) check() error {
	if g.Scale < 1 {
		return fmt.Errorf("criteria.grade.scale must be at least 1 (got %d)", g.Scale)
	}
	if c := g.Cap.WhenC1Fail; c != nil && (*c < 0 || *c > g.Scale) {
		return fmt.Errorf("criteria.grade.cap.whenC1Fail must be between 0 and %d (got %d)", g.Scale, *c)
	}
	if len(g.Criteria) != len(gradeCriteriaIDs) {
		return fmt.Errorf("criteria.grade.criteria must list the %d criteria C1–C8 (got %d)", len(gradeCriteriaIDs), len(g.Criteria))
	}
	for i, c := range g.Criteria {
		if c.ID != gradeCriteriaIDs[i] || c.Title == "" {
			return fmt.Errorf("criteria.grade.criteria[%d] must be %s with a title", i, gradeCriteriaIDs[i])
		}
	}
	return nil
}

// titleOf is the title of a criterion C1–C8.
func (g GradeRules) titleOf(id string) string {
	for _, c := range g.Criteria {
		if c.ID == id {
			return c.Title
		}
	}
	return id
}

// halvesOf is the cost of a status in halves of a point: FAIL 2 (one point), MANUAL 1 (half a
// point), anything else 0.
func halvesOf(status string) int {
	switch status {
	case "FAIL":
		return 2
	case "MANUAL":
		return 1
	}
	return 0
}

// costText writes a cost in points: 0, 0.5, 1…
func costText(halves int) string {
	return strconv.FormatFloat(float64(halves)/2, 'f', -1, 64)
}

// gradeFor is the grade of a total cost in halves of a point (8 minus the cost rounded up, never
// below 0), and whether the cap lowered it.
func (g GradeRules) gradeFor(halves int, c1Fail bool) (grade int, capped bool) {
	grade = max(g.Scale-(halves+1)/2, 0)
	if c := g.Cap.WhenC1Fail; c1Fail && c != nil && grade > *c {
		return *c, true
	}
	return grade, false
}
