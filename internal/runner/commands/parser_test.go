package commands

import (
	"bytes"
	"testing"
)

func TestParseLineLegacyHashSyntax(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		wantOK   bool
		wantName string
		wantMsg  string
		wantProp map[string]string
	}{
		{
			name:     "add-matcher from setup-go",
			line:     "##[add-matcher]/tmp/actqemu/actions/step-2-2/matchers.json",
			wantOK:   true,
			wantName: "add-matcher",
			wantMsg:  "/tmp/actqemu/actions/step-2-2/matchers.json",
		},
		{
			name:     "remove-matcher with owner property",
			line:     "##[remove-matcher owner=go]",
			wantOK:   true,
			wantName: "remove-matcher",
			wantMsg:  "",
			wantProp: map[string]string{"owner": "go"},
		},
		{
			name:     "legacy warning",
			line:     "##[warning]something deprecated",
			wantOK:   true,
			wantName: "warning",
			wantMsg:  "something deprecated",
		},
		{
			name:   "unrecognized legacy command passes through",
			line:   "##[unknown-cmd]hello",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, ok := ParseLine(tc.line)
			if ok != tc.wantOK {
				t.Fatalf("ParseLine(%q) ok=%v, want %v", tc.line, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if cmd.Name != tc.wantName || cmd.Message != tc.wantMsg {
				t.Fatalf("got (%q, %q), want (%q, %q)", cmd.Name, cmd.Message, tc.wantName, tc.wantMsg)
			}
			for k, v := range tc.wantProp {
				if cmd.Properties[k] != v {
					t.Fatalf("prop %q = %q, want %q", k, cmd.Properties[k], v)
				}
			}
		})
	}
}

func TestStreamWriterSuppressesLegacyAddMatcher(t *testing.T) {
	var out bytes.Buffer
	sw := NewStreamWriter(&out, NewMasker(), true, false)
	_, _ = sw.Write([]byte("Successfully set up Go version 1.26.0\n##[add-matcher]/tmp/actqemu/actions/step-2-2/matchers.json\n"))
	_ = sw.Flush()

	if got := out.String(); got != "Successfully set up Go version 1.26.0\n" {
		t.Fatalf("unexpected output: %q", got)
	}
}

func TestMaskerMultilineSecret(t *testing.T) {
	pem := "-----BEGIN PRIVATE KEY-----\nSUPER_SECRET_LINE_1\nSUPER_SECRET_LINE_2\n-----END PRIVATE KEY-----"
	m := NewMasker(pem)

	var out bytes.Buffer
	sw := NewStreamWriter(&out, m, true, false)
	_, _ = sw.Write([]byte("key line: SUPER_SECRET_LINE_1\nother: SUPER_SECRET_LINE_2\n"))
	_ = sw.Flush()

	got := out.String()
	if bytes.Contains([]byte(got), []byte("SUPER_SECRET_LINE_1")) || bytes.Contains([]byte(got), []byte("SUPER_SECRET_LINE_2")) {
		t.Fatalf("multiline secret leaked in output: %q", got)
	}
}
