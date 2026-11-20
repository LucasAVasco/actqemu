package discovery

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workflow/parser"
)

// Discover finds and parses workflow files from either an explicit file/directory path
// or the default .github/workflows directory under workDir.
func Discover(workDir, explicitPath string) ([]*model.Workflow, error) {
	var files []string

	if explicitPath != "" {
		target := explicitPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(workDir, target)
		}
		info, err := os.Stat(target)
		if err != nil {
			return nil, fmt.Errorf("stat workflow path %q: %w", explicitPath, err)
		}
		if info.IsDir() {
			found, err := listYAMLFiles(target)
			if err != nil {
				return nil, err
			}
			files = found
		} else {
			files = []string{target}
		}
	} else {
		defaultDir := filepath.Join(workDir, ".github", "workflows")
		found, err := listYAMLFiles(defaultDir)
		if err != nil {
			return nil, fmt.Errorf("discovering workflows in %q: %w", defaultDir, err)
		}
		files = found
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("no workflow files found")
	}

	workflows := make([]*model.Workflow, 0, len(files))
	for _, f := range files {
		wf, err := parser.ParseFile(f)
		if err != nil {
			return nil, err
		}
		workflows = append(workflows, wf)
	}
	return workflows, nil
}

func listYAMLFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	return files, nil
}
