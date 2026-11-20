package main

import (
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mdlayher/vsock"
	"google.golang.org/grpc"

	"github.com/LucasAVAsco/actqemu/guest-agent/internal/server"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

func main() {
	var (
		vsockPort    = flag.Uint("vsock-port", 50051, "AF_VSOCK port to listen on")
		tcpAddr      = flag.String("tcp-addr", "", "Optional TCP listen address instead of vsock (e.g. 127.0.0.1:50051)")
		allowedRoots = flag.String("allowed-roots", "/home/runner,/tmp/actqemu", "Comma-separated list of allowed filesystem roots")
		defaultRoot  = flag.String("default-root", "/home/runner/work", "Default root for relative paths")
	)
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var (
		lis net.Listener
		err error
	)
	if *tcpAddr != "" {
		lis, err = net.Listen("tcp", *tcpAddr)
		if err != nil {
			logger.Error("failed to listen on tcp", "addr", *tcpAddr, "error", err)
			os.Exit(1)
		}
		logger.Info("guest agent listening on tcp", "addr", lis.Addr().String())
	} else {
		lis, err = vsock.Listen(uint32(*vsockPort), nil)
		if err != nil {
			logger.Error("failed to listen on vsock", "port", *vsockPort, "error", err)
			os.Exit(1)
		}
		logger.Info("guest agent listening on vsock", "port", *vsockPort)
	}

	roots := strings.Split(*allowedRoots, ",")
	grpcServer := grpc.NewServer()
	guestv1.RegisterGuestAgentServer(grpcServer, server.New(roots, *defaultRoot))

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		logger.Info("shutting down guest agent", "signal", sig.String())
		grpcServer.GracefulStop()
	}()

	if err := grpcServer.Serve(lis); err != nil {
		logger.Error("gRPC server exited with error", "error", err)
		os.Exit(1)
	}
}
