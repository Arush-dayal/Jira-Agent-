// Package tools is the broker between the model and the system. An agent can
// read and write files inside its clone, search them, run bash commands there
// (clean env, scratch HOME, timeout), and optionally download files. Windows only for now.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentd/internal/llm"
)

const (
	maxOutput   = 6 << 10 // bytes of command output or file content returned to the model (small context window)
	maxDownload = 5 << 20
)

// Policy is what one agent may do: the TUI's grant.
type Policy struct {
	AllowWrite    bool
	AllowBash     bool
	AllowDownload bool
	Timeout       time.Duration
}

type job struct {
	cancel context.CancelFunc
	out    *capped
	done   chan struct{}
}

type Broker struct {
	Dir    string // absolute clone path
	Home   string // scratch HOME for commands: no git or ssh credentials live here
	Policy Policy

	mu   sync.Mutex
	jobs map[int]*job
	next int
}

// Specs are the tool definitions sent to the model.
func (b *Broker) Specs() []llm.Tool {
	t := func(name, desc, params string) llm.Tool {
		return llm.Tool{Type: "function", Function: llm.ToolSpec{Name: name, Description: desc, Parameters: json.RawMessage(params)}}
	}
	path := `{"type":"object","properties":{"path":{"type":"string","description":"relative to the repo root"}},"required":["path"]}`
	specs := []llm.Tool{
		t("list_files", "List files in a directory of the repo.", path),
		t("read_file", "Read a text file. Use start/end (1-based lines) for large files.",
			`{"type":"object","properties":{"path":{"type":"string"},"start":{"type":"integer"},"end":{"type":"integer"}},"required":["path"]}`),
		t("grep", "Search files for a regular expression. Returns path:line:text.",
			`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string","description":"directory or file, default repo root"}},"required":["pattern"]}`),
	}
	if b.Policy.AllowWrite {
		specs = append(specs,
			t("write_file", "Create or overwrite a file with the full new content.",
				`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`),
			t("edit_file", "Replace one exact occurrence of old with new in a file. Cheaper than write_file for small changes.",
				`{"type":"object","properties":{"path":{"type":"string"},"old":{"type":"string"},"new":{"type":"string"}},"required":["path","old","new"]}`))
	}
	if b.Policy.AllowBash {
		specs = append(specs,
			t("bash", "Run a bash command in the repo root (go build/test/vet, gofmt, git status/diff/log, ...). Git cannot change state: you cannot add, commit, push or checkout. With background=true it starts a job and returns its id.",
				`{"type":"object","properties":{"command":{"type":"string"},"background":{"type":"boolean"}},"required":["command"]}`),
			t("job_kill", "Kill a background job started with bash and return its last output.",
				`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}`))
	}
	if b.Policy.AllowDownload {
		specs = append(specs, t("download", "Download an http(s) URL into a file in the repo (max 5 MB).",
			`{"type":"object","properties":{"url":{"type":"string"},"path":{"type":"string"}},"required":["url","path"]}`))
	}
	if _, err := exec.LookPath("gopls"); err == nil {
		specs = append(specs, t("lsp", "Go language server lookups. action: symbols (list symbols in a file), definition or references (need line and col, 1-based).",
			`{"type":"object","properties":{"action":{"type":"string","enum":["symbols","definition","references"]},"path":{"type":"string"},"line":{"type":"integer"},"col":{"type":"integer"}},"required":["action","path"]}`))
	}
	return specs
}

// Call runs one tool call and returns text for the model and a one-line log summary.
// Errors are returned as text too, so the model can correct itself.
func (b *Broker) Call(ctx context.Context, name, args string) (string, string) {
	var a struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		Command    string `json:"command"`
		Background bool   `json:"background"`
		Pattern    string `json:"pattern"`
		Start      int    `json:"start"`
		End        int    `json:"end"`
		Old        string `json:"old"`
		New        string `json:"new"`
		URL        string `json:"url"`
		ID         int    `json:"id"`
		Action     string `json:"action"`
		Line       int    `json:"line"`
		Col        int    `json:"col"`
	}
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return "error: arguments are not valid JSON", "bad arguments for " + name
	}
	refuse := func(err error, what string) (string, string) { return "error: " + err.Error(), what }
	switch name {
	case "list_files":
		p, err := b.resolve(a.Path)
		if err != nil {
			return refuse(err, "list "+a.Path+" refused")
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return refuse(err, "list "+a.Path+" failed")
		}
		var out []string
		for _, e := range entries {
			if e.Name() == ".git" {
				continue
			}
			if e.IsDir() {
				out = append(out, e.Name()+"/")
			} else {
				out = append(out, e.Name())
			}
		}
		return clip(strings.Join(out, "\n")), "list " + a.Path
	case "read_file":
		p, err := b.resolve(a.Path)
		if err != nil {
			return refuse(err, "read "+a.Path+" refused")
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return refuse(err, "read "+a.Path+" failed")
		}
		s := string(data)
		if a.Start > 0 || a.End > 0 {
			s = lineRange(s, a.Start, a.End)
		}
		return clip(s), "read " + a.Path
	case "grep":
		out, err := b.grep(a.Pattern, a.Path)
		if err != nil {
			return refuse(err, "grep "+a.Pattern+" failed")
		}
		return out, "grep " + a.Pattern
	case "write_file":
		if !b.Policy.AllowWrite {
			return "error: writing is not permitted", "write " + a.Path + " refused"
		}
		p, err := b.resolve(a.Path)
		if err != nil {
			return refuse(err, "write "+a.Path+" refused")
		}
		old, _ := os.ReadFile(p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return refuse(err, "write "+a.Path+" failed")
		}
		if err := os.WriteFile(p, []byte(a.Content), 0o644); err != nil {
			return refuse(err, "write "+a.Path+" failed")
		}
		return "ok", fmt.Sprintf("write %s (%d -> %d lines)", a.Path, lines(string(old)), lines(a.Content))
	case "edit_file":
		if !b.Policy.AllowWrite {
			return "error: writing is not permitted", "edit " + a.Path + " refused"
		}
		p, err := b.resolve(a.Path)
		if err != nil {
			return refuse(err, "edit "+a.Path+" refused")
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return refuse(err, "edit "+a.Path+" failed")
		}
		if a.Old == "" || strings.Count(string(data), a.Old) != 1 {
			return "error: old must match exactly one place in the file", "edit " + a.Path + " no unique match"
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(data), a.Old, a.New, 1)), 0o644); err != nil {
			return refuse(err, "edit "+a.Path+" failed")
		}
		return "ok", "edit " + a.Path
	case "bash":
		if !b.Policy.AllowBash {
			return "error: bash is not permitted", "bash refused"
		}
		return b.bash(ctx, a.Command, a.Background)
	case "job_kill":
		if !b.Policy.AllowBash {
			return "error: bash is not permitted", "job_kill refused"
		}
		return b.killJob(a.ID)
	case "download":
		if !b.Policy.AllowDownload {
			return "error: download is not permitted", "download refused"
		}
		n, err := b.download(ctx, a.URL, a.Path)
		if err != nil {
			return refuse(err, "download "+a.URL+" failed")
		}
		return fmt.Sprintf("ok, %d bytes saved to %s", n, a.Path), "download " + a.URL
	case "lsp":
		return b.lsp(ctx, a.Action, a.Path, a.Line, a.Col)
	}
	return "error: unknown tool " + name, "unknown tool " + name
}

// gitWrite matches git subcommands that change state or reach the remote. This is a
// guardrail for the model's honest mistakes; the real barrier is that commands run
// with a scratch HOME and no system git config, so no credentials are available.
var gitWrite = regexp.MustCompile(`\bgit\b[^;&|\n]*\b(push|commit|checkout|switch|remote|config|reset|add|merge|rebase|fetch|pull|clone|restore|rm|stash|tag)\b`)

func (b *Broker) bash(ctx context.Context, command string, background bool) (string, string) {
	short := oneLine(command)
	if strings.TrimSpace(command) == "" {
		return "error: command is empty", "bash empty"
	}
	if gitWrite.MatchString(command) {
		return "error: git cannot change state here; the backend adds, commits and pushes for you", "bash " + short + " refused (git)"
	}
	if background {
		id, err := b.startJob(command)
		if err != nil {
			return "error: " + err.Error(), "bash " + short + " failed"
		}
		return fmt.Sprintf("started job %d", id), fmt.Sprintf("bash %q started job %d", short, id)
	}
	out, code, err := b.exec(ctx, bashPath(), "-c", command)
	summary := fmt.Sprintf("bash %q exit=%d", short, code)
	if err != nil {
		return "error: " + err.Error() + "\n" + out, summary + " " + err.Error()
	}
	return fmt.Sprintf("exit code %d\n%s", code, out), summary
}

// command builds an exec.Cmd in the clone with the clean env. Cancelling ctx kills the whole process tree.
func (b *Broker) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = b.Dir
	cmd.Env = b.env()
	cmd.Cancel = func() error { return killTree(cmd.Process.Pid) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// killTree ends a process and its children (Windows has no process groups to signal).
func killTree(pid int) error {
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// exec runs a command to completion with the policy timeout and capped output.
func (b *Broker) exec(ctx context.Context, name string, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, b.Policy.Timeout)
	defer cancel()
	cmd := b.command(ctx, name, args...)
	var out capped
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), -1, fmt.Errorf("timed out after %s", b.Policy.Timeout)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.String(), exit.ExitCode(), nil
	}
	if err != nil {
		return out.String(), -1, err
	}
	return out.String(), 0, nil
}

// RunArgv runs an argv list (no shell). The backend uses it for the test command.
func (b *Broker) RunArgv(ctx context.Context, argv []string) (string, int, error) {
	if len(argv) == 0 {
		return "", -1, errors.New("empty command")
	}
	return b.exec(ctx, argv[0], argv[1:]...)
}

func (b *Broker) startJob(command string) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := b.command(ctx, bashPath(), "-c", command)
	j := &job{cancel: cancel, out: &capped{}, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = j.out, j.out
	if err := cmd.Start(); err != nil {
		cancel()
		return 0, err
	}
	go func() { cmd.Wait(); close(j.done) }()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.jobs == nil {
		b.jobs = map[int]*job{}
	}
	b.next++
	b.jobs[b.next] = j
	return b.next, nil
}

func (b *Broker) killJob(id int) (string, string) {
	b.mu.Lock()
	j, ok := b.jobs[id]
	delete(b.jobs, id)
	b.mu.Unlock()
	if !ok {
		return "error: no such job", fmt.Sprintf("job_kill %d: no such job", id)
	}
	j.cancel()
	select {
	case <-j.done:
	case <-time.After(6 * time.Second):
	}
	return "killed. last output:\n" + j.out.String(), fmt.Sprintf("job_kill %d", id)
}

// Close kills any background jobs still running when the agent ends.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, j := range b.jobs {
		j.cancel()
		delete(b.jobs, id)
	}
}

var bashOnce sync.Once
var bashBin string

// bashPath prefers Git for Windows' bash: a bare "bash" on Windows can be the WSL launcher.
func bashPath() string {
	bashOnce.Do(func() {
		if p := os.Getenv("AGENTD_BASH"); p != "" {
			bashBin = p
			return
		}
		for _, p := range []string{`C:\Program Files\Git\bin\bash.exe`, `C:\Program Files (x86)\Git\bin\bash.exe`} {
			if _, err := os.Stat(p); err == nil {
				bashBin = p
				return
			}
		}
		bashBin = "bash"
	})
	return bashBin
}

// env passes through only what builds need; secrets like AGENTD_MODEL_KEY are not inherited.
// HOME is a scratch folder and the system git config is off, so git has no credentials.
func (b *Broker) env() []string {
	env := []string{"HOME=" + b.Home, "TMPDIR=" + b.Home, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	for _, k := range []string{"PATH", "SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "TEMP", "TMP", "LOCALAPPDATA",
		"LANG", "GOROOT", "GOPATH", "GOMODCACHE", "GOCACHE", "GOPROXY", "GOFLAGS", "GONOSUMDB", "GOPRIVATE", "GOTOOLCHAIN"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// resolve maps a model-supplied path into the clone, rejecting escapes and .git.
func (b *Broker) resolve(rel string) (string, error) {
	if rel == "" {
		rel = "."
	}
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", errors.New("path must be relative")
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes the repo")
	}
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return "", errors.New(".git is off limits")
		}
	}
	full := filepath.Join(b.Dir, clean)
	// Follow symlinks on the deepest existing part, then check it is still inside.
	existing := full
	for {
		if _, err := os.Lstat(existing); err == nil || !errors.Is(err, fs.ErrNotExist) {
			break
		}
		existing = filepath.Dir(existing)
	}
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(b.Dir)
	if err != nil {
		return "", err
	}
	if real != root && !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return "", errors.New("path escapes the repo")
	}
	return full, nil
}

// ReadFile returns a whole file inside the clone (path rules apply, symlinks out are refused).
// The backend uses it for the repo's AGENT.md; the caller caps the size.
func (b *Broker) ReadFile(rel string) (string, error) {
	p, err := b.resolve(rel)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	return string(data), err
}

// grep walks the clone (skipping .git) and returns up to 100 matching lines.
func (b *Broker) grep(pattern, rel string) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", err
	}
	start, err := b.resolve(rel)
	if err != nil {
		return "", err
	}
	var out []string
	filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out) >= 100 || !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > 1<<20 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		shown, _ := filepath.Rel(b.Dir, p)
		for i, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				out = append(out, fmt.Sprintf("%s:%d:%s", filepath.ToSlash(shown), i+1, strings.TrimRight(line, "\r")))
				if len(out) >= 100 {
					break
				}
			}
		}
		return nil
	})
	if len(out) == 0 {
		return "no matches", nil
	}
	return clip(strings.Join(out, "\n")), nil
}

func (b *Broker) download(ctx context.Context, url, rel string) (int64, error) {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return 0, errors.New("only http and https URLs are allowed")
	}
	p, err := b.resolve(rel)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("server answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return 0, err
	}
	if len(data) > maxDownload {
		return 0, errors.New("file is larger than 5 MB")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return 0, err
	}
	return int64(len(data)), os.WriteFile(p, data, 0o644)
}

// lsp asks gopls (if installed) about a Go file. Paths are checked like any other.
func (b *Broker) lsp(ctx context.Context, action, rel string, line, col int) (string, string) {
	p, err := b.resolve(rel)
	if err != nil {
		return "error: " + err.Error(), "lsp " + rel + " refused"
	}
	var args []string
	switch action {
	case "symbols":
		args = []string{"symbols", p}
	case "definition", "references":
		args = []string{action, fmt.Sprintf("%s:%d:%d", p, line, col)}
	default:
		return "error: action must be symbols, definition or references", "lsp bad action"
	}
	out, code, err := b.exec(ctx, "gopls", args...)
	if err != nil || code != 0 {
		return fmt.Sprintf("error: gopls exit %d %v\n%s", code, err, out), "lsp " + action + " failed"
	}
	return strings.ReplaceAll(out, b.Dir+string(filepath.Separator), ""), "lsp " + action + " " + rel
}

func clip(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	return s[:maxOutput] + "\n[truncated]"
}

func lineRange(s string, start, end int) string {
	ls := strings.Split(s, "\n")
	if start < 1 {
		start = 1
	}
	if end < 1 || end > len(ls) {
		end = len(ls)
	}
	if start > end {
		return ""
	}
	var b strings.Builder
	for i := start; i <= end; i++ {
		fmt.Fprintf(&b, "%d: %s\n", i, ls[i-1])
	}
	return b.String()
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}

func lines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// capped keeps the last bytes of command output (failures are at the end). Safe for
// a background job that is written to while it is read.
type capped struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buf.Write(p)
	if c.buf.Len() > 2*maxOutput {
		tail := append([]byte(nil), c.buf.Bytes()[c.buf.Len()-maxOutput:]...)
		c.buf.Reset()
		c.buf.Write(tail)
	}
	return len(p), nil
}

func (c *capped) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.buf.String()
	if len(s) > maxOutput {
		return "[earlier output dropped]\n" + s[len(s)-maxOutput:]
	}
	return s
}
