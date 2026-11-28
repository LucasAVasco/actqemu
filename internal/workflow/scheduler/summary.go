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

const (
	ansiReset      = "\033[0m"
	ansiBold       = "\033[1m"
	ansiDim        = "\033[2m"
	ansiRed        = "\033[31m"
	ansiGreen      = "\033[32m"
	ansiYellow     = "\033[33m"
	ansiBoldRed    = "\033[1;31m"
	ansiBoldYellow = "\033[1;33m"
	ansiBoldCyan   = "\033[1;36m"
	ansiPassBadge  = "\033[42;30;1m" // Green background, black bold foreground
	ansiFailBadge  = "\033[41;97;1m" // Red background, bright white bold foreground
	ansiAbortBadge = "\033[43;30;1m" // Yellow background, black bold foreground
)

// SummaryOptions controls what details are rendered in the execution summary.
type SummaryOptions struct {
	ShowMetrics    bool
	MetricsPerStep bool
	Color          bool
}

// FormatSummary writes a plain post-execution summary with per-job VM resource usage enabled.
func FormatSummary(w io.Writer, workflowName string, plan *planner.Plan, summary *Summary) {
	FormatSummaryWithOptions(w, workflowName, plan, summary, SummaryOptions{ShowMetrics: true, Color: false})
}

// FormatSummaryWithOptions writes a structured post-execution summary showing every planned job's
// outcome, duration, failing step reasons, optional VM resource usage, and overall totals.
func FormatSummaryWithOptions(w io.Writer, workflowName string, plan *planner.Plan, summary *Summary, opts SummaryOptions) {
	if w == nil || plan == nil || summary == nil {
		return
	}

	paint := func(code, text string) string {
		if !opts.Color || code == "" || text == "" {
			return text
		}
		return code + text + ansiReset
	}

	sep := paint(ansiDim, strings.Repeat("=", 60))
	dash := paint(ansiDim, strings.Repeat("-", 60))

	fmt.Fprintf(w, "\n%s\n", sep)
	if workflowName != "" {
		fmt.Fprintf(w, "%s\n", paint(ansiBoldCyan, fmt.Sprintf("Execution Summary — Workflow %q", workflowName)))
	} else {
		fmt.Fprintf(w, "%s\n", paint(ansiBoldCyan, "Execution Summary"))
	}
	fmt.Fprintf(w, "%s\n", sep)

	var succeeded, failed, aborted, skipped, cancelled int

	for _, pj := range plan.Jobs {
		res, ok := summary.Results[pj.InstanceID]
		if !ok || res == nil {
			skipped++
			fmt.Fprintf(w, "%s   %s\n", paint(ansiDim, "[SKIP]"), paint(ansiDim, pj.InstanceID))
			continue
		}

		dur := ""
		if res.Duration > 0 {
			dur = " " + paint(ansiDim, fmt.Sprintf("(%s)", res.Duration.Round(100*time.Millisecond)))
		}

		switch res.Status {
		case stepexec.StatusSuccess:
			succeeded++
			fmt.Fprintf(w, "%s   %s%s\n", paint(ansiPassBadge, "[PASS]"), paint(ansiBold, pj.InstanceID), dur)
		case stepexec.StatusAborted:
			aborted++
			fmt.Fprintf(w, "%s  %s%s\n", paint(ansiAbortBadge, "[ABORT]"), paint(ansiBold, pj.InstanceID), dur)
		case stepexec.StatusSkipped:
			skipped++
			fmt.Fprintf(w, "%s   %s\n", paint(ansiDim, "[SKIP]"), paint(ansiDim, pj.InstanceID))
		case stepexec.StatusCancelled:
			cancelled++
			fmt.Fprintf(w, "%s %s%s\n", paint(ansiBoldYellow, "[CANCEL]"), paint(ansiBold, pj.InstanceID), dur)
		default:
			failed++
			fmt.Fprintf(w, "%s   %s%s\n", paint(ansiFailBadge, "[FAIL]"), paint(ansiBold, pj.InstanceID), dur)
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
				fmt.Fprintf(w, "         %s\n", paint(ansiRed, fmt.Sprintf("└─ Step %q: %v", name, sRes.Err)))
			}
			if !printedStepErr && res.Err != nil {
				fmt.Fprintf(w, "         %s\n", paint(ansiRed, fmt.Sprintf("└─ %v", res.Err)))
			}
		}

		if opts.ShowMetrics {
			if res.Metrics != nil {
				metrics.FormatSummaryWithColor(w, "         ", res.Metrics, opts.Color)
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
						sDur = " " + paint(ansiDim, fmt.Sprintf("(%s)", sRes.Duration.Round(100*time.Millisecond)))
					}
					fmt.Fprintf(w, "         %s %s%s:\n", paint(ansiDim, "•"), paint(ansiBold, fmt.Sprintf("Step %q", name)), sDur)
					metrics.FormatSummaryWithColor(w, "             ", sRes.Metrics, opts.Color)
				}
			}
		}
	}

	fmt.Fprintf(w, "%s\n", dash)
	succColor := ansiDim
	if succeeded > 0 {
		succColor = ansiGreen
	}
	failColor := ansiDim
	if failed > 0 {
		failColor = ansiBoldRed
	}
	parts := []string{
		paint(succColor, fmt.Sprintf("%d succeeded", succeeded)),
		paint(failColor, fmt.Sprintf("%d failed", failed)),
	}
	if aborted > 0 {
		parts = append(parts, paint(ansiYellow, fmt.Sprintf("%d aborted", aborted)))
	}
	parts = append(parts, paint(ansiDim, fmt.Sprintf("%d skipped", skipped)))
	if cancelled > 0 {
		parts = append(parts, paint(ansiYellow, fmt.Sprintf("%d cancelled", cancelled)))
	}
	fmt.Fprintf(w, "%s %s\n%s\n", paint(ansiBold, "Total:"), strings.Join(parts, ", "), sep)
}
