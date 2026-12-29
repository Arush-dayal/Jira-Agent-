// Package llm is a minimal client for an OpenAI-compatible chat endpoint with tool calls.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"agentd/internal/config"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type Tool struct {
	Type     string   `json:"type"`
	Function ToolSpec `json:"function"`
}

type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Client calls one model.
type Client struct {
	model config.ModelConfig
	key   string // sent as a bearer token if set
	http  *http.Client
}

// New returns a client for the model. The key is separate because it is never in config.yaml.
func New(model config.ModelConfig, key string) *Client {
	return &Client{model: model, key: key, http: &http.Client{Timeout: 10 * time.Minute}}
}

// Usage is the token count the gateway reports; zero when it does not report one.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// Chat sends one request and returns the assistant's message and the reported usage.
// tools may be empty (no tool calls offered). maxTokens 0 means the model's configured max_tokens.
func (c *Client) Chat(ctx context.Context, msgs []Message, tools []Tool, maxTokens int) (Message, Usage, error) {
	if maxTokens == 0 {
		maxTokens = c.model.MaxTokens
	}
	req := map[string]any{"model": c.model.Model, "messages": msgs, "max_tokens": maxTokens}
	if len(tools) > 0 {
		req["tools"] = tools
	}
	if c.model.ReasoningEffort != "" {
		req["reasoning_effort"] = c.model.ReasoningEffort
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Message{}, Usage{}, err
	}
	url := strings.TrimRight(c.model.Endpoint, "/") + "/chat/completions"
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Message{}, Usage{}, err
	}
	hr.Header.Set("Content-Type", "application/json")
	if c.key != "" {
		hr.Header.Set("Authorization", "Bearer "+c.key)
	}
	for k, v := range c.model.Headers {
		hr.Header.Set(k, v)
	}
	resp, err := c.http.Do(hr)
	if err != nil {
		return Message{}, Usage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return Message{}, Usage{}, fmt.Errorf("model: %s: %s", resp.Status, b)
	}
	var out struct {
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
		Usage Usage `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); err != nil {
		return Message{}, Usage{}, err
	}
	if len(out.Choices) == 0 {
		return Message{}, Usage{}, errors.New("model returned no choices")
	}
	m := out.Choices[0].Message
	m.Role = "assistant"
	return m, out.Usage, nil
}
