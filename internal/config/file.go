package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// FileConfig represents the schema of actqemu.yaml and actqemu-local.yaml.
// Pointer fields distinguish unset keys from explicit zero/false values.
type FileConfig struct {
	CPUs           *int              `yaml:"cpus"`
	Memory         *string           `yaml:"memory"`
	DiskSize       *string           `yaml:"disk-size"`
	SwapSize       *string           `yaml:"swap-size"`
	CacheMaxSize   *string           `yaml:"cache-max-size"`
	SOPSFile       []string          `yaml:"sops-file"`
	MaxParallel    *int              `yaml:"max-parallel"`
	AbortOnFailure *bool             `yaml:"abort-on-failure"`
	MetricsPerStep *bool             `yaml:"metrics-per-step"`
	NoMetrics      *bool             `yaml:"no-metrics"`
	RetainVMs      *bool             `yaml:"retain-vms"`
	IncludeGit     *bool             `yaml:"include-git"`
	NoColor        *bool             `yaml:"no-color"`
	Verbose        *bool             `yaml:"verbose"`
	Workflows      *string           `yaml:"workflows"`
	Job            *string           `yaml:"job"`
	Event          *string           `yaml:"event"`
	EventPath      *string           `yaml:"eventpath"`
	GuestAgent     *string           `yaml:"guest-agent"`
	Vars           map[string]string `yaml:"vars"`
	Secrets        map[string]string `yaml:"secrets"`
}

// LoadAndApplyFiles loads actqemu.yaml (from explicitPath or workDir/actqemu.yaml)
// and optional sibling actqemu-local.yaml, applying them onto cfg in order.
func LoadAndApplyFiles(cfg *Config, workDir, explicitPath string) error {
	basePath := explicitPath
	required := false
	if basePath != "" {
		required = true
		if !filepath.IsAbs(basePath) {
			basePath = filepath.Join(workDir, basePath)
		}
	} else {
		basePath = filepath.Join(workDir, "actqemu.yaml")
	}

	if err := loadAndApplySingle(cfg, basePath, required); err != nil {
		return err
	}

	localPath := filepath.Join(filepath.Dir(basePath), "actqemu-local.yaml")
	if localPath != basePath {
		if err := loadAndApplySingle(cfg, localPath, false); err != nil {
			return err
		}
	}
	return nil
}

func loadAndApplySingle(cfg *Config, path string, required bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !required {
			return nil
		}
		return fmt.Errorf("reading config file %q: %w", path, err)
	}

	var fc FileConfig
	if err := yaml.Unmarshal(data, &fc); err != nil {
		return fmt.Errorf("parsing config file %q: %w", path, err)
	}
	if err := ApplyFileConfig(cfg, &fc); err != nil {
		return fmt.Errorf("applying config file %q: %w", path, err)
	}
	return nil
}

// ApplyFileConfig overlays non-nil values from fc onto cfg.
func ApplyFileConfig(cfg *Config, fc *FileConfig) error {
	if cfg == nil || fc == nil {
		return nil
	}
	if fc.CPUs != nil {
		if *fc.CPUs <= 0 {
			return fmt.Errorf("cpus must be positive, got %d", *fc.CPUs)
		}
		cfg.CPUs = *fc.CPUs
	}
	if fc.Memory != nil {
		mb, err := ParseMemoryMB(*fc.Memory)
		if err != nil {
			return fmt.Errorf("invalid memory %q: %w", *fc.Memory, err)
		}
		cfg.MemoryMB = mb
	}
	if fc.DiskSize != nil {
		norm, _, err := ParseSizeMB(*fc.DiskSize, false)
		if err != nil {
			return fmt.Errorf("invalid disk-size %q: %w", *fc.DiskSize, err)
		}
		cfg.DiskSize = norm
	}
	if fc.SwapSize != nil {
		norm, _, err := ParseSizeMB(*fc.SwapSize, true)
		if err != nil {
			return fmt.Errorf("invalid swap-size %q: %w", *fc.SwapSize, err)
		}
		cfg.SwapSize = norm
	}
	if fc.CacheMaxSize != nil {
		norm, _, err := ParseSizeMB(*fc.CacheMaxSize, true)
		if err != nil {
			return fmt.Errorf("invalid cache-max-size %q: %w", *fc.CacheMaxSize, err)
		}
		cfg.CacheMaxSize = norm
	}
	if len(fc.SOPSFile) > 0 {
		cfg.SOPSFiles = append(cfg.SOPSFiles, fc.SOPSFile...)
	}
	if fc.MaxParallel != nil {
		if *fc.MaxParallel <= 0 {
			return fmt.Errorf("max-parallel must be positive, got %d", *fc.MaxParallel)
		}
		cfg.MaxParallel = *fc.MaxParallel
	}
	if fc.AbortOnFailure != nil {
		cfg.AbortOnFailure = *fc.AbortOnFailure
	}
	if fc.MetricsPerStep != nil {
		cfg.MetricsPerStep = *fc.MetricsPerStep
	}
	if fc.NoMetrics != nil {
		cfg.NoMetrics = *fc.NoMetrics
	}
	if fc.RetainVMs != nil {
		cfg.RetainVMs = *fc.RetainVMs
	}
	if fc.IncludeGit != nil {
		cfg.IncludeGitDir = *fc.IncludeGit
	}
	if fc.NoColor != nil {
		cfg.NoColor = *fc.NoColor
	}
	if fc.Verbose != nil {
		cfg.Verbose = *fc.Verbose
	}
	if fc.Workflows != nil {
		cfg.WorkflowPath = *fc.Workflows
	}
	if fc.Job != nil {
		cfg.JobID = *fc.Job
	}
	if fc.Event != nil {
		cfg.EventName = *fc.Event
	}
	if fc.EventPath != nil {
		cfg.EventPath = *fc.EventPath
	}
	if fc.GuestAgent != nil {
		cfg.GuestAgentPath = *fc.GuestAgent
	}
	for k, v := range fc.Vars {
		cfg.Vars[k] = v
	}
	for k, v := range fc.Secrets {
		cfg.Secrets[k] = v
	}
	return nil
}
