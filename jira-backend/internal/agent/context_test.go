package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentd/internal/llm"
)

// history builds system, ticket, then n assistant-call + tool-reply pairs with big results.
func history(n int, size int) []llm.Message {
	msgs := []llm.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "ticket"}}
	for i := range n {
		call := llm.ToolCall{ID: "id", Type: "function"}
		call.Function.Name, call.Function.Arguments = "read_file", `{"path":"f.go"}`
		msgs = append(msgs,
			llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call}},
			llm.Message{Role: "tool", ToolCallID: "id", Content: strings.Repeat("x", size) + string(rune('a'+i%26))})
	}
	return msgs
}

func TestTrimElidesOldKeepsRecent(t *testing.T) {
	w := &window{ratio: 4}
	msgs := history(30, 6000)
	n := len(msgs)
	w.trim(msgs)
	if len(msgs) != n || w.tokens(msgs) > contextBudget {
		t.Fatalf("len %d (was %d), tokens %d", len(msgs), n, w.tokens(msgs))
	}
	if msgs[3].Content != elided || msgs[0].Content != "sys" || msgs[1].Content != "ticket" {
		t.Fatal("old output not elided or head changed")
	}
	if strings.HasPrefix(msgs[n-1].Content, "[elided") {
		t.Fatal("recent tool output was shrunk")
	}
}

func TestObserveCalibratesAndClamps(t *testing.T) {
	w := &window{ratio: 4, specChars: 1000}
	msgs := history(2, 100)
	c := chars(msgs) + 1000
	w.observe(msgs, llm.Usage{})
	if w.ratio != 4 {
		t.Fatal("zero usage must keep the estimate")
	}
	w.observe(msgs, llm.Usage{PromptTokens: c / 2})
	if w.ratio < 1.9 || w.ratio > 2.1 {
		t.Fatalf("ratio %v", w.ratio)
	}
	w.observe(msgs, llm.Usage{PromptTokens: 1}) // absurd: clamped
	if w.ratio != 6 {
		t.Fatalf("ratio %v", w.ratio)
	}
	w.observe(msgs, llm.Usage{PromptTokens: c * 10})
	if w.ratio != 1.5 {
		t.Fatalf("ratio %v", w.ratio)
	}
}

func TestCompressReplacesOldKeepsPairs(t *testing.T) {
	msgs := history(20, 100)
	var seen string
	out, notes, err := compress(context.Background(), msgs, func(_ context.Context, sm []llm.Message) (string, error) {
		seen = sm[1].Content
		return "read f.go, nothing edited yet", nil
	})
	if err != nil || notes == "" {
		t.Fatal(err, notes)
	}
	if out[0].Content != "sys" || out[1].Content != "ticket" {
		t.Fatal("head changed")
	}
	if !strings.HasPrefix(out[2].Content, notesOpen) || !strings.Contains(out[2].Content, "nothing edited yet") {
		t.Fatalf("no notes message: %q", out[2].Content)
	}
	if len(out) != 3+keepRecent && len(out) != 3+keepRecent-1 { // cut may move past a reply
		t.Fatalf("len %d", len(out))
	}
	if out[3].Role == "tool" {
		t.Fatal("kept history starts with an orphan tool reply")
	}
	if out[len(out)-1].Content != msgs[len(msgs)-1].Content {
		t.Fatal("last message lost")
	}
	if !strings.Contains(seen, "CALL: read_file") || !strings.Contains(seen, "RESULT:") {
		t.Fatalf("summarizer input: %q", seen)
	}
	// Compressing again merges: the old note is part of the chunk, so only one note remains.
	more := append(out, history(10, 100)[2:]...)
	out2, _, err := compress(context.Background(), more, func(_ context.Context, sm []llm.Message) (string, error) {
		if !strings.Contains(sm[1].Content, "nothing edited yet") {
			t.Error("previous note not passed to the summarizer")
		}
		return "second note", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	notesCount := 0
	for _, m := range out2 {
		if strings.HasPrefix(m.Content, notesOpen) {
			notesCount++
		}
	}
	if notesCount != 1 {
		t.Fatalf("%d notes", notesCount)
	}
}

func TestCompressFailureAndSmallHistory(t *testing.T) {
	msgs := history(20, 100)
	out, notes, err := compress(context.Background(), msgs, func(context.Context, []llm.Message) (string, error) {
		return "", errors.New("gateway down")
	})
	if err == nil || notes != "" || len(out) != len(msgs) {
		t.Fatal("failure must leave history unchanged")
	}
	if _, _, err := compress(context.Background(), msgs, func(context.Context, []llm.Message) (string, error) { return "  ", nil }); err == nil {
		t.Fatal("empty notes must be an error")
	}
	small := history(2, 10)
	called := false
	out, _, _ = compress(context.Background(), small, func(context.Context, []llm.Message) (string, error) { called = true; return "x", nil })
	if called || len(out) != len(small) {
		t.Fatal("nothing to compress, no call expected")
	}
}
