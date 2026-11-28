package commands

import "strings"

// Command represents a parsed GitHub Actions workflow command (e.g. ::warning file=app.go::msg).
type Command struct {
	Name       string
	Properties map[string]string
	Message    string
}

// ParseLine attempts to parse a single stdout line as a GitHub Actions workflow command.
// Supports both modern "::command prop=val::message" and legacy "##[command prop=val]message" syntax.
// Returns (cmd, true) if the line is a recognized workflow command, or (nil, false) otherwise.
func ParseLine(line string) (*Command, bool) {
	trimmed := strings.TrimSpace(line)

	var header, rawMsg string
	var propSep string

	switch {
	case strings.HasPrefix(trimmed, "::"):
		rest := trimmed[2:]
		endIdx := strings.Index(rest, "::")
		if endIdx == -1 {
			return nil, false
		}
		header = rest[:endIdx]
		rawMsg = rest[endIdx+2:]
		propSep = ","
	case strings.HasPrefix(trimmed, "##["):
		rest := trimmed[3:]
		endIdx := strings.IndexByte(rest, ']')
		if endIdx == -1 {
			return nil, false
		}
		header = rest[:endIdx]
		rawMsg = rest[endIdx+1:]
		propSep = ";"
	default:
		return nil, false
	}

	if header == "" {
		return nil, false
	}

	var name, propStr string
	if spIdx := strings.IndexByte(header, ' '); spIdx != -1 {
		name = strings.ToLower(strings.TrimSpace(header[:spIdx]))
		propStr = strings.TrimSpace(header[spIdx+1:])
	} else {
		name = strings.ToLower(strings.TrimSpace(header))
	}

	if !isSupportedCommand(name) {
		return nil, false
	}

	props := make(map[string]string)
	if propStr != "" {
		// Legacy ##[cmd] may use ';' or ',' between properties.
		pairs := strings.Split(propStr, propSep)
		if propSep == ";" && len(pairs) == 1 && strings.Contains(propStr, ",") {
			pairs = strings.Split(propStr, ",")
		}
		for _, pair := range pairs {
			if eq := strings.IndexByte(pair, '='); eq != -1 {
				k := strings.TrimSpace(pair[:eq])
				v := unescapeProperty(strings.TrimSpace(pair[eq+1:]))
				if k != "" {
					props[k] = v
				}
			}
		}
	}

	return &Command{
		Name:       name,
		Properties: props,
		Message:    unescapeData(rawMsg),
	}, true
}

func isSupportedCommand(name string) bool {
	switch name {
	case "debug", "notice", "warning", "error", "group", "endgroup", "add-mask", "add-matcher", "remove-matcher",
		"save-state", "set-output", "set-env", "add-path":
		return true
	default:
		return false
	}
}

func unescapeData(s string) string {
	r := strings.NewReplacer(
		"%0D", "\r", "%0d", "\r",
		"%0A", "\n", "%0a", "\n",
		"%25", "%",
	)
	return r.Replace(s)
}

func unescapeProperty(s string) string {
	r := strings.NewReplacer(
		"%0D", "\r", "%0d", "\r",
		"%0A", "\n", "%0a", "\n",
		"%3A", ":", "%3a", ":",
		"%2C", ",", "%2c", ",",
		"%25", "%",
	)
	return r.Replace(s)
}
