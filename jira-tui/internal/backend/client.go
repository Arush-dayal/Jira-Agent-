// Package backend is the TUI's client for agentd, over its Unix socket.
// The wire types below are copies of jira-backend/internal/api/api.go: agentd rejects
// unknown fields, so change both files together.
package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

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

type Repo struct {
	URL string `json:"url"`
}

type Tools struct {
	AllowWrite    bool     `json:"allow_write"`
	AllowBash     bool     `json:"allow_bash"`
	AllowDownload bool     `json:"allow_download"`
	Test          []string `json:"test"`
}

type Limits struct {
	MaxSteps          int `json:"max_steps"`
	MaxTestRounds     int `json:"max_test_rounds"`
	CommandTimeoutSec int `json:"command_timeout_sec"`
}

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

// API is what the TUI needs from agentd; tests replace it with a fake.
type API interface {
	Start(ctx context.Context, b Bundle) (Status, error)
	List(ctx context.Context) ([]Status, error)
	Status(ctx context.Context, ticket string) (Status, error)
	Logs(ctx context.Context, ticket string, tail int) ([]string, error)
}

type Client struct{ http *http.Client }

// New returns a client that talks HTTP over the Unix socket at path.
func New(socket string) *Client {
	return &Client{http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agentd"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach agentd (is it running?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return fmt.Errorf("agentd: %s", e.Error)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Start(ctx context.Context, b Bundle) (Status, error) {
	var st Status
	return st, c.do(ctx, "POST", "/agents", b, &st)
}

func (c *Client) List(ctx context.Context) ([]Status, error) {
	var st []Status
	return st, c.do(ctx, "GET", "/agents", nil, &st)
}

func (c *Client) Status(ctx context.Context, ticket string) (Status, error) {
	var st Status
	return st, c.do(ctx, "GET", "/agents/"+url.PathEscape(ticket), nil, &st)
}

func (c *Client) Logs(ctx context.Context, ticket string, tail int) ([]string, error) {
	var out struct {
		Lines []string `json:"lines"`
	}
	err := c.do(ctx, "GET", fmt.Sprintf("/agents/%s/logs?tail=%d", url.PathEscape(ticket), tail), nil, &out)
	return out.Lines, err
}
