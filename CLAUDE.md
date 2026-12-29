# CLAUDE.md

Guidance for Claude Code when working on this repository. Read `ARCHITECTURE.md` for the
full design; this file is the short version plus the rules for changing the code.

## What this is

Two Go programs that run on the same machine (Windows for now; a Linux/RHEL port comes later):

- `jira-tui/`: Bubble Tea command console. Reads Jira (mock for now), starts agents on the
  backend over a Unix socket (`start`, `agents`, `status`, `logs`), prints responses.
- `jira-backend/` (Go module and binary name `agentd`): backend. An orchestrator runs one
  coding-agent goroutine per ticket (max 7, one ticket per repo), clones the repo, lets the
  agent edit, test and commit on a new branch, then pushes the branch.

Production is offline/on-prem: Jira UAT, the git remote and the model gateway
(OpenAI-compatible, vLLM) are the only network endpoints. For local testing the model can be
Ollama (`http://localhost:11434/v1`). The model's context window is about 30k tokens.

## Layout

```
jira-backend/                    module "agentd", Go 1.23 (viper needs it)
  cmd/main.go                    flags, config, socket, shutdown
  config.yaml                    models (enabled flag), base_branch, allowed_repos (placeholders)
  internal/api/                  Bundle, Status, state constants (wire format)
  internal/server/               HTTP routes; server_test.go = end-to-end tests
  internal/orchestrator/         registry, limits, repo → ticket map, clone, push, cleanup
  internal/agent/                per-ticket loop, context.go (token window, rolling summary),
                                 agentmd.go (Agent.md: source, generate, inject),
                                 difflog.go (diff.log: every file change, then committed or not),
                                 pause/resume/stop, logs (agent.log, response.log, diff.log), add + commit
  internal/tools/                broker: file tools, grep, bash, jobs, download, lsp; path checks, env, timeouts
  internal/workspace/            every git command, via exec.Command
  internal/config/               config.yaml (viper), enabled-model choice, allowed repo check
  internal/llm/                  OpenAI-compatible chat client with tool calls and usage

jira-tui/                        module "jira-tui", Go 1.23, bubbletea + lipgloss + viper
  cmd/main.go                    flags, config, wiring, default tool grant sent with every start
  config.yaml                    jira.endpoint
  internal/config/               config.yaml loader
  internal/tui/                  model.go (commands, async results, view), styles.go
  internal/backend/client.go     agentd client + copies of the wire types
  internal/jira/                 Client interface, Mock, status sort
  internal/repo/                 epic → repo map, branch lister placeholder
CHANGES.md                       log of the changes made to get two tickets working
```

## Commands

```powershell
# jira-backend (first build downloads modules, e.g. viper)
cd jira-backend; gofmt -l .; go vet ./...; go test ./...
go run ./cmd -config config.yaml            # or: go build -o agentd.exe ./cmd

# jira-tui
cd jira-tui; gofmt -l .; go vet ./...; go test ./...
go run ./cmd
```

Run `gofmt`, `go vet` and `go test` for the module you touched before finishing. Add `-race`
where cgo is available (it is not on the current Windows machine). agentd's tests need `git`
and Git for Windows' `bash` on PATH (they create local bare repos as the remote). The
server tests take about a minute.

## Invariants: do not break these

1. **Git roles.** Only the orchestrator runs git commands that talk to the remote
   (`workspace.Clone`, `workspace.Push`). The agent runs only `workspace.Commit`
   (`git add -A`, `git commit`) and, for `diff.log`, `Snapshot`, `Diff`, `Head` and
   `ShowHead`. `Snapshot` stages into its own index file; it must never touch the clone's index or branch. The model can never change git state: the `bash` tool
   refuses `git push/commit/checkout/add/...` (`gitWrite` in `tools.go`) and runs with a
   scratch `HOME` and `GIT_CONFIG_NOSYSTEM=1`, so it has no credentials. The guard is a text
   match, not a sandbox: do not weaken it, and do not give commands the real `HOME`.
2. **All backend git goes through `workspace.git()`** (`exec.Command`, hooks disabled,
   `GIT_TERMINAL_PROMPT=0`). No git library, no tokens; the server user's own credentials
   are used.
3. **One ticket per repo, max 7 running.** Enforced in `orchestrator.Start` under `o.mu`.
   The repo is freed in `orchestrator.finish`/`release`; `push_failed` keeps it.
4. **The model acts only through `tools.Broker`.** File tools stay inside the clone
   (`resolve`). `bash` and the test command get the clean env from `Broker.env()`; never pass
   the parent environment or secrets such as `AGENTD_MODEL_KEY`. `bash` itself is not
   path-confined (no sandbox yet): say so in docs, and do not add tools that widen it
   without discussing.
5. **The backend verifies.** Tests are run by the agent's code (`tools.test`, an argv list),
   not trusted from the model's reply.
6. **Request/response only.** The TUI asks; agentd answers. Don't add timed polling or
   push streaming unless asked.
7. **Responsibilities stay split.** The TUI is the only part that talks to Jira; agentd
   never does. The TUI never runs git.
8. **Dependencies: ask first.** agentd was stdlib-only; viper was added (user's choice) for
   `config.yaml`, in both modules. Ask before adding anything else.
9. **Ticket text is data.** It is wrapped in `<ticket>` tags in the prompt (key, epic,
   summary and description all have `</ticket>` neutralised); keep it that way.
10. **Lock order:** orchestrator `o.mu`, then an agent's `a.mu`, never the reverse. Don't
    hold `o.mu` while doing git or network work.
11. **Context stays under the window.** `agent.fit` runs before every model call: over
    ~20k tokens it replaces old messages with a model-written `<progress_notes>` message,
    then falls back to `trim`. Tool results are capped at 6 KB. Never remove a tool call
    from the history while keeping its reply (or the reverse). A summary failure must not
    fail the run.
12. **Agent.md is data in `msgs[0]`.** `refreshSystem` puts `<run>/Agent.md` (capped at
    2000 tokens, tag-escaped) into the system message before every call; keep it there,
    never in a message that can be summarized. It lives outside the clone so it is never
    committed. Generating it uses a read-only broker (no write, bash or download).
13. **Don't hold log files open.** `agent.log`, `response.log` and `diff.log` are opened per write; an
    open handle blocks deleting the run folder on Windows.

## Wire format is duplicated

`jira-backend/internal/api/api.go` and `jira-tui/internal/backend/client.go` define the same
JSON. agentd decodes the start request with `DisallowUnknownFields`, so **any field
change must be made in both files in the same change**, and checked in both test suites.
`tui/agentd_test.go` uses a fake agentd interface; extend it when the bundle changes.

## How to make common changes

- **New agent state:** add the constant in `api`, update `api.Finished`, set it from the
  agent or orchestrator via `set`/`SetState`, decide in `orchestrator.finish` whether it
  frees the repo and deletes the clone, add it to the TUI's `agentStyle`, update the docs.
- **New tool for the model:** add the spec in `Broker.Specs` and the case in `Broker.Call`
  (return a result for the model and a one-line log summary), list it in `readOnlyTool`
  (`agent/difflog.go`) if it cannot change files, keep path and permission
  checks inside the broker, cap the result size, add a test in `tools_test.go`. A new
  permission flag also goes into `api.Tools`, `agent.go` and the TUI client (both wire files).
- **New API route:** handler in `server.go`, method on the orchestrator, map new errors in
  `reply()`, client method in the TUI's `backend/client.go`, command in `tui/model.go`
  (`run()` switch + help text), tests on both sides.
- **New TUI command:** add a case in `run()`, an async `tea.Cmd` returning `result{lines…}`,
  and a help line. Never block in `Update`.
- **New config key:** add it to the struct (`mapstructure` tag) in the module's
  `internal/config`, to `config.yaml` with a comment, to the config test, and to the docs.
  Unknown keys are errors on purpose. `GetConfig` is called only from `main`; pass the new
  value (or its sub-struct) down from there, never the whole `Config`.

## Testing patterns

- agentd `server_test.go`: real handler on a temp Unix socket, `fakeModel` (writes
  `hello.txt`, tries `git push` through `bash` which must be refused, then finishes; `gate`
  blocks the first call), `env.newRepo` makes a bare repo with `main` + `develop` under
  `example-org/`, `rejectPushes` installs a `pre-receive` hook to simulate a failed push.
  Use `waitState` instead of sleeps. The test command is `cmd /c type hello.txt`.
- agentd `agent/context_test.go`: pure tests of `trim`, `compress`, `window.observe`.
- jira-tui `model_test.go`: `typeCmd` types a command and runs its async command;
  `agentd_test.go` uses a fake `backend.API`.
- Bubble Tea or viper cannot be downloaded in some sandboxes; if so, type-check against
  minimal local stubs via `go mod edit -replace` in a throwaway copy, never in the repo.

## Known gaps (left as is on purpose; fix only when asked)

- The TUI has no commands for `pause`, `resume`, `stop`, `publish`; the backend routes exist.
- `jira.endpoint` in the TUI config is loaded but unused: Jira is mocked, branch listing is a
  placeholder, and the epic → repo map is hard-coded with `YOUR-ORG` URLs that must match
  `allowed_repos`.
- No sandbox (bwrap planned, then Podman). `bash` can read, write and use the network as the
  server user; the git guard is bypassable. `git add -A` commits any binary the model leaves.
- Windows only: `taskkill` for process trees, Git Bash for `bash`. Linux needs a port.
- State is in memory: a backend restart forgets runs and frees all repos; run folders stay.
- Failed/stopped clones are kept in `~/.agentd/runs/` and never cleaned up automatically.
- Stop during the push phase, Stop racing Publish, shutdown mid-push, server-side caps on
  limits, and a retry when the gateway rejects a too-long request are not handled.

## Style

- Keep changes minimal and in the existing structure; don't reorganize packages unasked.
- Plain, small functions; errors returned with context (`fmt.Errorf("…: %w", err)`).
- Comments say why, not what. Keep `README.md` files, `ARCHITECTURE.md` and this file in
  step with behavior changes, and add what you changed to `CHANGES.md`.
