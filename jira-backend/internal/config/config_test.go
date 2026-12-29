package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const repos = "allowed_repos:\n  - https://github.com/o/a.git\n"

func TestGetConfigPicksEnabledModel(t *testing.T) {
	c, err := GetConfig(write(t, "base_branch: main\n"+repos+`models:
  - {id: gateway, endpoint: "http://gw/v1", model: big, enabled: false}
  - {id: ollama, endpoint: "http://localhost:11434/v1", model: qwen, enabled: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.EnabledModel()
	if err != nil || m.ID != "ollama" || m.Model != "qwen" || m.Endpoint != "http://localhost:11434/v1" {
		t.Fatalf("%+v %v", m, err)
	}
	if m.MaxTokens != 2048 || m.APIKeyEnv != "AGENTD_MODEL_KEY" {
		t.Fatalf("defaults not filled in: %+v", m)
	}
	if c.BaseBranch != "main" || !c.AllowedRepos.Allowed("https://github.com/o/a") || c.AllowedRepos.Allowed("https://github.com/o/b") {
		t.Fatalf("%+v", c)
	}
}

func TestNoModelEnabledIsAnError(t *testing.T) {
	c, err := GetConfig(write(t, repos+"models:\n  - {id: a, endpoint: x, model: y, enabled: false}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.EnabledModel(); err == nil || !strings.Contains(err.Error(), "no model is enabled") {
		t.Fatalf("%v", err)
	}
}

func TestSeveralEnabledUsesOne(t *testing.T) {
	c, err := GetConfig(write(t, repos+"models:\n  - {id: a, endpoint: e1, model: m1, enabled: true}\n  - {id: b, endpoint: e2, model: m2, enabled: true}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := c.EnabledModel(); err != nil || (m.ID != "a" && m.ID != "b") {
		t.Fatalf("%q %v", m.ID, err)
	}
}

func TestBadFiles(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key":          repos + "modles: []\n",
		"no repos":             "models: []\n",
		"bad branch":           repos + "base_branch: --x\n",
		"not yaml":             "a: [b\n",
		"max_tokens too large": repos + "models: [{id: a, endpoint: e, model: m, enabled: true, max_tokens: 20000}]\n",
		"max_tokens negative":  repos + "models: [{id: a, endpoint: e, model: m, enabled: true, max_tokens: -1}]\n",
	} {
		if _, err := GetConfig(write(t, body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := GetConfig(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file: want error")
	}
	c, err := GetConfig(write(t, repos+"models:\n  - {id: a, enabled: true}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.EnabledModel(); err == nil {
		t.Error("enabled model without endpoint: want error")
	}
}

func TestModelExtras(t *testing.T) {
	c, err := GetConfig(write(t, repos+`models:
  - id: iso
    endpoint: https://api.example/v1
    model: m
    api_key_env: ISO_KEY
    headers: {Isoquant-ZDR: required}
    reasoning_effort: high
    max_tokens: 4096
    enabled: true
`))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := c.EnabledModel()
	if m.APIKeyEnv != "ISO_KEY" || m.Headers["isoquant-zdr"] != "required" || m.ReasoningEffort != "high" || m.MaxTokens != 4096 {
		t.Fatalf("%+v", m)
	}
}
