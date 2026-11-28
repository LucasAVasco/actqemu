package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadAndApplyFilesPrecedence(t *testing.T) {
	dir := t.TempDir()

	baseYAML := `
cpus: 4
memory: 6G
disk-size: 40G
swap-size: 4G
max-parallel: 3
abort-on-failure: true
metrics-per-step: true
no-metrics: false
no-color: false
workflows: .github/workflows/ci.yml
vars:
  A: from-base
  B: from-base
`
	localYAML := `
cpus: 8
memory: 8G
swap-size: 0
no-metrics: true
vars:
  B: from-local
  C: only-local
`
	if err := os.WriteFile(filepath.Join(dir, "actqemu.yaml"), []byte(baseYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "actqemu-local.yaml"), []byte(localYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if err := LoadAndApplyFiles(cfg, dir, ""); err != nil {
		t.Fatalf("LoadAndApplyFiles failed: %v", err)
	}

	if cfg.CPUs != 8 || cfg.MemoryMB != 8192 || cfg.DiskSize != "40G" || cfg.SwapSize != "0" || cfg.MaxParallel != 3 {
		t.Errorf("unexpected VM config: cpus=%d mem=%d disk=%s swap=%s maxp=%d", cfg.CPUs, cfg.MemoryMB, cfg.DiskSize, cfg.SwapSize, cfg.MaxParallel)
	}
	if !cfg.AbortOnFailure || !cfg.MetricsPerStep || !cfg.NoMetrics || cfg.WorkflowPath != ".github/workflows/ci.yml" {
		t.Errorf("unexpected flags: abort=%v perStep=%v noMetrics=%v wf=%q", cfg.AbortOnFailure, cfg.MetricsPerStep, cfg.NoMetrics, cfg.WorkflowPath)
	}
	if cfg.Vars["A"] != "from-base" || cfg.Vars["B"] != "from-local" || cfg.Vars["C"] != "only-local" {
		t.Errorf("unexpected merged vars: %+v", cfg.Vars)
	}
}

func TestLoadAndApplyFilesCustomAndMissing(t *testing.T) {
	dir := t.TempDir()
	cfg, _ := Default()

	// Missing default actqemu.yaml is silently ignored.
	if err := LoadAndApplyFiles(cfg, dir, ""); err != nil {
		t.Fatalf("expected missing default config to be ignored, got %v", err)
	}

	// Missing explicit --config must error.
	if err := LoadAndApplyFiles(cfg, dir, "missing.yaml"); err == nil {
		t.Error("expected error when explicit config path does not exist")
	}

	// Custom path + sibling actqemu-local.yaml.
	sub := filepath.Join(dir, "conf")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "custom.yaml"), []byte("cpus: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "actqemu-local.yaml"), []byte("disk-size: 50G\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LoadAndApplyFiles(cfg, dir, filepath.Join("conf", "custom.yaml")); err != nil {
		t.Fatalf("custom config failed: %v", err)
	}
	if cfg.CPUs != 3 || cfg.DiskSize != "50G" {
		t.Errorf("got cpus=%d disk=%s, want 3 / 50G", cfg.CPUs, cfg.DiskSize)
	}
}

func TestJSONSchemaMatchesFileConfig(t *testing.T) {
	schemaPath := filepath.Join("..", "..", "json-schemas", "actqemu.schema.json")
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("reading schema %q: %v", schemaPath, err)
	}

	var doc struct {
		Schema               string                 `json:"$schema"`
		AdditionalProperties bool                   `json:"additionalProperties"`
		Properties           map[string]interface{} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parsing schema JSON: %v", err)
	}
	if doc.Schema == "" {
		t.Fatal("schema missing $schema field")
	}
	if doc.AdditionalProperties {
		t.Error("expected additionalProperties=false in schema")
	}

	structKeys := make(map[string]bool)
	rt := reflect.TypeOf(FileConfig{})
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("yaml")
		if tag == "" || tag == "-" {
			continue
		}
		key := strings.Split(tag, ",")[0]
		structKeys[key] = true
		if _, ok := doc.Properties[key]; !ok {
			t.Errorf("FileConfig yaml key %q missing from json-schemas/actqemu.schema.json", key)
		}
	}

	for key := range doc.Properties {
		if !structKeys[key] {
			t.Errorf("schema property %q does not exist on FileConfig", key)
		}
	}
}
