package config

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
)

const (
	prepareMinCPUs     = 2
	prepareMaxCPUs     = 16
	prepareMinMemoryMB = 2048  // 2G
	prepareMaxMemoryMB = 16384 // 16G
	prepareMinSwapMB   = 2048  // 2G
	prepareMaxSwapMB   = 4096  // 4G
	prepareRoundMB     = 256
)

// HostResources captures detected host capacity relevant to sizing temporary prepare VMs.
type HostResources struct {
	CPUs              int
	AvailableMemoryMB int
}

// PrepareResources holds the resolved vCPU, memory, and swap allocations for `actqemu image prepare`.
type PrepareResources struct {
	CPUs     int
	MemoryMB int
	SwapSize string
}

// DetectHostResources reads logical CPU count and available host memory from /proc/meminfo.
func DetectHostResources() (HostResources, error) {
	res := HostResources{
		CPUs: runtime.NumCPU(),
	}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return res, fmt.Errorf("reading /proc/meminfo: %w", err)
	}
	defer f.Close()

	memMB, err := ParseMemInfoAvailableMB(f)
	if err != nil {
		return res, err
	}
	res.AvailableMemoryMB = memMB
	return res, nil
}

// ParseMemInfoAvailableMB parses Linux /proc/meminfo output and returns available memory in MB,
// preferring MemAvailable and falling back to MemTotal.
func ParseMemInfoAvailableMB(r io.Reader) (int, error) {
	var availKB, totalKB int64
	var hasAvail, hasTotal bool

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemAvailable:":
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil && v >= 0 {
				availKB = v
				hasAvail = true
			}
		case "MemTotal:":
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil && v >= 0 {
				totalKB = v
				hasTotal = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("scanning meminfo: %w", err)
	}
	if hasAvail {
		return int(availKB / 1024), nil
	}
	if hasTotal {
		return int(totalKB / 1024), nil
	}
	return 0, fmt.Errorf("neither MemAvailable nor MemTotal found in meminfo")
}

// DefaultPrepareResources computes host-scaled VM resources for `actqemu image prepare`:
//   - CPUs: 50% of host logical CPUs, clamped to [2, 16]
//   - Memory: 50% of available host RAM, clamped to [2G, 16G], rounded down to 256M
//   - Swap: 25% of available host RAM, clamped to [2G, 4G], rounded down to 256M
func DefaultPrepareResources(host HostResources) PrepareResources {
	cpus := clampInt(host.CPUs/2, prepareMinCPUs, prepareMaxCPUs)

	memMB := roundDownMB(clampInt(host.AvailableMemoryMB/2, prepareMinMemoryMB, prepareMaxMemoryMB), prepareRoundMB)
	if memMB < prepareMinMemoryMB {
		memMB = prepareMinMemoryMB
	}

	swapMB := roundDownMB(clampInt(host.AvailableMemoryMB/4, prepareMinSwapMB, prepareMaxSwapMB), prepareRoundMB)
	if swapMB < prepareMinSwapMB {
		swapMB = prepareMinSwapMB
	}

	return PrepareResources{
		CPUs:     cpus,
		MemoryMB: memMB,
		SwapSize: formatSizeMB(swapMB),
	}
}

// DetectPrepareResources detects host resources and computes default prepare VM allocations,
// safely falling back to minimums if /proc/meminfo is unavailable.
func DetectPrepareResources() PrepareResources {
	host, _ := DetectHostResources()
	return DefaultPrepareResources(host)
}

func clampInt(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func roundDownMB(v, step int) int {
	if step <= 0 {
		return v
	}
	return (v / step) * step
}

func formatSizeMB(mb int) string {
	if mb <= 0 {
		return "0"
	}
	if mb%1024 == 0 {
		return fmt.Sprintf("%dG", mb/1024)
	}
	return fmt.Sprintf("%dM", mb)
}
