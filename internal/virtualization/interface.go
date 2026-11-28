package virtualization

import (
	"context"
	"time"
)

// VMStatus represents the lifecycle state of a virtual machine.
type VMStatus string

const (
	VMStatusCreated VMStatus = "created"
	VMStatusRunning VMStatus = "running"
	VMStatusStopped VMStatus = "stopped"
	VMStatusFailed  VMStatus = "failed"
)

// VMConfig defines the parameters needed to provision a new virtual machine.
type VMConfig struct {
	ID             string
	RunnerLabel    string
	CPUs           int
	MemoryMB       int
	DiskSize       string
	SwapSize       string
	Retain         bool
	GuestAgentPath string
	VsockPort      uint32
}

// VMInfo captures observable metadata about a virtual machine.
type VMInfo struct {
	ID         string    `json:"id"`
	Image      string    `json:"image"`
	Runner     string    `json:"runner"`
	DiskPath   string    `json:"disk_path"`
	SeedISO    string    `json:"seed_iso"`
	ConsoleLog string    `json:"console_log"`
	PID        int       `json:"pid"`
	VsockCID   uint32    `json:"vsock_cid"`
	VsockPort  uint32    `json:"vsock_port"`
	Status     VMStatus  `json:"status"`
	Retained   bool      `json:"retained"`
	CreatedAt  time.Time `json:"created_at"`
}

// VM represents an active or stopped virtual machine instance.
type VM interface {
	ID() string
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Cleanup() error
	Info() VMInfo
}

// Backend abstracts the underlying virtualization technology from the workflow runner.
type Backend interface {
	Preflight(ctx context.Context) error
	CreateVM(ctx context.Context, cfg VMConfig) (VM, error)
	ListVMs(ctx context.Context) ([]VMInfo, error)
	PruneVMs(ctx context.Context) (int, error)
}
