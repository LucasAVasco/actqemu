package scheduler

import (
	"context"
	"fmt"
	"sync"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
)

// RunnerFunc executes a single PlannedJob given its resolved upstream `needs` contexts.
type RunnerFunc func(ctx context.Context, pj *planner.PlannedJob, needs map[string]*exprctx.NeedContext) (*jobexec.Result, error)

// Options configures workflow scheduling.
type Options struct {
	MaxConcurrent  int
	AbortOnFailure bool
	BaseContext    *exprctx.EvalContext
}

// Summary aggregates results across all planned jobs in a workflow run.
type Summary struct {
	Results map[string]*jobexec.Result
	Failed  bool
	Errors  []error
}

// Run executes all planned jobs concurrently while respecting `needs`, job-level `if:`,
// `strategy.fail-fast`, `strategy.max-parallel`, and global `MaxConcurrent`.
func Run(ctx context.Context, plan *planner.Plan, runner RunnerFunc, opts Options) (*Summary, error) {
	maxConc := opts.MaxConcurrent
	if maxConc <= 0 {
		maxConc = 2
	}
	globalSem := make(chan struct{}, maxConc)

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	// Group PlannedJobs by logical JobID so we know when all matrix instances of a job finish.
	groupCount := make(map[string]int)
	groupSem := make(map[string]chan struct{})
	groupCtx := make(map[string]context.Context)
	groupCancel := make(map[string]context.CancelFunc)

	for _, pj := range plan.Jobs {
		groupCount[pj.JobID]++
		if _, ok := groupCtx[pj.JobID]; !ok {
			gCtx, gCancel := context.WithCancel(runCtx)
			groupCtx[pj.JobID] = gCtx
			groupCancel[pj.JobID] = gCancel
			if pj.Job.Strategy != nil && pj.Job.Strategy.MaxParallel > 0 {
				groupSem[pj.JobID] = make(chan struct{}, pj.Job.Strategy.MaxParallel)
			}
		}
	}
	defer func() {
		for _, cancel := range groupCancel {
			cancel()
		}
	}()

	var (
		mu             sync.Mutex
		cond           = sync.NewCond(&mu)
		groupDoneCount = make(map[string]int)
		groupResults   = make(map[string]*exprctx.NeedContext)
		summary        = &Summary{Results: make(map[string]*jobexec.Result)}
	)

	// Helper to aggregate logical job result across matrix instances.
	recordInstance := func(pj *planner.PlannedJob, res *jobexec.Result, runErr error) {
		mu.Lock()
		defer mu.Unlock()

		summary.Results[pj.InstanceID] = res
		if runErr != nil && res.Status == stepexec.StatusFailure {
			summary.Failed = true
			summary.Errors = append(summary.Errors, fmt.Errorf("job %q: %w", pj.InstanceID, runErr))
		}

		nc, ok := groupResults[pj.JobID]
		if !ok {
			nc = &exprctx.NeedContext{
				Outputs: make(map[string]string),
				Result:  string(stepexec.StatusSuccess),
			}
			groupResults[pj.JobID] = nc
		}
		for k, v := range res.Outputs {
			nc.Outputs[k] = v
		}
		nc.Result = combineResult(nc.Result, string(res.Status))

		groupDoneCount[pj.JobID]++
		cond.Broadcast()
	}

	var wg sync.WaitGroup
	for _, pj := range plan.Jobs {
		pj := pj
		wg.Add(1)
		go func() {
			defer wg.Done()

			// Wait until all upstream `needs` logical jobs have completed.
			mu.Lock()
			for !allNeedsDone(pj.Needs, groupDoneCount, groupCount) {
				cond.Wait()
			}
			needsSnapshot := make(map[string]*exprctx.NeedContext, len(pj.Needs))
			anyNeedFailedOrCancelled := false
			for _, dep := range pj.Needs {
				if nc, ok := groupResults[dep]; ok {
					needsSnapshot[dep] = &exprctx.NeedContext{
						Outputs: cloneStringMap(nc.Outputs),
						Result:  nc.Result,
					}
					if nc.Result != string(stepexec.StatusSuccess) {
						anyNeedFailedOrCancelled = true
					}
				}
			}
			mu.Unlock()

			// Evaluate job-level `if:` condition.
			evalCtx := cloneBaseContext(opts.BaseContext)
			evalCtx.Needs = needsSnapshot
			evalCtx.Matrix = pj.Matrix
			if anyNeedFailedOrCancelled {
				evalCtx.JobStatus = "failure"
			}
			if groupCtx[pj.JobID].Err() != nil {
				evalCtx.Cancelled = true
				evalCtx.JobStatus = "cancelled"
			}

			shouldRun, condErr := evaluator.EvalCondition(pj.Job.If, evalCtx)
			if condErr != nil {
				recordInstance(pj, &jobexec.Result{
					JobID:   pj.JobID,
					Status:  stepexec.StatusFailure,
					Outputs: map[string]string{},
					Err:     condErr,
				}, condErr)
				return
			}
			if !shouldRun {
				status := stepexec.StatusSkipped
				if evalCtx.Cancelled && !opts.AbortOnFailure {
					status = stepexec.StatusCancelled
				}
				recordInstance(pj, &jobexec.Result{
					JobID:   pj.JobID,
					Status:  status,
					Outputs: map[string]string{},
				}, nil)
				return
			}

			// If run was aborted before this job ever acquired a slot, skip it cleanly.
			if opts.AbortOnFailure && runCtx.Err() != nil {
				recordInstance(pj, &jobexec.Result{
					JobID:   pj.JobID,
					Status:  stepexec.StatusSkipped,
					Outputs: map[string]string{},
				}, nil)
				return
			}

			// Acquire per-job max-parallel semaphore (if set) and global concurrency semaphore.
			if sem, ok := groupSem[pj.JobID]; ok {
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-groupCtx[pj.JobID].Done():
					status := stepexec.StatusCancelled
					if opts.AbortOnFailure && runCtx.Err() != nil {
						status = stepexec.StatusSkipped
					}
					recordInstance(pj, &jobexec.Result{
						JobID:   pj.JobID,
						Status:  status,
						Outputs: map[string]string{},
					}, nil)
					return
				}
			}
			select {
			case globalSem <- struct{}{}:
				defer func() { <-globalSem }()
			case <-groupCtx[pj.JobID].Done():
				status := stepexec.StatusCancelled
				if opts.AbortOnFailure && runCtx.Err() != nil {
					status = stepexec.StatusSkipped
				}
				recordInstance(pj, &jobexec.Result{
					JobID:   pj.JobID,
					Status:  status,
					Outputs: map[string]string{},
				}, nil)
				return
			}

			res, err := runner(groupCtx[pj.JobID], pj, needsSnapshot)
			if res == nil {
				status := stepexec.StatusFailure
				if opts.AbortOnFailure && runCtx.Err() != nil && err != nil {
					status = stepexec.StatusAborted
					err = nil
				}
				res = &jobexec.Result{
					JobID:   pj.JobID,
					Status:  status,
					Outputs: map[string]string{},
					Err:     err,
				}
			} else if res.Status == stepexec.StatusAborted {
				err = nil
			}
			if err != nil {
				if opts.AbortOnFailure {
					runCancel()
				}
				if pj.Job.Strategy.IsFailFast() {
					groupCancel[pj.JobID]()
				}
			}
			recordInstance(pj, res, err)
		}()
	}

	wg.Wait()

	if summary.Failed {
		return summary, summary.Errors[0]
	}
	return summary, nil
}

func allNeedsDone(needs []string, doneCount, totalCount map[string]int) bool {
	for _, dep := range needs {
		if doneCount[dep] < totalCount[dep] {
			return false
		}
	}
	return true
}

func combineResult(current, next string) string {
	// Precedence: failure > cancelled > skipped > success
	rank := map[string]int{
		string(stepexec.StatusSuccess):   1,
		string(stepexec.StatusSkipped):   2,
		string(stepexec.StatusCancelled): 3,
		string(stepexec.StatusFailure):   4,
	}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

func cloneBaseContext(base *exprctx.EvalContext) *exprctx.EvalContext {
	c := exprctx.New()
	c.Vars["ACTQEMU"] = "true"
	if base == nil {
		return c
	}
	for k, v := range base.GitHub {
		c.GitHub[k] = v
	}
	for k, v := range base.Runner {
		c.Runner[k] = v
	}
	for k, v := range base.Env {
		c.Env[k] = v
	}
	for k, v := range base.Vars {
		c.Vars[k] = v
	}
	for k, v := range base.Secrets {
		c.Secrets[k] = v
	}
	c.Vars["ACTQEMU"] = "true"
	c.WorkspaceDir = base.WorkspaceDir
	return c
}

func cloneStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
