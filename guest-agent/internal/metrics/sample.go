package metrics

import (
	"bufio"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// Sample collects an instantaneous VM resource usage snapshot directly from Linux /proc and statfs.
func Sample(diskPath string) (*guestv1.ResourceUsageResponse, error) {
	if diskPath == "" {
		diskPath = "/"
	}
	resp := &guestv1.ResourceUsageResponse{
		TimestampUnixMs: time.Now().UnixMilli(),
	}

	if f, err := os.Open("/proc/meminfo"); err == nil {
		resp.MemTotalBytes, resp.MemUsedBytes, resp.SwapTotalBytes, resp.SwapUsedBytes = ParseMemInfo(f)
		_ = f.Close()
	}

	if f, err := os.Open("/proc/stat"); err == nil {
		resp.CpuTotalTicks, resp.CpuIdleTicks, resp.PerCpu = ParseProcStat(f)
		_ = f.Close()
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs(diskPath, &st); err == nil {
		bsize := uint64(st.Bsize)
		resp.DiskTotalBytes = st.Blocks * bsize
		if st.Blocks >= st.Bfree {
			resp.DiskUsedBytes = (st.Blocks - st.Bfree) * bsize
		}
	}

	return resp, nil
}

// ParseMemInfo parses /proc/meminfo and returns memTotal, memUsed, swapTotal, swapUsed in bytes.
func ParseMemInfo(r io.Reader) (memTotal, memUsed, swapTotal, swapUsed uint64) {
	var memAvailable, memFree, buffers, cached, swapFree uint64
	hasAvailable := false

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		valKB, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		valBytes := valKB * 1024
		switch fields[0] {
		case "MemTotal:":
			memTotal = valBytes
		case "MemAvailable:":
			memAvailable = valBytes
			hasAvailable = true
		case "MemFree:":
			memFree = valBytes
		case "Buffers:":
			buffers = valBytes
		case "Cached:":
			cached = valBytes
		case "SwapTotal:":
			swapTotal = valBytes
		case "SwapFree:":
			swapFree = valBytes
		}
	}

	if hasAvailable {
		if memTotal >= memAvailable {
			memUsed = memTotal - memAvailable
		}
	} else if memTotal >= memFree+buffers+cached {
		memUsed = memTotal - memFree - buffers - cached
	}
	if swapTotal >= swapFree {
		swapUsed = swapTotal - swapFree
	}
	return memTotal, memUsed, swapTotal, swapUsed
}

// ParseProcStat parses /proc/stat and returns aggregate and per-vCPU (total, idle) ticks.
func ParseProcStat(r io.Reader) (aggTotal, aggIdle uint64, perCPU []*guestv1.CoreTicks) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		var total, idle uint64
		for i := 1; i < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				continue
			}
			total += v
			// fields[4] = idle, fields[5] = iowait
			if i == 4 || i == 5 {
				idle += v
			}
		}

		if fields[0] == "cpu" {
			aggTotal = total
			aggIdle = idle
		} else {
			coreID, err := strconv.ParseUint(strings.TrimPrefix(fields[0], "cpu"), 10, 32)
			if err != nil {
				continue
			}
			perCPU = append(perCPU, &guestv1.CoreTicks{
				CoreId:     uint32(coreID),
				TotalTicks: total,
				IdleTicks:  idle,
			})
		}
	}
	return aggTotal, aggIdle, perCPU
}
