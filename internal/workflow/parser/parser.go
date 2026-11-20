package parser

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
)

// ParseFile reads and parses a GitHub Actions workflow YAML file.
func ParseFile(path string) (*model.Workflow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading workflow %q: %w", path, err)
	}
	wf, err := ParseBytes(data, path)
	if err != nil {
		return nil, fmt.Errorf("parsing workflow %q: %w", path, err)
	}
	return wf, nil
}

// ParseBytes parses raw workflow YAML bytes into a typed Workflow model.
func ParseBytes(data []byte, sourcePath string) (*model.Workflow, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("workflow root must be a YAML mapping")
	}

	root := doc.Content[0]
	wf := &model.Workflow{
		FilePath: sourcePath,
		Env:      make(map[string]string),
		Jobs:     make(map[string]*model.Job),
	}

	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		val := root.Content[i+1]

		switch key {
		case "name":
			wf.Name = val.Value
		case "on":
			events, err := parseEvents(val)
			if err != nil {
				return nil, fmt.Errorf("invalid 'on' trigger: %w", err)
			}
			wf.On = events
		case "env":
			env, err := parseStringMap(val)
			if err != nil {
				return nil, fmt.Errorf("invalid workflow 'env': %w", err)
			}
			wf.Env = env
		case "jobs":
			if val.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("'jobs' must be a mapping")
			}
			for j := 0; j+1 < len(val.Content); j += 2 {
				jobID := val.Content[j].Value
				jobNode := val.Content[j+1]
				job, err := parseJob(jobID, jobNode)
				if err != nil {
					return nil, fmt.Errorf("job %q: %w", jobID, err)
				}
				wf.Jobs[jobID] = job
				wf.JobOrder = append(wf.JobOrder, jobID)
			}
		}
	}

	if wf.Name == "" && sourcePath != "" {
		wf.Name = filepath.Base(sourcePath)
	}
	if len(wf.Jobs) == 0 {
		return nil, fmt.Errorf("workflow must define at least one job")
	}

	return wf, nil
}

func parseJob(id string, node *yaml.Node) (*model.Job, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("job definition must be a mapping")
	}

	job := &model.Job{
		ID:  id,
		Env: make(map[string]string),
	}

	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]

		switch key {
		case "name":
			job.Name = val.Value
		case "runs-on":
			labels, err := parseStringOrSlice(val)
			if err != nil {
				return nil, fmt.Errorf("invalid 'runs-on': %w", err)
			}
			job.RunsOn = labels
		case "needs":
			needs, err := parseStringOrSlice(val)
			if err != nil {
				return nil, fmt.Errorf("invalid 'needs': %w", err)
			}
			job.Needs = needs
		case "env":
			env, err := parseStringMap(val)
			if err != nil {
				return nil, fmt.Errorf("invalid job 'env': %w", err)
			}
			job.Env = env
		case "timeout-minutes":
			var timeout int
			if err := val.Decode(&timeout); err != nil {
				return nil, fmt.Errorf("invalid 'timeout-minutes': %w", err)
			}
			job.Timeout = timeout
		case "steps":
			if val.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("'steps' must be a sequence")
			}
			for idx, stepNode := range val.Content {
				step, err := parseStep(stepNode)
				if err != nil {
					return nil, fmt.Errorf("step %d: %w", idx+1, err)
				}
				job.Steps = append(job.Steps, step)
			}
		}
	}

	if len(job.RunsOn) == 0 {
		return nil, fmt.Errorf("missing required 'runs-on' field")
	}

	return job, nil
}

func parseStep(node *yaml.Node) (*model.Step, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("step must be a mapping")
	}

	step := &model.Step{
		Env:  make(map[string]string),
		With: make(map[string]string),
	}

	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := node.Content[i+1]

		switch key {
		case "id":
			step.ID = val.Value
		case "name":
			step.Name = val.Value
		case "run":
			step.Run = val.Value
		case "uses":
			step.Uses = val.Value
		case "shell":
			step.Shell = val.Value
		case "working-directory":
			step.WorkingDirectory = val.Value
		case "env":
			env, err := parseStringMap(val)
			if err != nil {
				return nil, fmt.Errorf("invalid step 'env': %w", err)
			}
			step.Env = env
		case "with":
			with, err := parseStringMap(val)
			if err != nil {
				return nil, fmt.Errorf("invalid step 'with': %w", err)
			}
			step.With = with
		}
	}

	if step.Run == "" && step.Uses == "" {
		return nil, fmt.Errorf("step must specify either 'run' or 'uses'")
	}

	return step, nil
}

func parseEvents(node *yaml.Node) ([]string, error) {
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Value == "" {
			return nil, fmt.Errorf("empty event name")
		}
		return []string{node.Value}, nil
	case yaml.SequenceNode:
		var out []string
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("event list items must be strings")
			}
			out = append(out, item.Value)
		}
		return out, nil
	case yaml.MappingNode:
		var out []string
		for i := 0; i+1 < len(node.Content); i += 2 {
			out = append(out, node.Content[i].Value)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported YAML kind for 'on'")
	}
}

func parseStringOrSlice(node *yaml.Node) ([]string, error) {
	switch node.Kind {
	case yaml.ScalarNode:
		if node.Value == "" {
			return nil, fmt.Errorf("empty string value")
		}
		return []string{node.Value}, nil
	case yaml.SequenceNode:
		var out []string
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("sequence items must be strings")
			}
			out = append(out, item.Value)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected string or sequence of strings")
	}
}

func parseStringMap(node *yaml.Node) (map[string]string, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected mapping")
	}
	out := make(map[string]string, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		out[node.Content[i].Value] = node.Content[i+1].Value
	}
	return out, nil
}
