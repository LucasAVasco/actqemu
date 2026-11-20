package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for actqemu.
type Config struct {
	WorkDir        string
	WorkflowPath   string
	JobID          string
	EventName      string
	CPUs           int
	MemoryMB       int
	RetainVMs      bool
	Verbose        bool
	ListOnly       bool
	BootTimeout    time.Duration
	ImageCacheDir  string
	VMStateDir     string
	GuestAgentPath string
	IncludeGitDir  bool
}

// Default returns a Config populated with sensible XDG-compliant defaults.
func Default() (*Config, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("determining working directory: %w", err)
	}

	cacheBase, err := os.UserCacheDir()
	if err != nil {
		home, hErr := os.UserHomeDir()
		if hErr != nil {
			return nil, fmt.Errorf("determining cache directory: %w", err)
		}
		cacheBase = filepath.Join(home, ".cache")
	}

	dataBase := os.Getenv("XDG_DATA_HOME")
	if dataBase == "" {
		home, hErr := os.UserHomeDir()
		if hErr != nil {
			return nil, fmt.Errorf("determining home directory: %w", hErr)
		}
		dataBase = filepath.Join(home, ".local", "share")
	}

	return &Config{
		WorkDir:       wd,
		EventName:     "push",
		CPUs:          2,
		MemoryMB:      2048,
		BootTimeout:   3 * time.Minute,
		ImageCacheDir: filepath.Join(cacheBase, "actqemu", "images"),
		VMStateDir:    filepath.Join(dataBase, "actqemu", "vms"),
		IncludeGitDir: false,
	}, nil
}

// ParseMemoryMB parses memory strings like "2048", "2G", "4096M", "512MB" into megabytes.
func ParseMemoryMB(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return 0, fmt.Errorf("memory value must not be empty")
	}

	multiplier := 1
	switch {
	case strings.HasSuffix(s, "GB"):
		multiplier = 1024
		s = strings.TrimSuffix(s, "GB")
	case strings.HasSuffix(s, "G"):
		multiplier = 1024
		s = strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "MB"):
		multiplier = 1
		s = strings.TrimSuffix(s, "MB")
	case strings.HasSuffix(s, "M"):
		multiplier = 1
		s = strings.TrimSuffix(s, "M")
	}

	val, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid memory size %q", raw)
	}
	return val * multiplier, nil
}
