package model

import "fmt"

// Workflow represents a parsed GitHub Actions workflow definition.
type Workflow struct {
	Name     string
	FilePath string
	On       []string
	Env      map[string]string
	Jobs     map[string]*Job
	JobOrder []string
}

// Job represents a single job within a workflow.
type Job struct {
	ID      string
	Name    string
	RunsOn  []string
	Needs   []string
	Env     map[string]string
	Steps   []*Step
	Timeout int
}

// DisplayName returns the human-readable job name, falling back to its ID.
func (j *Job) DisplayName() string {
	if j.Name != "" {
		return j.Name
	}
	return j.ID
}

// PrimaryRunner returns the primary runs-on label (e.g. "ubuntu-24.04").
func (j *Job) PrimaryRunner() string {
	if len(j.RunsOn) > 0 {
		return j.RunsOn[0]
	}
	return ""
}

// Step represents a single step within a job.
type Step struct {
	ID               string
	Name             string
	Run              string
	Uses             string
	Shell            string
	WorkingDirectory string
	Env              map[string]string
	With             map[string]string
}

// DisplayName returns the human-readable step name, falling back to ID or a truncated command.
func (s *Step) DisplayName(index int) string {
	if s.Name != "" {
		return s.Name
	}
	if s.ID != "" {
		return s.ID
	}
	if s.Uses != "" {
		return s.Uses
	}
	return fmt.Sprintf("Step %d", index+1)
}
