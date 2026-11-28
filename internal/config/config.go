package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for actqemu.
type Config struct {
	WorkDir         string
	WorkflowPath    string
	JobID           string
	EventName       string
	EventPath       string
	Secrets         map[string]string
	Vars            map[string]string
	CPUs            int
	MemoryMB        int
	DiskSize        string
	SwapSize        string
	CacheMaxSize    string
	SOPSFiles       []string
	MaxParallel     int
	AbortOnFailure  bool
	MetricsPerStep  bool
	NoMetrics       bool
	RetainVMs       bool
	NoColor         bool
	Verbose         bool
	ListOnly        bool
	BootTimeout     time.Duration
	ImageCacheDir   string
	ActionCacheDir  string
	RuntimeCacheDir string
	CacheDir        string
	ArtifactDir     string
	VMStateDir      string
	GuestAgentPath  string
	IncludeGitDir   bool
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
			return nil, fmt.Errorf("determining cache directory: %w", hErr)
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
		WorkDir:         wd,
		EventName:       "push",
		Secrets:         make(map[string]string),
		Vars:            make(map[string]string),
		CPUs:            2,
		MemoryMB:        4096,
		DiskSize:        "20G",
		SwapSize:        "2G",
		CacheMaxSize:    "2G",
		MaxParallel:     2,
		BootTimeout:     3 * time.Minute,
		ImageCacheDir:   filepath.Join(cacheBase, "actqemu", "images"),
		ActionCacheDir:  filepath.Join(cacheBase, "actqemu", "actions"),
		RuntimeCacheDir: filepath.Join(cacheBase, "actqemu", "runtimes"),
		CacheDir:        filepath.Join(cacheBase, "actqemu", "cache"),
		ArtifactDir:     filepath.Join(dataBase, "actqemu", "artifacts"),
		VMStateDir:      filepath.Join(dataBase, "actqemu", "vms"),
		IncludeGitDir:   false,
		NoColor:         os.Getenv("NO_COLOR") != "",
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

// ParseSizeMB parses storage sizes like "20G", "2048M", "512MB", or "0"/"none" (when allowZero is true)
// and returns a normalized QEMU/fallocate-compatible string (e.g. "20G", "512M", "0") and megabytes.
func ParseSizeMB(raw string, allowZero bool) (string, int, error) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return "", 0, fmt.Errorf("size value must not be empty")
	}
	if allowZero && (s == "0" || s == "0M" || s == "0G" || s == "NONE" || s == "OFF") {
		return "0", 0, nil
	}
	mb, err := ParseMemoryMB(s)
	if err != nil {
		return "", 0, fmt.Errorf("invalid size %q", raw)
	}
	if mb%1024 == 0 {
		return fmt.Sprintf("%dG", mb/1024), mb, nil
	}
	return fmt.Sprintf("%dM", mb), mb, nil
}

// ParseKeyValuePairs parses CLI KEY=VALUE pairs (if VALUE is omitted, reads from host env).
func ParseKeyValuePairs(pairs []string) (map[string]string, error) {
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		if eq := strings.IndexByte(p, '='); eq != -1 {
			key := strings.TrimSpace(p[:eq])
			if key == "" {
				return nil, fmt.Errorf("empty key in %q", p)
			}
			out[key] = p[eq+1:]
		} else {
			key := strings.TrimSpace(p)
			if key == "" {
				return nil, fmt.Errorf("empty key")
			}
			out[key] = os.Getenv(key)
		}
	}
	return out, nil
}

// LoadKeyValueFile reads dotenv-style KEY=VALUE lines (skipping comments and blank lines).
func LoadKeyValueFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening %q: %w", path, err)
	}
	defer f.Close()

	out := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq == -1 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if key != "" {
			out[key] = val
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LoadEventPayload reads a JSON event payload file into a generic map.
func LoadEventPayload(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading event file %q: %w", path, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("parsing event JSON %q: %w", path, err)
	}
	return payload, nil
}
