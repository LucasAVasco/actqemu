package metrics

import (
	"bytes"
	"context"
	"regexp"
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

func TestFormatSummaryAlignment(t *testing.T) {
	const mib = 1024 * 1024
	const gib = 1024 * mib

	s := &Summary{
		Memory:          RangeBytes{Total: 4 * gib, Min: 1 * gib, Max: 2 * gib, Sum: 3 * gib, Samples: 2},
		Swap:            RangeBytes{Total: 2 * gib, Min: 0, Max: 512 * mib, Sum: 512 * mib, Samples: 2},
		Disk:            RangeBytes{Total: 20 * gib, Min: 5 * gib, Max: 7 * gib, Sum: 12 * gib, Samples: 2},
		DiskBeforeBytes: 5 * gib,
		DiskAfterBytes:  7 * gib,
		CPUAll:          RangePct{Min: 50.0, Max: 80.0, Sum: 130.0, Samples: 2},
		CPUBeforePct:    10.0,
		HasCPUBefore:    true,
		PerCPU: map[uint32]*RangePct{
			0: {Min: 50.0, Max: 80.0, Sum: 130.0, Samples: 2},
			1: {Min: 50.0, Max: 80.0, Sum: 130.0, Samples: 2},
		},
	}

	var buf bytes.Buffer
	FormatSummary(&buf, "         ", s)
	out := buf.String()
	t.Logf("Aligned summary:\n%s", out)

	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines, got %d:\n%s", len(lines), out)
	}

	pipePositions := func(line string) []int {
		var pos []int
		for i, ch := range line {
			if ch == '|' {
				pos = append(pos, i)
			}
		}
		return pos
	}

	// Verify no trailing spaces on any line.
	for i, line := range lines {
		if strings.HasSuffix(line, " ") {
			t.Errorf("line %d has trailing space: %q", i, line)
		}
	}

	// First 4 lines (Memory, Swap, Disk, CPU) must align on every '|', '[', and the 3 stat '%' signs.
	pctPositions := func(line string) []int {
		var pos []int
		for i, ch := range line {
			if ch == '%' {
				pos = append(pos, i)
			}
		}
		return pos
	}

	refPipes := pipePositions(lines[2]) // Disk has all 3 '|' separators
	if len(refPipes) != 3 {
		t.Fatalf("expected 3 '|' separators on Disk line, got %v in %q", refPipes, lines[2])
	}
	refBracket := strings.IndexByte(lines[0], '[')
	if refBracket < 0 {
		t.Fatalf("expected '[' on Memory line: %q", lines[0])
	}
	refPcts := pctPositions(lines[0])
	if len(refPcts) != 3 {
		t.Fatalf("expected 3 '%%' signs on Memory line, got %v in %q", refPcts, lines[0])
	}

	for _, idx := range []int{0, 1, 2, 3} {
		gotPipes := pipePositions(lines[idx])
		for k, p := range gotPipes {
			if p != refPipes[k] {
				t.Errorf("line %d pipe #%d at col %d, want col %d\nline: %q\ndisk: %q", idx, k, p, refPipes[k], lines[idx], lines[2])
			}
		}
		if b := strings.IndexByte(lines[idx], '['); b != refBracket {
			t.Errorf("line %d '[' at col %d, want col %d\nline: %q", idx, b, refBracket, lines[idx])
		}
		gotPcts := pctPositions(lines[idx])
		for k := 0; k < 3; k++ {
			if gotPcts[k] != refPcts[k] {
				t.Errorf("line %d '%%' #%d at col %d, want col %d\nline: %q\nmem:  %q", idx, k, gotPcts[k], refPcts[k], lines[idx], lines[0])
			}
		}
	}

	// PerCPU line should be present and unaligned (only 1 '|' between vCPU0 and vCPU1).
	if !strings.Contains(lines[4], "PerCPU: vCPU0 50.0/65.0/80.0% | vCPU1 50.0/65.0/80.0% (min/avg/max)") {
		t.Errorf("unexpected PerCPU line: %q", lines[4])
	}

	// Also verify disabled swap does not disrupt alignment of remaining rows.
	s.Swap.Total = 0
	buf.Reset()
	FormatSummary(&buf, "  ", s)
	disabledLines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if !strings.Contains(disabledLines[1], "Swap:   disabled (0 B)") {
		t.Errorf("expected disabled swap line, got %q", disabledLines[1])
	}
	memPipes := pipePositions(disabledLines[0])
	diskPipes := pipePositions(disabledLines[2])
	cpuPipes := pipePositions(disabledLines[3])
	if memPipes[0] != diskPipes[0] || diskPipes[0] != cpuPipes[0] ||
		memPipes[1] != diskPipes[1] || diskPipes[1] != cpuPipes[1] ||
		diskPipes[2] != cpuPipes[2] {
		t.Errorf("misaligned pipes with disabled swap:\n%s", buf.String())
	}
}

func TestFormatSummaryWithColorPreservesAlignment(t *testing.T) {
	const gib = 1024 * 1024 * 1024
	s := &Summary{
		Memory:          RangeBytes{Total: 4 * gib, Min: gib, Max: 3800 * 1024 * 1024, Sum: 4800 * 1024 * 1024, Samples: 2},
		Swap:            RangeBytes{Total: 2 * gib, Min: 0, Max: gib, Sum: gib, Samples: 2},
		Disk:            RangeBytes{Total: 20 * gib, Min: 5 * gib, Max: 14 * gib, Sum: 19 * gib, Samples: 2},
		DiskBeforeBytes: 5 * gib,
		DiskAfterBytes:  14 * gib,
		CPUAll:          RangePct{Min: 15.0, Max: 92.0, Sum: 107.0, Samples: 2},
		CPUBeforePct:    5.0,
		HasCPUBefore:    true,
		PerCPU: map[uint32]*RangePct{
			0: {Min: 15.0, Max: 92.0, Sum: 107.0, Samples: 2},
		},
	}

	var plain, colored bytes.Buffer
	FormatSummaryWithColor(&plain, "  ", s, false)
	FormatSummaryWithColor(&colored, "  ", s, true)

	if strings.Contains(plain.String(), "\033[") {
		t.Fatalf("expected no ANSI codes in plain output, got:\n%s", plain.String())
	}
	if !strings.Contains(colored.String(), "\033[") {
		t.Fatalf("expected ANSI codes in colored output, got:\n%s", colored.String())
	}

	ansiRe := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	stripped := ansiRe.ReplaceAllString(colored.String(), "")
	if stripped != plain.String() {
		t.Fatalf("stripped colored output differs from plain output:\n--- plain ---\n%s\n--- stripped ---\n%s", plain.String(), stripped)
	}
}
