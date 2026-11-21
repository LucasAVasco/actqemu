package environment

import (
	"os/exec"
	"path/filepath"
	"strings"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
)

// BuildOptions provides local repository and execution metadata used to populate
// GitHub Actions contexts and environment variables.
type BuildOptions struct {
	HostWorkDir    string
	GuestWorkspace string
	WorkflowName   string
	EventName      string
	EventPayload   map[string]any
	EventPathGuest string
	RunnerName     string
	RunnerOS       string
	RunnerArch     string
	RunnerTemp     string
	ToolCache      string
	Actor          string
	Secrets        map[string]string
	Vars           map[string]string
}

// GitInfo holds metadata extracted from a local git repository, when present.
type GitInfo struct {
	Repository string
	Ref        string
	RefName    string
	SHA        string
}

// DetectGitInfo inspects hostWorkDir using git if available, falling back to safe local defaults.
func DetectGitInfo(hostWorkDir string) GitInfo {
	info := GitInfo{
		Repository: "local/" + filepath.Base(hostWorkDir),
		Ref:        "refs/heads/main",
		RefName:    "main",
		SHA:        "0000000000000000000000000000000000000000",
	}

	if branch := runGit(hostWorkDir, "rev-parse", "--abbrev-ref", "HEAD"); branch != "" && branch != "HEAD" {
		info.RefName = branch
		info.Ref = "refs/heads/" + branch
	}
	if sha := runGit(hostWorkDir, "rev-parse", "HEAD"); len(sha) == 40 {
		info.SHA = sha
	}
	if remote := runGit(hostWorkDir, "config", "--get", "remote.origin.url"); remote != "" {
		if repo := parseRepoFromRemote(remote); repo != "" {
			info.Repository = repo
		}
	}
	return info
}

// Build constructs an EvalContext and the initial GITHUB_* / RUNNER_* environment variables.
func Build(opts BuildOptions) (*exprctx.EvalContext, map[string]string) {
	gitInfo := DetectGitInfo(opts.HostWorkDir)

	eventName := opts.EventName
	if eventName == "" {
		eventName = "push"
	}
	actor := opts.Actor
	if actor == "" {
		actor = "actqemu"
	}
	runnerOS := opts.RunnerOS
	if runnerOS == "" {
		runnerOS = "Linux"
	}
	runnerArch := opts.RunnerArch
	if runnerArch == "" {
		runnerArch = "X64"
	}
	runnerName := opts.RunnerName
	if runnerName == "" {
		runnerName = "actqemu-local"
	}
	runnerTemp := opts.RunnerTemp
	if runnerTemp == "" {
		runnerTemp = "/tmp/actqemu"
	}
	toolCache := opts.ToolCache
	if toolCache == "" {
		toolCache = "/opt/hostedtoolcache"
	}
	eventPayload := opts.EventPayload
	if eventPayload == nil {
		eventPayload = map[string]any{}
	}

	ctx := exprctx.New()
	ctx.WorkspaceDir = opts.HostWorkDir
	ctx.GitHub = map[string]any{
		"repository":        gitInfo.Repository,
		"ref":               gitInfo.Ref,
		"ref_name":          gitInfo.RefName,
		"sha":               gitInfo.SHA,
		"event_name":        eventName,
		"event":             eventPayload,
		"event_path":        opts.EventPathGuest,
		"actor":             actor,
		"workflow":          opts.WorkflowName,
		"workspace":         opts.GuestWorkspace,
		"run_id":            "local",
		"run_number":        "1",
		"action":            "",
		"action_path":       "",
		"action_repository": "",
		"action_ref":        "",
	}
	ctx.Runner = map[string]any{
		"os":         runnerOS,
		"arch":       runnerArch,
		"name":       runnerName,
		"temp":       runnerTemp,
		"tool_cache": toolCache,
	}
	for k, v := range opts.Vars {
		ctx.Vars[k] = v
	}
	ctx.Vars["ACTQEMU"] = "true"
	ctx.Env["ACTQEMU"] = "true"
	for k, v := range opts.Secrets {
		ctx.Secrets[k] = v
	}

	env := map[string]string{
		"ACTQEMU":                         "true",
		"CI":                              "true",
		"COREPACK_ENABLE_DOWNLOAD_PROMPT": "0",
		"GITHUB_ACTION":                   "",
		"GITHUB_ACTION_PATH":              "",
		"GITHUB_ACTION_REPOSITORY":        "",
		"GITHUB_ACTION_REF":               "",
		"GITHUB_ACTOR":                    actor,
		"GITHUB_EVENT_NAME":               eventName,
		"GITHUB_EVENT_PATH":               opts.EventPathGuest,
		"GITHUB_REF":                      gitInfo.Ref,
		"GITHUB_REPOSITORY":               gitInfo.Repository,
		"GITHUB_RUN_ID":                   "local",
		"GITHUB_RUN_NUMBER":               "1",
		"GITHUB_SHA":                      gitInfo.SHA,
		"GITHUB_WORKFLOW":                 opts.WorkflowName,
		"GITHUB_WORKSPACE":                opts.GuestWorkspace,
		"RUNNER_ARCH":                     runnerArch,
		"RUNNER_NAME":                     runnerName,
		"RUNNER_OS":                       runnerOS,
		"RUNNER_TEMP":                     runnerTemp,
		"RUNNER_TOOL_CACHE":               toolCache,
	}

	return ctx, env
}

func runGit(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func parseRepoFromRemote(remote string) string {
	r := strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	// Handle SSH form: git@github.com:owner/repo
	if idx := strings.LastIndex(r, ":"); idx != -1 && !strings.Contains(r[idx+1:], "://") {
		candidate := strings.TrimPrefix(r[idx+1:], "/")
		if strings.Count(candidate, "/") == 1 {
			return candidate
		}
	}
	// Handle HTTPS form: https://github.com/owner/repo
	parts := strings.Split(r, "/")
	if len(parts) >= 2 {
		owner := parts[len(parts)-2]
		repo := parts[len(parts)-1]
		if owner != "" && repo != "" {
			return owner + "/" + repo
		}
	}
	return ""
}
