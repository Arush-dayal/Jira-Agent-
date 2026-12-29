# Jira Agent: Architecture

A terminal frontend (`jira-tui`) and a backend service (`agentd`) that runs coding
agents on Jira tickets. A developer picks a ticket in the TUI and starts an agent on it.
The backend clones the ticket's repo, the agent makes and tests the change on a new
branch, and the backend pushes that branch to the remote repo.

Both programs are written in Go and run on the same machine. For now that machine is
Windows (build, tests, and the model's `bash` tool via Git for Windows); a Linux (RHEL)
port comes later. The backend module is `jira-backend/` (Go module name `agentd`, the
binary is called agentd); the frontend module is `jira-tui/`. Each has a `config.yaml`.

---

## 1. Components

```
 Developer's terminal (same machine)
 ┌──────────────────────────────┐
 │ jira-tui  (Bubble Tea)       │──── network ────► Jira UAT  (tickets, read-only; mock for now)
 │ command console              │
 └──────────────┬───────────────┘
                │ HTTP + JSON over Unix socket  ~/.agentd/agentd.sock  (mode 600 on Linux)
                │ request/response only, never pushed
 ┌──────────────▼──────────────────────────────────────────────────────┐
 │ agentd                                                              │
 │  server ─► orchestrator (central service)                           │
 │             • agent registry: ticket → agent (max 7 running)        │
 │             • repo map: repo URL → ticket (one ticket per repo)     │
 │             • git clone / branch / push / cleanup                   │──── network ────► Git remote (GitHub)
 │             │                                                       │
 │             ├─ agent goroutine PAY-101 ─► clone A, branch agent/…   │
 │             ├─ agent goroutine LED-220 ─► clone B, branch agent/…   │──── network ────► Model gateway
 │             └─ …                          (tools via broker)        │                   (OpenAI-compatible: vLLM, Ollama)
 └─────────────────────────────────────────────────────────────────────┘
```

| Component | Talks to | Responsibilities |
|---|---|---|
| **jira-tui** | Jira, agentd | List and show tickets, map epic → repo, build the start request, send agent commands, show responses |
| **agentd server** | TUI | HTTP routes on the Unix socket, error → status code mapping |
| **orchestrator** | git remote | Start/stop/pause agents, enforce limits, one ticket per repo, clone + branch, push, free repo, delete clone |
| **agent** (goroutine per ticket) | model gateway | Model ⇄ tool loop inside its clone, context compression, backend-run tests, `git add` + `git commit` |
| **tool broker** | local files, bash, downloads | The only way an agent touches the system |

The TUI never touches git. The backend never touches Jira. Only the orchestrator talks
to the git remote.

---

## 2. Git flow

All git commands, the orchestrator's and the agent's, run through Go's `exec.Command`,
the same as typing them in a shell. They use the server user's own git credentials
(SSH key or credential helper). No token is configured in agentd.

```
   orchestrator                          agent goroutine                  orchestrator
 ┌───────────────────────────────┐    ┌──────────────────────────┐    ┌─────────────────────────────┐
 │ git clone --single-branch     │    │ edit files (tools)       │    │ git push origin             │
 │   --branch <base>    <repo>     │ ─► │ backend runs the tests   │ ─► │   HEAD:refs/heads/agent/<id>│
 │   <run>/workspace             │    │ git add -A               │    │ delete <run>/workspace      │
 │ git checkout -b agent/<run-id>│    │ git commit -m "KEY: …"   │    │ free the repo               │
 └───────────────────────────────┘    └──────────────────────────┘    └─────────────────────────────┘
        talks to the remote                 local only                     talks to the remote
```

Rules:

- **One ticket per repo.** The orchestrator keeps `repo URL → ticket`. Starting a second
  ticket on a busy repo is refused with `409` and
  `repo <url> is being worked on by PAY-101`, which the TUI prints.
- **Base branch** is `base_branch` in `config.yaml` (defaults to `develop` if missing). Each
  run gets its own branch `agent/<run-id>`, e.g. `agent/PAY-101-20261217-162501-3`.
- **The model cannot change git state.** The `bash` tool refuses commands that run
  `git push/commit/checkout/add/reset/...` and runs with a scratch `HOME` and no system git
  config, so it has no credentials. That is a guardrail, not a sandbox (see section 8). Add
  and commit are done by the agent's own code after the tests pass. Push is done only by the
  orchestrator. Push is never forced.
- **Freeing the repo:**

| Outcome | Repo | Clone (`<run>/workspace`) |
|---|---|---|
| `pushed`, or `done` (no changes) | freed | deleted |
| `failed`, `stopped` | freed | kept for inspection |
| `push_failed` | held, so the push can be retried | kept |

  `stop` on a `push_failed` run gives up the push and frees the repo.

---

## 3. Flow of one ticket

```
TUI                              agentd orchestrator                agent goroutine
 │ select PAY-101                     │                                  │
 │ start ─ fetch ticket (Jira)        │                                  │
 │       ─ epic → repo URL            │                                  │
 │ POST /agents {bundle} ────────────►│ validate, allowed repo?          │
 │                                    │ ticket busy? repo busy? 7 max?   │
 │◄──── 201 {state: preparing} ───────│ register, go run ───────────────►│
 │                                    │                                  │ prepare (orchestrator code):
 │                                    │                                  │   git clone <base>, checkout -b
 │                                    │                                  │ coding: model ⇄ tools
 │ status ─ GET /agents/PAY-101 ─────►│ snapshot ◄───────────────────────│   (pause/stop checked between steps)
 │◄──── {state: coding, step: 4} ─────│                                  │ testing: backend runs tools.test
 │ logs 50 ─ GET …/logs?tail=50 ─────►│ tail of agent.log                │   fail → output back to model
 │                                    │                                  │ committed: git add -A, git commit
 │                                    │ push ◄───────────────────────────│ (goroutine returns)
 │                                    │ pushing: git push origin
 │                                    │ pushed: delete clone, free repo
 │ status ───────────────────────────►│
 │◄──── {state: pushed, message: "pushed agent/… (3 files) to …"}
```

The TUI only shows what the user asks for (`agents`, `status`, `logs`). Nothing is polled
or streamed.

### Agent states

```
preparing → coding ⇄ testing → committed → pushing → pushed
                │                              └───→ push_failed ─(publish)→ pushing
                └─ paused (between steps) ─ resume ─┘
any running state → stopped | failed
no file changes  → done
```

| State | Finished? | Meaning |
|---|---|---|
| `preparing` | no | orchestrator cloning and branching |
| `coding` | no | model ⇄ tool loop |
| `testing` | no | backend running the test command |
| `paused` | no | waiting at a step boundary for resume or stop |
| `committed` | no | agent committed; waiting for the orchestrator |
| `pushing` | no | orchestrator pushing |
| `pushed` | yes | branch on the remote; clone deleted; repo freed |
| `push_failed` | yes | commit kept; repo held; retry with `publish` or `stop` |
| `done` | yes | finished with no changes; nothing pushed |
| `failed` | yes | error, test rounds or step limit exhausted |
| `stopped` | yes | stopped by the user |

Unfinished states count toward the limit of 7, including `paused`.

---

## 4. Backend API (agentd)

HTTP over the Unix socket. JSON bodies. Errors are `{"error": "..."}`.

| Request | Does | Errors |
|---|---|---|
| `GET /agents` | all agents (latest run per ticket), oldest first | |
| `POST /agents` (bundle) | start an agent, `201` + status | `400` invalid / repo not allowed, `409` ticket or repo busy, `429` 7 running |
| `GET /agents/{ticket}` | one agent's status | `404` |
| `GET /agents/{ticket}/logs?tail=N` | last N log lines (default 100, max 2000) | `404` |
| `POST /agents/{ticket}/pause` | pause at the next step boundary | `400` if finished |
| `POST /agents/{ticket}/resume` | continue | `400` if not paused |
| `POST /agents/{ticket}/stop` | cancel; on `push_failed`, give up the push | `400` if finished |
| `POST /agents/{ticket}/publish` | retry the push of a `push_failed` run | `400` otherwise |

### Start request (bundle), built by the TUI

```json
{
  "ticket": {"key": "PAY-101", "summary": "…", "epic_id": "PAY-EPIC-1", "description": "…",
             "assignee": "ash", "jira_url": "https://jira-uat…/browse/PAY-101"},
  "repo":   {"url": "https://github.com/example-org/payments-api.git"},
  "tools":  {"allow_write": true, "allow_bash": true, "allow_download": false,
             "test": ["go","test","./..."]},
  "limits": {"max_steps": 40, "max_test_rounds": 3, "command_timeout_sec": 600}
}
```

Unknown fields are rejected. Limits default to 40 / 3 / 600 when missing. The model
endpoint and base branch come from the backend's `config.yaml`, not from the request.
`tools.test` is an argv list (no shell) that the backend runs itself.

### Status

`ticket, run_id, state, pause_requested, step, message, branch, run_dir, started_at, updated_at`

---

## 5. Inside an agent

1. **Prepare** (orchestrator code, run as the agent's first step so it can be stopped):
   clone `base_branch` into `<run>/workspace`, create `agent/<run-id>`.
   **Agent.md** (see below) is created here, once per run, before the loop.
2. **Loop**, up to `max_steps`:
   - checkpoint (block while paused, exit if stopped)
   - re-read `Agent.md` into the system message
   - **fit the context** (see below), then send the system prompt, the ticket (wrapped in
     `<ticket>` tags as data) and the history to the model, with tool definitions
   - append the model's reply to `response.log` exactly as returned
   - for each tool call: checkpoint, run it through the broker, log one line, append the result;
     if files in the clone changed, append the diff to `diff.log`
   - a reply with no tool calls means "done": go to testing
3. **Test:** the backend runs `tools.test` itself and writes `test.log`. On failure the last
   3000 characters of output go back to the model, up to `max_test_rounds`.
4. **Commit:** `git add -A`, `git commit -m "<KEY>: <summary>"`, write `changes.patch`.
   The goroutine ends in `committed` (or `done` if nothing changed).

5. **Outcome:** however the run ended, the last entry in `diff.log` says `COMMITTED` (with the
   commit) or `NOT COMMITTED: <reason>` (with the files left uncommitted).

### diff.log: every file change, and whether it was committed

After each tool call that can change files (`write_file`, `edit_file`, `bash`, `job_kill`,
`download`) and after each test round, the agent snapshots the clone and logs the diff from
the previous snapshot. It compares the files themselves, so edits made by a `bash` command
are included; files ignored by `.gitignore` are not. A background job's edits appear under
the next snapshot. Several edits inside one command are one entry.

A snapshot is `git add -A` and `git write-tree` with a separate index file
(`<run>/diff.index`, deleted at the end), so the clone's real index, branch and history are
untouched. Starting git is slow on Windows (about 0.3 s per snapshot, more in a large repo),
so the agent first scans file sizes, times and modes in Go and runs git only if one changed.
An edit that keeps all three is missed by the scan, but shows in the last entry: the commit's
own diff, or a final git check that always runs when nothing was committed.

The outcome is read from the branch (did HEAD
move?), so a run stopped just after its commit is still logged as committed. "Committed"
means the local commit; the push result is in `agent.log`.

### Agent.md: the repo's architecture, sent on every call

Every agent has `<run>/Agent.md`, a short description of the architecture of the repo it
works on. It is outside the clone, so it is never committed. Its source, in order:

1. the repo's own `AGENT.md` (or `Agent.md`) at the clone root;
2. a cached overview from an earlier run on the same repo, `~/.agentd/repo-notes/<repo>.md`
   (delete it to regenerate; edit it to correct the model);
3. otherwise the agent writes it first: a short exploration (up to 12 steps) with read-only
   tools only (`list_files`, `read_file`, `grep`), ending in a markdown overview. It is saved
   to the run folder and the cache.

A failure to create it is logged and the run goes on without it. Before every model call
the file is re-read and placed in the system message inside `<repo_architecture>` tags (data,
not instructions), capped at about 2000 tokens. The system message is never summarized or
elided, so compression cannot drop it, and an edit to the file applies on the next call.

### Context window (about 30k tokens)

The history is one in-memory slice per agent; the whole slice is resent on every call.
`internal/agent/context.go` keeps each request under 20k tokens (the rest is the reply,
`max_tokens` in `config.yaml`, 2048 by default and at most 8192, plus margin):

- **Token estimate.** Characters ÷ ratio, starting at 4 chars per token and corrected after
  every call from the `usage.prompt_tokens` the gateway returns (clamped 1.5 to 6; gateways
  that return no usage keep the guess). The size of the tool definitions is counted.
- **Rolling summary.** Over budget, the agent asks the model once for short progress notes
  (files read and edited, findings, test status, what is left) and replaces everything
  between the ticket and the last 6 messages with one `<progress_notes>` message. The cut
  never separates a tool call from its replies. A later compression merges the old notes.
  The notes are also saved to `notes.txt`.
- **Fallback.** If the summary call fails, or the history is still too big, old tool output
  is replaced with `[elided to save context]`, then old tool-call arguments with `{}`.
  The run never fails because of this.
- **Agent.md** (up to ~2k tokens) is part of the system message and counts toward the 20k.
- **Caps before that:** each tool result 6 KB (command output keeps its tail), ticket
  description 6000 characters, test-failure feedback 3000 characters.

### Tools the model gets

| Tool | Given when | Rules |
|---|---|---|
| `list_files`, `read_file` (optional `start`/`end` lines), `grep` | always | paths inside the clone only; no `..`, absolute paths, drive letters, `.git`, or symlinks out; grep returns up to 100 lines |
| `write_file`, `edit_file` | `allow_write` | same path rules; `edit_file` replaces one exact match |
| `bash`, `job_kill` | `allow_bash` | `bash -c` in the clone; `background: true` starts a job, `job_kill` stops it; git write commands refused |
| `download` | `allow_download` | http(s) GET into a clone path, 5 MB max |
| `lsp` | `gopls` on PATH | `symbols`, `definition`, `references` for a Go file |

Commands (and the test command) get the clone as working directory, a clean environment
(`PATH`, Windows system variables, Go cache and proxy vars; `HOME`/`TMPDIR` set to
`<run>/home`, `GIT_CONFIG_NOSYSTEM=1`), a timeout, and output capped at 6 KB (tail kept). On
timeout or stop the whole process tree is killed (`taskkill /T /F`). Background jobs are
killed when the agent ends. `bash` is Git for Windows' `bash.exe` (override with
`AGENTD_BASH`).

### Run folder

```
~/.agentd/runs/<TICKET>/<run-id>/
  bundle.json     the start request
  agent.log       one line per event: clone, model steps and token counts, tool calls, tests, commit, push, free
  Agent.md        architecture of the repo, injected into every model call
  response.log    every model reply exactly as returned (content and tool calls) with token usage
  notes.txt       latest progress notes, if the context was compressed
  test.log        last test output
  diff.log        the diff of every file change as it happens, then COMMITTED or NOT COMMITTED
  changes.patch   diff from the base commit
  home/           scratch HOME for commands
  workspace/      the clone (deleted after a successful push or no-change finish)
```

---

## 6. TUI frontend (jira-tui)

A Bubble Tea command console. The user types a command; the response is printed into the
scrollback. Up/down recall history, esc clears the line, ctrl+c quits.

| Command | Does |
|---|---|
| `list` | tickets assigned to the user, sorted Accepted, In Dev, Done |
| `select <KEY\|n>` | select a ticket by key or by number from `list` |
| `details [KEY]` | description, epic, repo (from the epic map), branches |
| `repo [KEY]` | repo and branches only |
| `start [KEY]` | fetch the ticket, check the assignee, map epic → repo, send the bundle |
| `agents` | all backend agents |
| `status [KEY]` | one agent's state, run, branch, times |
| `logs [KEY]` | last 30 lines of the agent log |
| `help`, `clear`, `quit` | |

`[KEY]` defaults to the selected ticket. If agentd is not running, the agent commands print
`cannot reach agentd (is it running?)` and the Jira commands keep working. The backend has
`pause`, `resume`, `stop` and `publish` routes, but the TUI has no commands for them yet
(use curl, see `jira-backend/README.md`).

`start` sends `allow_write` and `allow_bash` (not `allow_download`) and the test command from
the `-test` flag (default `go test ./...`).

Config (`jira-tui/config.yaml`): `jira.endpoint`, the Jira REST base URL. It is loaded and
shown in the banner but not used yet, because Jira is still a mock.

Current placeholders in the TUI:

- Jira is a mock client (`jira.NewMock`) behind the `jira.Client` interface.
- The epic → repo map is `repo.DefaultEpicMap()` with `YOUR-ORG` GitHub URLs. Replace them;
  they must match `allowed_repos` in the backend's `config.yaml`.
- Branch listing for `details`/`repo` is a placeholder (`repo.Placeholder`).

---

## 7. Limits and concurrency

| Concern | How |
|---|---|
| Running agents | at most 7 (`-max`), counted under the orchestrator lock |
| Same ticket twice | refused while the previous run is unfinished (`409`) |
| Same repo twice | refused while another ticket holds it (`409`) |
| Agent registry, repo map | orchestrator mutex |
| One agent's status, pause channel, log | that agent's mutex (always taken after the orchestrator's) |
| Stop | context cancellation; kills in-flight model request and command process group |
| Crash in an agent | `recover()` turns it into `failed` |
| Shutdown (SIGINT/SIGTERM) | stop accepting requests, stop all agents, wait up to 30 s, remove socket |

---

## 8. Security model

- Socket mode `600` (Linux; Windows ignores Unix modes, so the socket is protected only by
  the user's folder permissions).
- Only allowlisted repo URLs (`allowed_repos`) can be started.
- Model-triggered actions go through the broker: file paths are checked, commands get a clean
  environment, a scratch `HOME` and a timeout. The model's secrets (`AGENTD_MODEL_KEY`) are
  not passed to commands.
- Ticket text is passed as data inside `<ticket>` tags (including key, epic and summary,
  with `</ticket>` neutralised); the system prompt says it cannot change the rules.
- The model never changes git state: the `bash` tool refuses git write commands and has no
  git credentials. Only the orchestrator talks to the remote.
- **No sandbox yet, and `bash` widens the gap.** It is a free-form shell, so only file tools
  are path-checked; `bash` can read or write outside the clone and use the network as the
  server user, and `download` can fetch from any http(s) URL when granted. The git guard is a
  text match and can be bypassed by a determined model; the empty `HOME` is the real barrier.
  Use with internal tickets only until bwrap or Podman is available.

---

## 9. Running it

Windows (PowerShell). Needs Go 1.23+ (the modules use Go 1.23.0, toolchain 1.24.5, because of
viper) and Git for Windows. The first build downloads modules.

```powershell
# backend: edit config.yaml first (models, base_branch, allowed_repos)
cd jira-backend
$env:AGENTD_MODEL_KEY = "..."           # only if the gateway needs a key
go run ./cmd -config config.yaml        # or: go build -o agentd.exe ./cmd

# frontend (second terminal): edit config.yaml and the epic map in internal/repo/repo.go
cd jira-tui
go run ./cmd -user ash -test "go test ./..."
```

Backend `config.yaml`: `base_branch`, `allowed_repos`, and a `models` list where each entry
has `id`, `endpoint`, `model`, `enabled`. The first entry with `enabled: true` is used; if
none is enabled agentd refuses to start. Unknown keys are an error. Config is read with viper.

In both programs `config.yaml` is read once: `main` calls `config.GetConfig`, which returns a
struct shaped like the file, and passes on only the parts each package needs. In the backend
the enabled `ModelConfig` goes to `llm.New`, and the repo check and base branch go to
`orchestrator.New`. In the TUI the Jira endpoint goes to `tui.Deps`. A change to the file
needs a restart.

Before the first real run, check as the agentd user that `git clone <repo>` and
`git push` work without prompts.

agentd flags: `-config` (default `config.yaml`), `-socket`, `-data`, `-max`.
jira-tui flags: `-config` (default `config.yaml`), `-user`, `-socket`, `-test`.

Tests: `go test ./...` in each module (`-race` needs cgo, which may not be installed).

---

## 10. Not built yet (deliberately)

- Real Jira client, real branch listing in the TUI
- Pull requests (removed for now; the branch is pushed only)
- Sandboxing (bwrap now, Podman later)
- Surviving a backend restart (state is in memory; run folders stay on disk)
- Live event streaming to the TUI
- Supporting documents as context
- TUI commands for `pause`, `resume`, `stop`, `publish` (the backend routes exist)
- Linux/RHEL port (process-tree kill uses `taskkill`; `bash` path is Windows-specific)
- Retry when the gateway rejects a request as too long
- Stage 2c daemon features (multi-user, systemd, socket API auth); the design file
  `AGENTD-2C-DESIGN.md` mentioned earlier is not in the repo
