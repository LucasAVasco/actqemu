package planner

import (
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
)

func TestExpandMatrixCartesianExcludeInclude(t *testing.T) {
	strat := &model.Strategy{
		Matrix: &model.Matrix{
			Dimensions: map[string][]any{
				"os": {"ubuntu-22.04", "ubuntu-24.04"},
				"go": {"1.23", "1.24"},
			},
			Exclude: []map[string]any{
				{"os": "ubuntu-22.04", "go": "1.23"},
			},
			Include: []map[string]any{
				// Augments existing combination
				{"os": "ubuntu-24.04", "go": "1.24", "experimental": true},
				// Adds brand new combination
				{"os": "ubuntu-24.04", "go": "1.25", "experimental": true},
			},
		},
	}

	combos, err := ExpandMatrix(strat)
	if err != nil {
		t.Fatalf("ExpandMatrix failed: %v", err)
	}
	// 2*2 - 1 excluded + 1 new include = 4 combinations.
	if len(combos) != 4 {
		t.Fatalf("got %d combinations, want 4: %+v", len(combos), combos)
	}

	foundAugmented := false
	foundAdded := false
	for _, c := range combos {
		if c["os"] == "ubuntu-22.04" && c["go"] == "1.23" {
			t.Errorf("excluded combo should not be present: %+v", c)
		}
		if c["os"] == "ubuntu-24.04" && c["go"] == "1.24" && c["experimental"] == true {
			foundAugmented = true
		}
		if c["os"] == "ubuntu-24.04" && c["go"] == "1.25" && c["experimental"] == true {
			foundAdded = true
		}
	}
	if !foundAugmented || !foundAdded {
		t.Errorf("expected both augmented (%v) and added (%v) include entries", foundAugmented, foundAdded)
	}
}

func TestBuildPlanDAGAndTargetFiltering(t *testing.T) {
	wf := &model.Workflow{
		Name:     "DAG",
		JobOrder: []string{"deploy", "test", "lint", "independent"},
		Jobs: map[string]*model.Job{
			"lint":        {ID: "lint", RunsOn: []string{"ubuntu-24.04"}},
			"test":        {ID: "test", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"lint"}},
			"deploy":      {ID: "deploy", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"test"}},
			"independent": {ID: "independent", RunsOn: []string{"ubuntu-24.04"}},
		},
	}

	plan, err := BuildPlan(wf, "")
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	if len(plan.Jobs) != 4 {
		t.Fatalf("got %d planned jobs, want 4", len(plan.Jobs))
	}

	pos := make(map[string]int)
	for i, id := range plan.JobOrder {
		pos[id] = i
	}
	if !(pos["lint"] < pos["test"] && pos["test"] < pos["deploy"]) {
		t.Errorf("invalid topological order: %v", plan.JobOrder)
	}

	// Filtering to "test" must include "lint" + "test" and exclude "deploy" & "independent".
	subPlan, err := BuildPlan(wf, "test")
	if err != nil {
		t.Fatalf("BuildPlan(test) failed: %v", err)
	}
	if len(subPlan.JobOrder) != 2 || subPlan.JobOrder[0] != "lint" || subPlan.JobOrder[1] != "test" {
		t.Errorf("subPlan.JobOrder = %v, want [lint test]", subPlan.JobOrder)
	}
}

func TestBuildPlanErrors(t *testing.T) {
	// Cycle detection
	cyclic := &model.Workflow{
		Name:     "Cyclic",
		JobOrder: []string{"a", "b"},
		Jobs: map[string]*model.Job{
			"a": {ID: "a", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"b"}},
			"b": {ID: "b", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"a"}},
		},
	}
	if _, err := BuildPlan(cyclic, ""); err == nil {
		t.Error("expected cycle detection error")
	}

	// Unknown dependency
	unknownDep := &model.Workflow{
		Name:     "Unknown",
		JobOrder: []string{"a"},
		Jobs: map[string]*model.Job{
			"a": {ID: "a", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"missing"}},
		},
	}
	if _, err := BuildPlan(unknownDep, ""); err == nil {
		t.Error("expected unknown dependency error")
	}
}
