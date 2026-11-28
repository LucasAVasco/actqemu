package scheduler

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
)

func TestFormatSummary(t *testing.T) {
	plan := &planner.Plan{
		Jobs: []*planner.PlannedJob{
			{InstanceID: "lint", JobID: "lint", Job: &model.Job{ID: "lint"}},
			{InstanceID: "test", JobID: "test", Job: &model.Job{ID: "test"}},
			{InstanceID: "vuln", JobID: "vuln", Job: &model.Job{ID: "vuln"}},
			{InstanceID: "deploy", JobID: "deploy", Job: &model.Job{ID: "deploy"}},
			{InstanceID: "matrix (go=1.24)", JobID: "matrix", Job: &model.Job{ID: "matrix"}},
		},
	}

	summary := &Summary{
		Failed: true,
		Results: map[string]*jobexec.Result{
			"lint": {
				JobID:    "lint",
				Status:   stepexec.StatusSuccess,
				Duration: 12300 * time.Millisecond,
			},
			"test": {
				JobID:    "test",
				Status:   stepexec.StatusFailure,
				Duration: 35200 * time.Millisecond,
				StepResults: []*stepexec.Result{
					{Name: "Checkout", Status: stepexec.StatusSuccess},
					{Name: "make coverage", Status: stepexec.StatusFailure, Err: errors.New("step exited with code 1")},
				},
			},
			"vuln": {
				JobID:  "vuln",
				Status: stepexec.StatusFailure,
				Err:    errors.New("waiting for guest agent readiness: timeout"),
			},
			"deploy": {
				JobID:  "deploy",
				Status: stepexec.StatusSkipped,
			},
			"matrix (go=1.24)": {
				JobID:  "matrix",
				Status: stepexec.StatusCancelled,
			},
		},
	}

	var buf bytes.Buffer
	FormatSummary(&buf, "CI", plan, summary)
	out := buf.String()

	for _, expected := range []string{
		`Execution Summary — Workflow "CI"`,
		`[PASS]   lint (12.3s)`,
		`[FAIL]   test (35.2s)`,
		`Step "make coverage": step exited with code 1`,
		`[FAIL]   vuln`,
		`waiting for guest agent readiness: timeout`,
		`[SKIP]   deploy`,
		`[CANCEL] matrix (go=1.24)`,
		`Total: 1 succeeded, 2 failed, 1 skipped, 1 cancelled`,
	} {
		if !strings.Contains(out, expected) {
			t.Errorf("summary missing %q;\ngot:\n%s", expected, out)
		}
	}
}
