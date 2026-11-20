package context

import "testing"

func TestEvalContextLookup(t *testing.T) {
	var nilCtx *EvalContext
	if _, ok := nilCtx.Lookup("github"); ok {
		t.Fatal("expected nil EvalContext.Lookup to return false")
	}

	ctx := New()
	ctx.GitHub["repository"] = "owner/repo"
	ctx.Runner["os"] = "Linux"
	ctx.Env["FOO"] = "bar"
	ctx.Vars["V"] = "1"
	ctx.Secrets["S"] = "hidden"
	ctx.Steps["s1"] = &StepContext{
		Outputs:    map[string]string{"out": "val"},
		Outcome:    "success",
		Conclusion: "success",
	}
	ctx.Needs["build"] = &NeedContext{
		Outputs: map[string]string{"art": "bin"},
		Result:  "success",
	}
	ctx.Matrix["os"] = "ubuntu-24.04"
	ctx.Inputs["debug"] = true
	ctx.JobStatus = "failure"

	names := []string{
		"github", "GITHUB", "runner", "env", "vars", "secrets",
		"steps", "needs", "matrix", "inputs", "job",
	}
	for _, name := range names {
		val, ok := ctx.Lookup(name)
		if !ok || val == nil {
			t.Errorf("Lookup(%q) = (%v, %v), want non-nil true", name, val, ok)
		}
	}

	if _, ok := ctx.Lookup("unknown_context"); ok {
		t.Error("expected unknown_context to return false")
	}

	jobMap := mustMap(t, ctx, "job")
	if jobMap["status"] != "failure" {
		t.Errorf("job.status = %v, want failure", jobMap["status"])
	}
	stepsMap := mustMap(t, ctx, "steps")
	s1 := stepsMap["s1"].(map[string]any)
	if s1["outcome"] != "success" || s1["outputs"].(map[string]any)["out"] != "val" {
		t.Errorf("unexpected steps.s1: %#v", s1)
	}
	needsMap := mustMap(t, ctx, "needs")
	build := needsMap["build"].(map[string]any)
	if build["result"] != "success" || build["outputs"].(map[string]any)["art"] != "bin" {
		t.Errorf("unexpected needs.build: %#v", build)
	}
}

func mustMap(t *testing.T, ctx *EvalContext, name string) map[string]any {
	t.Helper()
	val, ok := ctx.Lookup(name)
	if !ok {
		t.Fatalf("missing context %q", name)
	}
	m, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("context %q is %T, want map[string]any", name, val)
	}
	return m
}
