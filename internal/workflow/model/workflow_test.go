package model

import "testing"

func TestModelDisplayHelpers(t *testing.T) {
	j1 := &Job{ID: "build", RunsOn: []string{"ubuntu-24.04"}}
	if j1.DisplayName() != "build" || j1.PrimaryRunner() != "ubuntu-24.04" {
		t.Errorf("unexpected j1 helpers: %q / %q", j1.DisplayName(), j1.PrimaryRunner())
	}

	j2 := &Job{ID: "build", Name: "Build App"}
	if j2.DisplayName() != "Build App" || j2.PrimaryRunner() != "" {
		t.Errorf("unexpected j2 helpers: %q / %q", j2.DisplayName(), j2.PrimaryRunner())
	}

	if (&Step{Name: "Named"}).DisplayName(0) != "Named" {
		t.Error("expected step Name")
	}
	if (&Step{ID: "my_id"}).DisplayName(0) != "my_id" {
		t.Error("expected step ID")
	}
	if (&Step{Uses: "actions/checkout@v4"}).DisplayName(0) != "actions/checkout@v4" {
		t.Error("expected step Uses")
	}
	if (&Step{Run: "echo hi"}).DisplayName(11) != "Step 12" {
		t.Errorf("got %q, want 'Step 12'", (&Step{Run: "echo hi"}).DisplayName(11))
	}
}
