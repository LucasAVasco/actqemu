package events

import (
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
)

func TestBuildPayloadAllSupportedEventsAndOverrides(t *testing.T) {
	gitInfo := environment.GitInfo{
		Repository: "LucasAVAsco/actqemu",
		Ref:        "refs/heads/main",
		RefName:    "main",
		SHA:        "1234567890123456789012345678901234567890",
	}

	for _, ev := range SupportedEvents {
		p := BuildPayload(ev, gitInfo, nil)
		repo, ok := p["repository"].(map[string]any)
		if !ok || repo["full_name"] != "LucasAVAsco/actqemu" {
			t.Errorf("event %q missing repository.full_name: %+v", ev, p)
		}
	}

	// Verify deep merge with custom overrides.
	custom := map[string]any{
		"pull_request": map[string]any{
			"title": "Custom PR Title",
		},
		"extra": "val",
	}
	pr := BuildPayload("pull_request", gitInfo, custom)
	prObj := pr["pull_request"].(map[string]any)
	if prObj["title"] != "Custom PR Title" || prObj["state"] != "open" || pr["extra"] != "val" {
		t.Errorf("unexpected merged PR payload: %+v", pr)
	}
}
