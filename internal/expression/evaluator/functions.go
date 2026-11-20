package evaluator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/parser"
)

func evalCall(call *parser.CallExpr, ctx *exprctx.EvalContext) (any, error) {
	args := make([]any, 0, len(call.Args))
	for _, argExpr := range call.Args {
		val, err := evalNode(argExpr, ctx)
		if err != nil {
			return nil, err
		}
		args = append(args, val)
	}

	switch strings.ToLower(call.Name) {
	case "success":
		if len(args) != 0 {
			return nil, fmt.Errorf("success() takes no arguments")
		}
		return !ctx.Cancelled && ctx.JobStatus == "success", nil

	case "failure":
		if len(args) != 0 {
			return nil, fmt.Errorf("failure() takes no arguments")
		}
		return !ctx.Cancelled && ctx.JobStatus == "failure", nil

	case "always":
		if len(args) != 0 {
			return nil, fmt.Errorf("always() takes no arguments")
		}
		return true, nil

	case "cancelled":
		if len(args) != 0 {
			return nil, fmt.Errorf("cancelled() takes no arguments")
		}
		return ctx.Cancelled || ctx.JobStatus == "cancelled", nil

	case "contains":
		if len(args) != 2 {
			return nil, fmt.Errorf("contains() expects 2 arguments, got %d", len(args))
		}
		return fnContains(args[0], args[1]), nil

	case "startswith":
		if len(args) != 2 {
			return nil, fmt.Errorf("startsWith() expects 2 arguments, got %d", len(args))
		}
		return strings.HasPrefix(strings.ToLower(ToString(args[0])), strings.ToLower(ToString(args[1]))), nil

	case "endswith":
		if len(args) != 2 {
			return nil, fmt.Errorf("endsWith() expects 2 arguments, got %d", len(args))
		}
		return strings.HasSuffix(strings.ToLower(ToString(args[0])), strings.ToLower(ToString(args[1]))), nil

	case "format":
		if len(args) < 1 {
			return nil, fmt.Errorf("format() expects at least 1 argument")
		}
		return fnFormat(ToString(args[0]), args[1:])

	case "join":
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("join() expects 1 or 2 arguments, got %d", len(args))
		}
		sep := ","
		if len(args) == 2 {
			sep = ToString(args[1])
		}
		return fnJoin(args[0], sep), nil

	case "tojson":
		if len(args) != 1 {
			return nil, fmt.Errorf("toJSON() expects 1 argument, got %d", len(args))
		}
		b, err := json.MarshalIndent(args[0], "", "  ")
		if err != nil {
			return nil, fmt.Errorf("toJSON(): %w", err)
		}
		return string(b), nil

	case "fromjson":
		if len(args) != 1 {
			return nil, fmt.Errorf("fromJSON() expects 1 argument, got %d", len(args))
		}
		var out any
		if err := json.Unmarshal([]byte(ToString(args[0])), &out); err != nil {
			return nil, fmt.Errorf("fromJSON(): %w", err)
		}
		return out, nil

	case "hashfiles":
		if len(args) < 1 {
			return nil, fmt.Errorf("hashFiles() expects at least 1 pattern argument")
		}
		patterns := make([]string, len(args))
		for i, a := range args {
			patterns[i] = ToString(a)
		}
		return fnHashFiles(ctx.WorkspaceDir, patterns)

	default:
		return nil, fmt.Errorf("unknown function %q", call.Name)
	}
}

func fnContains(search, item any) bool {
	if arr, ok := search.([]any); ok {
		for _, elem := range arr {
			if equals(elem, item) {
				return true
			}
		}
		return false
	}
	return strings.Contains(strings.ToLower(ToString(search)), strings.ToLower(ToString(item)))
}

func fnFormat(template string, args []any) (string, error) {
	var sb strings.Builder
	i := 0
	n := len(template)
	for i < n {
		switch template[i] {
		case '{':
			if i+1 < n && template[i+1] == '{' {
				sb.WriteByte('{')
				i += 2
				continue
			}
			closeIdx := strings.IndexByte(template[i+1:], '}')
			if closeIdx == -1 {
				return "", fmt.Errorf("unclosed '{' in format string %q", template)
			}
			numStr := template[i+1 : i+1+closeIdx]
			idx, err := strconv.Atoi(numStr)
			if err != nil || idx < 0 || idx >= len(args) {
				return "", fmt.Errorf("invalid format placeholder {%s}", numStr)
			}
			sb.WriteString(ToString(args[idx]))
			i = i + 1 + closeIdx + 1
		case '}':
			if i+1 < n && template[i+1] == '}' {
				sb.WriteByte('}')
				i += 2
				continue
			}
			return "", fmt.Errorf("unmatched '}' in format string %q", template)
		default:
			sb.WriteByte(template[i])
			i++
		}
	}
	return sb.String(), nil
}

func fnJoin(val any, sep string) string {
	switch v := val.(type) {
	case []any:
		parts := make([]string, len(v))
		for i, elem := range v {
			parts[i] = ToString(elem)
		}
		return strings.Join(parts, sep)
	default:
		return ToString(val)
	}
}

// fnHashFiles computes the GitHub Actions hashFiles() SHA-256 digest over matched workspace files.
func fnHashFiles(workspaceDir string, patterns []string) (string, error) {
	if workspaceDir == "" {
		return "", nil
	}

	var includes, excludes []string
	for _, raw := range patterns {
		for _, line := range strings.Split(raw, "\n") {
			p := strings.TrimSpace(line)
			if p == "" {
				continue
			}
			if strings.HasPrefix(p, "!") {
				excludes = append(excludes, strings.TrimPrefix(p, "!"))
			} else {
				includes = append(includes, p)
			}
		}
	}

	matched := make(map[string]struct{})
	err := filepath.WalkDir(workspaceDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(workspaceDir, path)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)

		inc := false
		for _, pat := range includes {
			if matchGlob(pat, slashRel) {
				inc = true
				break
			}
		}
		if !inc {
			return nil
		}
		for _, pat := range excludes {
			if matchGlob(pat, slashRel) {
				return nil
			}
		}
		matched[slashRel] = struct{}{}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hashFiles walking workspace: %w", err)
	}

	if len(matched) == 0 {
		return "", nil
	}

	files := make([]string, 0, len(matched))
	for f := range matched {
		files = append(files, f)
	}
	sort.Strings(files)

	// GitHub Actions hashFiles hashes each file's SHA-256 bytes into a final SHA-256 digest.
	outer := sha256.New()
	for _, rel := range files {
		f, err := os.Open(filepath.Join(workspaceDir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		inner := sha256.New()
		_, copyErr := io.Copy(inner, f)
		_ = f.Close()
		if copyErr != nil {
			return "", copyErr
		}
		outer.Write(inner.Sum(nil))
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}

// matchGlob matches simplified GitHub glob patterns including `**/` recursive prefixes.
func matchGlob(pattern, relPath string) bool {
	pat := filepath.ToSlash(strings.TrimPrefix(pattern, "./"))
	if strings.HasPrefix(pat, "**/") {
		sub := strings.TrimPrefix(pat, "**/")
		if ok, _ := filepath.Match(sub, relPath); ok {
			return true
		}
		if ok, _ := filepath.Match(sub, filepath.Base(relPath)); ok {
			return true
		}
		parts := strings.Split(relPath, "/")
		for i := range parts {
			if ok, _ := filepath.Match(sub, strings.Join(parts[i:], "/")); ok {
				return true
			}
		}
		return false
	}
	ok, _ := filepath.Match(pat, relPath)
	return ok
}
