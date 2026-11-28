package metrics

import (
	"strings"
	"testing"
)

func TestParseMemInfo(t *testing.T) {
	raw := `MemTotal:        4194304 kB
MemFree:         1000000 kB
MemAvailable:    2097152 kB
SwapTotal:       2097152 kB
SwapFree:        1048576 kB
`
	mt, mu, st, su := ParseMemInfo(strings.NewReader(raw))
	if mt != 4*1024*1024*1024 || mu != 2*1024*1024*1024 {
		t.Errorf("mem = (%d, %d), want (4GiB, 2GiB)", mt, mu)
	}
	if st != 2*1024*1024*1024 || su != 1*1024*1024*1024 {
		t.Errorf("swap = (%d, %d), want (2GiB, 1GiB)", st, su)
	}
}

func TestParseProcStat(t *testing.T) {
	raw := `cpu  100 0 50 850 0 0 0 0 0 0
cpu0 60 0 20 420 0 0 0 0 0 0
cpu1 40 0 30 430 0 0 0 0 0 0
intr 12345
`
	total, idle, cores := ParseProcStat(strings.NewReader(raw))
	if total != 1000 || idle != 850 {
		t.Errorf("agg = (%d, %d), want (1000, 850)", total, idle)
	}
	if len(cores) != 2 || cores[0].CoreId != 0 || cores[0].TotalTicks != 500 || cores[1].CoreId != 1 || cores[1].IdleTicks != 430 {
		t.Errorf("unexpected per-cpu: %+v", cores)
	}
}
