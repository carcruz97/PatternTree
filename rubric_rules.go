package main

import "fmt"

// The rubric is the table of what each criterion C1–C8 allows and forbids, written for people in
// Spanish (rules/criteria.json, section "rubric"). It does not change any verdict: the verdicts come from
// the measures of the tool; the rubric explains them and is what the CSV files of -rubric are built from.

// RubricRules is the "rubric" section of the criteria rules.
type RubricRules struct {
	Criteria     []RubricCriterion `json:"criteria"`     // the criteria C1–C8, in order
	Requirements map[string]string `json:"requirements"` // title in Spanish of each sub-requirement (R1.1, R3.2...)
}

// RubricCriterion is one criterion with the rule in words and the lists of allowed and forbidden things.
type RubricCriterion struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Rule      string   `json:"rule"`
	Allowed   []string `json:"allowed"`
	Forbidden []string `json:"forbidden"`
}

// check validates the rubric: the eight criteria in order, each with a title, a rule and both lists.
// An empty rubric is valid (the CSV files are then written without it).
func (r RubricRules) check() error {
	if len(r.Criteria) == 0 {
		return nil
	}
	if len(r.Criteria) != len(gradeCriteriaIDs) {
		return fmt.Errorf("criteria.rubric.criteria must list the %d criteria C1–C8 (got %d)", len(gradeCriteriaIDs), len(r.Criteria))
	}
	for i, c := range r.Criteria {
		if c.ID != gradeCriteriaIDs[i] || c.Title == "" || c.Rule == "" || len(c.Allowed) == 0 || len(c.Forbidden) == 0 {
			return fmt.Errorf("criteria.rubric.criteria[%d] must be %s with a title, a rule, and allowed and forbidden things", i, gradeCriteriaIDs[i])
		}
	}
	return nil
}

// of is the rubric of a criterion; the second value is false when the rules have none.
func (r RubricRules) of(id string) (RubricCriterion, bool) {
	for _, c := range r.Criteria {
		if c.ID == id {
			return c, true
		}
	}
	return RubricCriterion{ID: id}, false
}

// requirement is the title in Spanish of a sub-requirement, or the given fallback.
func (r RubricRules) requirement(id, fallback string) string {
	if t := r.Requirements[id]; t != "" {
		return t
	}
	return fallback
}
