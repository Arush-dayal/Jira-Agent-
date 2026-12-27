// Package tui is the stage 1 read-only command console built on Bubble Tea.
// The user types a command; the TUI prints its response into the scrollback.
package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"jira-tui/internal/backend"
	"jira-tui/internal/jira"
	"jira-tui/internal/repo"
)

// Deps are the external systems the TUI reads from.
type Deps struct {
	User         string
	JiraEndpoint string // from config.yaml; shown in the banner until a real Jira client uses it
	Jira         jira.Client
	Epics        repo.EpicMap
	Branches     repo.BranchLister
	Timeout      time.Duration

	Agentd backend.API // nil: the backend commands are unavailable
	Test   []string    // test command the backend runs to verify a ticket, e.g. go test ./...
}

// result is what an async command sends back: lines to print, plus state updates.
type result struct {
	lines    []string
	tickets  []jira.Ticket // set by "list"
	selected *jira.Ticket  // set by "select"
}

type Model struct {
	d Deps

	out   []string // scrollback: commands and responses
	input []rune
	hist  []string
	histI int
	busy  bool

	tickets  []jira.Ticket // last "list" result, used for "select <n>"
	selected *jira.Ticket

	width, height int
}

func New(d Deps) Model {
	if d.Timeout == 0 {
		d.Timeout = 10 * time.Second
	}
	m := Model{d: d}
	m.print(titleStyle.Render("Jira agent · stage 1 (read-only)") + dimStyle.Render("  user: "+d.User))
	if d.JiraEndpoint != "" {
		m.print(dimStyle.Render("jira: " + d.JiraEndpoint + " (mock tickets for now)"))
	}
	m.print(dimStyle.Render("Type 'help' for commands."), "")
	return m
}

func (m Model) Init() tea.Cmd { return nil }

func (m *Model) print(lines ...string) { m.out = append(m.out, lines...) }

// ---- input handling ----

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case result:
		m.busy = false
		if msg.tickets != nil {
			m.tickets = msg.tickets
		}
		if msg.selected != nil {
			m.selected = msg.selected
		}
		m.print(msg.lines...)
		m.print("")

	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyCtrlC:
			return m, tea.Quit
		case tea.KeyEnter:
			if m.busy {
				return m, nil
			}
			line := strings.TrimSpace(string(m.input))
			m.input = nil
			if line == "" {
				return m, nil
			}
			m.hist = append(m.hist, line)
			m.histI = len(m.hist)
			m.print(promptStyle.Render("> ") + cmdStyle.Render(line))
			return m.run(line)
		case tea.KeyBackspace:
			if len(m.input) > 0 {
				m.input = m.input[:len(m.input)-1]
			}
		case tea.KeyEsc:
			m.input = nil
		case tea.KeyUp:
			if m.histI > 0 {
				m.histI--
				m.input = []rune(m.hist[m.histI])
			}
		case tea.KeyDown:
			if m.histI < len(m.hist)-1 {
				m.histI++
				m.input = []rune(m.hist[m.histI])
			} else {
				m.histI, m.input = len(m.hist), nil
			}
		case tea.KeySpace:
			m.input = append(m.input, ' ')
		case tea.KeyRunes:
			m.input = append(m.input, msg.Runes...)
		}
	}
	return m, nil
}

// ---- commands ----

const helpText = `Commands:
  list              list tickets assigned to you (Accepted, In Dev, Done)
  select <KEY|n>    select a ticket by key (PAY-101) or by number from 'list'
  details [KEY]     description, documents, epic, git repo and branches
                    of the selected ticket, or of KEY
  repo [KEY]        just the git repo and branches
  start [KEY]       start a coding agent on the ticket (selected one, or KEY)
  agents            list running and finished agents
  status [KEY]      state of the ticket's agent
  logs [KEY]        last lines of the ticket's agent log
  help             show this help
  clear             clear the screen
  quit              exit`

func (m Model) run(line string) (tea.Model, tea.Cmd) {
	f := strings.Fields(line)
	name, args := strings.ToLower(f[0]), f[1:]

	switch name {
	case "help", "?":
		m.print(strings.Split(helpText, "\n")...)
		m.print("")
		return m, nil
	case "clear", "cls":
		m.out = nil
		return m, nil
	case "quit", "exit", "q":
		return m, tea.Quit
	case "list", "ls":
		return m.async(m.listCmd())
	case "select", "sel":
		if len(args) != 1 {
			return m.fail("usage: select <KEY|n>")
		}
		key, err := m.resolve(args[0])
		if err != nil {
			return m.fail(err.Error())
		}
		return m.async(m.selectCmd(key))
	case "details", "show", "repo":
		key := ""
		switch {
		case len(args) == 1:
			k, err := m.resolve(args[0])
			if err != nil {
				return m.fail(err.Error())
			}
			key = k
		case len(args) > 1:
			return m.fail("usage: " + name + " [KEY]")
		case m.selected != nil:
			key = m.selected.Key
		default:
			return m.fail("no ticket selected: run 'select <KEY>' or '" + name + " <KEY>'")
		}
		return m.async(m.detailsCmd(key, name == "repo"))
	case "start", "status", "logs", "agents":
		if m.d.Agentd == nil {
			return m.fail("agentd is not configured (use the -socket flag)")
		}
		if name == "agents" {
			return m.async(m.agentsCmd())
		}
		key, err := m.keyArg(name, args)
		if err != nil {
			return m.fail(err.Error())
		}
		switch name {
		case "start":
			return m.async(m.startCmd(key))
		case "status":
			return m.async(m.statusCmd(key))
		}
		return m.async(m.logsCmd(key))
	}
	return m.fail(fmt.Sprintf("unknown command %q, type 'help'", name))
}

func (m Model) fail(msg string) (tea.Model, tea.Cmd) {
	m.print(errStyle.Render(msg), "")
	return m, nil
}

func (m Model) async(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m.busy = true
	return m, cmd
}

// resolve turns "2" into the key of item 2 from the last list, and upper-cases keys.
func (m Model) resolve(arg string) (string, error) {
	if n, err := strconv.Atoi(arg); err == nil {
		if len(m.tickets) == 0 {
			return "", fmt.Errorf("run 'list' before selecting by number")
		}
		if n < 1 || n > len(m.tickets) {
			return "", fmt.Errorf("no ticket #%d (list has %d)", n, len(m.tickets))
		}
		return m.tickets[n-1].Key, nil
	}
	return strings.ToUpper(arg), nil
}

func (m Model) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), m.d.Timeout)
}

func (m Model) listCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		ts, err := m.d.Jira.AssignedTo(ctx, m.d.User)
		if err != nil {
			return result{lines: []string{errStyle.Render("could not list tickets: " + err.Error())}}
		}
		if len(ts) == 0 {
			return result{lines: []string{dimStyle.Render("no tickets assigned to " + m.d.User)}, tickets: []jira.Ticket{}}
		}
		lines := []string{headerStyle.Render(fmt.Sprintf("%-3s %-10s %-10s %s", "#", "KEY", "STATUS", "SUMMARY"))}
		for i, t := range ts {
			lines = append(lines, fmt.Sprintf("%-3d %-10s %s %s", i+1, t.Key,
				statusStyle(t.Status).Render(fmt.Sprintf("%-10s", t.Status)), t.Summary))
		}
		lines = append(lines, dimStyle.Render(fmt.Sprintf("%d tickets", len(ts))))
		return result{lines: lines, tickets: ts}
	}
}

func (m Model) selectCmd(key string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		t, err := m.d.Jira.Ticket(ctx, key)
		if err != nil {
			return result{lines: []string{errStyle.Render(err.Error())}}
		}
		if t.Assignee != m.d.User {
			return result{lines: []string{errStyle.Render(t.Key + " is not assigned to " + m.d.User)}}
		}
		return result{
			lines:    []string{okStyle.Render("selected ") + t.Key + "  " + t.Summary + "  " + statusStyle(t.Status).Render("["+t.Status+"]")},
			selected: &t,
		}
	}
}

func (m Model) detailsCmd(key string, repoOnly bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		t, err := m.d.Jira.Ticket(ctx, key)
		if err != nil {
			return result{lines: []string{errStyle.Render(err.Error())}}
		}
		var l []string
		add := func(s ...string) { l = append(l, s...) }
		if !repoOnly {
			add(titleStyle.Render(t.Key+"  "+t.Summary),
				labelStyle.Render("Status: ")+statusStyle(t.Status).Render(t.Status),
				labelStyle.Render("Epic:   ")+t.EpicID, "",
				labelStyle.Render("Description"))
			add(strings.Split(t.Description, "\n")...)
			add("", labelStyle.Render("Supporting documents"))
			if len(t.Documents) == 0 {
				add(dimStyle.Render("  none"))
			}
			for _, d := range t.Documents {
				add("  • " + d.Title + "  " + dimStyle.Render(d.URL))
			}
			add("")
		}
		url, ok := m.d.Epics.RepoFor(t.EpicID)
		if !ok {
			add(errStyle.Render("no git repo mapped for epic " + t.EpicID))
			return result{lines: l}
		}
		add(labelStyle.Render("Git repo ")+dimStyle.Render("(epic "+t.EpicID+")"), "  "+url)
		branches, err := m.d.Branches.Branches(ctx, url)
		if err != nil {
			add(errStyle.Render("  branches unavailable: " + err.Error()))
			return result{lines: l}
		}
		add(labelStyle.Render("Branches ") + dimStyle.Render("(placeholder)"))
		for _, b := range branches {
			add("  • " + b)
		}
		return result{lines: l}
	}
}

// ---- agentd commands ----

// keyArg is the ticket for start/status/logs: the argument, else the selected ticket.
func (m Model) keyArg(name string, args []string) (string, error) {
	switch {
	case len(args) == 1:
		return m.resolve(args[0])
	case len(args) > 1:
		return "", fmt.Errorf("usage: %s [KEY]", name)
	case m.selected != nil:
		return m.selected.Key, nil
	}
	return "", fmt.Errorf("no ticket selected: run 'select <KEY>' or '%s <KEY>'", name)
}

func (m Model) statusLine(s backend.Status) string {
	line := fmt.Sprintf("%-10s %s  step %d  %s", s.Ticket, agentStyle(s.State).Render(fmt.Sprintf("%-11s", s.State)), s.Step, s.Message)
	if s.Branch != "" {
		line += dimStyle.Render("  [" + s.Branch + "]")
	}
	return line
}

func (m Model) fromErr(err error) tea.Msg {
	return result{lines: []string{errStyle.Render(err.Error())}}
}

// startCmd builds the bundle from the Jira ticket and sends it. Jira is read here,
// in the TUI; agentd never talks to Jira.
func (m Model) startCmd(key string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		t, err := m.d.Jira.Ticket(ctx, key)
		if err != nil {
			return m.fromErr(err)
		}
		if t.Assignee != m.d.User {
			return m.fromErr(fmt.Errorf("%s is not assigned to %s", t.Key, m.d.User))
		}
		url, ok := m.d.Epics.RepoFor(t.EpicID)
		if !ok {
			return m.fromErr(fmt.Errorf("no git repo mapped for epic %s", t.EpicID))
		}
		st, err := m.d.Agentd.Start(ctx, backend.Bundle{
			Ticket: backend.Ticket{Key: t.Key, Summary: t.Summary, EpicID: t.EpicID, Description: t.Description, Assignee: t.Assignee},
			Repo:   backend.Repo{URL: url},
			Tools:  backend.Tools{AllowWrite: true, AllowBash: true, Test: m.d.Test},
		})
		if err != nil {
			return m.fromErr(err)
		}
		return result{lines: []string{okStyle.Render("started ") + m.statusLine(st), dimStyle.Render("repo " + url)}}
	}
}

func (m Model) agentsCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		sts, err := m.d.Agentd.List(ctx)
		if err != nil {
			return m.fromErr(err)
		}
		if len(sts) == 0 {
			return result{lines: []string{dimStyle.Render("no agents yet")}}
		}
		var l []string
		for _, s := range sts {
			l = append(l, m.statusLine(s))
		}
		return result{lines: l}
	}
}

func (m Model) statusCmd(key string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		s, err := m.d.Agentd.Status(ctx, key)
		if err != nil {
			return m.fromErr(err)
		}
		return result{lines: []string{m.statusLine(s), dimStyle.Render("run folder " + s.RunDir)}}
	}
}

func (m Model) logsCmd(key string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx()
		defer cancel()
		lines, err := m.d.Agentd.Logs(ctx, key, 30)
		if err != nil {
			return m.fromErr(err)
		}
		return result{lines: lines}
	}
}

// ---- view ----

func (m Model) View() string {
	var lines []string
	for _, l := range m.out {
		lines = append(lines, wrap(l, m.width)...)
	}
	prompt := promptStyle.Render("> ") + string(m.input) + "█"
	if m.busy {
		prompt = dimStyle.Render("working…")
	}
	status := dimStyle.Render("no ticket selected")
	if m.selected != nil {
		status = dimStyle.Render("selected: ") + m.selected.Key
	}
	footer := []string{"", prompt, status + dimStyle.Render("  ·  ↑/↓ history · esc clear line · ctrl+c quit")}

	// Show the newest output that fits above the prompt.
	if m.height > 0 {
		room := m.height - len(footer)
		if room < 1 {
			room = 1
		}
		if len(lines) > room {
			lines = lines[len(lines)-room:]
		}
	}
	return strings.Join(append(lines, footer...), "\n")
}

// wrap hard-wraps plain text to the width. Styled lines (with escape codes)
// are left as they are, since their visible width differs from their length.
func wrap(s string, width int) []string {
	r := []rune(s)
	if width <= 0 || len(r) <= width || strings.ContainsRune(s, '\x1b') {
		return []string{s}
	}
	var out []string
	for len(r) > width {
		out = append(out, string(r[:width]))
		r = r[width:]
	}
	return append(out, string(r))
}
