# Running the Jira agent on tickets and repos

How to set up and run the two programs on Windows, and what to change for each new ticket
or repo. For how it works inside, see `ARCHITECTURE.md`.

- `jira-backend` (agentd) clones the repo, runs the coding agent, commits and pushes a branch.
- `jira-tui` is the console where you list tickets and start agents.

All commands are for PowerShell.

## 1. Before the first run

You need:

- Go 1.23 or later (`go version`).
- Git for Windows, including Git Bash (`git --version`).
- A saved Git login that can clone from and push to your repos. To check, run
  `git clone <repo-url>` and `git push` once by hand. They must work without asking for a
  password.
- An API key for the model, unless you use Ollama.
- Whatever the repo's own test command needs, such as Python for a Python repo.

If `go env GOPATH` prints a path but `$env:GOPATH` is empty, set it in the backend's terminal
with `$env:GOPATH = go env GOPATH`. Without it, Go repos with outside dependencies fail to
build inside the agent.

## 2. Choose the model

Edit `models` in `jira-backend/config.yaml`. The first entry with `enabled: true` is used.

```yaml
models:
  - id: isoquant
    endpoint: https://api.isoquant.ai/v1     # without /chat/completions
    model: deepseek-v4.1-flash
    api_key_env: ISOQUANT_APIKEY             # name of the variable, not the key itself
    headers:
      Isoquant-ZDR: required
    reasoning_effort: low                    # optional
    max_tokens: 4096                         # optional, default 2048, at most 8192
    enabled: true
```

Never put the key in this file. Set it in the terminal that runs the backend:

```powershell
$env:ISOQUANT_APIKEY = "your-key"
```

**To use Ollama instead:** set `enabled: false` on isoquant and `enabled: true` on `ollama`,
and put the exact name from `ollama list` in `model`. Start Ollama with
`OLLAMA_CONTEXT_LENGTH` set to at least 24576. The model must support tool calls.

## 3. Add a repo

The repo URL goes in **two** places, and they must match.

1. `jira-backend/config.yaml`: allow the backend to use it.

   ```yaml
   base_branch: main        # must exist in every repo you list
   allowed_repos:
     - https://github.com/YOUR-NAME/your-repo.git
   ```

2. `jira-tui/internal/repo/repo.go`: link the ticket's epic to it, in `DefaultEpicMap`.

   ```go
   "DL-EPIC-1": "https://github.com/YOUR-NAME/your-repo.git",
   ```

`base_branch` applies to all repos. If one uses `master`, either rename its branch or run it
separately with a different config file (`-config other.yaml`).

Check that the repo's `.gitignore` covers build output (`__pycache__/`, `*.exe` and so on).
The agent commits everything that isn't ignored.

## 4. Add a ticket

Jira isn't connected yet, so tickets are written in `jira-tui/internal/jira/mock.go`:

```go
{
    Key: "DL-220", Summary: "Included data augmentation", Status: StatusInDev,
    Assignee: "ash", EpicID: "DL-EPIC-1",
    Description: "Add data augmentation in IM2IM_model.py ...",
},
```

| Field | Rule |
|---|---|
| `Key` | Capital letters, a hyphen, then a number: `DL-220`. `DL_220` is rejected. |
| `Assignee` | Must match the TUI's `-user` flag (default `ash`). |
| `EpicID` | Must be in the epic map from step 3. |
| `Description` | This is what the agent works from (first 6000 characters). Name the files to change and say what counts as done. |

If you rename or remove the existing mock tickets, some TUI tests need the same change.

## 5. Choose the test command

The backend runs this command itself, and only commits if it passes. Set it with the TUI's
`-test` flag. It applies to every ticket started from that TUI window.

| Repo | Flag |
|---|---|
| Go | none needed, the default is `go test ./...` |
| Python with pytest | `-test "python -m pytest -q"` |
| Python without tests | `-test "python -m ast IM2IM_model.py"` (only checks that the file is valid Python) |

The command is split on spaces and runs without a shell, so quotes inside it, `&&` and pipes
don't work. It runs in the root of the clone. **It must already pass on the base branch**,
otherwise the agent has to fix unrelated failures first.

## 6. Run it

**Terminal 1, backend:**

```powershell
cd C:\Arush_new\jira_agent\jira-backend
$env:ISOQUANT_APIKEY = "your-key"

go run ./cmd -config config.yaml -check     # tests the model, then exits
go run ./cmd -config config.yaml            # starts the backend, leave it running
```

`-check` must print `ok` for both the plain chat and the tool call. Wait for
`agentd listening on ...` before going on.

**Terminal 2, TUI:**

```powershell
cd C:\Arush_new\jira_agent\jira-tui
go run ./cmd                                                # Go repo
go run ./cmd -test "python -m ast IM2IM_model.py"           # StyleTransferNet
```

**In the TUI:**

| Command | Does |
|---|---|
| `list` | Shows your tickets |
| `details DL-220` | Shows the ticket and its repo |
| `start DL-220` | Starts an agent on it |
| `status DL-220` | Shows its current state |
| `logs DL-220` | Shows the last 30 log lines |
| `agents` | Shows all agents since the backend started |
| `quit` | Closes the TUI. Agents keep running in the backend. |

The TUI doesn't refresh by itself, so repeat `status` or `logs`. A normal run goes
`preparing` → `coding` → `testing` → `committed` → `pushing` → `pushed`.

**What needs a restart:** after changing `config.yaml`, restart that program. After changing
`mock.go`, `repo.go` or the `-test` flag, restart the TUI. Stopping the backend stops any
running agents.

## 7. Check the result

On GitHub there is a new branch, `agent/<ticket>-<date>-<time>-<n>`, with one commit. The
base branch isn't touched and no pull request is opened. Read the change before you merge it.

Logs are in `%USERPROFILE%\.agentd\runs\<ticket>\<run-id>\`:

| File | Use it to see |
|---|---|
| `agent.log` | What happened, step by step |
| `diff.log` | Every file change, then `COMMITTED` or `NOT COMMITTED: <reason>` |
| `response.log` | What the model replied, including its tool calls |
| `test.log` | Output of the latest test run |
| `Agent.md` | The repo overview sent to the model |

The repo overview is reused between runs. To have it written again, delete the repo's file in
`%USERPROFILE%\.agentd\repo-notes\`.

## 8. Stop an agent or retry a push

The TUI has no commands for these yet, so call the backend directly:

```powershell
$sock = "$HOME\.agentd\agentd.sock"
curl.exe -s -X POST --unix-socket $sock http://agentd/agents/DL-220/stop
curl.exe -s -X POST --unix-socket $sock http://agentd/agents/DL-220/publish   # retry after push_failed
```

`pause` and `resume` work the same way.

## 9. Two tickets at once

Only one ticket can use a repo at a time, so the two tickets need different repos. Add both
repos as in step 3, then `start` both tickets. Up to 7 agents can run together.

If the repos need different test commands, open a second TUI window with its own `-test`
flag. Both windows use the same backend.

## 10. If something goes wrong

| Message | Fix |
|---|---|
| `no git repo mapped for epic ...` | Add the epic to `repo.go` (step 3) and restart the TUI |
| `repo is not in the backend's allowed_repos` | Add the same URL to `config.yaml` and restart the backend |
| `ticket.key must look like PAY-101` | Use a hyphen in the ticket key |
| `... is not assigned to ...` | Match `Assignee` to the `-user` flag |
| `repo is already being worked on` | Wait for the other ticket, or stop it. A `push_failed` run holds its repo until you retry or stop it. |
| `cannot reach agentd (is it running?)` | Start the backend |
| `another agentd is already listening` | A backend is already running, so close that one first |
| `no model is enabled` | Set `enabled: true` on one model |
| `model: 401 ...` | Set the key in the backend's terminal, under the name in `api_key_env` |
| Fails during `preparing` | Clone the URL by hand to check your login, and check that `base_branch` exists |
| `tests still failing after 3 rounds` | Read `test.log`, and check that the command passes on the base branch |
| `push_failed` | Check that you have write access, then retry with `publish` |
| `done`, "nothing to push" | The model changed no files. Read `response.log` and make the ticket more specific. |

## Safety

- The agent sends the ticket and the code it reads to the model provider.
- Its commands run as your Windows user, without a sandbox. They can reach files outside the
  clone and the network, so only use repos and tickets you trust.
- Clones of failed or stopped runs are kept. Delete old folders in
  `%USERPROFILE%\.agentd\runs\` to free space, especially for repos with large files.
