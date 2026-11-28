package config

import (
	"testing"
)

func TestParseSOPSPlaintext(t *testing.T) {
	t.Run("yaml with top-level and nested secrets", func(t *testing.T) {
		raw := []byte("API_KEY: top-secret\nPORT: 8443\nsecrets:\n  DB_PASS: hunter2\nsops:\n  version: 3.8.1\n")
		got, err := ParseSOPSPlaintext("secrets.enc.yaml", raw)
		if err != nil {
			t.Fatalf("ParseSOPSPlaintext: %v", err)
		}
		if got["API_KEY"] != "top-secret" || got["PORT"] != "8443" || got["DB_PASS"] != "hunter2" {
			t.Fatalf("unexpected parsed secrets: %+v", got)
		}
		if _, exists := got["sops"]; exists {
			t.Fatal("sops metadata key should be ignored")
		}
	})

	t.Run("json format", func(t *testing.T) {
		raw := []byte(`{"TOKEN": "tok-123", "SECRET_B": "val-b"}`)
		got, err := ParseSOPSPlaintext("secrets.enc.json", raw)
		if err != nil {
			t.Fatalf("ParseSOPSPlaintext json: %v", err)
		}
		if got["TOKEN"] != "tok-123" || got["SECRET_B"] != "val-b" {
			t.Fatalf("unexpected json secrets: %+v", got)
		}
	})

	t.Run("dotenv format", func(t *testing.T) {
		raw := []byte("# comment\nFOO=bar\nQUOTED=\"baz qux\"\n")
		got, err := ParseSOPSPlaintext("secrets.enc.env", raw)
		if err != nil {
			t.Fatalf("ParseSOPSPlaintext env: %v", err)
		}
		if got["FOO"] != "bar" || got["QUOTED"] != "baz qux" {
			t.Fatalf("unexpected env secrets: %+v", got)
		}
	})
}

func TestResolveSecretFlags(t *testing.T) {
	t.Setenv("FROM_ENV", "env-val")

	existing := map[string]string{
		"FROM_SOPS": "sops-val",
	}

	var prompted []string
	promptFn := func(key string) (string, error) {
		prompted = append(prompted, key)
		return "typed-" + key, nil
	}

	resolved, err := ResolveSecretFlags([]string{
		"INLINE=inline-val",
		"FROM_ENV",
		"FROM_SOPS",
		"PROMPT_ONE",
		"PROMPT_TWO",
	}, existing, promptFn)
	if err != nil {
		t.Fatalf("ResolveSecretFlags: %v", err)
	}

	want := map[string]string{
		"INLINE":     "inline-val",
		"FROM_ENV":   "env-val",
		"FROM_SOPS":  "sops-val",
		"PROMPT_ONE": "typed-PROMPT_ONE",
		"PROMPT_TWO": "typed-PROMPT_TWO",
	}
	for k, wv := range want {
		if resolved[k] != wv {
			t.Errorf("resolved[%q] = %q, want %q", k, resolved[k], wv)
		}
	}
	if len(prompted) != 2 || prompted[0] != "PROMPT_ONE" || prompted[1] != "PROMPT_TWO" {
		t.Errorf("prompted = %v, want [PROMPT_ONE PROMPT_TWO]", prompted)
	}
}
