package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentd/internal/llm"
)

// The model's window is about 30k tokens. We keep each request under contextBudget
// tokens, which leaves room for the reply (max_tokens in config.yaml, at most 8192) and for estimate error.
const (
	contextBudget = 20000 // tokens
	summaryTokens = 400
	keepRecent    = 6 // messages never summarized or shrunk
	elided        = "[elided to save context]"
	notesOpen     = "<progress_notes>"
	notesClose    = "</progress_notes>"
	maxRender     = 24000 // chars of old history shown to the summarizer
)

// window estimates how many tokens a request will use. It starts at 4 chars per
// token and corrects itself from the prompt_tokens the gateway reports.
type window struct {
	ratio     float64 // chars per token
	specChars int     // size of the tool definitions, sent with every request
}

func newWindow(specs []llm.Tool) *window {
	b, _ := json.Marshal(specs)
	return &window{ratio: 4, specChars: len(b)}
}

func chars(msgs []llm.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content)
		for _, tc := range m.ToolCalls {
			n += len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
	return n
}

func (w *window) tokens(msgs []llm.Message) int {
	return int(float64(chars(msgs)+w.specChars) / w.ratio)
}

// observe recalibrates from the gateway's real prompt token count for msgs as sent.
// Gateways that report no usage leave the estimate as it was.
func (w *window) observe(msgs []llm.Message, u llm.Usage) {
	if u.PromptTokens <= 0 {
		return
	}
	r := float64(chars(msgs)+w.specChars) / float64(u.PromptTokens)
	w.ratio = min(max(r, 1.5), 6)
}

// trim shrinks old history in place until it fits the budget. It never removes a
// message, so each assistant tool call keeps its tool reply. The system prompt, the
// ticket and the last keepRecent messages are left alone. Oldest tool output goes
// first, then the arguments of old tool calls (such as large write_file contents).
func (w *window) trim(msgs []llm.Message) {
	end := len(msgs) - keepRecent
	for i := 2; i < end && w.tokens(msgs) > contextBudget; i++ {
		if msgs[i].Role == "tool" && msgs[i].Content != elided {
			msgs[i].Content = elided
		}
	}
	for i := 2; i < end && w.tokens(msgs) > contextBudget; i++ {
		for j := range msgs[i].ToolCalls {
			msgs[i].ToolCalls[j].Function.Arguments = "{}"
		}
	}
}

// Summarizer writes the notes. It is the model client plus where to send the request.
type summarizer func(ctx context.Context, msgs []llm.Message) (string, error)

// compress replaces the old middle of the history with one short progress note.
// msgs[0] (system) and msgs[1] (ticket) stay; so do the last keepRecent messages. The
// cut never lands on a tool reply, so no tool call loses its answer. A previous note
// is part of the chunk, so notes are merged rather than stacked. It returns msgs
// unchanged if there is nothing to compress or the summary fails.
func compress(ctx context.Context, msgs []llm.Message, summarize summarizer) ([]llm.Message, string, error) {
	cut := len(msgs) - keepRecent
	for cut < len(msgs) && cut > 2 && msgs[cut].Role == "tool" {
		cut++ // move forward past replies so a call and its answers stay together
	}
	if cut <= 3 || cut >= len(msgs) {
		return msgs, "", nil
	}
	chunk := msgs[2:cut]
	notes, err := summarize(ctx, []llm.Message{
		{Role: "system", Content: "You write progress notes for a coding agent whose older messages are being removed. " +
			"Be factual and short (at most 200 words). List: files read, files created or edited and how, key findings, " +
			"test or build results, and what is still left to do. Merge any earlier <progress_notes> into your notes."},
		{Role: "user", Content: render(chunk)},
	})
	if err != nil {
		return msgs, "", err
	}
	notes = strings.TrimSpace(notes)
	if notes == "" {
		return msgs, "", fmt.Errorf("model returned empty notes")
	}
	out := make([]llm.Message, 0, len(msgs)-len(chunk)+1)
	out = append(out, msgs[:2]...)
	out = append(out, llm.Message{Role: "user", Content: notesOpen + "\n" + notes + "\n" + notesClose})
	out = append(out, msgs[cut:]...)
	return out, notes, nil
}

// render writes old messages as plain text for the summarizer, clipping long parts and
// keeping the newest text if the whole is too long.
func render(chunk []llm.Message) string {
	var b strings.Builder
	for _, m := range chunk {
		switch {
		case m.Role == "tool":
			fmt.Fprintf(&b, "RESULT: %s\n", clipTo(m.Content, 400))
		case len(m.ToolCalls) > 0:
			if m.Content != "" {
				fmt.Fprintf(&b, "ASSISTANT: %s\n", clipTo(m.Content, 400))
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&b, "CALL: %s(%s)\n", tc.Function.Name, clipTo(tc.Function.Arguments, 300))
			}
		default:
			fmt.Fprintf(&b, "%s: %s\n", strings.ToUpper(m.Role), clipTo(m.Content, 1500))
		}
	}
	s := b.String()
	if len(s) > maxRender {
		s = "[older history cut]\n" + s[len(s)-maxRender:]
	}
	return s
}

func clipTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
