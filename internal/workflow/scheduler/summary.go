package scheduler

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/metrics"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
)

// SummaryOptions controls what details are rendered in the execution summary.
type SummaryOptions struct {
	ShowMetrics    bool
	MetricsPerStep bool
}

// FormatSummary writes a post-execution summary with per-job VM resource usage enabled.
func FormatSummary(w io.Writer, workflowName string, plan *planner.Plan, summary *Summary) {
	FormatSummaryWithOptions(w, workflowName, plan, summary, SummaryOptions{ShowMetrics: true})
}

// FormatSummaryWithOptions writes a structured post-execution summary showing every planned job's
// outcome, duration, failing step reasons, optional VM resource usage, and overall totals.
func FormatSummaryWithOptions(w io.Writer, workflowName string, plan *planner.Plan, summary *Summary, opts SummaryOptions) {
	if w == nil || plan == nil || summary == nil {
		return
	}

	sep := strings.Repeat("=", 60)
	dash := strings.Repeat("-", 60)

	fmt.Fprintf(w, "\n%s\n", sep)
	if workflowName != "" {
		fmt.Fprintf(w, "Execution Summary — Workflow %q\n", workflowName)
	} else {
		fmt.Fprintln(w, "Execution Summary")
	}
	fmt.Fprintf(w, "%s\n", sep)

	var succeeded, failed, aborted, skipped, cancelled int

	for _, pj := range plan.Jobs {
		res, ok := summary.Results[pj.InstanceID]
		if !ok || res == nil {
			skipped++
			fmt.Fprintf(w, "[SKIP]   %s\n", pj.InstanceID)
			continue
		}

		dur := ""
		if res.Duration > 0 {
			dur = fmt.Sprintf(" (%s)", res.Duration.Round(100*time.Millisecond))
		}

		switch res.Status {
		case stepexec.StatusSuccess:
			succeeded++
			fmt.Fprintf(w, "[PASS]   %s%s\n", pj.InstanceID, dur)
		case stepexec.StatusAborted:
			aborted++
			fmt.Fprintf(w, "[ABORT]  %s%s\n", pj.InstanceID, dur)
		case stepexec.StatusSkipped:
			skipped++
			fmt.Fprintf(w, "[SKIP]   %s\n", pj.InstanceID)
		case stepexec.StatusCancelled:
			cancelled++
			fmt.Fprintf(w, "[CANCEL] %s%s\n", pj.InstanceID, dur)
		default:
			failed++
			fmt.Fprintf(w, "[FAIL]   %s%s\n", pj.InstanceID, dur)
			printedStepErr := false
			for _, sRes := range res.StepResults {
				if sRes == nil || sRes.Status != stepexec.StatusFailure || sRes.Err == nil {
					continue
				}
				printedStepErr = true
				name := sRes.Name
				if name == "" {
					name = sRes.ExecutionID
				}
				fmt.Fprintf(w, "         └─ Step %q: %v\n", name, sRes.Err)
			}
			if !printedStepErr && res.Err != nil {
				fmt.Fprintf(w, "         └─ %v\n", res.Err)
			}
		}

		if opts.ShowMetrics {
			if res.Metrics != nil {
				metrics.FormatSummary(w, "         ", res.Metrics)
			}
			if opts.MetricsPerStep {
				for _, sRes := range res.StepResults {
					if sRes == nil || sRes.Metrics == nil {
						continue
					}
					name := sRes.Name
					if name == "" {
						name = sRes.ExecutionID
					}
					sDur := ""
					if sRes.Duration > 0 {
						sDur = fmt.Sprintf(" (%s)", sRes.Duration.Round(100*time.Millisecond))
					}
					fmt.Fprintf(w, "         • Step %q%s:\n", name, sDur)
					metrics.FormatSummary(w, "             ", sRes.Metrics)
				}
			}
		}
	}

	fmt.Fprintf(w, "%s\n", dash)
	totals := fmt.Sprintf("Total: %d succeeded, %d failed", succeeded, failed)
	if aborted > 0 {
		totals += fmt.Sprintf(", %d aborted", aborted)
	}
	totals += fmt.Sprintf(", %d skipped", skipped)
	if cancelled > 0 {
		totals += fmt.Sprintf(", %d cancelled", cancelled)
	}
	fmt.Fprintf(w, "%s\n%s\n", totals, sep)
}
