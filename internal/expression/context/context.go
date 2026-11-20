package context

import "strings"

// StepContext stores outputs and status for a completed or skipped step.
type StepContext struct {
	Outputs    map[string]string
	Outcome    string
	Conclusion string
}

// NeedContext stores outputs and result for a completed upstream job.
type NeedContext struct {
	Outputs map[string]string
	Result  string
}

// EvalContext holds all GitHub Actions expression contexts available during evaluation.
type EvalContext struct {
	GitHub       map[string]any
	Runner       map[string]any
	Env          map[string]string
	Vars         map[string]string
	Secrets      map[string]string
	Steps        map[string]*StepContext
	Needs        map[string]*NeedContext
	Matrix       map[string]any
	Inputs       map[string]any
	JobStatus    string // "success", "failure", or "cancelled"
	Cancelled    bool
	WorkspaceDir string
}

// New creates an initialized EvalContext with empty maps and JobStatus "success".
func New() *EvalContext {
	return &EvalContext{
		GitHub:    make(map[string]any),
		Runner:    make(map[string]any),
		Env:       make(map[string]string),
		Vars:      make(map[string]string),
		Secrets:   make(map[string]string),
		Steps:     make(map[string]*StepContext),
		Needs:     make(map[string]*NeedContext),
		Matrix:    make(map[string]any),
		Inputs:    make(map[string]any),
		JobStatus: "success",
	}
}

// Lookup resolves a top-level context name case-insensitively.
func (c *EvalContext) Lookup(name string) (any, bool) {
	if c == nil {
		return nil, false
	}
	switch strings.ToLower(name) {
	case "github":
		return c.GitHub, true
	case "runner":
		return c.Runner, true
	case "env":
		return stringMapToAny(c.Env), true
	case "vars":
		return stringMapToAny(c.Vars), true
	case "secrets":
		return stringMapToAny(c.Secrets), true
	case "steps":
		out := make(map[string]any, len(c.Steps))
		for id, st := range c.Steps {
			out[id] = map[string]any{
				"outputs":    stringMapToAny(st.Outputs),
				"outcome":    st.Outcome,
				"conclusion": st.Conclusion,
			}
		}
		return out, true
	case "needs":
		out := make(map[string]any, len(c.Needs))
		for id, nd := range c.Needs {
			out[id] = map[string]any{
				"outputs": stringMapToAny(nd.Outputs),
				"result":  nd.Result,
			}
		}
		return out, true
	case "matrix":
		return c.Matrix, true
	case "inputs":
		return c.Inputs, true
	case "job":
		return map[string]any{
			"status": c.JobStatus,
		}, true
	default:
		return nil, false
	}
}

func stringMapToAny(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
