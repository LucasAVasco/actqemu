package commands

import (
	"bytes"
	"fmt"
	"io"
	"sync"
)

// StreamWriter intercepts streaming step output line-by-line, parses GitHub Actions
// workflow commands, updates the Masker on ::add-mask::, and masks secrets before
// writing to the underlying host writer.
type StreamWriter struct {
	mu           sync.Mutex
	out          io.Writer
	masker       *Masker
	verbose      bool
	parseCmd     bool
	buf          bytes.Buffer
	Commands     []*Command
	StateUpdates map[string]string
	Outputs      map[string]string
	EnvUpdates   map[string]string
	PathPrepend  []string
}

// NewStreamWriter creates a StreamWriter. Set parseCommands=true for stdout and false for stderr.
func NewStreamWriter(out io.Writer, masker *Masker, parseCommands, verbose bool) *StreamWriter {
	if out == nil {
		out = io.Discard
	}
	if masker == nil {
		masker = NewMasker()
	}
	return &StreamWriter{
		out:          out,
		masker:       masker,
		parseCmd:     parseCommands,
		verbose:      verbose,
		StateUpdates: make(map[string]string),
		Outputs:      make(map[string]string),
		EnvUpdates:   make(map[string]string),
	}
}

func (w *StreamWriter) Write(p []byte) (int, error) {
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
		if err := w.handleLine(line, true); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

// Flush processes any trailing partial line without a newline.
func (w *StreamWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() == 0 {
		return nil
	}
	line := w.buf.String()
	w.buf.Reset()
	return w.handleLine(line, false)
}

func (w *StreamWriter) handleLine(line string, newline bool) error {
	cleanLine := line
	if len(cleanLine) > 0 && cleanLine[len(cleanLine)-1] == '\r' {
		cleanLine = cleanLine[:len(cleanLine)-1]
	}

	if w.parseCmd {
		if cmd, ok := ParseLine(cleanLine); ok {
			w.Commands = append(w.Commands, cmd)
			return w.emitCommand(cmd)
		}
	}

	masked := w.masker.Mask(line)
	if newline {
		masked += "\n"
	}
	_, err := io.WriteString(w.out, masked)
	return err
}

func (w *StreamWriter) emitCommand(cmd *Command) error {
	switch cmd.Name {
	case "add-mask":
		w.masker.Add(cmd.Message)
		return nil
	case "debug":
		if !w.verbose {
			return nil
		}
		_, err := fmt.Fprintf(w.out, "[debug] %s\n", w.masker.Mask(cmd.Message))
		return err
	case "notice":
		_, err := fmt.Fprintf(w.out, "[notice] %s\n", w.masker.Mask(cmd.Message))
		return err
	case "warning":
		_, err := fmt.Fprintf(w.out, "[warning] %s\n", w.masker.Mask(cmd.Message))
		return err
	case "error":
		_, err := fmt.Fprintf(w.out, "[error] %s\n", w.masker.Mask(cmd.Message))
		return err
	case "group":
		_, err := fmt.Fprintf(w.out, "▼ %s\n", w.masker.Mask(cmd.Message))
		return err
	case "endgroup":
		return nil
	case "add-matcher", "remove-matcher":
		return nil
	case "save-state":
		if name := cmd.Properties["name"]; name != "" {
			w.StateUpdates[name] = cmd.Message
		}
		return nil
	case "set-output":
		if name := cmd.Properties["name"]; name != "" {
			w.Outputs[name] = cmd.Message
		}
		return nil
	case "set-env":
		if name := cmd.Properties["name"]; name != "" {
			w.EnvUpdates[name] = cmd.Message
		}
		return nil
	case "add-path":
		if cmd.Message != "" {
			w.PathPrepend = append(w.PathPrepend, cmd.Message)
		}
		return nil
	default:
		return nil
	}
}
