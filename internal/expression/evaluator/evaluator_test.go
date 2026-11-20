package evaluator_test

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
)

func newTestCtx(t *testing.T) *exprctx.EvalContext {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "go.sum"), []byte("checksum-data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "sub", "ignore.tmp"), []byte("tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := exprctx.New()
	ctx.WorkspaceDir = ws
	ctx.GitHub = map[string]any{
		"repository": "LucasAVAsco/actqemu",
		"ref":        "refs/heads/main",
		"event_name": "push",
		"event": map[string]any{
			"commits": []any{
				map[string]any{"id": "c1", "msg": "first"},
				map[string]any{"id": "c2", "msg": "second"},
			},
		},
	}
	ctx.Runner = map[string]any{
		"os":   "Linux",
		"arch": "X64",
	}
	ctx.Env["MY_VAR"] = "hello"
	ctx.Vars["DEPLOY_ENV"] = "staging"
	ctx.Secrets["API_KEY"] = "super-secret"
	ctx.Steps["build"] = &exprctx.StepContext{
		Outputs:    map[string]string{"version": "1.2.3"},
		Outcome:    "success",
		Conclusion: "success",
	}
	ctx.Needs["test"] = &exprctx.NeedContext{
		Outputs: map[string]string{"sha": "abc123"},
		Result:  "success",
	}
	ctx.Matrix["go"] = "1.24"
	return ctx
}

func TestEvalContextsAndOperators(t *testing.T) {
	ctx := newTestCtx(t)

	cases := []struct {
		expr string
		want any
	}{
		{"github.repository", "LucasAVAsco/actqemu"},
		{"GITHUB.REF", "refs/heads/main"},
		{"runner.os == 'linux'", true},
		{"runner.os != 'Windows'", true},
		{"matrix.go", "1.24"},
		{"steps.build.outputs.version", "1.2.3"},
		{"needs.test.result == 'success'", true},
		{"env.MY_VAR", "hello"},
		{"vars.DEPLOY_ENV", "staging"},
		{"secrets.API_KEY", "super-secret"},
		{"!false && (1 < 2 || false)", true},
		{"'' || 'fallback'", "fallback"},
		{"'a' && 'b'", "b"},
		{"'a''b'", "a'b"},
		{"null == false", true},
		{"1 < 2", true},
		{"2 <= 2", true},
		{"3 > 2", true},
		{"2 >= 3", false},
		{"'alpha' < 'Beta'", true},
		{"'beta' > 'Alpha'", true},
		{"'42' == 42", true},
		{"true == 1", true},
		{"github.event.commits[1].id", "c2"},
		{"github.event.commits[99]", nil},
		{"github.event.commits[-1]", nil},
		{"github['REPOSITORY']", "LucasAVAsco/actqemu"},
		{"unknown.prop", nil},
		{"github.missing.nested", nil},
	}

	for _, tc := range cases {
		got, err := evaluator.Eval(tc.expr, ctx)
		if err != nil {
			t.Errorf("Eval(%q) error: %v", tc.expr, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Eval(%q) = %#v, want %#v", tc.expr, got, tc.want)
		}
	}
}

func TestShortCircuitLogicalOperators(t *testing.T) {
	ctx := newTestCtx(t)

	// RHS calls an unknown function; short-circuiting must prevent evaluating it.
	if got, err := evaluator.Eval("false && nonexistent()", ctx); err != nil || got != false {
		t.Errorf("false && nonexistent() = (%v, %v), want (false, nil)", got, err)
	}
	if got, err := evaluator.Eval("true || nonexistent()", ctx); err != nil || got != true {
		t.Errorf("true || nonexistent() = (%v, %v), want (true, nil)", got, err)
	}
}

func TestBuiltinFunctions(t *testing.T) {
	ctx := newTestCtx(t)

	cases := []struct {
		expr string
		want any
	}{
		{"success()", true},
		{"failure()", false},
		{"always()", true},
		{"cancelled()", false},
		{"contains('Hello World', 'world')", true},
		{"contains('Hello', 'xyz')", false},
		{"startsWith('refs/heads/main', 'refs/heads/')", true},
		{"endsWith('app.tar.gz', '.gz')", true},
		{"format('Repo: {0} ({1})', github.repository, runner.os)", "Repo: LucasAVAsco/actqemu (Linux)"},
		{"format('{{escaped}} {0}', 'ok')", "{escaped} ok"},
		{"join(fromJSON('[\"a\",\"b\",\"c\"]'), '-')", "a-b-c"},
		{"join(fromJSON('[\"a\",\"b\"]'))", "a,b"},
		{"join('scalar', '-')", "scalar"},
		{"contains(fromJSON('[\"x\",\"y\"]'), 'Y')", true},
		{"contains(fromJSON('[\"x\",\"y\"]'), 'z')", false},
		{"fromJSON('{\"a\":{\"b\":42}}').a.b", float64(42)},
		{"join(fromJSON('[{\"n\":\"a\"},{\"n\":\"b\"}]').*.n, ',')", "a,b"},
		{"join(github.event.commits.*.id, ':')", "c1:c2"},
	}

	for _, tc := range cases {
		got, err := evaluator.Eval(tc.expr, ctx)
		if err != nil {
			t.Errorf("Eval(%q) error: %v", tc.expr, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Eval(%q) = %#v, want %#v", tc.expr, got, tc.want)
		}
	}

	// toJSON
	jsonVal, err := evaluator.Eval("toJSON(runner)", ctx)
	if err != nil {
		t.Fatalf("toJSON failed: %v", err)
	}
	if s, ok := jsonVal.(string); !ok || s == "" {
		t.Fatalf("unexpected toJSON output: %#v", jsonVal)
	}

	// hashFiles with inclusion and exclusion patterns
	h1, err := evaluator.Eval("hashFiles('**/go.sum')", ctx)
	if err != nil {
		t.Fatalf("hashFiles failed: %v", err)
	}
	hStr, ok := h1.(string)
	if !ok || len(hStr) != 64 {
		t.Fatalf("expected 64-char sha256 hex from hashFiles, got %#v", h1)
	}
	hExcl, err := evaluator.Eval("hashFiles('**/*', '!**/ignore.tmp')", ctx)
	if err != nil {
		t.Fatalf("hashFiles with exclusion failed: %v", err)
	}
	if hExcl != hStr {
		t.Errorf("hashFiles excluding ignore.tmp should match go.sum-only hash: got %v, want %v", hExcl, hStr)
	}
	hEmpty, err := evaluator.Eval("hashFiles('nonexistent-*.lock')", ctx)
	if err != nil {
		t.Fatalf("hashFiles empty failed: %v", err)
	}
	if hEmpty != "" {
		t.Errorf("expected empty hash for unmatched pattern, got %#v", hEmpty)
	}
}

func TestBuiltinFunctionErrors(t *testing.T) {
	ctx := newTestCtx(t)

	badCalls := []string{
		"unknownFn()",
		"success(1)",
		"failure(1)",
		"always(1)",
		"cancelled(1)",
		"contains('a')",
		"startsWith('a')",
		"endsWith('a')",
		"format()",
		"format('{0}')",
		"format('{unclosed', 'a')",
		"format('bad } brace', 'a')",
		"join()",
		"join('a', ',', 'extra')",
		"toJSON()",
		"fromJSON()",
		"fromJSON('{bad json')",
		"hashFiles()",
	}
	for _, expr := range badCalls {
		if _, err := evaluator.Eval(expr, ctx); err == nil {
			t.Errorf("Eval(%q) succeeded, expected error", expr)
		}
	}
}

func TestInterpolateAndConditions(t *testing.T) {
	ctx := newTestCtx(t)

	out, err := evaluator.Interpolate("Building ${{ github.repository }} v${{ steps.build.outputs.version }} on ${{ runner.os }}", ctx)
	if err != nil {
		t.Fatalf("Interpolate failed: %v", err)
	}
	want := "Building LucasAVAsco/actqemu v1.2.3 on Linux"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}

	// Closing braces inside a single-quoted string must not terminate the expression early.
	braces, err := evaluator.Interpolate("val=${{ 'a}}b' }}!", ctx)
	if err != nil || braces != "val=a}}b!" {
		t.Errorf("Interpolate with embedded '}}': got (%q, %v), want ('val=a}}b!', nil)", braces, err)
	}

	// Unclosed expression must error.
	if _, err := evaluator.Interpolate("broken ${{ github.ref", ctx); err == nil {
		t.Error("expected error for unclosed ${{")
	}

	// Empty condition defaults to success().
	if ok, err := evaluator.EvalCondition("", ctx); err != nil || !ok {
		t.Errorf("empty condition on success = (%v, %v), want (true, nil)", ok, err)
	}

	// Implicit success() when job fails.
	ctx.JobStatus = "failure"
	if ok, err := evaluator.EvalCondition("", ctx); err != nil || ok {
		t.Errorf("empty condition on failure = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := evaluator.EvalCondition("runner.os == 'Linux'", ctx); err != nil || ok {
		t.Errorf("condition without status fn on failure = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := evaluator.EvalCondition("failure() && runner.os == 'Linux'", ctx); err != nil || !ok {
		t.Errorf("failure() condition = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := evaluator.EvalCondition("${{ always() }}", ctx); err != nil || !ok {
		t.Errorf("always() condition = (%v, %v), want (true, nil)", ok, err)
	}

	// Cancelled state
	ctx.Cancelled = true
	if ok, err := evaluator.EvalCondition("cancelled()", ctx); err != nil || !ok {
		t.Errorf("cancelled() when cancelled = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := evaluator.EvalCondition("failure()", ctx); err != nil || ok {
		t.Errorf("failure() when cancelled = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestTypeConversions(t *testing.T) {
	if evaluator.ToBool(nil) || evaluator.ToBool(0) || evaluator.ToBool(int64(0)) || evaluator.ToBool("") || evaluator.ToBool(math.NaN()) {
		t.Error("expected falsy values to convert to false")
	}
	if !evaluator.ToBool(1) || !evaluator.ToBool(int64(5)) || !evaluator.ToBool("x") || !evaluator.ToBool([]any{}) {
		t.Error("expected truthy values to convert to true")
	}

	if evaluator.ToString(nil) != "" || evaluator.ToString(true) != "true" || evaluator.ToString(false) != "false" {
		t.Error("unexpected ToString for nil/bool")
	}
	if evaluator.ToString(float64(3.5)) != "3.5" || evaluator.ToString(42) != "42" || evaluator.ToString(int64(7)) != "7" {
		t.Error("unexpected ToString for numbers")
	}
	if evaluator.ToString(math.NaN()) != "NaN" || evaluator.ToString(math.Inf(1)) != "Infinity" || evaluator.ToString(math.Inf(-1)) != "-Infinity" {
		t.Error("unexpected ToString for NaN/Inf")
	}
	if evaluator.ToString([]any{1}) != "Array" || evaluator.ToString(map[string]any{}) != "Object" {
		t.Error("unexpected ToString for composite values")
	}
}
