// Package config loads the TUI's config.yaml.
package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

type Jira struct {
	Endpoint string `mapstructure:"endpoint"` // Jira REST base URL, e.g. https://jira-uat.example/rest/api/2
}

type Config struct {
	Jira Jira `mapstructure:"jira"`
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
	c.Jira.Endpoint = strings.TrimRight(strings.TrimSpace(c.Jira.Endpoint), "/")
	if !strings.HasPrefix(c.Jira.Endpoint, "http://") && !strings.HasPrefix(c.Jira.Endpoint, "https://") {
		return nil, errors.New("config: jira.endpoint must be an http(s) URL")
	}
	return &c, nil
}
