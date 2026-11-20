package environment

import (
	"fmt"
	"strings"
)

// ParseKeyValueFile parses GitHub Actions runner files (GITHUB_ENV, GITHUB_OUTPUT, GITHUB_STATE).
// Supports both single-line `KEY=VALUE` and multiline heredoc syntax:
//
//	KEY<<DELIMITER
//	line 1
//	line 2
//	DELIMITER
func ParseKeyValueFile(content string) (map[string]string, error) {
	result := make(map[string]string)
	if content == "" {
		return result, nil
	}

	// Normalize CRLF to LF.
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			continue
		}

		// Check for heredoc delimiter syntax: NAME<<DELIMITER
		if idx := strings.Index(line, "<<"); idx != -1 {
			eqIdx := strings.IndexByte(line, '=')
			if eqIdx == -1 || idx < eqIdx {
				name := line[:idx]
				delim := line[idx+2:]
				if name == "" || delim == "" {
					return nil, fmt.Errorf("invalid heredoc syntax on line %d: %q", i+1, line)
				}
				var valueLines []string
				found := false
				for j := i + 1; j < len(lines); j++ {
					if lines[j] == delim {
						i = j
						found = true
						break
					}
					valueLines = append(valueLines, lines[j])
				}
				if !found {
					return nil, fmt.Errorf("unterminated heredoc for %q (missing delimiter %q)", name, delim)
				}
				result[name] = strings.Join(valueLines, "\n")
				continue
			}
		}

		// Single-line KEY=VALUE
		eqIdx := strings.IndexByte(line, '=')
		if eqIdx == -1 {
			return nil, fmt.Errorf("invalid key-value entry on line %d: %q", i+1, line)
		}
		name := line[:eqIdx]
		if name == "" {
			return nil, fmt.Errorf("empty key on line %d: %q", i+1, line)
		}
		result[name] = line[eqIdx+1:]
	}

	return result, nil
}

// ParsePathFile parses GITHUB_PATH (one directory path per non-empty line).
func ParsePathFile(content string) []string {
	if content == "" {
		return nil
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var paths []string
	for _, line := range lines {
		p := strings.TrimSpace(line)
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}
