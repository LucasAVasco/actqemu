package client_test

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type stubAgentServer struct {
	guestv1.UnimplementedGuestAgentServer
	terminatedID string
}

func (s *stubAgentServer) GetSystemInfo(_ context.Context, _ *guestv1.SystemInfoRequest) (*guestv1.SystemInfoResponse, error) {
	return &guestv1.SystemInfoResponse{Os: "linux", Arch: "amd64", ProtocolVersion: "v1"}, nil
}

func (s *stubAgentServer) Execute(req *guestv1.ExecuteRequest, stream guestv1.GuestAgent_ExecuteServer) error {
	_ = stream.Send(&guestv1.ExecuteResponse{Event: &guestv1.ExecuteResponse_Started{Started: &guestv1.ProcessStarted{Pid: 99}}})
	_ = stream.Send(&guestv1.ExecuteResponse{Event: &guestv1.ExecuteResponse_Stdout{Stdout: []byte("out-data")}})
	_ = stream.Send(&guestv1.ExecuteResponse{Event: &guestv1.ExecuteResponse_Stderr{Stderr: []byte("err-data")}})
	return stream.Send(&guestv1.ExecuteResponse{Event: &guestv1.ExecuteResponse_Exited{Exited: &guestv1.ProcessExited{ExitCode: 0}}})
}

func (s *stubAgentServer) Upload(stream guestv1.GuestAgent_UploadServer) error {
	var total int64
	for {
		c, err := stream.Recv()
		if err != nil {
			break
		}
		total += int64(len(c.GetData()))
	}
	return stream.SendAndClose(&guestv1.UploadResponse{BytesWritten: total, FilesWritten: 1})
}

func (s *stubAgentServer) Download(_ *guestv1.DownloadRequest, stream guestv1.GuestAgent_DownloadServer) error {
	return stream.Send(&guestv1.FileChunk{Path: "f.txt", Data: []byte("abc"), Eof: true})
}

func (s *stubAgentServer) Terminate(_ context.Context, req *guestv1.TerminateRequest) (*guestv1.TerminateResponse, error) {
	s.terminatedID = req.GetExecutionId()
	return &guestv1.TerminateResponse{Terminated: true, Message: "ok"}, nil
}

func TestGRPCClientAllMethods(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubAgentServer{}
	srv := grpc.NewServer()
	guestv1.RegisterGuestAgentServer(srv, stub)
	go func() { _ = srv.Serve(lis) }()
	defer srv.GracefulStop()

	c, err := guestclient.DialTCP(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	info, err := c.WaitReady(ctx)
	if err != nil || info.GetOs() != "linux" {
		t.Fatalf("WaitReady = (%+v, %v)", info, err)
	}
	if _, err := c.GetSystemInfo(ctx); err != nil {
		t.Fatalf("GetSystemInfo: %v", err)
	}

	var stdout, stderr bytes.Buffer
	res, err := c.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "id-1",
		Executable:  "echo",
		Stdout:      &stdout,
		Stderr:      &stderr,
	})
	if err != nil || res.PID != 99 || res.ExitCode != 0 || stdout.String() != "out-data" || stderr.String() != "err-data" {
		t.Fatalf("Execute unexpected: res=%+v err=%v out=%q errOut=%q", res, err, stdout.String(), stderr.String())
	}

	up, err := c.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		return send(&guestv1.FileChunk{Path: "a", Data: []byte("1234"), Eof: true})
	})
	if err != nil || up.GetBytesWritten() != 4 {
		t.Fatalf("Upload = (%+v, %v)", up, err)
	}

	var dl bytes.Buffer
	if err := c.Download(ctx, "f.txt", func(chunk *guestv1.FileChunk) error {
		dl.Write(chunk.GetData())
		return nil
	}); err != nil || dl.String() != "abc" {
		t.Fatalf("Download = (%q, %v)", dl.String(), err)
	}

	termResp, err := c.Terminate(ctx, "id-1", true)
	if err != nil || !termResp.GetTerminated() || stub.terminatedID != "id-1" {
		t.Fatalf("Terminate = (%+v, %v)", termResp, err)
	}
}
