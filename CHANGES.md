# Change log: make 2 tickets on 2 GitHub repos work (Windows only, 30k-context model)

Every change made for this task. Target: Windows only for tools, build and tests.

## Decisions (from the user)
- TUI gets start/agents/status/logs commands that talk to agentd over the Unix socket.
- Windows only for now (no Linux port); `bash` = Git Bash from Git for Windows.
- Model gets a `bash` tool; git is read-only for it (guard + credential-less scratch HOME).
- Model context window is ~30k tokens, so history is trimmed before every call.

## jira-backend (module `agentd`)

| File | Change |
|---|---|
| `internal/tools/tools.go` | Rewritten. Removed argv allowlist (`Intersect`, `Allowed`, `run_command`) and the Linux-only `syscall.Setpgid/Kill`. New tools: `grep`, `edit_file`, `bash` (+ `background`), `job_kill`, `download` (flag-gated, 5 MB, http/https), `lsp` (only offered if `gopls` is on PATH). `read_file` takes `start`/`end` lines. Process trees are killed with `taskkill /T /F`. `bash` uses Git for Windows' `bash.exe` (override with `AGENTD_BASH`). Git write guard (`push/commit/checkout/...`) plus scratch `HOME`, `GIT_CONFIG_NOSYSTEM=1`. `env()` now passes the Windows variables Go and git need. `resolve()` also rejects drive letters and is case-insensitive for `.git`. Output cap 64 KB → 6 KB. **Bug fix:** `capped.String()` now keeps the tail of output, not the head. `RunArgv` runs the backend's test command (no shell). |
| `internal/agent/agent.go` | `Deps.Ceiling` removed. Broker built from `AllowWrite/AllowBash/AllowDownload`. Test command run via `broker.RunArgv`. `trim()` called before each model call. Test-failure feedback 8000 → 3000 chars. System prompt tells the model the window is small. Ticket description capped at 6000 chars; `</ticket>` escaped in key, epic, summary and description. Background jobs killed when the run ends. **Bug fix:** log file is opened per write (was held open for the agent's life; on Windows that blocked deleting run folders and failed tests). Removed unused `short()`. |
| `internal/agent/context.go` (new) | `trim`/`size`: 4 chars ≈ 1 token, budget ~20k tokens. Replaces old tool output with `[elided…]`, then old tool-call arguments, never removes a message, keeps system, ticket and last 6 messages. |
| `internal/api/api.go` | `Tools`: removed `Commands`; added `AllowBash`, `AllowDownload`. **Wire change, mirrored in `jira-tui/internal/backend/client.go`.** |
| `internal/llm/llm.go` | Request now sends `max_tokens: 2048`. |
| `internal/workspace/workspace.go` | `core.hooksPath=/dev/null` → `NUL`. |
| `cmd/main.go` | Removed `defaultCeiling`, the `-ceiling` flag and its JSON import. Socket `Chmod` is best effort (Windows). |
| `agentd.example.json` | Placeholders for the model endpoint/name, `base_branch`, and two GitHub repos. **This overwrote an existing file of the same name**; check it. |
| `internal/tools/tools_test.go` | Rewritten for the new tools: paths, file tools, bash and git guard, timeout and background jobs, tail truncation. |
| `internal/agent/context_test.go` (new) | `trim` test. |
| `internal/server/server_test.go` | Fake model now calls `bash` with `git push` (must be refused); test command is `cmd /c type hello.txt`; `Ceiling`/`Commands` removed; gofmt. |

## jira-tui (module `jira-tui`)

| File | Change |
|---|---|
| `internal/backend/client.go` (new) | HTTP-over-Unix-socket client for agentd and copies of the wire types. `API` interface for tests. |
| `internal/tui/model.go` | `Deps.Agentd` and `Deps.Test`. New commands `start [KEY]`, `agents`, `status [KEY]`, `logs [KEY]` (async, no polling) and help text. `start` builds the bundle from the Jira ticket and epic→repo URL. |
| `internal/tui/styles.go` | `agentStyle` for agent states. |
| `internal/tui/agentd_test.go` (new) | Two tickets → two repos, same-repo conflict, unmapped epic, status/logs. |
| `cmd/main.go` | New `-socket` and `-test` flags. |
| `internal/repo/repo.go` | `PAY-EPIC-1` and `LED-EPIC-7` now point at `https://github.com/YOUR-ORG/...`. **You must replace these** with your repos and put the same URLs in `allowed_repos`. |

## Verification run
- `jira-backend`: `gofmt -l`, `go vet`, `go test ./...` pass. `-race` was not run: it needs cgo, which this machine does not have.
- `jira-tui`: `gofmt -l`, `go vet`, `go test ./...` pass.
- Not run: a real model gateway, a real GitHub push, Git Bash path behaviour with your install, `gopls` tool.

## Known remaining gaps (not changed, on purpose)
- `bash` is not sandboxed: it can read or write outside the clone and use the network. Only git state changes are blocked, by the guard and the empty HOME.
- Stop during the push phase, Stop vs publish race, shutdown during push, server-side limit caps (from the earlier review).
- `git add -A` still commits any binary the model leaves in the repo.
- `CLAUDE.md`, `README.md` and `ARCHITECTURE.md` are still partly out of date (names `agentd/`, `cmd/agentd`, the old allowlist invariants).

## Round 2: rolling summary, real token counts, response log

| File | Change |
|---|---|
| `jira-backend/internal/llm/llm.go` | `Chat` now returns `(Message, Usage, error)` and takes `maxTokens`. Parses `usage` from the response. `tools` is omitted when empty (summary call). |
| `jira-backend/internal/agent/context.go` | Rewritten. `window` estimates tokens (4 chars/token to start) and recalibrates from the gateway's `prompt_tokens` (clamped 1.5-6; no usage = unchanged). Tool-spec size is counted for real. `compress` replaces old middle messages with one `<progress_notes>` message written by the model (system, ticket and last 6 messages kept; the cut never splits a tool call from its replies; an earlier note is merged). `trim` kept as fallback. |
| `jira-backend/internal/agent/agent.go` | `fit()` runs before every model call: compress if over 20k tokens, else/also trim. Summary failure never fails the run. Notes saved to `<run dir>/notes.txt`. `logResponse()` appends every raw model reply (content and tool calls) plus token usage to `<run dir>/response.log` (named `.log`, not `response.go`; rename if you want something else). `agent.log` now has a prompt/completion token line per step. System prompt explains `<progress_notes>`. |
| `jira-backend/internal/agent/context_test.go` | Rewritten: trim, token calibration and clamping, compress (pairs kept, merge, failure, nothing to do). |
| `jira-backend/internal/server/server_test.go` | `TestFullFlow` checks `response.log`. |

Verification: `gofmt`, `go vet`, `go test ./...` pass in `jira-backend` (no `-race`: no cgo). Not run against a real gateway.

## Round 3: config.yaml for both programs (viper)

| File | Change |
|---|---|
| `jira-backend/config.yaml` (new) | `base_branch`, `allowed_repos`, and a `models:` list (`id`, `endpoint`, `model`, `enabled`). Ships with a disabled `gateway` entry and an enabled `ollama` entry; edit before use. Replaces `agentd.json`. |
| `jira-backend/agentd.example.json` | Deleted (replaced by `config.yaml`). |
| `jira-backend/internal/config/config.go` | Rewritten with viper (`UnmarshalExact`, so unknown keys are errors). `Config.Model()` returns the first model with `enabled: true`; none enabled is an error; several enabled use the first. Missing endpoint/model on the enabled entry is an error. |
| `jira-backend/internal/config/config_test.go` (new) | enabled pick, none enabled, several enabled, bad files. |
| `jira-backend/cmd/main.go` | `-config` default is now `config.yaml`; uses `cfg.Model()`; startup log shows the chosen model and endpoint. |
| `jira-tui/config.yaml` (new) | `jira.endpoint`. |
| `jira-tui/internal/config/` (new) | viper loader and tests; endpoint must be http(s). |
| `jira-tui/cmd/main.go`, `internal/tui/model.go` | New `-config` flag (default `config.yaml`); endpoint is passed in `Deps.JiraEndpoint` and shown in the banner. Tickets still come from the mock; the real Jira client is not written yet. |
| both `go.mod`/`go.sum` | Added `github.com/spf13/viper` (user chose viper). **Go version in both modules rose from 1.22 to 1.23.0 with toolchain 1.24.5 because viper requires it.** agentd is no longer stdlib-only; update CLAUDE.md invariant 8. |

Verification: `gofmt`, `go vet`, `go test ./...` pass in both modules (no `-race`: no cgo).

## Round 4: docs brought up to date

`CLAUDE.md` (rewritten: layout, commands, invariants 1, 4, 8, 11, 12, testing, known gaps), `ARCHITECTURE.md` (Windows target, config.yaml, new tools, context window section, run folder files, TUI commands as built, security model, running it, not-built list), `jira-backend/README.md` and `jira-tui/README.md` (rewritten). Corrected earlier doc errors: `agentd/` and `cmd/agentd` paths, the missing `AGENTD-2C-DESIGN.md` (now noted as absent), `-jira-url` flag (does not exist), TUI `pause/resume/stop/publish` commands (not built), "calls GET /agents at startup" (not built).

## Round 5: Agent.md (repo architecture) injected on every call

| File | Change |
|---|---|
| `jira-backend/internal/agent/agentmd.go` (new) | `ensureAgentMD`: the repo's own `AGENT.md`, else cached `<data>/repo-notes/<repo>.md`, else the model explores the clone (read-only tools, up to 12 steps) and writes an overview. Saved as `<run dir>/Agent.md` (outside the clone). `refreshSystem` re-reads it before every model call into `msgs[0]` inside `<repo_architecture>` tags, capped at ~2k tokens. Failures never fail the run. |
| `jira-backend/internal/agent/agent.go` | `Deps.NotesDir`; calls `ensureAgentMD` after the clone and `refreshSystem` each step; system prompt mentions `<repo_architecture>`. |
| `jira-backend/internal/tools/tools.go` | New `Broker.ReadFile` (path-checked) used to read the repo's own AGENT.md safely. |
| `jira-backend/cmd/main.go` | `NotesDir` = `<data>/repo-notes`. |
| `jira-backend/internal/agent/agentmd_test.go` (new) | cap, key, repo file wins, generation is read-only and cached, failure is not fatal, edits picked up. |
| `jira-backend/internal/server/server_test.go` | Fake model answers the exploration call; `TestFullFlow` checks `Agent.md`, injection into the system message, and that a second run reuses the cache. |
| `ARCHITECTURE.md`, `jira-backend/README.md`, `CLAUDE.md` | Documented. |

Verification: `gofmt`, `go vet`, `go test ./...` pass in `jira-backend` (no `-race`).

## Round 6: isoquant model support and `-check`

| File | Change |
|---|---|
| `jira-backend/internal/config/config.go`, `internal/api/api.go` | Per-model `api_key_env`, `headers`, `reasoning_effort`. |
| `jira-backend/internal/llm/llm.go` | Client sends the extra headers and `reasoning_effort`. |
| `jira-backend/cmd/main.go`, `cmd/check.go` (new) | Bearer token read from the env var named by `api_key_env`; warning if empty. New `-check` flag: plain chat plus a tool-call request against the enabled model, prints usage, exits. |
| `jira-backend/config.yaml` | New enabled `isoquant` entry (`https://api.isoquant.ai/v1`, `deepseek-v4.1-flash`, `Isoquant-ZDR: required`, `reasoning_effort: high`, key from `ISOQUANT_API_KEY`); ollama now disabled. |
| `jira-backend/internal/config/config_test.go`, `README.md` | Test and docs for the new keys. |

Not verified live: the key was not available to this session (see the chat), so only the unauthenticated 401 from the gateway was observed.

## Round 7: diff.log

| File | Change |
|---|---|
| `jira-backend/internal/workspace/workspace.go` | New `ShowHead` (`git show --stat --patch HEAD`, local and read-only). |
| `jira-backend/internal/agent/agent.go` | `logCommit` appends each local commit (time, branch, hash, message, file stats, diff) to `<run dir>/diff.log`. Nothing is written if the run changed no files. |
| `jira-backend/internal/server/server_test.go` | `TestFullFlow` checks `diff.log`. |
| `ARCHITECTURE.md`, `CLAUDE.md`, `jira-backend/README.md` | Documented. |

## Round 8: diff.log records every file change and the outcome

| File | Change |
|---|---|
| `jira-backend/internal/agent/difflog.go` (new) | Logs a diff to `diff.log` whenever files in the clone changed since the last entry, then a final `COMMITTED` or `NOT COMMITTED: <reason>` entry. |
| `jira-backend/internal/agent/agent.go` | Calls it after each tool call that can change files, after each test round, and at the end of the run (also when stopped or failed). `logCommit` removed: the `COMMITTED` entry replaces it. |
| `jira-backend/internal/workspace/workspace.go` | New `Snapshot` (separate index file, real index untouched), `Diff`, `Head`; `gitEnv` for the extra variable. |
| `jira-backend/internal/agent/difflog_test.go` (new) | Edit, new, ignored and deleted files; real index untouched; both outcomes; stopped after commit. |
| `jira-backend/internal/server/server_test.go` | `TestFullFlow` checks the new entries; new `TestDiffLogNotCommitted`; `waitState` waits up to about 20s instead of 5s because the snapshots add git calls. |
| `ARCHITECTURE.md`, `CLAUDE.md`, `jira-backend/README.md` | Documented. |

## Round 9: run git for diff.log only if a file changed

| File | Change |
|---|---|
| `jira-backend/internal/agent/difflog.go` | `scan` compares file sizes, times and modes in Go before each snapshot; git is skipped if nothing changed. If the scan cannot read something, git runs as before. The final check of an uncommitted run always uses git with a fresh index. |
| `jira-backend/internal/agent/difflog_test.go` | Git is not started without a change; an edit that keeps size and time is found by the final check. |
| `ARCHITECTURE.md` | Documented. |

## Round 10: isoquant request settings

| File | Change |
|---|---|
| `jira-backend/config.yaml` | `isoquant` entry matches the working curl request: key from `ISOQUANT_APIKEY` (was `ISOQUANT_API_KEY`), `reasoning_effort: low` (was `high`), `max_tokens: 4096`. |
| `jira-backend/internal/config/config.go`, `internal/api/api.go` | New optional per-model `max_tokens` (default 2048, at most 8192). |
| `jira-backend/internal/agent/agent.go`, `agentmd.go`, `context.go`, `cmd/check.go` | Use it instead of the fixed 2048. |
| `jira-backend/internal/config/config_test.go` | Default, set value and too-large value. |
| `jira-tui/internal/repo/repo.go` | Comment pointed at the removed `agentd.json`. |
| `ARCHITECTURE.md`, `jira-backend/README.md` | Documented. |

## Round 11: config read once, parts passed down from main

| File | Change |
|---|---|
| `internal/config/config.go` (both programs) | `Load` renamed to `GetConfig`; structs mirror the YAML (`Config`, `ModelConfig`, `JiraConfig`). In the backend, defaults and the `max_tokens` check are applied there for every model entry, `Model()` became `EnabledModel()`, and `RepoAllowed` moved to `RepoList.Allowed`. |
| `cmd/main.go` (both programs) | The only caller of `GetConfig`. The backend passes the model config to `llm.New`, and the repo check and base branch to the orchestrator. |
| `jira-backend/internal/llm/llm.go` | The client is built from a `ModelConfig` and the key; `Chat` no longer takes the endpoint and model name. |
| `jira-backend/internal/api/api.go`, `internal/agent/agent.go`, `agentmd.go`, `cmd/check.go` | Duplicate `api.Model` and `Deps.Model` removed. |
| `jira-backend/internal/llm/llm_test.go` (new) | Endpoint, key, headers, model, effort and `max_tokens` all reach the gateway. |
| Config, agent and server tests; `ARCHITECTURE.md`, `CLAUDE.md` | Updated. |

## Round 12: DL-EPIC-1 test ticket

| File | Change |
|---|---|
| `jira-tui/internal/repo/repo.go` | `DL-EPIC-1` mapped to the StyleTransferNet repo (it was only in the backend's `allowed_repos`). |
| `jira-tui/internal/jira/mock.go` | Ticket key `DL_220` changed to `DL-220`; the backend only accepts keys like `PAY-101`. |
| `jira-tui/internal/jira/jira_test.go`, `internal/tui/agentd_test.go`, `internal/tui/model_test.go` | Use `DL-220` instead of the removed `LED-220`. |

## Round 13: run guide

| File | Change |
|---|---|
| `RUNNING.md` (new) | Commands and config changes for running the agent on a ticket and repo, how to check results, and common errors. |
