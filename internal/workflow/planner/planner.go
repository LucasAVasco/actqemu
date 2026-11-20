package planner

import (
	"fmt"
	"sort"
	"strings"

	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
)

// PlannedJob represents a single concrete job execution (including matrix expansion).
type PlannedJob struct {
	InstanceID string
	JobID      string
	Job        *model.Job
	Matrix     map[string]any
	Needs      []string
}

// Plan holds the topologically validated job execution graph.
type Plan struct {
	Workflow *model.Workflow
	JobOrder []string // logical job IDs in topological order
	Jobs     []*PlannedJob
}

// BuildPlan validates the workflow's job dependency DAG, detects cycles,
// optionally filters to targetJobID and its transitive dependencies, and expands matrix jobs.
func BuildPlan(wf *model.Workflow, targetJobID string) (*Plan, error) {
	if wf == nil || len(wf.Jobs) == 0 {
		return nil, fmt.Errorf("workflow has no jobs")
	}

	// Determine selected logical job IDs.
	selected := make(map[string]bool)
	if targetJobID != "" {
		if _, ok := wf.Jobs[targetJobID]; !ok {
			return nil, fmt.Errorf("job %q not found in workflow %q", targetJobID, wf.Name)
		}
		var visit func(id string) error
		visit = func(id string) error {
			if selected[id] {
				return nil
			}
			j, ok := wf.Jobs[id]
			if !ok {
				return fmt.Errorf("unknown dependency job %q", id)
			}
			selected[id] = true
			for _, dep := range j.Needs {
				if err := visit(dep); err != nil {
					return err
				}
			}
			return nil
		}
		if err := visit(targetJobID); err != nil {
			return nil, err
		}
	} else {
		for _, id := range wf.JobOrder {
			selected[id] = true
		}
	}

	// Validate all `needs` references and run Kahn's algorithm for cycle detection.
	inDegree := make(map[string]int, len(selected))
	dependents := make(map[string][]string, len(selected))
	for id := range selected {
		j := wf.Jobs[id]
		inDegree[id] = 0
		for _, dep := range j.Needs {
			if _, ok := wf.Jobs[dep]; !ok {
				return nil, fmt.Errorf("job %q depends on unknown job %q", id, dep)
			}
			inDegree[id]++
			dependents[dep] = append(dependents[dep], id)
		}
	}

	var queue []string
	for _, id := range wf.JobOrder {
		if selected[id] && inDegree[id] == 0 {
			queue = append(queue, id)
		}
	}

	var topoOrder []string
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		topoOrder = append(topoOrder, cur)
		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}

	if len(topoOrder) != len(selected) {
		return nil, fmt.Errorf("cyclic job dependency detected in workflow %q", wf.Name)
	}

	plan := &Plan{
		Workflow: wf,
		JobOrder: topoOrder,
	}

	for _, id := range topoOrder {
		j := wf.Jobs[id]
		combos, err := ExpandMatrix(j.Strategy)
		if err != nil {
			return nil, fmt.Errorf("job %q matrix expansion: %w", id, err)
		}
		for _, combo := range combos {
			instID := formatInstanceID(id, combo)
			plan.Jobs = append(plan.Jobs, &PlannedJob{
				InstanceID: instID,
				JobID:      id,
				Job:        j,
				Matrix:     combo,
				Needs:      append([]string(nil), j.Needs...),
			})
		}
	}

	return plan, nil
}

func formatInstanceID(jobID string, matrix map[string]any) string {
	if len(matrix) == 0 {
		return jobID
	}
	keys := make([]string, 0, len(matrix))
	for k := range matrix {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%v", k, matrix[k])
	}
	return fmt.Sprintf("%s (%s)", jobID, strings.Join(parts, ", "))
}
