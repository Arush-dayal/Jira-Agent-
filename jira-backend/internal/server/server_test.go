package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentd/internal/agent"
	"agentd/internal/api"
	"agentd/internal/config"
	"agentd/internal/llm"
	"agentd/internal/orchestrator"
)

// fakeModel writes hello.txt on the first call of each conversation, then says it is done.
// If gate is set, the first call waits on it.
type fakeModel struct {
	gate     chan struct{}
	mu       sync.Mutex
	hits     int
	explores int    // Agent.md exploration calls
	system   string // system message of the latest main-loop call
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Messages []llm.Message `json:"messages"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "architecture overview") {
		// The agent's exploration call for Agent.md: answer at once, no tools, not gated.
		f.mu.Lock()
		f.explores++
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{
			"role": "assistant", "content": "# Fake repo architecture\nOne package, one test."}}}})
		return
	}
	f.mu.Lock()
	f.hits++
	if len(req.Messages) > 0 {
		f.system = req.Messages[0].Content
	}
	f.mu.Unlock()
	msg := map[string]any{"role": "assistant", "content": "Done: added hello.txt"}
	if len(req.Messages) == 2 { // first turn: system + ticket
		if f.gate != nil {
			select {
			case <-f.gate:
			case <-r.Context().Done():
				return
			}
		}
		msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []map[string]any{
			{"id": "1", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"hello.txt","content":"hi\n"}`}},
			{"id": "2", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"../../etc/passwd"}`}},
			{"id": "3", "type": "function", "function": map[string]any{"name": "bash", "arguments": `{"command":"git push origin HEAD"}`}},
		}}
	}
	json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": msg}}})
}

type env struct {
	client *http.Client
	o      *orchestrator.Orchestrator
	model  *fakeModel
	root   string
	repo   string // dummy "GitHub" repo: a local bare repo with a develop branch
}

// newRepo makes a dummy GitHub repo: a bare repo at <root>/example-org/<name>.git with main and develop.
func (e *env) newRepo(t *testing.T, name string) string {
	t.Helper()
	repo := filepath.Join(e.root, "example-org", name+".git")
	if _, err := os.Stat(repo); err == nil {
		return repo
	}
	src := filepath.Join(e.root, "src-"+name)
	git(t, "init", "-q", "-b", "main", src)
	git(t, "-C", src, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	git(t, "-C", src, "branch", "develop")
	git(t, "clone", "-q", "--bare", src, repo)
	return repo
}

func git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func setup(t *testing.T, gate chan struct{}) *env {
	t.Helper()
	root := t.TempDir()

	model := &fakeModel{gate: gate}
	ms := httptest.NewServer(model)
	t.Cleanup(ms.Close)

	data := t.TempDir()
	o := orchestrator.New(7, filepath.Join(data, "runs"), agent.Deps{
		LLM:      llm.New(config.ModelConfig{Endpoint: ms.URL, Model: "fake"}, ""),
		NotesDir: filepath.Join(data, "repo-notes"),
	}, func(u string) bool { return strings.HasPrefix(u, root) }, "develop")
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: Handler(o)}
	go srv.Serve(ln)
	t.Cleanup(func() {
		if gate != nil {
			select {
			case <-gate:
			default:
				close(gate)
			}
		}
		o.Shutdown(10 * time.Second)
		srv.Close()
	})
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	e := &env{client: client, o: o, model: model, root: root}
	e.repo = e.newRepo(t, "payments-api")
	return e
}

func (e *env) bundle(key string) api.Bundle {
	return api.Bundle{
		Ticket: api.Ticket{Key: key, Summary: "Add hello file", Description: "Create hello.txt",
			Assignee: "ash", JiraURL: "https://jira-uat.example/browse/" + key},
		Repo: api.Repo{URL: e.repo},
		Tools: api.Tools{
			AllowWrite: true,
			AllowBash:  true,
			Test:       []string{"cmd", "/c", "type", "hello.txt"}, // fails unless hello.txt exists
		},
	}
}

func (e *env) do(t *testing.T, method, path string, body any, out any) int {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, "http://agentd"+path, rd)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (e *env) waitState(t *testing.T, key, want string) api.Status {
	t.Helper()
	var st api.Status
	for i := 0; i < 800; i++ { // about 20s: git is slow to start on Windows
		e.do(t, "GET", "/agents/"+key, nil, &st)
		if st.State == want {
			return st
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("%s never reached %s; last %+v", key, want, st)
	return st
}

func TestFullFlow(t *testing.T) {
	e := setup(t, nil)
	var st api.Status
	if code := e.do(t, "POST", "/agents", e.bundle("PAY-101"), &st); code != http.StatusCreated {
		t.Fatalf("start: %d", code)
	}
	st = e.waitState(t, "PAY-101", api.StatePushed)
	if !strings.Contains(st.Message, "pushed "+st.Branch+" (1 files)") {
		t.Fatalf("status: %+v", st)
	}
	// The branch really was pushed to the dummy GitHub repo, on top of develop.
	if out := git(t, "-C", e.repo, "log", "--format=%s", "-2", st.Branch); out != "PAY-101: Add hello file\ninit" {
		t.Fatalf("pushed branch: %q", out)
	}
	patch, _ := os.ReadFile(filepath.Join(st.RunDir, "changes.patch"))
	if !strings.Contains(string(patch), "+hi") {
		t.Fatalf("patch: %s", patch)
	}
	// diff.log holds each file change as it happened, then the commit with its message and diff.
	diff, _ := os.ReadFile(filepath.Join(st.RunDir, "diff.log"))
	for _, want := range []string{"changed after step 1: write hello.txt (0 -> 1 lines)", " COMMITTED on " + st.Branch, "PAY-101: Add hello file", "hello.txt", "+hi"} {
		if !strings.Contains(string(diff), want) {
			t.Fatalf("diff.log missing %q:\n%s", want, diff)
		}
	}
	// response.log holds the model's replies as returned, with raw tool call arguments.
	resp, _ := os.ReadFile(filepath.Join(st.RunDir, "response.log"))
	for _, want := range []string{"step 1 reply", `"name": "write_file"`, `hello.txt`, "Done: added hello.txt"} {
		if !strings.Contains(string(resp), want) {
			t.Fatalf("response.log missing %q:\n%s", want, resp)
		}
	}
	// Agent.md: written by the model, outside the clone, and injected into the system message.
	md, _ := os.ReadFile(filepath.Join(st.RunDir, "Agent.md"))
	if !strings.Contains(string(md), "Fake repo architecture") {
		t.Fatalf("Agent.md: %q", md)
	}
	e.model.mu.Lock()
	system, explores := e.model.system, e.model.explores
	e.model.mu.Unlock()
	if explores != 1 || !strings.Contains(system, "<repo_architecture>") || !strings.Contains(system, "Fake repo architecture") {
		t.Fatalf("explores=%d system=%q", explores, system)
	}
	if !strings.Contains(string(resp), "explore") {
		t.Fatal("exploration not in response.log")
	}
	// After the push the orchestrator deleted the clone to free its space.
	if _, err := os.Stat(filepath.Join(st.RunDir, "workspace")); !os.IsNotExist(err) {
		t.Fatalf("clone not removed: %v", err)
	}

	var logs struct{ Lines []string }
	e.do(t, "GET", "/agents/PAY-101/logs?tail=50", nil, &logs)
	all := strings.Join(logs.Lines, "\n")
	for _, want := range []string{"write hello.txt (0 -> 1 lines)", "read ../../etc/passwd refused", `refused (git)`, "orchestrator cloned", "from develop@", "tests passed", "agent committed 1 files", "committed: 1 files changed, tests passed, waiting to push", "pushing: orchestrator pushing", "pushed: pushed", "orchestrator freed"} {
		if !strings.Contains(all, want) {
			t.Fatalf("logs missing %q:\n%s", want, all)
		}
	}

	var list []api.Status
	e.do(t, "GET", "/agents", nil, &list)
	if len(list) != 1 || list[0].Ticket != "PAY-101" {
		t.Fatalf("list: %+v", list)
	}
	// A finished ticket can be started again as a new run.
	if code := e.do(t, "POST", "/agents", e.bundle("PAY-101"), &st); code != http.StatusCreated {
		t.Fatalf("restart: %d", code)
	}
	st2 := e.waitState(t, "PAY-101", api.StatePushed)
	if st2.RunID == list[0].RunID {
		t.Fatal("rerun reused the run ID")
	}
	// The second run on the same repo reused the cached overview: no new exploration.
	if md2, _ := os.ReadFile(filepath.Join(st2.RunDir, "Agent.md")); !strings.Contains(string(md2), "Fake repo architecture") {
		t.Fatalf("second Agent.md: %q", md2)
	}
	e.model.mu.Lock()
	n := e.model.explores
	e.model.mu.Unlock()
	if n != 1 {
		t.Fatalf("explorations after rerun: %d", n)
	}
}

// A run whose tests never pass keeps its changes in diff.log, marked as not committed.
func TestDiffLogNotCommitted(t *testing.T) {
	e := setup(t, nil)
	b := e.bundle("PAY-107")
	b.Tools.Test = []string{"cmd", "/c", "exit", "1"}
	b.Limits.MaxTestRounds = 2
	e.do(t, "POST", "/agents", b, nil)
	st := e.waitState(t, "PAY-107", api.StateFailed)
	diff, _ := os.ReadFile(filepath.Join(st.RunDir, "diff.log"))
	for _, want := range []string{"changed after step 1: write hello.txt", "+hi", "NOT COMMITTED: tests still failing after 2 rounds", "Uncommitted changes left in"} {
		if !strings.Contains(string(diff), want) {
			t.Fatalf("diff.log missing %q:\n%s", want, diff)
		}
	}
	if strings.Contains(string(diff), " COMMITTED on ") {
		t.Fatalf("diff.log claims a commit:\n%s", diff)
	}
}

func TestPauseResumeStop(t *testing.T) {
	gate := make(chan struct{})
	e := setup(t, gate)
	e.do(t, "POST", "/agents", e.bundle("PAY-102"), nil)
	e.waitState(t, "PAY-102", api.StateCoding)

	var st api.Status
	if code := e.do(t, "POST", "/agents/PAY-102/pause", nil, &st); code != 200 || !st.PauseRequested {
		t.Fatalf("pause: %d %+v", code, st)
	}
	close(gate) // let the in-flight model call finish; the agent then pauses
	e.waitState(t, "PAY-102", api.StatePaused)
	hits := e.model.hits
	time.Sleep(200 * time.Millisecond)
	if e.model.hits != hits {
		t.Fatal("agent kept calling the model while paused")
	}
	e.do(t, "POST", "/agents/PAY-102/resume", nil, nil)
	e.waitState(t, "PAY-102", api.StatePushed)

	// Stop on a fresh run that is blocked.
	e2 := setup(t, make(chan struct{}))
	e2.do(t, "POST", "/agents", e2.bundle("OPS-1"), nil)
	e2.waitState(t, "OPS-1", api.StateCoding)
	e2.do(t, "POST", "/agents/OPS-1/stop", nil, &st)
	e2.waitState(t, "OPS-1", api.StateStopped)
}

func TestLimitsAndErrors(t *testing.T) {
	e := setup(t, make(chan struct{})) // every agent blocks on its first model call
	onRepo := func(key, repo string) api.Bundle {
		b := e.bundle(key)
		b.Repo.URL = e.newRepo(t, repo)
		return b
	}
	for i := 1; i <= 7; i++ {
		if code := e.do(t, "POST", "/agents", onRepo(fmt.Sprintf("T-%d", i), fmt.Sprintf("repo%d", i)), nil); code != http.StatusCreated {
			t.Fatalf("agent %d: %d", i, code)
		}
	}
	var apiErr api.Error
	if code := e.do(t, "POST", "/agents", onRepo("T-8", "repo8"), &apiErr); code != http.StatusTooManyRequests {
		t.Fatalf("8th agent: %d %s", code, apiErr.Error)
	}
	if code := e.do(t, "POST", "/agents", onRepo("T-1", "repo1"), nil); code != http.StatusConflict {
		t.Fatalf("duplicate: %d", code)
	}
	if code := e.do(t, "GET", "/agents/NOPE-1", nil, nil); code != http.StatusNotFound {
		t.Fatalf("missing: %d", code)
	}
	bad := e.bundle("T-9")
	bad.Ticket.Key = "not a key"
	if code := e.do(t, "POST", "/agents", bad, nil); code != http.StatusBadRequest {
		t.Fatalf("bad bundle: %d", code)
	}
	other := e.bundle("T-10")
	other.Repo.URL = "https://github.com/someone-else/repo.git"
	if code := e.do(t, "POST", "/agents", other, &apiErr); code != http.StatusBadRequest || !strings.Contains(apiErr.Error, "allowed_repos") {
		t.Fatalf("disallowed repo: %d %s", code, apiErr.Error)
	}
	if code := e.do(t, "POST", "/agents/T-1/resume", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("resume when not paused: %d", code)
	}
	// Stopping one frees a slot.
	e.do(t, "POST", "/agents/T-3/stop", nil, nil)
	e.waitState(t, "T-3", api.StateStopped)
	if code := e.do(t, "POST", "/agents", onRepo("T-8", "repo8"), nil); code != http.StatusCreated {
		t.Fatalf("after stop: %d", code)
	}
}

// rejectPushes makes the dummy remote refuse pushes until the returned func is called.
func rejectPushes(t *testing.T, repo string) func() {
	hook := filepath.Join(repo, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho rejected by test >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() { os.Remove(hook) }
}

func TestPushRetry(t *testing.T) {
	e := setup(t, nil)
	allow := rejectPushes(t, e.repo)
	e.do(t, "POST", "/agents", e.bundle("PAY-103"), nil)
	st := e.waitState(t, "PAY-103", api.StatePushFailed)
	if !strings.Contains(st.Message, "push failed") || !strings.Contains(st.Message, "rejected by test") {
		t.Fatalf("message: %q", st.Message)
	}
	allow()
	if code := e.do(t, "POST", "/agents/PAY-103/publish", nil, nil); code != 200 {
		t.Fatalf("retry: %d", code)
	}
	st = e.waitState(t, "PAY-103", api.StatePushed)
	git(t, "-C", e.repo, "rev-parse", st.Branch) // branch is on the remote now
	// Retrying again is refused once pushed.
	if code := e.do(t, "POST", "/agents/PAY-103/publish", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("second retry: %d", code)
	}
}

func TestOneTicketPerRepo(t *testing.T) {
	gate := make(chan struct{})
	e := setup(t, gate)
	e.do(t, "POST", "/agents", e.bundle("PAY-101"), nil)
	e.waitState(t, "PAY-101", api.StateCoding)

	// A second ticket on the same repo is blocked with a clear message.
	var apiErr api.Error
	if code := e.do(t, "POST", "/agents", e.bundle("PAY-104"), &apiErr); code != http.StatusConflict ||
		!strings.Contains(apiErr.Error, "is being worked on by PAY-101") {
		t.Fatalf("same repo: %d %q", code, apiErr.Error)
	}
	// A different repo is fine.
	other := e.bundle("LED-220")
	other.Repo.URL = e.newRepo(t, "ledger-service")
	if code := e.do(t, "POST", "/agents", other, nil); code != http.StatusCreated {
		t.Fatalf("other repo: %d", code)
	}

	// Once PAY-101 is pushed, its repo is free again.
	close(gate)
	e.waitState(t, "PAY-101", api.StatePushed)
	e.waitState(t, "LED-220", api.StatePushed)
	if code := e.do(t, "POST", "/agents", e.bundle("PAY-104"), &apiErr); code != http.StatusCreated {
		t.Fatalf("after release: %d %q", code, apiErr.Error)
	}
	e.waitState(t, "PAY-104", api.StatePushed)
}

func TestFailedPushHoldsRepoUntilStopped(t *testing.T) {
	e := setup(t, nil)
	rejectPushes(t, e.repo)
	e.do(t, "POST", "/agents", e.bundle("PAY-105"), nil)
	st := e.waitState(t, "PAY-105", api.StatePushFailed)
	if code := e.do(t, "POST", "/agents", e.bundle("PAY-106"), nil); code != http.StatusConflict {
		t.Fatalf("repo should stay held for retry: %d", code)
	}
	// Stop gives up on pushing: repo freed, clone kept for inspection.
	if code := e.do(t, "POST", "/agents/PAY-105/stop", nil, &st); code != 200 || st.State != api.StateStopped {
		t.Fatalf("stop: %d %+v", code, st)
	}
	if _, err := os.Stat(filepath.Join(st.RunDir, "workspace")); err != nil {
		t.Fatalf("clone should be kept: %v", err)
	}
	if code := e.do(t, "POST", "/agents", e.bundle("PAY-106"), nil); code != http.StatusCreated {
		t.Fatalf("after stop: %d", code)
	}
}
