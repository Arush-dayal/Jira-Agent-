package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentd/internal/config"
)

// The model settings from config.yaml must all reach the gateway.
func TestChatSendsModelConfig(t *testing.T) {
	var path, auth, zdr string
	var body map[string]any
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth, zdr = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Isoquant-ZDR")
		body = nil
		json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(`{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`))
	}))
	defer ms.Close()

	c := New(config.ModelConfig{
		Endpoint: ms.URL + "/v1/", Model: "deepseek", MaxTokens: 4096, ReasoningEffort: "low",
		Headers: map[string]string{"isoquant-zdr": "required"}, // viper lowercases keys
	}, "secret")
	msgs := []Message{{Role: "user", Content: "Hello!"}}

	reply, usage, err := c.Chat(context.Background(), msgs, nil, 0)
	if err != nil || reply.Content != "hi" || usage.PromptTokens != 5 {
		t.Fatalf("%+v %+v %v", reply, usage, err)
	}
	if path != "/v1/chat/completions" || auth != "Bearer secret" || zdr != "required" {
		t.Fatalf("path=%q auth=%q zdr=%q", path, auth, zdr)
	}
	if body["model"] != "deepseek" || body["reasoning_effort"] != "low" || body["max_tokens"] != 4096.0 {
		t.Fatalf("body: %v", body)
	}
	// A caller can ask for less, as the context summary does.
	if _, _, err := c.Chat(context.Background(), msgs, nil, 400); err != nil || body["max_tokens"] != 400.0 {
		t.Fatalf("override: %v %v", body["max_tokens"], err)
	}
}
