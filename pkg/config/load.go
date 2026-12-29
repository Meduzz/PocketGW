package config

import (
	"fmt"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// envPrefix triggers secret resolution from the environment: "env:VAR".
const envPrefix = "env:"

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	// Pre-seed defaults; yaml leaves absent keys untouched.
	cfg := &Config{Chat: Chat{MaxBodyMB: DefaultChatMaxBodyMB}}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("config %q: invalid port %d", path, cfg.Port)
	}

	if cfg.Chat.MaxBodyMB <= 0 {
		return nil, fmt.Errorf("config %q: chat.max_body_mb must be > 0, got %d", path, cfg.Chat.MaxBodyMB)
	}

	if len(cfg.Secrets) == 0 {
		return nil, fmt.Errorf("config %q: at least one gateway secret is required", path)
	}
	for i, s := range cfg.Secrets {
		if s == "" {
			return nil, fmt.Errorf("config %q: secrets[%d] is empty", path, i)
		}
		cfg.Secrets[i], err = expandSecret(path, fmt.Sprintf("secrets[%d]", i), s)
		if err != nil {
			return nil, err
		}
	}

	for i, p := range cfg.Providers {
		if p == nil {
			continue
		}
		field := fmt.Sprintf("providers[%d]", i)
		if p.Slug != "" {
			field = fmt.Sprintf("providers[%d] (%s)", i, p.Slug)
		}
		p.Secret, err = expandSecret(path, field, p.Secret)
		if err != nil {
			return nil, err
		}
	}

	return cfg, nil
}

// expandSecret resolves "env:VAR" to the value of environment variable VAR.
// Other values are returned unchanged.
func expandSecret(path, field, val string) (string, error) {
	if !strings.HasPrefix(val, envPrefix) {
		return val, nil
	}
	name := strings.TrimSpace(strings.TrimPrefix(val, envPrefix))
	if name == "" {
		return "", fmt.Errorf("config %q: %s: %q prefix with no variable name", path, field, envPrefix)
	}
	secret := strings.TrimSpace(os.Getenv(name))
	if secret == "" {
		return "", fmt.Errorf("config %q: %s: env var %s is unset or empty", path, field, name)
	}
	return secret, nil
}
