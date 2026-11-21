package logging

import (
	"bytes"
	"io"
	"sync"
)

// PrefixedWriter wraps an io.Writer and prepends "[<prefix>] " to every non-empty line,
// emitting each complete line in a single atomic Write call so concurrent jobs never
// interleave mid-line.
type PrefixedWriter struct {
	mu     sync.Mutex
	out    io.Writer
	prefix string
	buf    bytes.Buffer
}

// NewPrefixedWriter creates a line-buffered PrefixedWriter.
func NewPrefixedWriter(out io.Writer, prefix string) *PrefixedWriter {
	if out == nil {
		out = io.Discard
	}
	p := ""
	if prefix != "" {
		p = "[" + prefix + "] "
	}
	return &PrefixedWriter{
		out:    out,
		prefix: p,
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
		outLine = w.prefix + line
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
