package config

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

// LoadSOPSFile decrypts a SOPS-encrypted file in memory via `sops --decrypt` and parses
// its key-value secrets without writing plaintext to disk.
func LoadSOPSFile(ctx context.Context, path string) (map[string]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("sops file path must not be empty")
	}
	sopsBin, err := exec.LookPath("sops")
	if err != nil {
		return nil, fmt.Errorf("sops binary not found in PATH; install sops to decrypt %q", path)
	}

	cmd := exec.CommandContext(ctx, sopsBin, "--decrypt", path)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("decrypting sops file %q: %w (%s)", path, err, msg)
		}
		return nil, fmt.Errorf("decrypting sops file %q: %w", path, err)
	}

	return ParseSOPSPlaintext(path, stdout.Bytes())
}

// ParseSOPSPlaintext parses decrypted SOPS output (YAML, JSON, or dotenv) into a flat secret map.
func ParseSOPSPlaintext(path string, data []byte) (map[string]string, error) {
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".env") || strings.HasSuffix(lower, ".dotenv") {
		return parseKeyValueReader(bytes.NewReader(data))
	}

	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing decrypted sops file %q: %w", path, err)
	}

	out := make(map[string]string)
	for k, v := range raw {
		if k == "sops" || v == nil {
			continue
		}
		if k == "secrets" {
			if sub, ok := v.(map[string]any); ok {
				for sk, sv := range sub {
					if sv != nil {
						out[sk] = fmt.Sprint(sv)
					}
				}
				continue
			}
		}
		switch val := v.(type) {
		case map[string]any, []any:
			// Skip non-scalar nested structures other than "secrets".
			continue
		default:
			out[k] = fmt.Sprint(val)
		}
	}
	return out, nil
}

// ResolveSecretFlags resolves CLI `-s` flags in order:
//   - "KEY=VALUE": uses VALUE directly (highest precedence, never prompts).
//   - "KEY": checks host environment (os.LookupEnv), then existing secrets (from SOPS/secret-file/config),
//     and finally calls promptFn(KEY) if not found.
func ResolveSecretFlags(pairs []string, existing map[string]string, promptFn func(key string) (string, error)) (map[string]string, error) {
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		if eq := strings.IndexByte(p, '='); eq != -1 {
			key := strings.TrimSpace(p[:eq])
			if key == "" {
				return nil, fmt.Errorf("empty secret key in %q", p)
			}
			out[key] = p[eq+1:]
			continue
		}

		key := strings.TrimSpace(p)
		if key == "" {
			return nil, fmt.Errorf("empty secret key")
		}
		if val, ok := os.LookupEnv(key); ok {
			out[key] = val
			continue
		}
		if existing != nil {
			if val, ok := existing[key]; ok {
				out[key] = val
				continue
			}
		}
		if promptFn == nil {
			return nil, fmt.Errorf("secret %q not found in environment or secret files", key)
		}
		val, err := promptFn(key)
		if err != nil {
			return nil, fmt.Errorf("reading secret %q: %w", key, err)
		}
		out[key] = val
	}
	return out, nil
}

// PromptSecretTTY prompts for a secret value on promptOut while disabling terminal echo on Linux TTYs.
func PromptSecretTTY(key string, in *os.File, promptOut io.Writer) (string, error) {
	if in == nil {
		return "", fmt.Errorf("no input stream available for secret prompt")
	}
	if promptOut == nil {
		promptOut = os.Stderr
	}

	fmt.Fprintf(promptOut, "Enter secret value for %s: ", key)

	fd := int(in.Fd())
	if oldState, err := unix.IoctlGetTermios(fd, unix.TCGETS); err == nil {
		noEcho := *oldState
		noEcho.Lflag &^= unix.ECHO
		if setErr := unix.IoctlSetTermios(fd, unix.TCSETS, &noEcho); setErr == nil {
			defer func() {
				_ = unix.IoctlSetTermios(fd, unix.TCSETS, oldState)
				fmt.Fprintln(promptOut)
			}()
		}
	}

	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func parseKeyValueReader(r io.Reader) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(r)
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
