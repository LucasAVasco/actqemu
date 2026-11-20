package events

import (
	"strings"

	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
)

// SupportedEvents lists the GitHub Actions events with built-in local default payloads.
var SupportedEvents = []string{
	"push",
	"pull_request",
	"pull_request_target",
	"workflow_dispatch",
	"schedule",
	"release",
	"workflow_call",
	"repository_dispatch",
}

// BuildPayload constructs a local default event payload for eventName using gitInfo,
// and recursively merges any user-supplied overrides from customPayload.
func BuildPayload(eventName string, gitInfo environment.GitInfo, customPayload map[string]any) map[string]any {
	owner, repoName := splitRepo(gitInfo.Repository)

	baseRepo := map[string]any{
		"name":           repoName,
		"full_name":      gitInfo.Repository,
		"default_branch": gitInfo.RefName,
		"owner": map[string]any{
			"login": owner,
		},
	}

	var payload map[string]any
	switch strings.ToLower(strings.TrimSpace(eventName)) {
	case "", "push":
		payload = map[string]any{
			"ref":        gitInfo.Ref,
			"after":      gitInfo.SHA,
			"before":     "0000000000000000000000000000000000000000",
			"repository": baseRepo,
			"head_commit": map[string]any{
				"id": gitInfo.SHA,
			},
			"pusher": map[string]any{
				"name": "actqemu",
			},
		}

	case "pull_request", "pull_request_target":
		payload = map[string]any{
			"action": "opened",
			"number": 1,
			"pull_request": map[string]any{
				"number": 1,
				"title":  "Local pull request simulation",
				"state":  "open",
				"head": map[string]any{
					"ref": gitInfo.RefName,
					"sha": gitInfo.SHA,
				},
				"base": map[string]any{
					"ref": "main",
					"sha": gitInfo.SHA,
				},
			},
			"repository": baseRepo,
		}

	case "workflow_dispatch":
		payload = map[string]any{
			"ref":        gitInfo.Ref,
			"inputs":     map[string]any{},
			"repository": baseRepo,
		}

	case "schedule":
		payload = map[string]any{
			"schedule":   "0 0 * * *",
			"repository": baseRepo,
		}

	case "release":
		payload = map[string]any{
			"action": "published",
			"release": map[string]any{
				"tag_name": "v0.0.0-local",
				"name":     "Local Release",
				"draft":    false,
			},
			"repository": baseRepo,
		}

	case "workflow_call":
		payload = map[string]any{
			"inputs":     map[string]any{},
			"repository": baseRepo,
		}

	case "repository_dispatch":
		payload = map[string]any{
			"action":         "local_dispatch",
			"client_payload": map[string]any{},
			"repository":     baseRepo,
		}

	default:
		payload = map[string]any{
			"repository": baseRepo,
		}
	}

	if len(customPayload) > 0 {
		mergeMaps(payload, customPayload)
	}
	return payload
}

func mergeMaps(dst, src map[string]any) {
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, ok := dst[k].(map[string]any); ok {
				mergeMaps(dstMap, srcMap)
				continue
			}
		}
		dst[k] = v
	}
}

func splitRepo(full string) (string, string) {
	parts := strings.SplitN(full, "/", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "local", full
}
