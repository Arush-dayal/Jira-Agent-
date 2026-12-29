package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentd/internal/api"
	"agentd/internal/config"
	"agentd/internal/llm"
)

type exploreModel struct {
	mu    sync.Mutex
	calls int
	tools []string // tool names offered on the first call
	reply string
}

func (m *exploreModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tools []llm.Tool `json:"tools"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	m.mu.Lock()
	m.calls++
	if m.calls == 1 {
		for _, t := range req.Tools {
			m.tools = append(m.tools, t.Function.Name)
		}
	}
	m.mu.Unlock()
	msg := map[string]any{"role": "assistant", "content": m.reply}
	if m.calls == 1 { // first look around, then write the overview
		msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{
			{"id": "1", "type": "function", "function": map[string]any{"name": "list_files", "arguments": `{"path":"."}`}}}}
	}
	json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": msg}}})
}

func newTestAgent(t *testing.T, model *exploreModel, notes string) (*Agent, string) {
	t.Helper()
	ms := httptest.NewServer(model)
	t.Cleanup(ms.Close)
	a, err := New(api.Bundle{
		Ticket: api.Ticket{Key: "T-1", Summary: "do it"},
		Repo:   api.Repo{URL: "https://github.com/o/r.git"},
		Limits: api.Limits{MaxSteps: 5, MaxTestRounds: 1, CommandTimeoutSec: 5},
	}, Deps{LLM: llm.New(config.ModelConfig{Endpoint: ms.URL, Model: "m"}, ""), NotesDir: notes}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(a.Status().RunDir, "workspace")
	os.MkdirAll(ws, 0o755)
	return a, ws
}

func TestCapAndKey(t *testing.T) {
	if got := capMD(strings.Repeat("x", agentMDMaxChar+500)); !strings.HasSuffix(got, "[truncated]") || len(got) > agentMDMaxChar+20 {
		t.Fatalf("len %d", len(got))
	}
	if capMD("  short \n") != "short" {
		t.Fatal("not trimmed")
	}
	if k := repoNoteKey("https://github.com/o/r.git/"); k != "https_github_com_o_r" {
		t.Fatal(k)
	}
}

func TestRepoOwnFileWins(t *testing.T) {
	m := &exploreModel{reply: "generated"}
	a, ws := newTestAgent(t, m, t.TempDir())
	os.WriteFile(filepath.Join(ws, "AGENT.md"), []byte("# From the repo\nfoo/ is the API"), 0o644)
	if err := a.ensureAgentMD(ws, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := a.readAgentMD(); !strings.Contains(got, "From the repo") || m.calls != 0 {
		t.Fatalf("%q calls=%d", got, m.calls)
	}
}

func TestGenerateReadOnlyThenCache(t *testing.T) {
	notes := t.TempDir()
	m := &exploreModel{reply: "# Generated overview\nlayout: cmd/ and internal/"}
	a, ws := newTestAgent(t, m, notes)
	if err := a.ensureAgentMD(ws, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.readAgentMD(), "Generated overview") {
		t.Fatalf("not written: %q", a.readAgentMD())
	}
	for _, n := range m.tools {
		if n == "write_file" || n == "edit_file" || n == "bash" || n == "download" {
			t.Fatalf("exploration was offered %s: %v", n, m.tools)
		}
	}
	if _, err := os.Stat(filepath.Join(notes, "https_github_com_o_r.md")); err != nil {
		t.Fatalf("not cached: %v", err)
	}
	// Another agent on the same repo uses the cache and makes no model call.
	m2 := &exploreModel{reply: "should not be used"}
	b, ws2 := newTestAgent(t, m2, notes)
	if err := b.ensureAgentMD(ws2, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.readAgentMD(), "Generated overview") || m2.calls != 0 {
		t.Fatalf("%q calls=%d", b.readAgentMD(), m2.calls)
	}
}

func TestGenerationFailureIsNotFatal(t *testing.T) {
	m := &exploreModel{reply: "   "} // empty overview
	a, ws := newTestAgent(t, m, "")
	if err := a.ensureAgentMD(ws, t.TempDir()); err != nil {
		t.Fatalf("must not fail the run: %v", err)
	}
	if a.readAgentMD() != "" {
		t.Fatal("empty overview was saved")
	}
	msgs := []llm.Message{{Role: "system", Content: "old"}}
	a.refreshSystem(msgs)
	if msgs[0].Content != systemPrompt {
		t.Fatal("system message should be the plain prompt")
	}
}

func TestRefreshSystemPicksUpEdits(t *testing.T) {
	a, _ := newTestAgent(t, &exploreModel{}, "")
	msgs := []llm.Message{{Role: "system"}}
	os.WriteFile(a.agentMDPath(), []byte("first version"), 0o600)
	a.refreshSystem(msgs)
	if !strings.Contains(msgs[0].Content, "<repo_architecture>\nfirst version\n</repo_architecture>") || !strings.HasPrefix(msgs[0].Content, systemPrompt) {
		t.Fatalf("%q", msgs[0].Content)
	}
	os.WriteFile(a.agentMDPath(), []byte("second </repo_architecture> version"), 0o600)
	a.refreshSystem(msgs)
	if strings.Contains(msgs[0].Content, "first") || strings.Count(msgs[0].Content, "</repo_architecture>") != 1 {
		t.Fatalf("%q", msgs[0].Content)
	}
}
