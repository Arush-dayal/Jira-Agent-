// Package config loads the backend's config.yaml.
package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/viper"

	"agentd/internal/api"
)

// ModelEntry is one model the backend could call. Only enabled entries are used.
type ModelEntry struct {
	ID       string `mapstructure:"id"`       // label for logs, e.g. "gateway" or "ollama"
	Endpoint string `mapstructure:"endpoint"` // OpenAI-compatible base URL, e.g. http://host:11434/v1
	Model    string `mapstructure:"model"`    // model name sent in the request
	Enabled  bool   `mapstructure:"enabled"`

	APIKeyEnv       string            `mapstructure:"api_key_env"`      // env var with the bearer token (default AGENTD_MODEL_KEY)
	Headers         map[string]string `mapstructure:"headers"`          // extra request headers
	ReasoningEffort string            `mapstructure:"reasoning_effort"` // low, medium or high; omitted when empty
}

type Config struct {
	BaseBranch   string       `mapstructure:"base_branch"`   // branch the orchestrator clones, e.g. develop
	AllowedRepos []string     `mapstructure:"allowed_repos"` // repo URLs the TUI may ask for
	Models       []ModelEntry `mapstructure:"models"`
}

// Load reads and checks the YAML file. Unknown keys are an error, like a typo would be.
func Load(path string) (*Config, error) {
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
	return &c, nil
}

// Model returns the model to call: the first entry with enabled: true. It is an error
// if none is enabled. If several are, any may be used; the first is taken.
func (c *Config) Model() (api.Model, string, error) {
	for _, m := range c.Models {
		if !m.Enabled {
			continue
		}
		if m.Endpoint == "" || m.Model == "" {
			return api.Model{}, "", fmt.Errorf("config: enabled model %q needs endpoint and model", m.ID)
		}
		return api.Model{Endpoint: m.Endpoint, Name: m.Model, APIKeyEnv: m.APIKeyEnv, Headers: m.Headers, ReasoningEffort: m.ReasoningEffort}, m.ID, nil
	}
	return api.Model{}, "", errors.New("config: no model is enabled (set enabled: true on one entry in models)")
}

// RepoAllowed compares URLs ignoring a trailing slash or .git.
func (c *Config) RepoAllowed(url string) bool {
	for _, r := range c.AllowedRepos {
		if norm(r) == norm(url) {
			return true
		}
	}
	return false
}

func norm(u string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), ".git")
}
