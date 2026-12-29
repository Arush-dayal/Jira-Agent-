package config

import (
	"os"
	"path/filepath"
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

func TestGetConfig(t *testing.T) {
	c, err := GetConfig(write(t, "jira:\n  endpoint: https://jira-uat.example/rest/api/2/\n"))
	if err != nil || c.Jira.Endpoint != "https://jira-uat.example/rest/api/2" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestBadFiles(t *testing.T) {
	for name, body := range map[string]string{
		"no endpoint": "jira: {}\n",
		"not a url":   "jira:\n  endpoint: jira-uat\n",
		"unknown key": "jira:\n  endpoint: http://x\n  user: me\n",
		"not yaml":    "jira: [x\n",
	} {
		if _, err := GetConfig(write(t, body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := GetConfig(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file: want error")
	}
}
