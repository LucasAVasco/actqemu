package composite

import (
	"context"
	"fmt"
	"io"
	"time"

	jsaction "github.com/LucasAVAsco/actqemu/internal/actions/javascript"
	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/runner/commands"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workspace"
)

const maxCompositeDepth = 10

// RunOptions configures execution of a composite action inside an existing job VM.
type RunOptions struct {
	ExecutionID     string
	ActionID        string
	Action          *resolver.ResolvedAction
	HostWorkDir     string
	WorkspaceDir    string
	ParentEnv       map[string]string
	ParentEvalCtx   *exprctx.EvalContext
	PathPrepend     []string
	With            map[string]string
	Masker          *commands.Masker
	Verbose         bool
	ContinueOnError bool
	Stdout          io.Writer
	Stderr          io.Writer
	Depth           int
}

// Executor runs composite actions recursively inside the current job's guest VM.
type Executor struct {
	client          guestclient.Client
	actionResolver  *resolver.Resolver
	nodeProvisioner jsaction.RuntimeProvisioner
}

// NewExecutor creates a composite action Executor.
func NewExecutor(client guestclient.Client, res *resolver.Resolver, nodeProv jsaction.RuntimeProvisioner) *Executor {
	return &Executor{
		client:          client,
		actionResolver:  res,
		nodeProvisioner: nodeProv,
	}
}

// Run executes all steps of a composite action inside the current VM and evaluates composite outputs.
func (e *Executor) Run(ctx context.Context, opts RunOptions) (*stepexec.Result, error) {
	start := time.Now()
	res := &stepexec.Result{
		ExecutionID:  opts.ExecutionID,
		Status:       stepexec.StatusFailure,
		Outcome:      stepexec.StatusFailure,
		Conclusion:   stepexec.StatusFailure,
		EnvUpdates:   make(map[string]string),
		Outputs:      make(map[string]string),
		StateUpdates: make(map[string]string),
	}

	if opts.Depth >= maxCompositeDepth {
		res.Err = fmt.Errorf("composite action nesting exceeded maximum depth (%d)", maxCompositeDepth)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	guestActionDir := "/tmp/actqemu/actions/" + opts.ExecutionID
	if _, err := workspace.Transfer(ctx, e.client, workspace.Options{
		HostDir:       opts.Action.LocalDir,
		GuestDir:      guestActionDir,
		IncludeGitDir: false,
	}); err != nil {
		res.Err = fmt.Errorf("uploading composite action %q: %w", opts.Action.Ref.Raw, err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	// Build scoped child EvalContext with composite inputs and fresh inner steps map.
	childCtx := cloneContextForComposite(opts.ParentEvalCtx, guestActionDir)
	for k, inp := range opts.Action.Metadata.Inputs {
		if inp.Default != "" {
			val, err := evaluator.Interpolate(inp.Default, childCtx)
			if err == nil {
				childCtx.Inputs[k] = val
			} else {
				childCtx.Inputs[k] = inp.Default
			}
		}
	}
	for k, v := range opts.With {
		childCtx.Inputs[k] = v
	}

	curEnv := make(map[string]string, len(opts.ParentEnv)+4)
	for k, v := range opts.ParentEnv {
		curEnv[k] = v
	}
	curEnv["GITHUB_ACTION"] = opts.ActionID
	curEnv["GITHUB_ACTION_PATH"] = guestActionDir
	curEnv["GITHUB_ACTION_REPOSITORY"] = opts.Action.Ref.Repository()
	curEnv["GITHUB_ACTION_REF"] = opts.Action.Ref.Ref

	curPath := append([]string(nil), opts.PathPrepend...)
	stepRunner := stepexec.NewExecutor(e.client)
	jsRunner := jsaction.NewExecutor(e.client)

	var firstErr error
	for i, cst := range opts.Action.Metadata.Runs.Steps {
		shouldRun, err := evaluator.EvalCondition(cst.If, childCtx)
		if err != nil {
			res.Err = fmt.Errorf("composite step %d condition: %w", i+1, err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
		if !shouldRun {
			if cst.ID != "" {
				childCtx.Steps[cst.ID] = &exprctx.StepContext{
					Outputs:    map[string]string{},
					Outcome:    string(stepexec.StatusSkipped),
					Conclusion: string(stepexec.StatusSkipped),
				}
			}
			continue
		}

		// Merge inner step env.
		stepEnv := make(map[string]string, len(curEnv)+len(cst.Env))
		for k, v := range curEnv {
			stepEnv[k] = v
		}
		savedEnv := childCtx.Env
		stepEvalEnv := make(map[string]string, len(childCtx.Env)+len(cst.Env))
		for k, v := range childCtx.Env {
			stepEvalEnv[k] = v
		}
		for k, v := range cst.Env {
			iv, err := evaluator.Interpolate(v, childCtx)
			if err != nil {
				res.Err = fmt.Errorf("composite step %d env %q: %w", i+1, k, err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
			stepEnv[k] = iv
			stepEvalEnv[k] = iv
		}
		stepEnv["ACTQEMU"] = "true"
		stepEvalEnv["ACTQEMU"] = "true"
		childCtx.Env = stepEvalEnv

		subExecID := fmt.Sprintf("%s-c%d", opts.ExecutionID, i+1)
		stdoutW := commands.NewStreamWriter(opts.Stdout, opts.Masker, true, opts.Verbose)
		stderrW := commands.NewStreamWriter(opts.Stderr, opts.Masker, false, opts.Verbose)

		var (
			subRes *stepexec.Result
			subErr error
		)

		if cst.Uses != "" {
			if e.actionResolver == nil {
				subErr = fmt.Errorf("nested action %q requires an action resolver", cst.Uses)
				subRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: subErr}
			} else {
				nested, rErr := e.actionResolver.Resolve(ctx, opts.HostWorkDir, cst.Uses)
				if rErr != nil {
					subErr = rErr
					subRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: subErr}
				} else {
					nestedWith := make(map[string]string, len(cst.With))
					for k, v := range cst.With {
						iv, _ := evaluator.Interpolate(v, childCtx)
						nestedWith[k] = iv
					}
					switch {
					case nested.Metadata != nil && nested.Metadata.IsComposite():
						subRes, subErr = e.Run(ctx, RunOptions{
							ExecutionID:     subExecID,
							ActionID:        cst.ID,
							Action:          nested,
							HostWorkDir:     opts.HostWorkDir,
							WorkspaceDir:    opts.WorkspaceDir,
							ParentEnv:       stepEnv,
							ParentEvalCtx:   childCtx,
							PathPrepend:     curPath,
							With:            nestedWith,
							Masker:          opts.Masker,
							Verbose:         opts.Verbose,
							ContinueOnError: cst.ContinueOnError,
							Stdout:          opts.Stdout,
							Stderr:          opts.Stderr,
							Depth:           opts.Depth + 1,
						})
					case nested.Metadata != nil && nested.Metadata.IsJavaScript():
						nodeBin, nErr := e.nodeProvisioner.EnsureInGuest(ctx, e.client, nested.Metadata.NodeMajorVersion())
						if nErr != nil {
							subErr = nErr
							subRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: subErr}
						} else if gDir, uErr := jsRunner.UploadAction(ctx, subExecID, nested.LocalDir); uErr != nil {
							subErr = uErr
							subRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: subErr}
						} else {
							subRes, subErr = jsRunner.RunPhase(ctx, jsaction.PhaseOptions{
								ExecutionID:     subExecID,
								ActionID:        cst.ID,
								Phase:           jsaction.PhaseMain,
								Entrypoint:      nested.Metadata.Runs.Main,
								Action:          nested,
								GuestActionDir:  gDir,
								GuestNodeBin:    nodeBin,
								WorkspaceDir:    opts.WorkspaceDir,
								Env:             stepEnv,
								With:            nestedWith,
								ContinueOnError: cst.ContinueOnError,
								Stdout:          stdoutW,
								Stderr:          stderrW,
							})
						}
					default:
						subErr = fmt.Errorf("unsupported nested action %q", cst.Uses)
						subRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: subErr}
					}
				}
			}
		} else {
			runText, err := evaluator.Interpolate(cst.Run, childCtx)
			if err != nil {
				childCtx.Env = savedEnv
				res.Err = fmt.Errorf("interpolating composite step %d run: %w", i+1, err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
			workDir, _ := evaluator.Interpolate(cst.WorkingDirectory, childCtx)
			subRes, subErr = stepRunner.Run(ctx, &model.Step{
				ID:               cst.ID,
				Name:             cst.Name,
				Run:              runText,
				Shell:            cst.Shell,
				WorkingDirectory: workDir,
				ContinueOnError:  cst.ContinueOnError,
			}, stepexec.Context{
				StepIndex:    i,
				ExecutionID:  subExecID,
				WorkspaceDir: opts.WorkspaceDir,
				Env:          stepEnv,
				PathPrepend:  curPath,
				Stdout:       stdoutW,
				Stderr:       stderrW,
			})
		}

		_ = stdoutW.Flush()
		_ = stderrW.Flush()
		childCtx.Env = savedEnv

		if subRes != nil {
			for k, v := range subRes.EnvUpdates {
				curEnv[k] = v
				childCtx.Env[k] = v
				res.EnvUpdates[k] = v
			}
			if len(subRes.PathPrepend) > 0 {
				curPath = append(subRes.PathPrepend, curPath...)
				res.PathPrepend = append(subRes.PathPrepend, res.PathPrepend...)
			}
			if cst.ID != "" {
				childCtx.Steps[cst.ID] = &exprctx.StepContext{
					Outputs:    subRes.Outputs,
					Outcome:    string(subRes.Outcome),
					Conclusion: string(subRes.Conclusion),
				}
			}
		}

		if subErr != nil {
			if firstErr == nil {
				firstErr = subErr
			}
			childCtx.JobStatus = "failure"
		}
	}

	// Evaluate composite action output expressions.
	for name, outDef := range opts.Action.Metadata.Outputs {
		if outDef.Value == "" {
			continue
		}
		val, err := evaluator.Interpolate(outDef.Value, childCtx)
		if err == nil {
			res.Outputs[name] = val
		}
	}

	res.Duration = time.Since(start)
	if firstErr != nil {
		res.Err = firstErr
		if opts.ContinueOnError {
			res.Outcome = stepexec.StatusFailure
			res.Conclusion = stepexec.StatusSuccess
			res.Status = stepexec.StatusSuccess
			return res, nil
		}
		return res, firstErr
	}

	res.Outcome = stepexec.StatusSuccess
	res.Conclusion = stepexec.StatusSuccess
	res.Status = stepexec.StatusSuccess
	return res, nil
}

func cloneContextForComposite(parent *exprctx.EvalContext, guestActionDir string) *exprctx.EvalContext {
	c := exprctx.New()
	if parent != nil {
		for k, v := range parent.GitHub {
			c.GitHub[k] = v
		}
		for k, v := range parent.Runner {
			c.Runner[k] = v
		}
		for k, v := range parent.Env {
			c.Env[k] = v
		}
		for k, v := range parent.Vars {
			c.Vars[k] = v
		}
		for k, v := range parent.Secrets {
			c.Secrets[k] = v
		}
		for k, v := range parent.Needs {
			c.Needs[k] = v
		}
		for k, v := range parent.Matrix {
			c.Matrix[k] = v
		}
		c.WorkspaceDir = parent.WorkspaceDir
	}
	c.Vars["ACTQEMU"] = "true"
	c.Env["ACTQEMU"] = "true"
	c.GitHub["action_path"] = guestActionDir
	return c
}
