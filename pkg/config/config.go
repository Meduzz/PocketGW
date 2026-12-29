package config

// DefaultChatMaxBodyMB is the chat/completions body cap when unset.
const DefaultChatMaxBodyMB = 16

type (
	Config struct {
		Port      int         `yaml:"port"`
		Chat      Chat        `yaml:"chat"`
		Providers []*Provider `yaml:"providers"`
		Secrets   []string    `yaml:"secrets"` // gateway secrets; literal or env:VAR
	}

	Chat struct {
		MaxBodyMB int `yaml:"max_body_mb"` // request body cap for /v1/chat/completions
	}

	Provider struct {
		Slug     string `yaml:"slug"`     // provider1
		URL      string `yaml:"url"`      // http(s)://a.b.c/v1
		Secret   string `yaml:"secret"`   // literal or env:MY_SECRET
		Fallback string `yaml:"fallback"` // like URL
	}
)
