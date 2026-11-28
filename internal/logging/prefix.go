package logging

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
)

const (
	ansiReset     = "\033[0m"
	ansiErrorBg   = "\033[41;97;1m" // Red background, bright white bold foreground
	ansiWarningBg = "\033[43;30;1m" // Yellow background, black bold foreground
)

// PrefixedWriter wraps an io.Writer and prepends "[<prefix>] " to every non-empty line,
// emitting each complete line in a single atomic Write call so concurrent jobs never
// interleave mid-line. When color is enabled, error and warning lines highlight only the
// "[<prefix>]" identifier with red/yellow background without altering guest text colors.
type PrefixedWriter struct {
	mu     sync.Mutex
	out    io.Writer
	rawTag string
	prefix string
	color  bool
	buf    bytes.Buffer
}

// NewPrefixedWriter creates a line-buffered PrefixedWriter respecting the NO_COLOR env var.
func NewPrefixedWriter(out io.Writer, prefix string) *PrefixedWriter {
	return NewPrefixedWriterWithColor(out, prefix, os.Getenv("NO_COLOR") == "")
}

// NewPrefixedWriterWithColor creates a line-buffered PrefixedWriter with explicit color control.
func NewPrefixedWriterWithColor(out io.Writer, prefix string, color bool) *PrefixedWriter {
	if out == nil {
		out = io.Discard
	}
	rawTag := ""
	p := ""
	if prefix != "" {
		rawTag = "[" + prefix + "]"
		p = rawTag + " "
	}
	return &PrefixedWriter{
		out:    out,
		rawTag: rawTag,
		prefix: p,
		color:  color,
	}
}

func (w *PrefixedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx == -1 {
			break
		}
		line := string(data[:idx])
		w.buf.Next(idx + 1)
		if err := w.emitLine(line, true); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

// Flush writes any remaining buffered partial line without a trailing newline.
func (w *PrefixedWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() == 0 {
		return nil
	}
	line := w.buf.String()
	w.buf.Reset()
	return w.emitLine(line, false)
}

func (w *PrefixedWriter) emitLine(line string, newline bool) error {
	var outLine string
	if line == "" {
		if newline {
			outLine = "\n"
		}
	} else {
		outLine = w.formatPrefix(line) + line
		if newline {
			outLine += "\n"
		}
	}
	if outLine == "" {
		return nil
	}
	_, err := io.WriteString(w.out, outLine)
	return err
}

func (w *PrefixedWriter) formatPrefix(line string) string {
	if w.rawTag == "" {
		return ""
	}
	if !w.color {
		return w.prefix
	}
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "[error]"), strings.HasPrefix(trimmed, "[FAILED]"):
		return ansiErrorBg + w.rawTag + ansiReset + " "
	case strings.HasPrefix(trimmed, "[warning]"), strings.HasPrefix(trimmed, "[WARNING]"):
		return ansiWarningBg + w.rawTag + ansiReset + " "
	default:
		return w.prefix
	}
}
