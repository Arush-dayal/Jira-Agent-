# agentd (jira-backend)

Backend for the Jira agent. Listens on a Unix socket for the TUI and runs one agent
goroutine per ticket, at most 7 at once and at most one ticket per repo. It only answers
requests: status and logs reach the TUI when the user asks for them, never on a timer.
Go module name `agentd`; needs Go 1.23+ (viper) and, on Windows, Git for Windows.

## How it works

- **Orchestrator** (central service): keeps a map of repo → ticket. A ticket on a repo that
  is already being worked on is refused (409) with
  `repo … is being worked on by PAY-101`, which the TUI shows.
- **Git flow:**
  1. orchestrator: `git clone --single-branch --branch <base_branch> <repo> <run>/workspace`,
     then `git checkout -b agent/<run-id>`
  2. agent: edits files; the backend runs the tests; the agent runs `git add -A` and `git commit`
  3. orchestrator: `git push origin agent/<run-id>`, deletes the clone, frees the repo
- Every git command runs through `exec.Command`, like a shell would, using the server
  user's own git credentials (credential helper or SSH key). No token is configured in
  agentd. Only the orchestrator's commands talk to the remote.
- **Small context window (about 30k tokens).** Each model call is kept under ~20k tokens:
  tool results are capped, the token count is taken from the gateway's `usage` field, and
  when the history grows the old messages are replaced by a model-written
  `<progress_notes>` summary (the last 6 messages are kept). Details in `ARCHITECTURE.md`.

- **Agent.md.** Each agent has `<run>/Agent.md`, the architecture of its repo, put into the
  system message on every call (capped at ~2k tokens, re-read each step). It comes from the
  repo's own `AGENT.md`, else a cached overview in `~/.agentd/repo-notes/`, else the model
  writes it first using read-only tools. Delete the cache file to regenerate it.

## Run (Windows, PowerShell)

    cd jira-backend
    # edit config.yaml: models (enable one), base_branch, allowed_repos
    $env:AGENTD_MODEL_KEY = "..."          # gateway key, if your gateway needs one
    go run ./cmd -config config.yaml       # or: go build -o agentd.exe ./cmd

Check first that `git clone <repo>` and `git push` work for this user without prompts.

Flags: `-config` (default config.yaml), `-socket` (default ~/.agentd/agentd.sock),
`-data` (runs, each with its clone while active; default ~/.agentd), `-max` (default 7).
Stop with Ctrl+C: agents are stopped and the socket is removed.

## Config (config.yaml)

    base_branch: main
    allowed_repos:
      - https://github.com/YOUR-ORG/payments-api.git
      - https://github.com/YOUR-ORG/ledger-service.git
    models:
      - {id: gateway, endpoint: "http://gateway.local:8000/v1", model: qwen-coder, enabled: false}
      - {id: ollama,  endpoint: "http://localhost:11434/v1", model: qwen2.5-coder:7b, enabled: true}

- `base_branch`: the branch the orchestrator clones; agent branches start from it
  (defaults to `develop` if omitted).
- `allowed_repos`: the TUI sends the repo URL, so only these are accepted. They must match
  the TUI's epic → repo map.
- `models`: OpenAI-compatible endpoints (the client posts to `<endpoint>/chat/completions`).
  The first entry with `enabled: true` is used. None enabled is an error; several enabled
  is fine, the first one wins. The model must support tool calls. For Ollama set
  `OLLAMA_CONTEXT_LENGTH` to at least 24576, since its default window is 4096.
- Optional per model: `api_key_env` (name of the env var holding the bearer token, default
  `AGENTD_MODEL_KEY`), `headers` (extra request headers, e.g. `Isoquant-ZDR: required`) and
  `reasoning_effort` (sent as is),
  `max_tokens` (longest reply, thinking included; default 2048, at most 8192). The token itself is never in the file.
- Viper lowercases header names; HTTP treats them as the same header.
- Unknown keys are an error. `go run ./cmd -config config.yaml -check` sends a plain chat and
  a tool-call request to the enabled model, prints token usage and exits; run it first.

## API (HTTP over the socket)

| Request | Does |
|---|---|
| `GET /agents` | all agents and their state |
| `POST /agents` (body: bundle) | start an agent; 409 if the ticket or its repo is busy, 429 if 7 are running |
| `GET /agents/{ticket}` | one agent's status |
| `GET /agents/{ticket}/logs?tail=100` | last lines of its log: clone, steps, tool calls, tests, commit, push |
| `POST /agents/{ticket}/pause` | pause at the next step (a running command finishes first) |
| `POST /agents/{ticket}/resume` | continue |
| `POST /agents/{ticket}/stop` | cancel; repo freed, clone kept. On `push_failed`: give up the push |
| `POST /agents/{ticket}/publish` | retry the push of a run in `push_failed` |

The TUI has commands for start, agents, status and logs. For pause, resume, stop and publish
use curl (on Windows 10+ the real `curl.exe`, not the PowerShell alias):

    curl.exe --unix-socket %USERPROFILE%\.agentd\agentd.sock http://x/agents
    curl.exe --unix-socket %USERPROFILE%\.agentd\agentd.sock -X POST http://x/agents/PAY-101/stop

## Bundle (sent by the TUI)

    {
      "ticket": {
        "key": "PAY-101", "summary": "...", "epic_id": "PAY-EPIC-1", "description": "...",
        "assignee": "ash", "jira_url": "https://jira-uat.example.internal/browse/PAY-101"
      },
      "repo":   {"url": "https://github.com/YOUR-ORG/payments-api.git"},
      "tools": {"allow_write": true, "allow_bash": true, "allow_download": false,
                "test": ["go","test","./..."]},
      "limits": {"max_steps": 40, "max_test_rounds": 3, "command_timeout_sec": 600}
    }

Unknown fields are rejected. `tools.test` is an argv list the backend runs itself to verify
the work.

## Tools the model gets

| Tool | When |
|---|---|
| `list_files`, `read_file` (with `start`/`end`), `grep` | always; paths stay inside the clone |
| `write_file`, `edit_file` | `allow_write` |
| `bash` (optionally in the background), `job_kill` | `allow_bash`; `bash -c` from Git for Windows (set `AGENTD_BASH` to override); git commands that change state are refused and there is no git credential in its environment |
| `download` | `allow_download`; http(s) only, 5 MB |
| `lsp` | only if `gopls` is on PATH |

## States

    preparing       orchestrator: clone base branch, create agent/<run-id>
    coding          model ⇄ tools
    testing         when the model says it is done, the backend runs tools.test itself;
                    on failure the output goes back to the model (up to max_test_rounds)
    committed       agent: git add + git commit on agent/<run-id>
    pushing         orchestrator: git push
    pushed          finished; clone deleted, repo freed
    push_failed     finished; repo and clone kept; retry with publish, or stop to free the repo
    done            finished with no changes, nothing pushed; clone deleted, repo freed
    failed/stopped  repo freed; clone kept for inspection (delete the run folder when done)
    paused

Per run, under ~/.agentd/runs/<ticket>/<run-id>/: `bundle.json`, `agent.log` (events and
token counts), `Agent.md`, `response.log` (every model reply exactly as returned, with tool calls),
`notes.txt` (latest progress notes, if the context was compressed), `test.log`,
`diff.log` (the diff of every file change as it happens, then a last entry `COMMITTED` or
`NOT COMMITTED: <reason>`), `changes.patch`, and `workspace/` (the clone) while it is kept.

## Layout

    cmd/                    main: config, socket, flags, shutdown
    config.yaml             models, base_branch, allowed_repos (placeholders: edit before use)
    internal/api/           bundle and status types shared with the TUI
    internal/server/        HTTP handlers (+ end-to-end tests)
    internal/orchestrator/  agents (max 7, one per ticket), repo → ticket map, clone, push, cleanup
    internal/agent/         per-ticket loop, context.go (token window, rolling summary), pause/resume/stop, logs, add + commit
    internal/tools/         broker: file tools, grep, bash, jobs, download, lsp; path checks, clean env, timeouts
    internal/workspace/     git via exec.Command: Clone, NewBranch, Push, Remove (orchestrator), Commit and diff.log snapshots (agent)
    internal/config/        config.yaml (viper), model choice, allowed repo check
    internal/llm/           OpenAI-compatible chat client with tool calls and usage

## Limits of this version

- No sandbox. `bash` runs as your user and can read or write outside the clone and use the
  network; only git state changes are blocked (a text guard plus no credentials). Use only
  for internal tickets until a sandbox exists.
- Windows only for now: process trees are killed with `taskkill`, and `bash` is Git Bash.
- `git add -A` commits whatever is in the clone, including a binary the model left behind.
- State lives in memory: after a backend restart, earlier runs are not listed and repos
  are free again (run folders remain on disk).
- Not yet handled: a stop during the push phase, a stop racing a publish, and shutting down
  mid-push. A request the gateway rejects as too long fails the run (no retry yet).
- Tests use local bare repos as the remote, including a rejected push; the first real run
  is the first test against GitHub and your model gateway.
