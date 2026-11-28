package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/mdlayher/vsock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// DefaultVsockPort is the default AF_VSOCK port used by actqemu-guest-agent.
const DefaultVsockPort uint32 = 50051

// ExecOptions defines parameters for executing a command inside the guest.
type ExecOptions struct {
	ExecutionID string
	Executable  string
	Args        []string
	Env         map[string]string
	WorkingDir  string
	Stdin       []byte
	Timeout     time.Duration
	Stdout      io.Writer
	Stderr      io.Writer
}

// ExecResult captures the outcome of a command executed inside the guest.
type ExecResult struct {
	PID      int32
	ExitCode int32
	Error    string
}

// Client defines the host-side interface to communicate with a guest agent.
type Client interface {
	WaitReady(ctx context.Context) (*guestv1.SystemInfoResponse, error)
	GetSystemInfo(ctx context.Context) (*guestv1.SystemInfoResponse, error)
	GetResourceUsage(ctx context.Context) (*guestv1.ResourceUsageResponse, error)
	Execute(ctx context.Context, opts ExecOptions) (*ExecResult, error)
	Upload(ctx context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error)
	Download(ctx context.Context, path string, consumer func(*guestv1.FileChunk) error) error
	Terminate(ctx context.Context, executionID string, force bool) (*guestv1.TerminateResponse, error)
	Close() error
}

// GRPCClient communicates with the guest agent over gRPC (vsock or TCP).
type GRPCClient struct {
	conn   *grpc.ClientConn
	client guestv1.GuestAgentClient
}

// DialVsock establishes a gRPC client connection to a guest VM via AF_VSOCK.
func DialVsock(cid, port uint32) (*GRPCClient, error) {
	dialer := func(ctx context.Context, _ string) (net.Conn, error) {
		type result struct {
			conn net.Conn
			err  error
		}
		ch := make(chan result, 1)
		go func() {
			c, err := vsock.Dial(cid, port, nil)
			ch <- result{conn: c, err: err}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-ch:
			return r.conn, r.err
		}
	}

	conn, err := grpc.NewClient(
		fmt.Sprintf("passthrough:///vsock:%d:%d", cid, port),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(dialer),
	)
	if err != nil {
		return nil, fmt.Errorf("creating vsock grpc client (cid=%d, port=%d): %w", cid, port, err)
	}
	return &GRPCClient{
		conn:   conn,
		client: guestv1.NewGuestAgentClient(conn),
	}, nil
}

// DialTCP establishes a gRPC client connection over TCP (primarily for testing).
func DialTCP(addr string) (*GRPCClient, error) {
	conn, err := grpc.NewClient(
		addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("creating tcp grpc client (%s): %w", addr, err)
	}
	return &GRPCClient{
		conn:   conn,
		client: guestv1.NewGuestAgentClient(conn),
	}, nil
}

// WaitReady polls GetSystemInfo until the guest agent responds or ctx expires.
func (c *GRPCClient) WaitReady(ctx context.Context) (*guestv1.SystemInfoResponse, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var lastErr error
	for {
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		info, err := c.client.GetSystemInfo(callCtx, &guestv1.SystemInfoRequest{})
		cancel()
		if err == nil {
			return info, nil
		}
		lastErr = err

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("guest agent did not become ready (%w): last error: %v", ctx.Err(), lastErr)
		case <-ticker.C:
		}
	}
}

func (c *GRPCClient) GetSystemInfo(ctx context.Context) (*guestv1.SystemInfoResponse, error) {
	return c.client.GetSystemInfo(ctx, &guestv1.SystemInfoRequest{})
}

func (c *GRPCClient) GetResourceUsage(ctx context.Context) (*guestv1.ResourceUsageResponse, error) {
	return c.client.GetResourceUsage(ctx, &guestv1.ResourceUsageRequest{})
}

func (c *GRPCClient) Execute(ctx context.Context, opts ExecOptions) (*ExecResult, error) {
	req := &guestv1.ExecuteRequest{
		ExecutionId:    opts.ExecutionID,
		Executable:     opts.Executable,
		Args:           opts.Args,
		Env:            opts.Env,
		WorkingDir:     opts.WorkingDir,
		Stdin:          opts.Stdin,
		TimeoutSeconds: int64(opts.Timeout.Seconds()),
	}

	stream, err := c.client.Execute(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("starting guest execution: %w", err)
	}

	res := &ExecResult{}
	for {
		resp, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return res, nil
		}
		if err != nil {
			if ctx.Err() != nil && opts.ExecutionID != "" {
				termCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_, _ = c.Terminate(termCtx, opts.ExecutionID, false)
				cancel()
			}
			return res, err
		}

		switch ev := resp.GetEvent().(type) {
		case *guestv1.ExecuteResponse_Started:
			res.PID = ev.Started.GetPid()
		case *guestv1.ExecuteResponse_Stdout:
			if opts.Stdout != nil && len(ev.Stdout) > 0 {
				if _, wErr := opts.Stdout.Write(ev.Stdout); wErr != nil {
					return res, wErr
				}
			}
		case *guestv1.ExecuteResponse_Stderr:
			if opts.Stderr != nil && len(ev.Stderr) > 0 {
				if _, wErr := opts.Stderr.Write(ev.Stderr); wErr != nil {
					return res, wErr
				}
			}
		case *guestv1.ExecuteResponse_Exited:
			res.ExitCode = ev.Exited.GetExitCode()
			res.Error = ev.Exited.GetError()
		}
	}
}

func (c *GRPCClient) Upload(ctx context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	stream, err := c.client.Upload(ctx)
	if err != nil {
		return nil, fmt.Errorf("opening upload stream: %w", err)
	}
	if err := producer(stream.Send); err != nil {
		_, _ = stream.CloseAndRecv()
		return nil, err
	}
	resp, err := stream.CloseAndRecv()
	if err != nil {
		return nil, fmt.Errorf("completing upload stream: %w", err)
	}
	return resp, nil
}

func (c *GRPCClient) Download(ctx context.Context, path string, consumer func(*guestv1.FileChunk) error) error {
	stream, err := c.client.Download(ctx, &guestv1.DownloadRequest{Path: path})
	if err != nil {
		return fmt.Errorf("opening download stream: %w", err)
	}
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := consumer(chunk); err != nil {
			return err
		}
	}
}

func (c *GRPCClient) Terminate(ctx context.Context, executionID string, force bool) (*guestv1.TerminateResponse, error) {
	return c.client.Terminate(ctx, &guestv1.TerminateRequest{
		ExecutionId: executionID,
		Force:       force,
	})
}

func (c *GRPCClient) Close() error {
	if c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
