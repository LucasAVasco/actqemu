package shell

import (
	"slices"
	"testing"
)

func TestResolve(t *testing.T) {
	cases := []struct {
		name     string
		shell    string
		script   string
		wantExec string
		wantArgs []string
		wantErr  bool
	}{
		{"default", "", "/tmp/s.sh", "bash", []string{"--noprofile", "--norc", "-eo", "pipefail", "/tmp/s.sh"}, false},
		{"bash", "bash", "/tmp/s.sh", "bash", []string{"--noprofile", "--norc", "-eo", "pipefail", "/tmp/s.sh"}, false},
		{"sh", "sh", "/tmp/s.sh", "sh", []string{"-e", "/tmp/s.sh"}, false},
		{"python", "python", "/tmp/s.py", "python3", []string{"/tmp/s.py"}, false},
		{"custom", "perl -w {0}", "/tmp/s.pl", "perl", []string{"-w", "/tmp/s.pl"}, false},
		{"unsupported", "pwsh-custom", "/tmp/s.ps1", "", nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := Resolve(tc.shell, tc.script)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Resolve(%q) err = %v, wantErr = %v", tc.shell, err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if spec.Executable != tc.wantExec || !slices.Equal(spec.Args, tc.wantArgs) {
				t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", tc.shell, spec.Executable, spec.Args, tc.wantExec, tc.wantArgs)
			}
		})
	}
}
