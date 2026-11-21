package commands

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseLine(t *testing.T) {
	cmd, ok := ParseLine("::warning file=app.go,line=10,title=A%2CB::Hello%0AWorld%25")
	if !ok {
		t.Fatal("expected command to parse")
	}
	if cmd.Name != "warning" {
		t.Errorf("name = %q, want warning", cmd.Name)
	}
	if cmd.Properties["file"] != "app.go" || cmd.Properties["title"] != "A,B" {
		t.Errorf("unexpected props: %+v", cmd.Properties)
	}
	if cmd.Message != "Hello\nWorld%" {
		t.Errorf("message = %q, want %q", cmd.Message, "Hello\nWorld%")
	}

	if _, ok := ParseLine("ordinary log line"); ok {
		t.Error("expected ordinary line not to parse as command")
	}
	if _, ok := ParseLine("::unknown::msg"); ok {
		t.Error("expected unknown command to be ignored")
	}
}

func TestMaskerAndStreamWriter(t *testing.T) {
	masker := NewMasker("secret123", "secret123456")
	var out bytes.Buffer
	sw := NewStreamWriter(&out, masker, true, false)

	// Write across arbitrary chunk boundaries.
	chunks := []string{
		"Token is secret123456 and secret123\n",
		"::add-mask::dynamic-tok",
		"en\n",
		"Leaked dynamic-token here\n",
		"::debug::hidden debug\n",
		"::notice::visible notice\n",
		"::group::Build\n",
		"inside group\n",
		"::endgroup::\n",
	}
	for _, c := range chunks {
		if _, err := sw.Write([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sw.Flush(); err != nil {
		t.Fatal(err)
	}

	got := out.String()
	for _, forbidden := range []string{"secret123456", "secret123", "dynamic-token", "hidden debug"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("output must not contain %q; got:\n%s", forbidden, got)
		}
	}
	for _, required := range []string{"Token is *** and ***", "Leaked *** here", "[notice] visible notice", "▼ Build"} {
		if !strings.Contains(got, required) {
			t.Errorf("output must contain %q; got:\n%s", required, got)
		}
	}
}

func TestLegacyStateOutputEnvAndPathCommands(t *testing.T) {
	var out bytes.Buffer
	sw := NewStreamWriter(&out, NewMasker(), true, false)

	lines := "::save-state name=isPost::true\n" +
		"::set-output name=ver::1.2.3\n" +
		"::set-env name=FOO::bar\n" +
		"::add-path::/opt/tools/bin\n"
	if _, err := sw.Write([]byte(lines)); err != nil {
		t.Fatal(err)
	}
	_ = sw.Flush()

	if sw.StateUpdates["isPost"] != "true" {
		t.Errorf("StateUpdates[isPost] = %q, want true", sw.StateUpdates["isPost"])
	}
	if sw.Outputs["ver"] != "1.2.3" {
		t.Errorf("Outputs[ver] = %q, want 1.2.3", sw.Outputs["ver"])
	}
	if sw.EnvUpdates["FOO"] != "bar" {
		t.Errorf("EnvUpdates[FOO] = %q, want bar", sw.EnvUpdates["FOO"])
	}
	if len(sw.PathPrepend) != 1 || sw.PathPrepend[0] != "/opt/tools/bin" {
		t.Errorf("PathPrepend = %v, want [/opt/tools/bin]", sw.PathPrepend)
	}
	if out.Len() != 0 {
		t.Errorf("legacy commands should not leak to stdout, got %q", out.String())
	}
}
