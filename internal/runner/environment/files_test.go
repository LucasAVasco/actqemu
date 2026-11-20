package environment

import (
	"slices"
	"testing"
)

func TestParseKeyValueFile(t *testing.T) {
	input := "FOO=bar\n" +
		"EMPTY=\n" +
		"MULTI<<EOF\n" +
		"line 1\n" +
		"line 2\n" +
		"EOF\n" +
		"WITH_EQ=a=b=c\n"

	got, err := ParseKeyValueFile(input)
	if err != nil {
		t.Fatalf("ParseKeyValueFile failed: %v", err)
	}

	want := map[string]string{
		"FOO":     "bar",
		"EMPTY":   "",
		"MULTI":   "line 1\nline 2",
		"WITH_EQ": "a=b=c",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("key %q = %q, want %q", k, got[k], v)
		}
	}
}

func TestParseKeyValueFileErrors(t *testing.T) {
	if _, err := ParseKeyValueFile("NO_EQUALS_HERE\n"); err == nil {
		t.Errorf("expected error for malformed line")
	}
	if _, err := ParseKeyValueFile("MULT<<END\nmissing terminator\n"); err == nil {
		t.Errorf("expected error for unterminated heredoc")
	}
}

func TestParsePathFile(t *testing.T) {
	got := ParsePathFile("/opt/custom/bin\n\n  /usr/local/tools  \r\n")
	want := []string{"/opt/custom/bin", "/usr/local/tools"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseRepoFromRemote(t *testing.T) {
	cases := map[string]string{
		"https://github.com/LucasAVAsco/actqemu.git": "LucasAVAsco/actqemu",
		"git@github.com:LucasAVAsco/actqemu.git":     "LucasAVAsco/actqemu",
		"https://github.com/owner/repo":              "owner/repo",
	}
	for in, want := range cases {
		if got := parseRepoFromRemote(in); got != want {
			t.Errorf("parseRepoFromRemote(%q) = %q, want %q", in, got, want)
		}
	}
}
