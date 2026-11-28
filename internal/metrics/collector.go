package metrics

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// Sampler abstracts fetching an instantaneous resource usage snapshot from the guest VM.
type Sampler interface {
	GetResourceUsage(ctx context.Context) (*guestv1.ResourceUsageResponse, error)
}

// RangeBytes tracks min/avg/max byte usage against a VM total capacity.
type RangeBytes struct {
	Total   uint64
	Min     uint64
	Max     uint64
	Sum     float64
	Samples int
}

func (r *RangeBytes) Record(used, total uint64) {
	if total > 0 {
		r.Total = total
	}
	if r.Samples == 0 || used < r.Min {
		r.Min = used
	}
	if used > r.Max {
		r.Max = used
	}
	r.Sum += float64(used)
	r.Samples++
}

func (r RangeBytes) Avg() uint64 {
	if r.Samples == 0 {
		return 0
	}
	return uint64(r.Sum / float64(r.Samples))
}

func (r RangeBytes) Pct(val uint64) float64 {
	if r.Total == 0 {
		return 0
	}
	return (float64(val) / float64(r.Total)) * 100.0
}

// RangePct tracks min/avg/max percentage usage (0..100%).
type RangePct struct {
	Min     float64
	Max     float64
	Sum     float64
	Samples int
}

func (r *RangePct) Record(pct float64) {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	if r.Samples == 0 || pct < r.Min {
		r.Min = pct
	}
	if pct > r.Max {
		r.Max = pct
	}
	r.Sum += pct
	r.Samples++
}

func (r RangePct) Avg() float64 {
	if r.Samples == 0 {
		return 0
	}
	return r.Sum / float64(r.Samples)
}

// Summary holds aggregated VM resource usage for a job or a single step.
type Summary struct {
	Memory          RangeBytes
	Swap            RangeBytes
	Disk            RangeBytes
	DiskBeforeBytes uint64
	DiskAfterBytes  uint64
	CPUAll          RangePct
	CPUBeforePct    float64
	HasCPUBefore    bool
	PerCPU          map[uint32]*RangePct
	PerCPUBeforePct map[uint32]float64
}

func newSummary() *Summary {
	return &Summary{
		PerCPU:          make(map[uint32]*RangePct),
		PerCPUBeforePct: make(map[uint32]float64),
	}
}

func (s *Summary) clone() *Summary {
	if s == nil {
		return nil
	}
	cp := *s
	cp.PerCPU = make(map[uint32]*RangePct, len(s.PerCPU))
	for k, v := range s.PerCPU {
		vc := *v
		cp.PerCPU[k] = &vc
	}
	cp.PerCPUBeforePct = make(map[uint32]float64, len(s.PerCPUBeforePct))
	for k, v := range s.PerCPUBeforePct {
		cp.PerCPUBeforePct[k] = v
	}
	return &cp
}

func (s *Summary) recordSnapshot(snap *guestv1.ResourceUsageResponse, prev *guestv1.ResourceUsageResponse) {
	if snap == nil {
		return
	}
	s.Memory.Record(snap.GetMemUsedBytes(), snap.GetMemTotalBytes())
	s.Swap.Record(snap.GetSwapUsedBytes(), snap.GetSwapTotalBytes())
	s.Disk.Record(snap.GetDiskUsedBytes(), snap.GetDiskTotalBytes())
	s.DiskAfterBytes = snap.GetDiskUsedBytes()

	if prev != nil {
		if pct, ok := cpuDeltaPct(prev.GetCpuTotalTicks(), prev.GetCpuIdleTicks(), snap.GetCpuTotalTicks(), snap.GetCpuIdleTicks()); ok {
			s.CPUAll.Record(pct)
		}
		prevCores := make(map[uint32]*guestv1.CoreTicks, len(prev.GetPerCpu()))
		for _, c := range prev.GetPerCpu() {
			prevCores[c.GetCoreId()] = c
		}
		for _, c := range snap.GetPerCpu() {
			if pc, ok := prevCores[c.GetCoreId()]; ok {
				if pct, valid := cpuDeltaPct(pc.GetTotalTicks(), pc.GetIdleTicks(), c.GetTotalTicks(), c.GetIdleTicks()); valid {
					r, exists := s.PerCPU[c.GetCoreId()]
					if !exists {
						r = &RangePct{}
						s.PerCPU[c.GetCoreId()] = r
					}
					r.Record(pct)
				}
			}
		}
	}
}

func cpuDeltaPct(prevTotal, prevIdle, curTotal, curIdle uint64) (float64, bool) {
	if curTotal <= prevTotal {
		return 0, false
	}
	dTotal := curTotal - prevTotal
	var dIdle uint64
	if curIdle >= prevIdle {
		dIdle = curIdle - prevIdle
	}
	if dIdle > dTotal {
		dIdle = dTotal
	}
	busy := float64(dTotal-dIdle) / float64(dTotal) * 100.0
	return busy, true
}

// Collector samples VM resource usage periodically during job and step execution.
type Collector struct {
	sampler  Sampler
	interval time.Duration

	mu       sync.Mutex
	job      *Summary
	step     *Summary
	lastSnap *guestv1.ResourceUsageResponse
	stopCh   chan struct{}
	doneCh   chan struct{}
}

// NewCollector creates a Collector polling sampler at interval (default 500ms).
func NewCollector(sampler Sampler, interval time.Duration) *Collector {
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	return &Collector{
		sampler:  sampler,
		interval: interval,
		job:      newSummary(),
	}
}

// Start captures the pre-job baseline (DiskBefore and a short CPU baseline) and starts polling.
func (c *Collector) Start(ctx context.Context) {
	if c == nil || c.sampler == nil {
		return
	}

	s1 := c.takeSample(ctx)
	if s1 != nil {
		c.mu.Lock()
		c.job.DiskBeforeBytes = s1.GetDiskUsedBytes()
		c.job.DiskAfterBytes = s1.GetDiskUsedBytes()
		c.lastSnap = s1
		c.mu.Unlock()

		// Measure short pre-job CPU baseline (150ms).
		select {
		case <-ctx.Done():
		case <-time.After(150 * time.Millisecond):
		}
		if s2 := c.takeSample(ctx); s2 != nil {
			c.mu.Lock()
			if pct, ok := cpuDeltaPct(s1.GetCpuTotalTicks(), s1.GetCpuIdleTicks(), s2.GetCpuTotalTicks(), s2.GetCpuIdleTicks()); ok {
				c.job.CPUBeforePct = pct
				c.job.HasCPUBefore = true
			}
			prevCores := make(map[uint32]*guestv1.CoreTicks, len(s1.GetPerCpu()))
			for _, core := range s1.GetPerCpu() {
				prevCores[core.GetCoreId()] = core
			}
			for _, core := range s2.GetPerCpu() {
				if pc, ok := prevCores[core.GetCoreId()]; ok {
					if pct, valid := cpuDeltaPct(pc.GetTotalTicks(), pc.GetIdleTicks(), core.GetTotalTicks(), core.GetIdleTicks()); valid {
						c.job.PerCPUBeforePct[core.GetCoreId()] = pct
					}
				}
			}
			c.job.DiskBeforeBytes = s2.GetDiskUsedBytes()
			c.job.DiskAfterBytes = s2.GetDiskUsedBytes()
			c.lastSnap = s2
			c.mu.Unlock()
		}
	}

	c.stopCh = make(chan struct{})
	c.doneCh = make(chan struct{})

	go func() {
		defer close(c.doneCh)
		ticker := time.NewTicker(c.interval)
		defer ticker.Stop()
		for {
			select {
			case <-c.stopCh:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.pollOnce(ctx)
			}
		}
	}()
}

// BeginStep starts tracking metrics for a new step.
func (c *Collector) BeginStep(ctx context.Context) {
	if c == nil || c.sampler == nil {
		return
	}
	snap := c.takeSample(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()

	st := newSummary()
	if snap != nil {
		st.DiskBeforeBytes = snap.GetDiskUsedBytes()
		st.DiskAfterBytes = snap.GetDiskUsedBytes()
		if c.lastSnap != nil {
			if pct, ok := cpuDeltaPct(c.lastSnap.GetCpuTotalTicks(), c.lastSnap.GetCpuIdleTicks(), snap.GetCpuTotalTicks(), snap.GetCpuIdleTicks()); ok {
				st.CPUBeforePct = pct
				st.HasCPUBefore = true
			}
		}
		st.recordSnapshot(snap, nil)
		c.job.recordSnapshot(snap, c.lastSnap)
		c.lastSnap = snap
	}
	c.step = st
}

// EndStep finishes tracking the current step and returns its Summary.
func (c *Collector) EndStep(ctx context.Context) *Summary {
	if c == nil || c.sampler == nil {
		return nil
	}
	snap := c.takeSample(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()

	if snap != nil {
		c.job.recordSnapshot(snap, c.lastSnap)
		if c.step != nil {
			c.step.recordSnapshot(snap, c.lastSnap)
		}
		c.lastSnap = snap
	}
	out := c.step.clone()
	c.step = nil
	return out
}

// Stop halts background polling, takes a final sample, and returns the job Summary.
func (c *Collector) Stop(ctx context.Context) *Summary {
	if c == nil || c.sampler == nil {
		return nil
	}
	if c.stopCh != nil {
		close(c.stopCh)
		<-c.doneCh
		c.stopCh = nil
	}
	snap := c.takeSample(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if snap != nil {
		c.job.recordSnapshot(snap, c.lastSnap)
		c.lastSnap = snap
	}
	if c.job.Memory.Samples == 0 && c.job.Disk.Samples == 0 {
		return nil
	}
	return c.job.clone()
}

func (c *Collector) pollOnce(ctx context.Context) {
	snap := c.takeSample(ctx)
	if snap == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.job.recordSnapshot(snap, c.lastSnap)
	if c.step != nil {
		c.step.recordSnapshot(snap, c.lastSnap)
	}
	c.lastSnap = snap
}

func (c *Collector) takeSample(ctx context.Context) *guestv1.ResourceUsageResponse {
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	snap, err := c.sampler.GetResourceUsage(callCtx)
	if err != nil {
		return nil
	}
	return snap
}

type metricCell struct {
	valPart   string
	pctStr    string
	hasParens bool
}

type metricRow struct {
	label     string
	raw       string
	cells     [3]metricCell
	totalPart string
	extraCol  string
}

// FormatSummary writes a readable multi-line VM resource usage block with indent.
// Metric rows (Memory, Swap, Disk, CPU) are aligned by their percentages, brackets,
// and '|' separator columns, while PerCPU is intentionally left unaligned.
func FormatSummary(w io.Writer, indent string, s *Summary) {
	if w == nil || s == nil {
		return
	}

	var rows []metricRow

	if s.Memory.Samples > 0 {
		rows = append(rows, metricRow{
			label: "Memory:",
			cells: [3]metricCell{
				{valPart: "min " + FormatBytes(s.Memory.Min), pctStr: fmt.Sprintf("%.1f%%", s.Memory.Pct(s.Memory.Min)), hasParens: true},
				{valPart: "avg " + FormatBytes(s.Memory.Avg()), pctStr: fmt.Sprintf("%.1f%%", s.Memory.Pct(s.Memory.Avg())), hasParens: true},
				{valPart: "max " + FormatBytes(s.Memory.Max), pctStr: fmt.Sprintf("%.1f%%", s.Memory.Pct(s.Memory.Max)), hasParens: true},
			},
			totalPart: fmt.Sprintf("[total %s]", FormatBytes(s.Memory.Total)),
		})
	}

	if s.Swap.Samples > 0 {
		if s.Swap.Total == 0 {
			rows = append(rows, metricRow{
				label: "Swap:",
				raw:   "disabled (0 B)",
			})
		} else {
			rows = append(rows, metricRow{
				label: "Swap:",
				cells: [3]metricCell{
					{valPart: "min " + FormatBytes(s.Swap.Min), pctStr: fmt.Sprintf("%.1f%%", s.Swap.Pct(s.Swap.Min)), hasParens: true},
					{valPart: "avg " + FormatBytes(s.Swap.Avg()), pctStr: fmt.Sprintf("%.1f%%", s.Swap.Pct(s.Swap.Avg())), hasParens: true},
					{valPart: "max " + FormatBytes(s.Swap.Max), pctStr: fmt.Sprintf("%.1f%%", s.Swap.Pct(s.Swap.Max)), hasParens: true},
				},
				totalPart: fmt.Sprintf("[total %s]", FormatBytes(s.Swap.Total)),
			})
		}
	}

	if s.Disk.Samples > 0 {
		delta := int64(s.DiskAfterBytes) - int64(s.DiskBeforeBytes)
		deltaSign := "+"
		absDelta := uint64(delta)
		if delta < 0 {
			deltaSign = "-"
			absDelta = uint64(-delta)
		}
		rows = append(rows, metricRow{
			label: "Disk:",
			cells: [3]metricCell{
				{valPart: "min " + FormatBytes(s.Disk.Min), pctStr: fmt.Sprintf("%.1f%%", s.Disk.Pct(s.Disk.Min)), hasParens: true},
				{valPart: "avg " + FormatBytes(s.Disk.Avg()), pctStr: fmt.Sprintf("%.1f%%", s.Disk.Pct(s.Disk.Avg())), hasParens: true},
				{valPart: "max " + FormatBytes(s.Disk.Max), pctStr: fmt.Sprintf("%.1f%%", s.Disk.Pct(s.Disk.Max)), hasParens: true},
			},
			totalPart: fmt.Sprintf("[total %s]", FormatBytes(s.Disk.Total)),
			extraCol: fmt.Sprintf("before %s -> after %s (%s%s)",
				FormatBytes(s.DiskBeforeBytes),
				FormatBytes(s.DiskAfterBytes),
				deltaSign, FormatBytes(absDelta),
			),
		})
	}

	if s.CPUAll.Samples > 0 || s.HasCPUBefore {
		beforeStr := "n/a"
		if s.HasCPUBefore {
			beforeStr = fmt.Sprintf("%.1f%%", s.CPUBeforePct)
		}
		vcpuCount := len(s.PerCPU)
		totalLabel := "100% VM"
		if vcpuCount > 0 {
			totalLabel = fmt.Sprintf("%d vCPUs = 100%%", vcpuCount)
		}
		rows = append(rows, metricRow{
			label: "CPU:",
			cells: [3]metricCell{
				{valPart: "min", pctStr: fmt.Sprintf("%.1f%%", s.CPUAll.Min)},
				{valPart: "avg", pctStr: fmt.Sprintf("%.1f%%", s.CPUAll.Avg())},
				{valPart: "max", pctStr: fmt.Sprintf("%.1f%%", s.CPUAll.Max)},
			},
			totalPart: fmt.Sprintf("[%s]", totalLabel),
			extraCol:  fmt.Sprintf("before %s", beforeStr),
		})
	}

	// Compute per-column value and percentage widths across all structured rows.
	var valWidth, pctWidth [3]int
	var anyParens [3]bool
	for _, r := range rows {
		if r.raw != "" {
			continue
		}
		for j := 0; j < 3; j++ {
			c := r.cells[j]
			if len(c.valPart) > valWidth[j] {
				valWidth[j] = len(c.valPart)
			}
			if len(c.pctStr) > pctWidth[j] {
				pctWidth[j] = len(c.pctStr)
			}
			if c.hasParens {
				anyParens[j] = true
			}
		}
	}

	// Render the 3 aligned stat columns plus optional 4th column, and compute col 2 width for '|'.
	renderedCols := make([][]string, len(rows))
	var colWidths [3]int
	for i, r := range rows {
		if r.raw != "" {
			continue
		}
		cols := make([]string, 3, 4)
		for j := 0; j < 3; j++ {
			c := r.cells[j]
			switch {
			case c.hasParens:
				cols[j] = fmt.Sprintf("%-*s (%*s)", valWidth[j], c.valPart, pctWidth[j], c.pctStr)
			case anyParens[j]:
				cols[j] = fmt.Sprintf("%-*s  %*s ", valWidth[j], c.valPart, pctWidth[j], c.pctStr)
			default:
				cols[j] = fmt.Sprintf("%-*s %*s", valWidth[j], c.valPart, pctWidth[j], c.pctStr)
			}
		}
		if r.totalPart != "" {
			cols[2] = cols[2] + " " + r.totalPart
		}
		if r.extraCol != "" {
			cols = append(cols, r.extraCol)
		}
		for j := 0; j < 3; j++ {
			if len(cols[j]) > colWidths[j] {
				colWidths[j] = len(cols[j])
			}
		}
		renderedCols[i] = cols
	}

	for i, r := range rows {
		if r.raw != "" {
			fmt.Fprintf(w, "%s%-7s %s\n", indent, r.label, r.raw)
			continue
		}
		cols := renderedCols[i]
		var b strings.Builder
		for j, col := range cols {
			if j > 0 {
				b.WriteString(" | ")
			}
			if j < len(cols)-1 {
				fmt.Fprintf(&b, "%-*s", colWidths[j], col)
			} else {
				b.WriteString(col)
			}
		}
		fmt.Fprintf(w, "%s%-7s %s\n", indent, r.label, b.String())
	}

	if (s.CPUAll.Samples > 0 || s.HasCPUBefore) && len(s.PerCPU) > 0 {
		ids := make([]uint32, 0, len(s.PerCPU))
		for id := range s.PerCPU {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			r := s.PerCPU[id]
			parts = append(parts, fmt.Sprintf("vCPU%d %.1f/%.1f/%.1f%%", id, r.Min, r.Avg(), r.Max))
		}
		fmt.Fprintf(w, "%s%-7s %s (min/avg/max)\n", indent, "PerCPU:", strings.Join(parts, " | "))
	}
}

// FormatBytes formats a byte count into human-readable IEC units (B, KiB, MiB, GiB).
func FormatBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
