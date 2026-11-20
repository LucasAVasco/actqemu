package metadata

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Input defines an action input in action.yml.
type Input struct {
	Description        string `yaml:"description"`
	Required           bool   `yaml:"required"`
	Default            string `yaml:"default"`
	DeprecationMessage string `yaml:"deprecationMessage"`
}

// Output defines an action output in action.yml.
type Output struct {
	Description string `yaml:"description"`
	Value       string `yaml:"value"`
}

// Branding describes marketplace icon/color metadata.
type Branding struct {
	Icon  string `yaml:"icon"`
	Color string `yaml:"color"`
}

// CompositeStep defines a single step inside a composite action's runs.steps list.
type CompositeStep struct {
	ID               string            `yaml:"id"`
	Name             string            `yaml:"name"`
	If               string            `yaml:"if"`
	Run              string            `yaml:"run"`
	Uses             string            `yaml:"uses"`
	Shell            string            `yaml:"shell"`
	WorkingDirectory string            `yaml:"working-directory"`
	Env              map[string]string `yaml:"env"`
	With             map[string]string `yaml:"with"`
	ContinueOnError  bool              `yaml:"continue-on-error"`
}

// Runs describes how the action is executed.
type Runs struct {
	Using          string            `yaml:"using"`
	Main           string            `yaml:"main"`
	Pre            string            `yaml:"pre"`
	PreIf          string            `yaml:"pre-if"`
	Post           string            `yaml:"post"`
	PostIf         string            `yaml:"post-if"`
	Steps          []CompositeStep   `yaml:"steps"`
	Image          string            `yaml:"image"`
	Entrypoint     string            `yaml:"entrypoint"`
	PreEntrypoint  string            `yaml:"pre-entrypoint"`
	PostEntrypoint string            `yaml:"post-entrypoint"`
	Args           []string          `yaml:"args"`
	Env            map[string]string `yaml:"env"`
}

// Action represents a parsed action.yml / action.yaml definition.
type Action struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description"`
	Author      string            `yaml:"author"`
	Inputs      map[string]Input  `yaml:"inputs"`
	Outputs     map[string]Output `yaml:"outputs"`
	Runs        Runs              `yaml:"runs"`
	Branding    Branding          `yaml:"branding"`
}

// LoadDir locates and parses action.yml or action.yaml inside actionDir.
func LoadDir(actionDir string) (*Action, error) {
	candidates := []string{
		filepath.Join(actionDir, "action.yml"),
		filepath.Join(actionDir, "action.yaml"),
	}
	var filePath string
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			filePath = c
			break
		}
	}
	if filePath == "" {
		return nil, fmt.Errorf("no action.yml or action.yaml found in %q", actionDir)
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("reading %q: %w", filePath, err)
	}
	act, err := ParseBytes(data)
	if err != nil {
		return nil, fmt.Errorf("parsing %q: %w", filePath, err)
	}
	return act, nil
}

// ParseBytes parses and validates raw action.yml YAML bytes.
func ParseBytes(data []byte) (*Action, error) {
	var act Action
	if err := yaml.Unmarshal(data, &act); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	if act.Inputs == nil {
		act.Inputs = make(map[string]Input)
	}
	if act.Outputs == nil {
		act.Outputs = make(map[string]Output)
	}
	if err := act.Validate(); err != nil {
		return nil, err
	}
	return &act, nil
}

// Validate checks required fields and entrypoint path safety.
func (a *Action) Validate() error {
	using := strings.ToLower(strings.TrimSpace(a.Runs.Using))
	if using == "" {
		return fmt.Errorf("action metadata missing required 'runs.using'")
	}
	switch {
	case isNodeRuntime(using):
		if strings.TrimSpace(a.Runs.Main) == "" {
			return fmt.Errorf("JavaScript action (%s) missing required 'runs.main'", using)
		}
		for label, rel := range map[string]string{
			"main": a.Runs.Main,
			"pre":  a.Runs.Pre,
			"post": a.Runs.Post,
		} {
			if rel == "" {
				continue
			}
			if err := validateRelativeEntrypoint(rel); err != nil {
				return fmt.Errorf("invalid runs.%s %q: %w", label, rel, err)
			}
		}
	case using == "composite":
		if len(a.Runs.Steps) == 0 {
			return fmt.Errorf("composite action must define at least one step in 'runs.steps'")
		}
		for i, st := range a.Runs.Steps {
			if strings.TrimSpace(st.Run) == "" && strings.TrimSpace(st.Uses) == "" {
				return fmt.Errorf("composite step %d must specify either 'run' or 'uses'", i+1)
			}
		}
	case using == "docker":
		if strings.TrimSpace(a.Runs.Image) == "" {
			return fmt.Errorf("Docker action missing required 'runs.image'")
		}
	default:
		return fmt.Errorf("unsupported runs.using value %q", a.Runs.Using)
	}
	return nil
}

// IsJavaScript reports whether this action runs on a Node.js runtime.
func (a *Action) IsJavaScript() bool {
	return isNodeRuntime(strings.ToLower(strings.TrimSpace(a.Runs.Using)))
}

// IsComposite reports whether this action is a composite action.
func (a *Action) IsComposite() bool {
	return strings.EqualFold(strings.TrimSpace(a.Runs.Using), "composite")
}

// IsDocker reports whether this action runs inside a container.
func (a *Action) IsDocker() bool {
	return strings.EqualFold(strings.TrimSpace(a.Runs.Using), "docker")
}

// NodeMajorVersion returns the target Node.js major version (20 or 24) for JS actions.
func (a *Action) NodeMajorVersion() int {
	switch strings.ToLower(strings.TrimSpace(a.Runs.Using)) {
	case "node24":
		return 24
	case "node20", "node16", "node12":
		return 20
	default:
		return 20
	}
}

func isNodeRuntime(using string) bool {
	switch using {
	case "node12", "node16", "node20", "node24":
		return true
	default:
		return false
	}
}

func validateRelativeEntrypoint(rel string) error {
	if strings.ContainsRune(rel, '\x00') {
		return fmt.Errorf("contains null byte")
	}
	if filepath.IsAbs(rel) {
		return fmt.Errorf("must be relative to action directory")
	}
	cleaned := filepath.Clean(rel)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("escapes action directory")
	}
	return nil
}
