package parser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseMilestone1Workflow(t *testing.T) {
	yamlData := `
name: QEMU runner test

on: push

jobs:
  test:
    runs-on: ubuntu-24.04

    steps:
      - name: Print greeting
        run: echo "Hello from QEMU!"

      - name: Inspect operating system
        run: uname -a

      - name: Inspect environment
        run: cat /etc/os-release

      - name: Create file
        run: echo "persistent" > test.txt

      - name: Read file
        run: cat test.txt
`
	wf, err := ParseBytes([]byte(yamlData), "milestone1.yml")
	if err != nil {
		t.Fatalf("ParseBytes failed: %v", err)
	}
	if wf.Name != "QEMU runner test" {
		t.Errorf("got workflow name %q, want %q", wf.Name, "QEMU runner test")
	}
	if len(wf.On) != 1 || wf.On[0] != "push" {
		t.Errorf("got events %v, want [push]", wf.On)
	}
	job, ok := wf.Jobs["test"]
	if !ok {
		t.Fatalf("expected job 'test'")
	}
	if job.PrimaryRunner() != "ubuntu-24.04" {
		t.Errorf("got runner %q, want ubuntu-24.04", job.PrimaryRunner())
	}
	if len(job.Steps) != 5 {
		t.Fatalf("got %d steps, want 5", len(job.Steps))
	}
	if job.Steps[0].Name != "Print greeting" || job.Steps[0].Run != `echo "Hello from QEMU!"` {
		t.Errorf("unexpected step 0: %+v", job.Steps[0])
	}
}

func TestParseFullFeaturesAndFile(t *testing.T) {
	yamlData := `
on: [push, pull_request]
env:
  GLOBAL: "1"
defaults:
  run:
    shell: bash
    working-directory: ./src
jobs:
  build:
    name: Build Job
    if: github.event_name == 'push'
    runs-on: [ubuntu-24.04, self-hosted]
    needs: [lint]
    timeout-minutes: 15
    continue-on-error: true
    env:
      JOB_VAR: "2"
    defaults:
      run:
        shell: sh
        working-directory: ./app
    outputs:
      ver: ${{ steps.s1.outputs.v }}
    steps:
      - id: s1
        name: Action step
        uses: ./my-action
        with:
          token: abc
      - id: s2
        if: always()
        shell: bash
        working-directory: ./sub
        continue-on-error: true
        timeout-minutes: 5
        env:
          STEP_VAR: "3"
        run: echo hi
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "ci.yml")
	if err := os.WriteFile(path, []byte(yamlData), 0o644); err != nil {
		t.Fatal(err)
	}

	wf, err := ParseFile(path)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	if wf.Name != "ci.yml" {
		t.Errorf("default name = %q, want ci.yml", wf.Name)
	}
	if wf.Env["GLOBAL"] != "1" || wf.Defaults.Run.Shell != "bash" || wf.Defaults.Run.WorkingDirectory != "./src" {
		t.Errorf("unexpected workflow env/defaults: %+v %+v", wf.Env, wf.Defaults)
	}

	j := wf.Jobs["build"]
	if j.Name != "Build Job" || j.If != "github.event_name == 'push'" || j.TimeoutMinutes != 15 || !j.ContinueOnError {
		t.Errorf("unexpected job fields: %+v", j)
	}
	if j.Defaults.Run.Shell != "sh" || j.Defaults.Run.WorkingDirectory != "./app" || j.Outputs["ver"] != "${{ steps.s1.outputs.v }}" {
		t.Errorf("unexpected job defaults/outputs: %+v %+v", j.Defaults, j.Outputs)
	}
	if len(j.Steps) != 2 || j.Steps[0].Uses != "./my-action" || j.Steps[0].With["token"] != "abc" {
		t.Errorf("unexpected step 0: %+v", j.Steps[0])
	}
	if !j.Steps[1].ContinueOnError || j.Steps[1].TimeoutMinutes != 5 || j.Steps[1].Env["STEP_VAR"] != "3" {
		t.Errorf("unexpected step 1: %+v", j.Steps[1])
	}
}

func TestParsePolymorphicOn(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want []string
	}{
		{
			name: "sequence",
			yaml: "on: [push, pull_request]\njobs:\n  b:\n    runs-on: ubuntu-24.04\n    steps:\n      - run: echo ok\n",
			want: []string{"push", "pull_request"},
		},
		{
			name: "mapping",
			yaml: "on:\n  push:\n    branches: [main]\n  workflow_dispatch:\njobs:\n  b:\n    runs-on: ubuntu-24.04\n    steps:\n      - run: echo ok\n",
			want: []string{"push", "workflow_dispatch"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wf, err := ParseBytes([]byte(tc.yaml), "test.yml")
			if err != nil {
				t.Fatalf("ParseBytes failed: %v", err)
			}
			if len(wf.On) != len(tc.want) {
				t.Fatalf("got events %v, want %v", wf.On, tc.want)
			}
			for i := range tc.want {
				if wf.On[i] != tc.want[i] {
					t.Errorf("event[%d] = %q, want %q", i, wf.On[i], tc.want[i])
				}
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{name: "invalid yaml", yaml: ": bad: [yaml"},
		{name: "non-mapping root", yaml: "- a\n- b\n"},
		{name: "no jobs", yaml: "name: empty\non: push\n"},
		{name: "missing runs-on", yaml: "on: push\njobs:\n  a:\n    steps:\n      - run: echo hi\n"},
		{name: "step without run or uses", yaml: "on: push\njobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - name: broken\n"},
		{name: "invalid timeout", yaml: "on: push\njobs:\n  a:\n    runs-on: ubuntu-24.04\n    timeout-minutes: notanumber\n    steps:\n      - run: echo hi\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseBytes([]byte(tc.yaml), "bad.yml"); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
	if _, err := ParseFile("/nonexistent/workflow.yml"); err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}
