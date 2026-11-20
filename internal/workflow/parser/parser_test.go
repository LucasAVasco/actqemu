package parser

import (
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
		{name: "no jobs", yaml: "name: empty\non: push\n"},
		{name: "missing runs-on", yaml: "on: push\njobs:\n  a:\n    steps:\n      - run: echo hi\n"},
		{name: "step without run or uses", yaml: "on: push\njobs:\n  a:\n    runs-on: ubuntu-24.04\n    steps:\n      - name: broken\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseBytes([]byte(tc.yaml), "bad.yml"); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
