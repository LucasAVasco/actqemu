package logging

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

func TestPrefixedWriterChunkedAndFlush(t *testing.T) {
	var buf bytes.Buffer
	pw := NewPrefixedWriter(&buf, "test-golang")

	_, _ = pw.Write([]byte("hel"))
	_, _ = pw.Write([]byte("lo\n\nworld"))
	if err := pw.Flush(); err != nil {
		t.Fatal(err)
	}

	want := "[test-golang] hello\n\n[test-golang] world"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func TestPrefixedWriterConcurrentNoInterleaving(t *testing.T) {
	sb := &syncBuf{}
	w1 := NewPrefixedWriter(sb, "job-a")
	w2 := NewPrefixedWriter(sb, "job-b")

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _ = w1.Write([]byte("line-from-a\n"))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_, _ = w2.Write([]byte("line-from-b\n"))
		}
	}()
	wg.Wait()

	lines := strings.Split(strings.TrimSpace(sb.buf.String()), "\n")
	if len(lines) != 100 {
		t.Fatalf("got %d lines, want 100", len(lines))
	}
	for _, l := range lines {
		if l != "[job-a] line-from-a" && l != "[job-b] line-from-b" {
			t.Errorf("corrupted/interleaved line: %q", l)
		}
	}
}

func TestPrefixedWriterErrorAndWarningColors(t *testing.T) {
	var colored bytes.Buffer
	pw := NewPrefixedWriterWithColor(&colored, "test-job", true)
	_, _ = pw.Write([]byte("normal output\n[error] something broke\n[FAILED] Step failed\n[warning] heads up\n"))

	got := colored.String()
	wantNormal := "[test-job] normal output\n"
	wantErr1 := ansiErrorBg + "[test-job]" + ansiReset + " [error] something broke\n"
	wantErr2 := ansiErrorBg + "[test-job]" + ansiReset + " [FAILED] Step failed\n"
	wantWarn := ansiWarningBg + "[test-job]" + ansiReset + " [warning] heads up\n"

	for _, want := range []string{wantNormal, wantErr1, wantErr2, wantWarn} {
		if !strings.Contains(got, want) {
			t.Errorf("colored output missing %q;\ngot:\n%q", want, got)
		}
	}

	// Verify color=false emits plain text without ANSI escapes.
	var plain bytes.Buffer
	pwPlain := NewPrefixedWriterWithColor(&plain, "test-job", false)
	_, _ = pwPlain.Write([]byte("[error] plain error\n[warning] plain warn\n"))
	if strings.Contains(plain.String(), "\033[") {
		t.Errorf("expected no ANSI codes when color=false, got %q", plain.String())
	}
}
