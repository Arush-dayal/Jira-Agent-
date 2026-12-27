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

func TestLoadPicksEnabledModel(t *testing.T) {
	c, err := Load(write(t, "base_branch: main\n"+repos+`models:
  - {id: gateway, endpoint: "http://gw/v1", model: big, enabled: false}
  - {id: ollama, endpoint: "http://localhost:11434/v1", model: qwen, enabled: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	m, id, err := c.Model()
	if err != nil || id != "ollama" || m.Name != "qwen" || m.Endpoint != "http://localhost:11434/v1" {
		t.Fatalf("%+v %q %v", m, id, err)
	}
	if c.BaseBranch != "main" || !c.RepoAllowed("https://github.com/o/a") {
		t.Fatalf("%+v", c)
	}
}

func TestNoModelEnabledIsAnError(t *testing.T) {
	c, err := Load(write(t, repos+"models:\n  - {id: a, endpoint: x, model: y, enabled: false}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Model(); err == nil || !strings.Contains(err.Error(), "no model is enabled") {
		t.Fatalf("%v", err)
	}
}

func TestSeveralEnabledUsesOne(t *testing.T) {
	c, _ := Load(write(t, repos+"models:\n  - {id: a, endpoint: e1, model: m1, enabled: true}\n  - {id: b, endpoint: e2, model: m2, enabled: true}\n"))
	if _, id, err := c.Model(); err != nil || (id != "a" && id != "b") {
		t.Fatalf("%q %v", id, err)
	}
}

func TestBadFiles(t *testing.T) {
	for name, body := range map[string]string{
		"unknown key": repos + "modles: []\n",
		"no repos":    "models: []\n",
		"bad branch":  repos + "base_branch: --x\n",
		"not yaml":    "a: [b\n",
	} {
		if _, err := Load(write(t, body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file: want error")
	}
	c, _ := Load(write(t, repos+"models:\n  - {id: a, enabled: true}\n"))
	if _, _, err := c.Model(); err == nil {
		t.Error("enabled model without endpoint: want error")
	}
}

func TestModelExtras(t *testing.T) {
	c, err := Load(write(t, repos+`models:
  - id: iso
    endpoint: https://api.example/v1
    model: m
    api_key_env: ISO_KEY
    headers: {Isoquant-ZDR: required}
    reasoning_effort: high
    enabled: true
`))
	if err != nil {
		t.Fatal(err)
	}
	m, _, _ := c.Model()
	if m.APIKeyEnv != "ISO_KEY" || m.Headers["isoquant-zdr"] != "required" || m.ReasoningEffort != "high" {
		t.Fatalf("%+v", m)
	}
}
