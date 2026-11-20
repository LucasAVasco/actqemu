package server_test

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/LucasAVAsco/actqemu/guest-agent/internal/server"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

func TestGRPCServerClientRoundTrip(t *testing.T) {
	root := t.TempDir()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	grpcServer := grpc.NewServer()
	guestv1.RegisterGuestAgentServer(grpcServer, server.New([]string{root}, root))
	go func() {
		_ = grpcServer.Serve(lis)
	}()
	defer grpcServer.GracefulStop()

	client, err := guestclient.DialTCP(lis.Addr().String())
	if err != nil {
		t.Fatalf("DialTCP: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. WaitReady & GetSystemInfo
	info, err := client.WaitReady(ctx)
	if err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
	if info.GetProtocolVersion() != server.ProtocolVersion || info.GetOs() == "" {
		t.Errorf("unexpected system info: %+v", info)
	}

	// 2. Upload & Download round-trip
	targetFile := filepath.Join(root, "hello.txt")
	upResp, err := client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		return send(&guestv1.FileChunk{
			Path: targetFile,
			Mode: 0o644,
			Data: []byte("roundtrip-payload"),
			Eof:  true,
		})
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if upResp.GetFilesWritten() != 1 {
		t.Errorf("FilesWritten = %d, want 1", upResp.GetFilesWritten())
	}

	var downloaded bytes.Buffer
	if err := client.Download(ctx, targetFile, func(c *guestv1.FileChunk) error {
		downloaded.Write(c.GetData())
		return nil
	}); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if downloaded.String() != "roundtrip-payload" {
		t.Errorf("downloaded = %q, want roundtrip-payload", downloaded.String())
	}

	// 3. Execute streaming stdout/stderr
	var stdout, stderr bytes.Buffer
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "exec-1",
		Executable:  "sh",
		Args:        []string{"-c", "cat hello.txt; echo err-line >&2"},
		WorkingDir:  root,
		Stdout:      &stdout,
		Stderr:      &stderr,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.ExitCode != 0 || res.PID <= 0 {
		t.Errorf("unexpected exec result: %+v", res)
	}
	if !strings.Contains(stdout.String(), "roundtrip-payload") || !strings.Contains(stderr.String(), "err-line") {
		t.Errorf("unexpected streams stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}
