package metrics

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type fakeSampler struct {
	mu    sync.Mutex
	snaps []*guestv1.ResourceUsageResponse
	idx   int
}

func (f *fakeSampler) GetResourceUsage(_ context.Context) (*guestv1.ResourceUsageResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.snaps) == 0 {
		return nil, nil
	}
	s := f.snaps[f.idx]
	if f.idx+1 < len(f.snaps) {
		f.idx++
	}
	return s, nil
}

func TestCollectorAndFormatSummary(t *testing.T) {
	const gib = 1024 * 1024 * 1024
	sampler := &fakeSampler{
		snaps: []*guestv1.ResourceUsageResponse{
			// Pre-job baseline 1
			{
				MemTotalBytes:  4 * gib,
				MemUsedBytes:   1 * gib,
				SwapTotalBytes: 2 * gib,
				SwapUsedBytes:  0,
				DiskTotalBytes: 20 * gib,
				DiskUsedBytes:  5 * gib,
				CpuTotalTicks:  1000,
				CpuIdleTicks:   900,
				PerCpu: []*guestv1.CoreTicks{
					{CoreId: 0, TotalTicks: 500, IdleTicks: 450},
					{CoreId: 1, TotalTicks: 500, IdleTicks: 450},
				},
			},
			// Pre-job baseline 2 (10% CPU before job)
			{
				MemTotalBytes:  4 * gib,
				MemUsedBytes:   1 * gib,
				SwapTotalBytes: 2 * gib,
				SwapUsedBytes:  0,
				DiskTotalBytes: 20 * gib,
				DiskUsedBytes:  5 * gib,
				CpuTotalTicks:  1100,
				CpuIdleTicks:   990,
				PerCpu: []*guestv1.CoreTicks{
					{CoreId: 0, TotalTicks: 550, IdleTicks: 495},
					{CoreId: 1, TotalTicks: 550, IdleTicks: 495},
				},
			},
			// Step 1 start
			{
				MemTotalBytes:  4 * gib,
				MemUsedBytes:   2 * gib, // 50% of 4GiB VM
				SwapTotalBytes: 2 * gib,
				SwapUsedBytes:  512 * 1024 * 1024, // 25% of 2GiB swap
				DiskTotalBytes: 20 * gib,
				DiskUsedBytes:  6 * gib,
				CpuTotalTicks:  1200,
				CpuIdleTicks:   1040, // 50% busy
				PerCpu: []*guestv1.CoreTicks{
					{CoreId: 0, TotalTicks: 600, IdleTicks: 520},
					{CoreId: 1, TotalTicks: 600, IdleTicks: 520},
				},
			},
			// Step 1 end
			{
				MemTotalBytes:  4 * gib,
				MemUsedBytes:   2 * gib,
				SwapTotalBytes: 2 * gib,
				SwapUsedBytes:  512 * 1024 * 1024,
				DiskTotalBytes: 20 * gib,
				DiskUsedBytes:  7 * gib, // +2 GiB total disk delta
				CpuTotalTicks:  1300,
				CpuIdleTicks:   1060, // 80% busy
				PerCpu: []*guestv1.CoreTicks{
					{CoreId: 0, TotalTicks: 650, IdleTicks: 530},
					{CoreId: 1, TotalTicks: 650, IdleTicks: 530},
				},
			},
		},
	}

	c := NewCollector(sampler, 10*time.Second)
	ctx := context.Background()
	c.Start(ctx)
	c.BeginStep(ctx)
	stepSum := c.EndStep(ctx)
	jobSum := c.Stop(ctx)

	if jobSum == nil || stepSum == nil {
		t.Fatal("expected non-nil job and step summaries")
	}
	if jobSum.Memory.Max != 2*gib || jobSum.Memory.Pct(jobSum.Memory.Max) != 50.0 {
		t.Errorf("mem max = %d (%.1f%%), want 2GiB (50.0%%)", jobSum.Memory.Max, jobSum.Memory.Pct(jobSum.Memory.Max))
	}
	if jobSum.DiskBeforeBytes != 5*gib || jobSum.DiskAfterBytes != 7*gib {
		t.Errorf("disk before/after = (%d, %d), want (5GiB, 7GiB)", jobSum.DiskBeforeBytes, jobSum.DiskAfterBytes)
	}
	if !jobSum.HasCPUBefore || jobSum.CPUBeforePct < 9.9 || jobSum.CPUBeforePct > 10.1 {
		t.Errorf("CPUBeforePct = %.2f (has=%v), want ~10.0%%", jobSum.CPUBeforePct, jobSum.HasCPUBefore)
	}

	var buf bytes.Buffer
	FormatSummary(&buf, "  ", jobSum)
	out := buf.String()
	for _, want := range []string{
		"Memory:", "50.0%", "[total 4.00 GiB]",
		"Swap:", "[total 2.00 GiB]",
		"Disk:", "before 5.00 GiB -> after 7.00 GiB (+2.00 GiB)",
		"CPU:", "before 10.0%", "2 vCPUs = 100%",
		"PerCPU:", "vCPU0", "vCPU1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("formatted metrics missing %q;\ngot:\n%s", want, out)
		}
	}
}
