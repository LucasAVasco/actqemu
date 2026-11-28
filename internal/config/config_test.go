package config

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestDefaultConfig(t *testing.T) {
	cfg, err := Default()
	if err != nil {
		t.Fatalf("Default() failed: %v", err)
	}
	if cfg.CPUs <= 0 || cfg.MemoryMB <= 0 || cfg.EventName != "push" {
		t.Errorf("unexpected default config: %+v", cfg)
	}
	if cfg.ImageCacheDir == "" || cfg.VMStateDir == "" {
		t.Error("expected non-empty XDG cache/state dirs")
	}
}

func TestParseKeyValuePairs(t *testing.T) {
	t.Setenv("ACTQEMU_TEST_ENV_VAR", "from-env")

	got, err := ParseKeyValuePairs([]string{"A=1", "B=x=y", "ACTQEMU_TEST_ENV_VAR"})
	if err != nil {
		t.Fatalf("ParseKeyValuePairs failed: %v", err)
	}
	if got["A"] != "1" || got["B"] != "x=y" || got["ACTQEMU_TEST_ENV_VAR"] != "from-env" {
		t.Errorf("unexpected result: %+v", got)
	}

	if _, err := ParseKeyValuePairs([]string{"=noval"}); err == nil {
		t.Error("expected error for empty key")
	}
}

func TestLoadKeyValueFileAndEventPayload(t *testing.T) {
	tmp := t.TempDir()

	secretFile := filepath.Join(tmp, ".secrets")
	content := "# comment\n\nKEY1=val1\nKEY2=\"quoted value\"\nKEY3='single'\n"
	if err := os.WriteFile(secretFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets, err := LoadKeyValueFile(secretFile)
	if err != nil {
		t.Fatalf("LoadKeyValueFile failed: %v", err)
	}
	if secrets["KEY1"] != "val1" || secrets["KEY2"] != "quoted value" || secrets["KEY3"] != "single" {
		t.Errorf("unexpected secrets: %+v", secrets)
	}

	eventFile := filepath.Join(tmp, "event.json")
	if err := os.WriteFile(eventFile, []byte(`{"ref":"refs/heads/dev","number":7}`), 0o644); err != nil {
		t.Fatal(err)
	}
	payload, err := LoadEventPayload(eventFile)
	if err != nil {
		t.Fatalf("LoadEventPayload failed: %v", err)
	}
	if payload["ref"] != "refs/heads/dev" || payload["number"] != float64(7) {
		t.Errorf("unexpected payload: %+v", payload)
	}

	badEvent := filepath.Join(tmp, "bad.json")
	if err := os.WriteFile(badEvent, []byte(`{invalid`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadEventPayload(badEvent); err == nil {
		t.Error("expected error for invalid event JSON")
	}
}

func TestParseSizeMB(t *testing.T) {
	norm, mb, err := ParseSizeMB("30G", false)
	if err != nil || norm != "30G" || mb != 30720 {
		t.Fatalf("ParseSizeMB(30G) = (%q, %d, %v)", norm, mb, err)
	}
	norm, mb, err = ParseSizeMB("512MB", false)
	if err != nil || norm != "512M" || mb != 512 {
		t.Fatalf("ParseSizeMB(512MB) = (%q, %d, %v)", norm, mb, err)
	}
	norm, mb, err = ParseSizeMB("0", true)
	if err != nil || norm != "0" || mb != 0 {
		t.Fatalf("ParseSizeMB(0, true) = (%q, %d, %v)", norm, mb, err)
	}
	if _, _, err := ParseSizeMB("0", false); err == nil {
		t.Error("expected error when allowZero=false for 0")
	}
}
