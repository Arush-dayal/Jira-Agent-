// Package api holds the types shared by the backend and the TUI.
package api

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// Bundle is everything an agent needs for one ticket. The TUI builds it from
// Jira and sends it with POST /agents. The backend never talks to Jira.
type Bundle struct {
	Ticket Ticket `json:"ticket"`
	Repo   Repo   `json:"repo"`
	Tools  Tools  `json:"tools"`
	Limits Limits `json:"limits"`
}

type Ticket struct {
	Key         string `json:"key"`
	Summary     string `json:"summary"`
	EpicID      string `json:"epic_id"`
	Description string `json:"description"`
	Assignee    string `json:"assignee"`
	JiraURL     string `json:"jira_url"`
}

// Repo is the GitHub repo to work on. The base branch comes from backend config.
type Repo struct {
	URL string `json:"url"`
}

// Tools are the permissions the TUI grants to the model.
type Tools struct {
	AllowWrite    bool     `json:"allow_write"`
	AllowBash     bool     `json:"allow_bash"`
	AllowDownload bool     `json:"allow_download"`
	Test          []string `json:"test"` // run by the backend to verify, e.g. ["go","test","./..."]
}

// Model is set in backend config, not sent by the TUI.
type Model struct {
	Endpoint        string            `json:"endpoint"` // OpenAI-compatible base URL, e.g. http://gateway/v1
	Name            string            `json:"name"`
	APIKeyEnv       string            `json:"api_key_env,omitempty"`      // env var holding the bearer token; AGENTD_MODEL_KEY if empty
	Headers         map[string]string `json:"headers,omitempty"`          // extra request headers
	ReasoningEffort string            `json:"reasoning_effort,omitempty"` // sent as reasoning_effort when set
}

type Limits struct {
	MaxSteps          int `json:"max_steps"`
	MaxTestRounds     int `json:"max_test_rounds"`
	CommandTimeoutSec int `json:"command_timeout_sec"`
}

var keyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)

// Validate checks the bundle and fills in default limits.
func (b *Bundle) Validate() error {
	switch {
	case !keyRe.MatchString(b.Ticket.Key):
		return errors.New("ticket.key must look like PAY-101")
	case b.Repo.URL == "" || strings.HasPrefix(b.Repo.URL, "-"):
		return errors.New("repo.url is required")
	}
	if b.Limits.MaxSteps <= 0 {
		b.Limits.MaxSteps = 40
	}
	if b.Limits.MaxTestRounds <= 0 {
		b.Limits.MaxTestRounds = 3
	}
	if b.Limits.CommandTimeoutSec <= 0 {
		b.Limits.CommandTimeoutSec = 600
	}
	return nil
}

// Agent states.
const (
	StatePreparing  = "preparing"
	StateCoding     = "coding"
	StateTesting    = "testing"
	StatePaused     = "paused"
	StateCommitted  = "committed"   // agent finished and committed; waiting for the orchestrator to push
	StatePushing    = "pushing"     // orchestrator is pushing the branch
	StatePushed     = "pushed"      // finished: branch pushed to the remote repo
	StatePushFailed = "push_failed" // finished: work committed, push failed; retry with POST .../publish
	StateDone       = "done"        // finished with no changes, so nothing to push
	StateFailed     = "failed"
	StateStopped    = "stopped"
)

// Finished reports whether an agent in this state has ended.
func Finished(state string) bool {
	switch state {
	case StatePushed, StatePushFailed, StateDone, StateFailed, StateStopped:
		return true
	}
	return false
}

// Status is what GET /agents and GET /agents/{ticket} return.
type Status struct {
	Ticket         string    `json:"ticket"`
	RunID          string    `json:"run_id"`
	State          string    `json:"state"`
	PauseRequested bool      `json:"pause_requested,omitempty"`
	Step           int       `json:"step"`
	Message        string    `json:"message"`
	Branch         string    `json:"branch"`
	RunDir         string    `json:"run_dir"`
	StartedAt      time.Time `json:"started_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Error is the body of every non-2xx response.
type Error struct {
	Error string `json:"error"`
}
