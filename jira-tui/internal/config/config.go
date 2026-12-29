// Package config reads the TUI's config.yaml into memory. main calls GetConfig once at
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
	Jira JiraConfig `mapstructure:"jira"`
}

type JiraConfig struct {
	Endpoint string `mapstructure:"endpoint"` // Jira REST base URL, e.g. https://jira-uat.example/rest/api/2
}

// GetConfig reads and checks the YAML file. Unknown keys are an error, like a typo would
// be. Call it only from main.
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
	c.Jira.Endpoint = strings.TrimRight(strings.TrimSpace(c.Jira.Endpoint), "/")
	if !strings.HasPrefix(c.Jira.Endpoint, "http://") && !strings.HasPrefix(c.Jira.Endpoint, "https://") {
		return nil, errors.New("config: jira.endpoint must be an http(s) URL")
	}
	return &c, nil
}
