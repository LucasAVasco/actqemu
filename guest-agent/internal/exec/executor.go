package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"sort"
	"sync"
	"syscall"
	"time"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

const outputChunkSize = 32 * 1024

type runningProcess struct {
	pgid   int
	cancel context.CancelFunc
}

// Executor manages command execution and process lifecycle inside the guest.
type Executor struct {
	mu      sync.Mutex
	running map[string]*runningProcess
}

// NewExecutor creates a new command Executor.
func NewExecutor() *Executor {
	return &Executor{
		running: make(map[string]*runningProcess),
	}
}

// Execute runs a command and streams stdout/stderr chunks via send.
func (e *Executor) Execute(ctx context.Context, req *guestv1.ExecuteRequest, send func(*guestv1.ExecuteResponse) error) error {
	if req.GetExecutable() == "" {
		return errors.New("executable must not be empty")
	}

	execCtx, cancel := context.WithCancel(ctx)
	if timeout := req.GetTimeoutSeconds(); timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	}
	defer cancel()

	cmd := osexec.Command(req.GetExecutable(), req.GetArgs()...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if wd := req.GetWorkingDir(); wd != "" {
		cmd.Dir = wd
	}

	cmd.Env = mergeEnv(os.Environ(), req.GetEnv())

	if len(req.GetStdin()) > 0 {
		cmd.Stdin = bytes.NewReader(req.GetStdin())
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("creating stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("creating stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return send(&guestv1.ExecuteResponse{
			Event: &guestv1.ExecuteResponse_Exited{
				Exited: &guestv1.ProcessExited{
					ExitCode: -1,
					Error:    err.Error(),
				},
			},
		})
	}

	pid := cmd.Process.Pid
	execID := req.GetExecutionId()
	if execID != "" {
		e.mu.Lock()
		e.running[execID] = &runningProcess{pgid: pid, cancel: cancel}
		e.mu.Unlock()
		defer func() {
			e.mu.Lock()
			delete(e.running, execID)
			e.mu.Unlock()
		}()
	}

	var sendMu sync.Mutex
	safeSend := func(resp *guestv1.ExecuteResponse) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return send(resp)
	}

	if err := safeSend(&guestv1.ExecuteResponse{
		Event: &guestv1.ExecuteResponse_Started{
			Started: &guestv1.ProcessStarted{Pid: int32(pid)},
		},
	}); err != nil {
		_ = killProcessGroup(pid, true)
		_ = cmd.Wait()
		return err
	}

	// Watch for context cancellation or timeout and terminate the process group.
	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-execCtx.Done():
			_ = killProcessGroup(pid, false)
			select {
			case <-doneWatch:
				return
			case <-time.After(3 * time.Second):
				_ = killProcessGroup(pid, true)
			}
		case <-doneWatch:
		}
	}()

	var wg sync.WaitGroup
	var streamErr error
	var streamErrMu sync.Mutex
	setStreamErr := func(err error) {
		if err == nil {
			return
		}
		streamErrMu.Lock()
		if streamErr == nil {
			streamErr = err
		}
		streamErrMu.Unlock()
	}

	streamPipe := func(r io.Reader, isStderr bool) {
		defer wg.Done()
		buf := make([]byte, outputChunkSize)
		for {
			n, readErr := r.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				var resp *guestv1.ExecuteResponse
				if isStderr {
					resp = &guestv1.ExecuteResponse{
						Event: &guestv1.ExecuteResponse_Stderr{Stderr: chunk},
					}
				} else {
					resp = &guestv1.ExecuteResponse{
						Event: &guestv1.ExecuteResponse_Stdout{Stdout: chunk},
					}
				}
				if err := safeSend(resp); err != nil {
					setStreamErr(err)
					return
				}
			}
			if readErr != nil {
				if !errors.Is(readErr, io.EOF) {
					setStreamErr(readErr)
				}
				return
			}
		}
	}

	wg.Add(2)
	go streamPipe(stdoutPipe, false)
	go streamPipe(stderrPipe, true)
	wg.Wait()

	waitErr := cmd.Wait()
	close(doneWatch)

	if streamErr != nil {
		return streamErr
	}

	exitCode := int32(0)
	var errMsg string
	if waitErr != nil {
		var exitErr *osexec.ExitError
		if errors.As(waitErr, &exitErr) {
			if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				sig := ws.Signal()
				exitCode = 128 + int32(sig)
				errMsg = fmt.Sprintf("terminated by signal %s (possible out-of-memory — try increasing --memory)", sig)
			} else {
				exitCode = int32(exitErr.ExitCode())
			}
		} else {
			exitCode = -1
			errMsg = waitErr.Error()
		}
	}
	if execCtx.Err() != nil && errMsg == "" {
		errMsg = execCtx.Err().Error()
	}

	return safeSend(&guestv1.ExecuteResponse{
		Event: &guestv1.ExecuteResponse_Exited{
			Exited: &guestv1.ProcessExited{
				ExitCode: exitCode,
				Error:    errMsg,
			},
		},
	})
}

// Terminate stops a running execution by ID.
func (e *Executor) Terminate(executionID string, force bool) (bool, string) {
	e.mu.Lock()
	proc, ok := e.running[executionID]
	e.mu.Unlock()

	if !ok {
		return false, fmt.Sprintf("execution %q not found", executionID)
	}

	if err := killProcessGroup(proc.pgid, force); err != nil {
		return false, err.Error()
	}
	proc.cancel()
	return true, "terminated"
}

func killProcessGroup(pgid int, force bool) error {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func mergeEnv(base []string, overrides map[string]string) []string {
	merged := make(map[string]string, len(base)+len(overrides))
	for _, entry := range base {
		for i := 0; i < len(entry); i++ {
			if entry[i] == '=' {
				merged[entry[:i]] = entry[i+1:]
				break
			}
		}
	}
	for k, v := range overrides {
		if k == "ACTQEMU_PATH_PREPEND" {
			continue
		}
		merged[k] = v
	}
	if prepend := overrides["ACTQEMU_PATH_PREPEND"]; prepend != "" {
		if existing := merged["PATH"]; existing != "" {
			merged["PATH"] = prepend + ":" + existing
		} else {
			merged["PATH"] = prepend
		}
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	result := make([]string, 0, len(keys))
	for _, k := range keys {
		result = append(result, k+"="+merged[k])
	}
	return result
}
