package config

import "testing"

func TestParseMemoryMB(t *testing.T) {
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"2048", 2048, false},
		{"2G", 2048, false},
		{"4gb", 4096, false},
		{"512M", 512, false},
		{"1024MB", 1024, false},
		{"", 0, true},
		{"-1G", 0, true},
		{"0", 0, true},
		{"abc", 0, true},
	}

	for _, tc := range cases {
		got, err := ParseMemoryMB(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseMemoryMB(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseMemoryMB(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
