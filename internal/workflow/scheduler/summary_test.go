package scheduler

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/metrics"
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

func TestFormatSummaryMetricsAndNoMetrics(t *testing.T) {
	const gib = 1024 * 1024 * 1024
	jobMetrics := &metrics.Summary{
		Memory: metrics.RangeBytes{Total: 4 * gib, Min: gib, Max: 2 * gib, Sum: 3 * gib, Samples: 2},
	}
	stepMetrics := &metrics.Summary{
		Memory: metrics.RangeBytes{Total: 4 * gib, Min: gib, Max: gib, Sum: gib, Samples: 1},
	}

	plan := &planner.Plan{
		Jobs: []*planner.PlannedJob{
			{InstanceID: "build", JobID: "build", Job: &model.Job{ID: "build"}},
		},
	}
	summary := &Summary{
		Results: map[string]*jobexec.Result{
			"build": {
				JobID:   "build",
				Status:  stepexec.StatusSuccess,
				Metrics: jobMetrics,
				StepResults: []*stepexec.Result{
					{Name: "Compile", Status: stepexec.StatusSuccess, Metrics: stepMetrics},
				},
			},
		},
	}

	// With ShowMetrics + MetricsPerStep
	var withSteps bytes.Buffer
	FormatSummaryWithOptions(&withSteps, "CI", plan, summary, SummaryOptions{ShowMetrics: true, MetricsPerStep: true})
	if !strings.Contains(withSteps.String(), "50.0%") || !strings.Contains(withSteps.String(), `Step "Compile"`) {
		t.Errorf("expected job & step metrics, got:\n%s", withSteps.String())
	}

	// With ShowMetrics=false (--no-metrics)
	var noMetrics bytes.Buffer
	FormatSummaryWithOptions(&noMetrics, "CI", plan, summary, SummaryOptions{ShowMetrics: false, MetricsPerStep: true})
	if strings.Contains(noMetrics.String(), "Memory:") {
		t.Errorf("expected no metrics when ShowMetrics=false, got:\n%s", noMetrics.String())
	}

	// With Color=true vs Color=false (--no-color)
	var colored, plain bytes.Buffer
	FormatSummaryWithOptions(&colored, "CI", plan, summary, SummaryOptions{ShowMetrics: true, Color: true})
	FormatSummaryWithOptions(&plain, "CI", plan, summary, SummaryOptions{ShowMetrics: true, Color: false})
	if !strings.Contains(colored.String(), "\033[") {
		t.Errorf("expected ANSI escape sequences when Color=true, got:\n%s", colored.String())
	}
	if strings.Contains(plain.String(), "\033[") {
		t.Errorf("expected no ANSI escape sequences when Color=false, got:\n%s", plain.String())
	}
}
