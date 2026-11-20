package shell

import (
	"fmt"
	"strings"
)

// Spec defines the executable and arguments used to run a shell script file.
type Spec struct {
	Executable string
	Args       []string
	Extension  string
}

// Resolve maps a GitHub Actions shell name (or empty for Linux default) to an executable and args
// with scriptPath substituted for {0}.
func Resolve(shellName, scriptPath string) (Spec, error) {
	name := strings.TrimSpace(shellName)
	switch name {
	case "", "bash":
		return Spec{
			Executable: "bash",
			Args:       []string{"--noprofile", "--norc", "-eo", "pipefail", scriptPath},
			Extension:  ".sh",
		}, nil
	case "sh":
		return Spec{
			Executable: "sh",
			Args:       []string{"-e", scriptPath},
			Extension:  ".sh",
		}, nil
	case "python":
		return Spec{
			Executable: "python3",
			Args:       []string{scriptPath},
			Extension:  ".py",
		}, nil
	default:
		if strings.Contains(name, "{0}") {
			parts := strings.Fields(name)
			if len(parts) == 0 {
				return Spec{}, fmt.Errorf("invalid custom shell %q", shellName)
			}
			args := make([]string, 0, len(parts)-1)
			for _, p := range parts[1:] {
				args = append(args, strings.ReplaceAll(p, "{0}", scriptPath))
			}
			return Spec{
				Executable: parts[0],
				Args:       args,
				Extension:  ".sh",
			}, nil
		}
		return Spec{}, fmt.Errorf("unsupported shell %q", shellName)
	}
}
