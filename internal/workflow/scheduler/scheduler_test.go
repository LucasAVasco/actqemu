package scheduler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
)

func TestSchedulerConcurrencyNeedsAndOutputs(t *testing.T) {
	wf := &model.Workflow{
		Name:     "Parallel",
		JobOrder: []string{"a", "b", "join", "skipped"},
		Jobs: map[string]*model.Job{
			"a":       {ID: "a", RunsOn: []string{"ubuntu-24.04"}},
			"b":       {ID: "b", RunsOn: []string{"ubuntu-24.04"}},
			"join":    {ID: "join", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"a", "b"}},
			"skipped": {ID: "skipped", RunsOn: []string{"ubuntu-24.04"}, If: "false"},
		},
	}
	plan, err := planner.BuildPlan(wf, "")
	if err != nil {
		t.Fatal(err)
	}

	var active, peak atomic.Int32
	var joinSawOutputs bool

	summary, err := Run(context.Background(), plan, func(_ context.Context, pj *planner.PlannedJob, needs map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
		cur := active.Add(1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		active.Add(-1)

		if pj.JobID == "join" {
			if needs["a"].Outputs["val"] == "from-a" && needs["b"].Outputs["val"] == "from-b" && needs["a"].Result == "success" {
				joinSawOutputs = true
			}
		}
		return &jobexec.Result{
			JobID:   pj.JobID,
			Status:  stepexec.StatusSuccess,
			Outputs: map[string]string{"val": "from-" + pj.JobID},
		}, nil
	}, Options{MaxConcurrent: 2})

	if err != nil {
		t.Fatalf("scheduler.Run failed: %v", err)
	}
	if peak.Load() < 2 {
		t.Errorf("expected concurrent execution (peak >= 2), got peak=%d", peak.Load())
	}
	if !joinSawOutputs {
		t.Error("downstream join job did not receive upstream outputs/results")
	}
	if summary.Results["skipped"].Status != stepexec.StatusSkipped {
		t.Errorf("skipped job status = %s, want skipped", summary.Results["skipped"].Status)
	}
}

func TestSchedulerFailFastCancelsSiblings(t *testing.T) {
	ff := true
	wf := &model.Workflow{
		Name:     "FailFast",
		JobOrder: []string{"m"},
		Jobs: map[string]*model.Job{
			"m": {
				ID:     "m",
				RunsOn: []string{"ubuntu-24.04"},
				Strategy: &model.Strategy{
					FailFast: &ff,
					Matrix: &model.Matrix{
						Dimensions: map[string][]any{"n": {1, 2}},
					},
				},
			},
		},
	}
	plan, err := planner.BuildPlan(wf, "")
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	var siblingCancelled atomic.Bool
	summary, err := Run(context.Background(), plan, func(ctx context.Context, pj *planner.PlannedJob, _ map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
		if pj.Matrix["n"] == 1 {
			<-started
			return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusFailure}, errors.New("boom")
		}
		close(started)
		select {
		case <-ctx.Done():
			siblingCancelled.Store(true)
			return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusCancelled}, nil
		case <-time.After(2 * time.Second):
			return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusSuccess}, nil
		}
	}, Options{MaxConcurrent: 2})

	if err == nil || !summary.Failed {
		t.Fatal("expected scheduler to report failure")
	}
	if !siblingCancelled.Load() || summary.Results["m (n=2)"].Status != stepexec.StatusCancelled {
		t.Errorf("expected fail-fast to cancel sibling matrix job; cancelled=%v status=%s", siblingCancelled.Load(), summary.Results["m (n=2)"].Status)
	}
}

func TestSchedulerActqemuJobCondition(t *testing.T) {
	wf := &model.Workflow{
		Name:     "EnvID",
		JobOrder: []string{"github-only", "actqemu-only"},
		Jobs: map[string]*model.Job{
			"github-only":  {ID: "github-only", If: "${{ vars.ACTQEMU != 'true' }}", RunsOn: []string{"ubuntu-latest"}},
			"actqemu-only": {ID: "actqemu-only", If: "${{ vars.ACTQEMU == 'true' }}", RunsOn: []string{"ubuntu-latest"}},
		},
	}
	plan, err := planner.BuildPlan(wf, "")
	if err != nil {
		t.Fatal(err)
	}

	var ran []string
	summary, err := Run(context.Background(), plan, func(_ context.Context, pj *planner.PlannedJob, _ map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
		ran = append(ran, pj.JobID)
		return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusSuccess}, nil
	}, Options{MaxConcurrent: 1})
	if err != nil {
		t.Fatalf("scheduler.Run failed: %v", err)
	}
	if summary.Results["github-only"].Status != stepexec.StatusSkipped {
		t.Errorf("github-only status = %s, want skipped", summary.Results["github-only"].Status)
	}
	if summary.Results["actqemu-only"].Status != stepexec.StatusSuccess {
		t.Errorf("actqemu-only status = %s, want success", summary.Results["actqemu-only"].Status)
	}
	if len(ran) != 1 || ran[0] != "actqemu-only" {
		t.Errorf("ran jobs = %v, want [actqemu-only]", ran)
	}
}

func TestSchedulerAbortOnFailure(t *testing.T) {
	wf := &model.Workflow{
		Name:     "AbortOnFail",
		JobOrder: []string{"failer", "sibling", "queued"},
		Jobs: map[string]*model.Job{
			"failer":  {ID: "failer", RunsOn: []string{"ubuntu-24.04"}},
			"sibling": {ID: "sibling", RunsOn: []string{"ubuntu-24.04"}},
			"queued":  {ID: "queued", RunsOn: []string{"ubuntu-24.04"}, Needs: []string{"sibling"}},
		},
	}
	plan, err := planner.BuildPlan(wf, "")
	if err != nil {
		t.Fatal(err)
	}

	siblingStarted := make(chan struct{})
	summary, err := Run(context.Background(), plan, func(ctx context.Context, pj *planner.PlannedJob, _ map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
		switch pj.JobID {
		case "sibling":
			close(siblingStarted)
			<-ctx.Done()
			return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusAborted}, nil
		case "failer":
			<-siblingStarted
			return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusFailure, Err: errors.New("root cause")}, errors.New("root cause")
		default:
			return &jobexec.Result{JobID: pj.JobID, Status: stepexec.StatusSuccess}, nil
		}
	}, Options{MaxConcurrent: 2, AbortOnFailure: true})

	if err == nil || !summary.Failed {
		t.Fatal("expected scheduler failure")
	}
	if summary.Results["failer"].Status != stepexec.StatusFailure {
		t.Errorf("failer = %s, want failure", summary.Results["failer"].Status)
	}
	if summary.Results["sibling"].Status != stepexec.StatusAborted {
		t.Errorf("sibling = %s, want aborted", summary.Results["sibling"].Status)
	}
	if summary.Results["queued"].Status != stepexec.StatusSkipped {
		t.Errorf("queued = %s, want skipped", summary.Results["queued"].Status)
	}
	if len(summary.Errors) != 1 {
		t.Errorf("expected only 1 failure error (root cause), got %d: %v", len(summary.Errors), summary.Errors)
	}
}
