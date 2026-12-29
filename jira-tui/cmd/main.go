package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"jira-tui/internal/backend"
	"jira-tui/internal/config"
	"jira-tui/internal/jira"
	"jira-tui/internal/repo"
	"jira-tui/internal/tui"
)

func main() {
	home, _ := os.UserHomeDir()
	user := flag.String("user", "ash", "Jira user whose assigned tickets are listed")
	socket := flag.String("socket", filepath.Join(home, ".agentd", "agentd.sock"), "agentd Unix socket")
	test := flag.String("test", "go test ./...", "command the backend runs to verify a ticket (split on spaces, no shell)")
	cfgPath := flag.String("config", "config.yaml", "config file: jira.endpoint")
	flag.Parse()

	cfg, err := config.GetConfig(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	m := tui.New(tui.Deps{
		User:         *user,
		JiraEndpoint: cfg.Jira.Endpoint,
		Jira:         jira.NewMock(),
		Epics:        repo.DefaultEpicMap(),
		Branches:     repo.Placeholder{Delay: 200 * time.Millisecond},
		Agentd:       backend.New(*socket),
		Test:         strings.Fields(*test),
	})
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
