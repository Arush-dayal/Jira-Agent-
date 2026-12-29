// Package config reads the backend's config.yaml into memory. main calls GetConfig once at
// startup and hands each part to the code that needs it; nothing else reads the config.
package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

// Config mirrors config.yaml.
type Config struct {
	BaseBranch   string        `mapstructure:"base_branch"`   // branch the orchestrator clones, e.g. develop
	AllowedRepos RepoList      `mapstructure:"allowed_repos"` // repo URLs the TUI may ask for
	Models       []ModelConfig `mapstructure:"models"`
}

// ModelConfig is one entry under models. Only enabled entries are used.
type ModelConfig struct {
	ID              string            `mapstructure:"id"`       // label for logs, e.g. "gateway" or "ollama"
	Endpoint        string            `mapstructure:"endpoint"` // OpenAI-compatible base URL, e.g. http://host:11434/v1
	Model           string            `mapstructure:"model"`    // model name sent in the request
	Enabled         bool              `mapstructure:"enabled"`
	APIKeyEnv       string            `mapstructure:"api_key_env"`      // env var with the bearer token (default AGENTD_MODEL_KEY)
	Headers         map[string]string `mapstructure:"headers"`          // extra request headers
	ReasoningEffort string            `mapstructure:"reasoning_effort"` // low, medium or high; omitted when empty
	MaxTokens       int               `mapstructure:"max_tokens"`       // longest reply (default 2048)
}

const (
	defaultKeyEnv    = "AGENTD_MODEL_KEY"
	defaultMaxTokens = 2048
	// maxTokensLimit keeps a full request (about 20k tokens) plus the reply inside the 30k window.
	maxTokensLimit = 8192
)

// GetConfig reads the YAML file, fills in defaults and checks the values. Unknown keys are
// an error, like a typo would be. Call it only from main.
func GetConfig(path string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	var c Config
	if err := v.UnmarshalExact(&c); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	if c.BaseBranch == "" {
		c.BaseBranch = "develop"
	}
	if strings.HasPrefix(c.BaseBranch, "-") {
		return nil, errors.New("config: bad base_branch")
	}
	if len(c.AllowedRepos) == 0 {
		return nil, errors.New("config: allowed_repos is empty")
	}
	for i := range c.Models {
		m := &c.Models[i]
		if m.APIKeyEnv == "" {
			m.APIKeyEnv = defaultKeyEnv
		}
		if m.MaxTokens == 0 {
			m.MaxTokens = defaultMaxTokens
		}
		if m.MaxTokens < 0 || m.MaxTokens > maxTokensLimit {
			return nil, fmt.Errorf("config: model %q: max_tokens must be between 1 and %d", m.ID, maxTokensLimit)
		}
	}
	return &c, nil
}

// EnabledModel returns the model to call: the first entry with enabled: true. It is an
// error if none is enabled. If several are, any may be used; the first is taken.
func (c *Config) EnabledModel() (ModelConfig, error) {
	for _, m := range c.Models {
		if !m.Enabled {
			continue
		}
		if m.Endpoint == "" || m.Model == "" {
			return ModelConfig{}, fmt.Errorf("config: enabled model %q needs endpoint and model", m.ID)
		}
		return m, nil
	}
	return ModelConfig{}, errors.New("config: no model is enabled (set enabled: true on one entry in models)")
}

// RepoList is the allowed_repos part of the config.
type RepoList []string

// Allowed compares URLs ignoring a trailing slash or .git.
func (l RepoList) Allowed(url string) bool {
	for _, r := range l {
		if norm(r) == norm(url) {
			return true
		}
	}
	return false
}

func norm(u string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), ".git")
}
