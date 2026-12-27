package tui

import "github.com/charmbracelet/lipgloss"

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63"))
	promptStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	cmdStyle    = lipgloss.NewStyle().Bold(true)
	labelStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("245"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	okStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))

	statusStyles = map[string]lipgloss.Style{
		"Accepted": lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		"In Dev":   lipgloss.NewStyle().Foreground(lipgloss.Color("39")),
		"Done":     lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
	}
)

// agentStyle colors an agentd state: green when pushed, red on failure, dim when waiting.
func agentStyle(state string) lipgloss.Style {
	switch state {
	case "pushed", "done":
		return okStyle
	case "failed", "push_failed", "stopped":
		return errStyle
	case "paused":
		return dimStyle
	}
	return statusStyles["In Dev"]
}

func statusStyle(s string) lipgloss.Style {
	if st, ok := statusStyles[s]; ok {
		return st
	}
	return dimStyle
}
