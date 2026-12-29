package models

import (
	"fmt"
	"strings"
)

type (
	Model struct {
		Provider string // config.provider.slug
		Name     string // model id at the provider
		Created  int64  // unix seconds, from upstream
	}
)

func (m *Model) Out() string {
	return fmt.Sprintf("%s/%s", m.Provider, m.Name)
}

// Split splits "provider/name" into its parts; ok is false if malformed.
func Split(model string) (provider, name string, ok bool) {
	provider, name, ok = strings.Cut(model, "/")
	if !ok || provider == "" || name == "" {
		return "", "", false
	}
	return provider, name, true
}
