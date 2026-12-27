# jira-tui

Bubble Tea command console. It reads tickets from a mock Jira API, and starts and watches
coding agents on the backend (`jira-backend`) over its Unix socket. You type a command; the
TUI prints its response. There is no separate log: the scrollback is the log.

## Run (Windows, PowerShell)

    # edit config.yaml (jira.endpoint) and the epic map in internal/repo/repo.go first
    go run ./cmd                              # or: go run ./cmd -user ash -test "go test ./..."
    go test ./...

Flags: `-config` (default config.yaml), `-user` (default ash), `-socket` (default
~/.agentd/agentd.sock, must match the backend), `-test` (command the backend runs to verify
a ticket, default `go test ./...`, split on spaces, no shell). The backend must be running
for the agent commands. Needs Go 1.23+.

## Config (config.yaml)

    jira:
      endpoint: https://jira-uat.example.internal/rest/api/2

`jira.endpoint` must be an http(s) URL; unknown keys are an error. It is loaded and shown in
the banner, but nothing calls it yet: tickets still come from the built-in mock.

## Commands

    list              tickets assigned to you, sorted Accepted, In Dev, Done
    select <KEY|n>    select by key (PAY-101) or by number from the last list
    details [KEY]     description, documents, epic, git repo and branches
    repo [KEY]        just the git repo (from the epic map) and branches
    start [KEY]       send the ticket and its repo to the backend and start an agent
    agents            all agents on the backend and their state
    status [KEY]      one agent's state, step, branch and run folder
    logs [KEY]        last 30 lines of that agent's log
    help | clear | quit

`[KEY]` defaults to the selected ticket. The TUI does not poll: run `agents` or `status`
again to refresh. A second ticket on a repo that is already being worked on is refused with
the backend's message. The backend also has pause, resume, stop and publish routes; the TUI
has no commands for them yet (see `../jira-backend/README.md` for curl examples).

Keys: up/down recall earlier commands, esc clears the line, ctrl+c quits.

## Layout

    cmd/                 wiring: config, mock Jira, placeholder git, agentd client
    config.yaml          jira.endpoint
    internal/config/     config.yaml loader (viper)
    internal/jira/       Ticket model, read-only Client interface, Mock, status sort
    internal/repo/       EpicMap (epic -> repo URL), BranchLister + Placeholder
    internal/backend/    agentd client over the Unix socket + copies of the wire types
    internal/tui/        Bubble Tea model: prompt, command parser, scrollback output

`internal/backend/client.go` duplicates the types in `jira-backend/internal/api/api.go`. The
backend rejects unknown fields, so change both files together.

## Swapping in real systems later

- Jira: add internal/jira/rest.go implementing Client with GET /rest/api/2/search
  (JQL: assignee = <user> AND status in ("Accepted","In Dev","Done")) and
  GET /rest/api/2/issue/<key>, using `jira.endpoint` from config. The epic ID comes from the
  parent field or the Epic Link custom field, depending on your Jira setup.
- Branches: implement BranchLister with `git ls-remote --heads <url>`.
- Epic map: load from the config file instead of `DefaultEpicMap` (the dummy `YOUR-ORG`
  URLs must be replaced and must match the backend's `allowed_repos`).
