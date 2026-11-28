package server

import (
	"context"
	"os"
	"runtime"
	"strings"

	guestexec "github.com/LucasAVAsco/actqemu/guest-agent/internal/exec"
	guestfs "github.com/LucasAVAsco/actqemu/guest-agent/internal/fs"
	guestmetrics "github.com/LucasAVAsco/actqemu/guest-agent/internal/metrics"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

const ProtocolVersion = "v1"

// AgentVersion is set at build time from the SemVer git tag via -ldflags.
var AgentVersion = "v0.0.0-dev"

// Server implements the GuestAgent gRPC service.
type Server struct {
	guestv1.UnimplementedGuestAgentServer
	executor *guestexec.Executor
	transfer *guestfs.Transfer
}

// New creates a new GuestAgent gRPC Server.
func New(allowedRoots []string, defaultRoot string) *Server {
	return &Server{
		executor: guestexec.NewExecutor(),
		transfer: guestfs.NewTransfer(allowedRoots, defaultRoot),
	}
}

func (s *Server) Execute(req *guestv1.ExecuteRequest, stream guestv1.GuestAgent_ExecuteServer) error {
	return s.executor.Execute(stream.Context(), req, stream.Send)
}

func (s *Server) Upload(stream guestv1.GuestAgent_UploadServer) error {
	resp, err := s.transfer.Upload(stream.Recv)
	if err != nil {
		return err
	}
	return stream.SendAndClose(resp)
}

func (s *Server) Download(req *guestv1.DownloadRequest, stream guestv1.GuestAgent_DownloadServer) error {
	return s.transfer.Download(req.GetPath(), stream.Send)
}

func (s *Server) Terminate(_ context.Context, req *guestv1.TerminateRequest) (*guestv1.TerminateResponse, error) {
	terminated, msg := s.executor.Terminate(req.GetExecutionId(), req.GetForce())
	return &guestv1.TerminateResponse{
		Terminated: terminated,
		Message:    msg,
	}, nil
}

func (s *Server) GetSystemInfo(_ context.Context, _ *guestv1.SystemInfoRequest) (*guestv1.SystemInfoResponse, error) {
	hostname, _ := os.Hostname()
	kernel := ""
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(data))
	}
	return &guestv1.SystemInfoResponse{
		Os:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Hostname:        hostname,
		KernelVersion:   kernel,
		AgentVersion:    AgentVersion,
		ProtocolVersion: ProtocolVersion,
	}, nil
}

func (s *Server) GetResourceUsage(_ context.Context, _ *guestv1.ResourceUsageRequest) (*guestv1.ResourceUsageResponse, error) {
	return guestmetrics.Sample("/")
}
