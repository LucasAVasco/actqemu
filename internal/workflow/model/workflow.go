package model

import "fmt"

// RunDefaults specifies default shell and working directory for run steps.
type RunDefaults struct {
	Shell            string
	WorkingDirectory string
}

// Defaults groups workflow-level or job-level default settings.
type Defaults struct {
	Run RunDefaults
}

// Concurrency describes workflow-level or job-level concurrency controls.
type Concurrency struct {
	Group            string
	CancelInProgress bool
}

// Matrix defines strategy.matrix dimensions, include, and exclude rules.
type Matrix struct {
	Dimensions map[string][]any
	Include    []map[string]any
	Exclude    []map[string]any
}

// Strategy defines job execution strategy (matrix, fail-fast, max-parallel).
type Strategy struct {
	Matrix      *Matrix
	FailFast    *bool
	MaxParallel int
}

// IsFailFast returns true unless fail-fast is explicitly set to false.
func (s *Strategy) IsFailFast() bool {
	if s == nil || s.FailFast == nil {
		return true
	}
	return *s.FailFast
}

// Workflow represents a parsed GitHub Actions workflow definition.
type Workflow struct {
	Name        string
	FilePath    string
	On          []string
	Env         map[string]string
	Defaults    Defaults
	Concurrency *Concurrency
	Jobs        map[string]*Job
	JobOrder    []string
}

// Job represents a single job within a workflow.
type Job struct {
	ID              string
	Name            string
	If              string
	RunsOn          []string
	Needs           []string
	Env             map[string]string
	Defaults        Defaults
	Outputs         map[string]string
	Strategy        *Strategy
	Concurrency     *Concurrency
	Steps           []*Step
	TimeoutMinutes  int
	ContinueOnError bool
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
	If               string
	Run              string
	Uses             string
	Shell            string
	WorkingDirectory string
	Env              map[string]string
	With             map[string]string
	ContinueOnError  bool
	TimeoutMinutes   int
}

// DisplayName returns the human-readable step name, falling back to ID or step number.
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
