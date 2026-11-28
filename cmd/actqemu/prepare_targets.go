package main

import (
	"fmt"
	"io"
	"strings"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
	qemuimage "github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/image"
	"github.com/LucasAVAsco/actqemu/internal/workflow/discovery"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
)

// resolvePrepareTargets resolves and deduplicates canonical runner image names to prepare.
// When args is non-empty, each argument must be a supported runner label.
// When args is empty, all GitHub Actions workflows in workDir (or workflowPath) are scanned,
// matrix jobs are expanded, supported runners are deduplicated, and unsupported runners are warned and skipped.
func resolvePrepareTargets(args []string, workDir, workflowPath string, imgMgr *qemuimage.Manager, warnOut io.Writer) ([]string, error) {
	if warnOut == nil {
		warnOut = io.Discard
	}
	if imgMgr == nil {
		imgMgr = qemuimage.NewManager("", qemuimage.DefaultRegistry(), nil)
	}

	seen := make(map[string]bool)
	var targets []string

	if len(args) > 0 {
		for _, raw := range args {
			label := strings.TrimSpace(raw)
			if label == "" {
				continue
			}
			_, spec, err := imgMgr.PreparedPath(label)
			if err != nil {
				return nil, err
			}
			if !seen[spec.Name] {
				seen[spec.Name] = true
				targets = append(targets, spec.Name)
			}
		}
		if len(targets) == 0 {
			return nil, fmt.Errorf("no runner images specified")
		}
		return targets, nil
	}

	workflows, err := discovery.Discover(workDir, workflowPath)
	if err != nil {
		return nil, fmt.Errorf("discovering workflows for image preparation: %w", err)
	}

	warnedUnsupported := make(map[string]bool)
	for _, wf := range workflows {
		plan, err := planner.BuildPlan(wf, "")
		if err != nil {
			return nil, fmt.Errorf("planning workflow %q: %w", wf.Name, err)
		}
		for _, pj := range plan.Jobs {
			label := pj.Job.PrimaryRunner()
			if len(pj.Matrix) > 0 {
				mCtx := exprctx.New()
				mCtx.Matrix = pj.Matrix
				if interp, iErr := evaluator.Interpolate(label, mCtx); iErr == nil && interp != "" {
					label = interp
				}
			}
			label = strings.TrimSpace(label)
			if label == "" {
				continue
			}
			_, spec, err := imgMgr.PreparedPath(label)
			if err != nil {
				if !warnedUnsupported[label] {
					warnedUnsupported[label] = true
					fmt.Fprintf(warnOut, "[WARNING] Skipping unsupported runner %q in workflow %q: %v\n", label, wf.Name, err)
				}
				continue
			}
			if !seen[spec.Name] {
				seen[spec.Name] = true
				targets = append(targets, spec.Name)
			}
		}
	}

	if len(targets) == 0 {
		return nil, fmt.Errorf("no supported runner images found in workflows")
	}
	return targets, nil
}
