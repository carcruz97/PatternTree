package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestRulesFileRubric(t *testing.T) {
	raw, err := os.ReadFile("rules/criteria.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Criteria struct {
			Rubric RubricRules `json:"rubric"`
		} `json:"criteria"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	r := file.Criteria.Rubric
	if len(r.Criteria) != 8 {
		t.Fatalf("the rubric must list 8 criteria, got %d", len(r.Criteria))
	}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"R1.5", "R3.2", "R4.4"} {
		if r.requirement(id, "") == "" {
			t.Errorf("no title in Spanish for %s", id)
		}
	}
	if _, ok := r.of("C9"); ok {
		t.Error("C9 is not a criterion")
	}
}

func TestRubricRejects(t *testing.T) {
	bad := RubricRules{Criteria: []RubricCriterion{{ID: "C1"}}}
	if bad.check() == nil {
		t.Error("a rubric with one criterion must be rejected")
	}
}
