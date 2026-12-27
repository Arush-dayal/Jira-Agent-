package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"agentd/internal/api"
	"agentd/internal/llm"
)

// checkModel proves the gateway, key, headers and tool calling work before any agent runs.
// It returns the process exit code.
func checkModel(c *llm.Client, m api.Model, id string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fmt.Printf("model %q (%s) at %s, reasoning_effort=%q\n", m.Name, id, m.Endpoint, m.ReasoningEffort)

	reply, u, err := c.Chat(ctx, m.Endpoint, m.Name, []llm.Message{{Role: "user", Content: "Hello!"}}, nil, 2048)
	if err != nil {
		fmt.Println("1. plain chat: FAILED:", err)
		return 1
	}
	fmt.Printf("1. plain chat: ok, prompt_tokens=%d completion_tokens=%d, reply: %.120q\n", u.PromptTokens, u.CompletionTokens, reply.Content)

	tool := llm.Tool{Type: "function", Function: llm.ToolSpec{Name: "read_file", Description: "Read a file.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)}}
	reply, u, err = c.Chat(ctx, m.Endpoint, m.Name, []llm.Message{{Role: "user", Content: "Use the read_file tool to read go.mod."}}, []llm.Tool{tool}, 2048)
	if err != nil {
		fmt.Println("2. tool call: FAILED:", err)
		return 1
	}
	if len(reply.ToolCalls) == 0 {
		fmt.Printf("2. tool call: the model did NOT call the tool (prompt_tokens=%d); agents will not work with it. Reply: %.120q\n", u.PromptTokens, reply.Content)
		return 1
	}
	fmt.Printf("2. tool call: ok, %s(%s), prompt_tokens=%d\n", reply.ToolCalls[0].Function.Name, reply.ToolCalls[0].Function.Arguments, u.PromptTokens)
	return 0
}
