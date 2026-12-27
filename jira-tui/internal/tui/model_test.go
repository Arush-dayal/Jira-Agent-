package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"jira-tui/internal/jira"
	"jira-tui/internal/repo"
)

// typeCmd types a line, presses enter and runs any async command to completion.
func typeCmd(t *testing.T, m tea.Model, line string) tea.Model {
	t.Helper()
	for _, r := range line {
		var k tea.KeyMsg
		if r == ' ' {
			k = tea.KeyMsg{Type: tea.KeySpace}
		} else {
			k = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
		}
		m, _ = m.Update(k)
	}
	var msg tea.Msg = tea.KeyMsg{Type: tea.KeyEnter}
	for msg != nil {
		var cmd tea.Cmd
		m, cmd = m.Update(msg)
		if cmd == nil {
			break
		}
		msg = cmd()
		if _, quit := msg.(tea.QuitMsg); quit {
			break
		}
	}
	return m
}

func newModel() tea.Model {
	mock := jira.NewMock()
	mock.Delay = 0
	return New(Deps{User: "ash", Jira: mock, Epics: repo.DefaultEpicMap(), Branches: repo.Placeholder{}})
}

func out(m tea.Model) string { return strings.Join(m.(Model).out, "\n") }

func TestListSelectDetails(t *testing.T) {
	m := newModel()
	m = typeCmd(t, m, "list")
	o := out(m)
	if strings.Contains(o, "PAY-110") {
		t.Fatal("other user's ticket listed")
	}
	if !(strings.Index(o, "PAY-101") < strings.Index(o, "LED-220") && strings.Index(o, "LED-220") < strings.Index(o, "OPS-12")) {
		t.Fatalf("not sorted:\n%s", o)
	}

	m = typeCmd(t, m, "select 2") // #2 is PAY-101
	if m.(Model).selected == nil || m.(Model).selected.Key != "PAY-101" {
		t.Fatalf("select by number failed:\n%s", out(m))
	}

	m = typeCmd(t, m, "details")
	for _, want := range []string{"Idempotency-Key", "PAY-EPIC-1", "Payments API spec", "payments-api.git", "develop"} {
		if !strings.Contains(out(m), want) {
			t.Fatalf("details missing %q:\n%s", want, out(m))
		}
	}
}

func TestErrorsAndShortcuts(t *testing.T) {
	m := newModel()
	m = typeCmd(t, m, "details")
	if !strings.Contains(out(m), "no ticket selected") {
		t.Fatal(out(m))
	}
	m = typeCmd(t, m, "select 1")
	if !strings.Contains(out(m), "run 'list' before") {
		t.Fatal(out(m))
	}
	m = typeCmd(t, m, "select pay-110")
	if !strings.Contains(out(m), "not assigned to ash") {
		t.Fatal(out(m))
	}
	m = typeCmd(t, m, "repo NEW-1")
	if !strings.Contains(out(m), "no git repo mapped for epic UNMAPPED-EPIC") {
		t.Fatal(out(m))
	}
	m = typeCmd(t, m, "frobnicate")
	if !strings.Contains(out(m), "unknown command") {
		t.Fatal(out(m))
	}
	m = typeCmd(t, m, "clear")
	if len(m.(Model).out) != 0 {
		t.Fatal("clear did not clear")
	}
	if !strings.Contains(m.View(), "> ") {
		t.Fatal("prompt missing")
	}
}
