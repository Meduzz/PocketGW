package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		t.Setenv("X", "sekret")
		cfg, err := Load(write(t, "port: 7070\nproviders:\n  - slug: local\n    url: http://x/v1\n    secret: env:X\nsecrets:\n  - s\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Port != 7070 || len(cfg.Providers) != 1 || cfg.Providers[0].Slug != "local" {
			t.Fatalf("unexpected config: %+v", cfg)
		}
		if cfg.Providers[0].Secret != "sekret" {
			t.Fatalf("provider secret %q, want resolved from env", cfg.Providers[0].Secret)
		}
	})

	t.Run("chat body default and override", func(t *testing.T) {
		cfg, err := Load(write(t, "port: 7070\nsecrets:\n  - s\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Chat.MaxBodyMB != DefaultChatMaxBodyMB {
			t.Fatalf("default max_body_mb %d, want %d", cfg.Chat.MaxBodyMB, DefaultChatMaxBodyMB)
		}
		cfg, err = Load(write(t, "port: 7070\nsecrets:\n  - s\nchat:\n  max_body_mb: 42\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Chat.MaxBodyMB != 42 {
			t.Fatalf("max_body_mb %d, want 42", cfg.Chat.MaxBodyMB)
		}
	})

	t.Run("missing file fails", func(t *testing.T) {
		if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("bad yaml fails", func(t *testing.T) {
		if _, err := Load(write(t, "port: [oops\n")); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("invalid port fails", func(t *testing.T) {
		for _, body := range []string{"port: 0\nsecrets:\n  - s\n", "port: 99999\nsecrets:\n  - s\n", "\n"} {
			if _, err := Load(write(t, body)); err == nil {
				t.Fatalf("expected error for %q", body)
			}
		}
	})

	t.Run("invalid max_body_mb fails", func(t *testing.T) {
		for _, body := range []string{
			"port: 7070\nsecrets:\n  - s\nchat:\n  max_body_mb: 0\n",
			"port: 7070\nsecrets:\n  - s\nchat:\n  max_body_mb: -3\n",
		} {
			if _, err := Load(write(t, body)); err == nil {
				t.Fatalf("expected error for %q", body)
			}
		}
	})

	t.Run("missing or empty secrets fail", func(t *testing.T) {
		for _, body := range []string{
			"port: 7070\n",
			"port: 7070\nsecrets: []\n",
			"port: 7070\nsecrets:\n  - \"\"\n",
		} {
			if _, err := Load(write(t, body)); err == nil {
				t.Fatalf("expected error for %q", body)
			}
		}
	})
}

func TestEnvSecrets(t *testing.T) {
	t.Run("gateway secret resolves from env", func(t *testing.T) {
		t.Setenv("GW_KEY", "  spaced-key  ")
		cfg, err := Load(write(t, "port: 7070\nsecrets:\n  - env:GW_KEY\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Secrets[0] != "spaced-key" {
			t.Fatalf("gateway secret %q, want trimmed env value", cfg.Secrets[0])
		}
	})

	t.Run("literal secrets pass through", func(t *testing.T) {
		cfg, err := Load(write(t, "port: 7070\nproviders:\n  - slug: p\n    url: http://x/v1\n    secret: tok:with:colons\nsecrets:\n  - s\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Providers[0].Secret != "tok:with:colons" {
			t.Fatalf("provider secret %q, want unchanged", cfg.Providers[0].Secret)
		}
		if cfg.Secrets[0] != "s" {
			t.Fatalf("gateway secret %q, want unchanged", cfg.Secrets[0])
		}
	})

	t.Run("missing env var fails naming slug and var", func(t *testing.T) {
		_, err := Load(write(t, "port: 7070\nproviders:\n  - slug: local\n    url: http://x/v1\n    secret: env:NOPE_KEY\nsecrets:\n  - s\n"))
		if err == nil {
			t.Fatal("expected error")
		}
		for _, want := range []string{"local", "NOPE_KEY"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err, want)
			}
		}
	})

	t.Run("empty env var fails", func(t *testing.T) {
		t.Setenv("EMPTY_KEY", "   ")
		_, err := Load(write(t, "port: 7070\nsecrets:\n  - env:EMPTY_KEY\n"))
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("bare env: prefix fails", func(t *testing.T) {
		for _, body := range []string{
			"port: 7070\nsecrets:\n  - env:\n",
			"port: 7070\nsecrets:\n  - s\nproviders:\n  - slug: p\n    url: http://x/v1\n    secret: env:  \n",
		} {
			if _, err := Load(write(t, body)); err == nil {
				t.Fatalf("expected error for %q", body)
			}
		}
	})
}
