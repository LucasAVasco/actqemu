package config

import (
	"strings"
	"testing"
)

func TestParseMemInfoAvailableMB(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantMB  int
		wantErr bool
	}{
		{
			name: "prefers MemAvailable over MemTotal",
			input: `MemTotal:       32768000 kB
MemFree:         4096000 kB
MemAvailable:   20971520 kB
`,
			wantMB: 20480,
		},
		{
			name: "falls back to MemTotal when MemAvailable missing",
			input: `MemTotal:        8388608 kB
MemFree:         2097152 kB
`,
			wantMB: 8192,
		},
		{
			name:    "errors when neither field present",
			input:   "SwapTotal: 4096 kB\n",
			wantErr: true,
		},
		{
			name:    "errors on empty input",
			input:   "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMemInfoAvailableMB(strings.NewReader(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %d", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.wantMB {
				t.Fatalf("got %d MB, want %d MB", got, tc.wantMB)
			}
		})
	}
}

func TestDefaultPrepareResources(t *testing.T) {
	tests := []struct {
		name string
		host HostResources
		want PrepareResources
	}{
		{
			name: "zero or unknown host falls back to minimums",
			host: HostResources{CPUs: 0, AvailableMemoryMB: 0},
			want: PrepareResources{CPUs: 2, MemoryMB: 2048, SwapSize: "2G"},
		},
		{
			name: "small host clamps to minimums",
			host: HostResources{CPUs: 2, AvailableMemoryMB: 3072},
			want: PrepareResources{CPUs: 2, MemoryMB: 2048, SwapSize: "2G"},
		},
		{
			name: "medium host scales proportionally",
			host: HostResources{CPUs: 8, AvailableMemoryMB: 12288},
			want: PrepareResources{CPUs: 4, MemoryMB: 6144, SwapSize: "3G"},
		},
		{
			name: "non-aligned memory rounds down to 256M",
			host: HostResources{CPUs: 6, AvailableMemoryMB: 10000},
			want: PrepareResources{CPUs: 3, MemoryMB: 4864, SwapSize: "2304M"},
		},
		{
			name: "large host caps swap at 4G while scaling memory",
			host: HostResources{CPUs: 16, AvailableMemoryMB: 24576},
			want: PrepareResources{CPUs: 8, MemoryMB: 12288, SwapSize: "4G"},
		},
		{
			name: "huge host applies all upper caps",
			host: HostResources{CPUs: 64, AvailableMemoryMB: 131072},
			want: PrepareResources{CPUs: 16, MemoryMB: 16384, SwapSize: "4G"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DefaultPrepareResources(tc.host)
			if got != tc.want {
				t.Fatalf("DefaultPrepareResources(%+v) = %+v, want %+v", tc.host, got, tc.want)
			}
		})
	}
}
