package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestScale(t *testing.T) {
	g := defaultGrade()
	if err := g.check(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		halves int
		c1     bool
		want   int
		capped bool
	}{
		{0, false, 8, false}, {1, false, 7, false}, {2, false, 7, false}, {3, false, 6, false}, {4, false, 6, false},
		{5, false, 5, false}, {6, false, 5, false}, {7, false, 4, false}, {8, false, 4, false}, {9, false, 3, false},
		{10, false, 3, false}, {11, false, 2, false}, {12, false, 2, false}, {13, false, 1, false}, {14, false, 1, false},
		{15, false, 0, false}, {16, false, 0, false},
		{2, true, 3, true}, {6, true, 3, true}, {8, true, 3, true}, {9, true, 3, false}, {12, true, 2, false}, {16, true, 0, false},
	}
	for _, c := range cases {
		got, capped := g.gradeFor(c.halves, c.c1)
		if got != c.want || capped != c.capped {
			t.Errorf("halves=%d c1=%v got %d/%v want %d/%v", c.halves, c.c1, got, capped, c.want, c.capped)
		}
	}
	if halvesOf("FAIL") != 2 || halvesOf("MANUAL") != 1 || halvesOf("PASS") != 0 || halvesOf("NA") != 0 {
		t.Error("cost per status")
	}
	for halves, want := range map[int]string{0: "0", 1: "0.5", 2: "1"} {
		if got := costText(halves); got != want {
			t.Errorf("costText(%d) = %q, want %q", halves, got, want)
		}
	}
}

func TestScaleWithoutCap(t *testing.T) {
	g := defaultGrade()
	g.Cap = GradeCap{}
	if got, capped := g.gradeFor(0, true); got != 8 || capped {
		t.Errorf("no cap: got %d/%v", got, capped)
	}
	zero := 0
	g.Cap = GradeCap{WhenC1Fail: &zero} // a cap of 0 is a real cap
	if got, capped := g.gradeFor(0, true); got != 0 || !capped {
		t.Errorf("cap 0: got %d/%v", got, capped)
	}
}

func TestScaleRejects(t *testing.T) {
	ok := defaultGrade()
	bad := func(name string, mutate func(g *GradeRules)) {
		g := defaultGrade()
		mutate(&g)
		if g.check() == nil {
			t.Errorf("must reject: %s", name)
		}
	}
	bad("scale below 1", func(g *GradeRules) { g.Scale = -1 })
	bad("cap above the scale", func(g *GradeRules) { nine := 9; g.Cap.WhenC1Fail = &nine })
	bad("missing criterion", func(g *GradeRules) { g.Criteria = g.Criteria[:6] })
	bad("criterion out of order", func(g *GradeRules) { g.Criteria[0], g.Criteria[1] = g.Criteria[1], g.Criteria[0] })
	bad("criterion without title", func(g *GradeRules) { g.Criteria[2].Title = "" })
	if err := ok.check(); err != nil {
		t.Error(err)
	}
}

// The rules file must carry a valid scale of 0 to 8 with the eight criteria.
func TestRulesFileScale(t *testing.T) {
	raw, err := os.ReadFile("rules/criteria.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Criteria struct {
			Grade GradeRules `json:"grade"`
		} `json:"criteria"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	g := file.Criteria.Grade
	g.fill()
	if err := g.check(); err != nil {
		t.Fatal(err)
	}
	if g.Scale != 8 {
		t.Errorf("the scale must be 8, got %d", g.Scale)
	}
	if g.titleOf("C5") == "C5" {
		t.Error("C5 has no title in the rules")
	}
}

// The points lost are always the scale minus the grade, with or without the cap.
func TestPointsLost(t *testing.T) {
	g := defaultGrade()
	for halves := 0; halves <= 16; halves++ {
		for _, c1 := range []bool{false, true} {
			grade, _ := g.gradeFor(halves, c1)
			if lost := g.Scale - grade; lost < 0 || lost > g.Scale {
				t.Errorf("halves=%d c1=%v: grade %d gives %d points lost", halves, c1, grade, lost)
			}
		}
	}
	if grade, _ := g.gradeFor(2, false); g.Scale-grade != 1 {
		t.Errorf("one FAIL must lose one point, lost %d", g.Scale-grade)
	}
	if grade, _ := g.gradeFor(1, false); g.Scale-grade != 1 {
		t.Errorf("one MANUAL rounds up to one point, lost %d", g.Scale-grade)
	}
	if grade, capped := g.gradeFor(6, true); g.Scale-grade != 5 || !capped {
		t.Errorf("C1 in FAIL with a cost of 3 points must cap the grade at 3 (5 lost), lost %d", g.Scale-grade)
	}
}
