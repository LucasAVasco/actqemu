package metadata

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDirAndParseValidActions(t *testing.T) {
	dir := t.TempDir()
	yml := `
name: Sample JS Action
description: A test action
inputs:
  foo-bar:
    description: Foo
    default: baz
outputs:
  result:
    description: Res
branding:
  icon: check
  color: green
runs:
  using: node20
  pre: dist/pre.js
  main: dist/index.js
  post: dist/post.js
  post-if: always()
`
	if err := os.WriteFile(filepath.Join(dir, "action.yaml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	act, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	if !act.IsJavaScript() || act.NodeMajorVersion() != 20 {
		t.Errorf("expected node20 JS action, got IsJS=%v major=%d", act.IsJavaScript(), act.NodeMajorVersion())
	}
	if act.Inputs["foo-bar"].Default != "baz" || act.Runs.Main != "dist/index.js" || act.Branding.Color != "green" {
		t.Errorf("unexpected parsed metadata: %+v", act)
	}

	act24, err := ParseBytes([]byte("runs:\n  using: node24\n  main: index.js\n"))
	if err != nil || act24.NodeMajorVersion() != 24 {
		t.Fatalf("node24 parse = (%+v, %v)", act24, err)
	}

	if actComp, err := ParseBytes([]byte("runs:\n  using: composite\n  steps:\n    - run: echo ok\n")); err != nil || !actComp.IsComposite() {
		t.Errorf("composite parse failed: (%+v, %v)", actComp, err)
	}
	if _, err := ParseBytes([]byte("runs:\n  using: composite\n")); err == nil {
		t.Errorf("expected error for composite action with no steps")
	}
	if _, err := ParseBytes([]byte("runs:\n  using: docker\n  image: Dockerfile\n")); err != nil {
		t.Errorf("docker parse failed: %v", err)
	}
}

func TestParseValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"missing using", "name: bad\n"},
		{"unsupported using", "runs:\n  using: ruby\n"},
		{"js missing main", "runs:\n  using: node20\n"},
		{"js escaping main", "runs:\n  using: node20\n  main: ../outside.js\n"},
		{"js absolute post", "runs:\n  using: node20\n  main: index.js\n  post: /etc/passwd\n"},
		{"docker missing image", "runs:\n  using: docker\n"},
		{"invalid yaml", ": [bad"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseBytes([]byte(tc.yaml)); err == nil {
				t.Errorf("expected error for %s", tc.name)
			}
		})
	}

	if _, err := LoadDir(t.TempDir()); err == nil {
		t.Error("expected error when action.yml is missing")
	}
}
