package environment

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBuildAndDetectGitInfo(t *testing.T) {
	// Non-git directory falls back to safe local defaults.
	nonGit := t.TempDir()
	ctx, env := Build(BuildOptions{
		HostWorkDir:    nonGit,
		GuestWorkspace: "/home/runner/work/repo",
		WorkflowName:   "CI",
		EventName:      "pull_request",
		EventPathGuest: "/tmp/actqemu/event.json",
		Secrets:        map[string]string{"TOK": "sec"},
		Vars:           map[string]string{"ENV": "dev", "ACTQEMU": "false"},
	})

	if env["GITHUB_EVENT_NAME"] != "pull_request" || env["RUNNER_OS"] != "Linux" || env["GITHUB_WORKSPACE"] != "/home/runner/work/repo" || env["ACTQEMU"] != "true" {
		t.Errorf("unexpected env: %+v", env)
	}
	if ctx.Secrets["TOK"] != "sec" || ctx.Vars["ENV"] != "dev" || ctx.Vars["ACTQEMU"] != "true" || ctx.Env["ACTQEMU"] != "true" || ctx.GitHub["workflow"] != "CI" {
		t.Errorf("unexpected context: secrets=%v vars=%v env=%v github=%v", ctx.Secrets, ctx.Vars, ctx.Env, ctx.GitHub)
	}

	// Real git repository extracts branch, commit SHA, and remote repo name.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	gitDir := t.TempDir()
	cmds := [][]string{
		{"init", "-b", "feature/test"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test User"},
		{"remote", "add", "origin", "https://github.com/LucasAVAsco/actqemu.git"},
	}
	for _, args := range cmds {
		c := exec.Command("git", args...)
		c.Dir = gitDir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(gitDir, "a.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "a.txt"}, {"commit", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = gitDir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}

	info := DetectGitInfo(gitDir)
	if info.Repository != "LucasAVAsco/actqemu" {
		t.Errorf("Repository = %q, want LucasAVAsco/actqemu", info.Repository)
	}
	if info.RefName != "feature/test" || info.Ref != "refs/heads/feature/test" {
		t.Errorf("Ref = %q (%q), want refs/heads/feature/test", info.Ref, info.RefName)
	}
	if len(info.SHA) != 40 || info.SHA == "0000000000000000000000000000000000000000" {
		t.Errorf("expected real 40-char git SHA, got %q", info.SHA)
	}
}
