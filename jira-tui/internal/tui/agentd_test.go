package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"jira-tui/internal/backend"
	"jira-tui/internal/jira"
	"jira-tui/internal/repo"
)

type fakeAgentd struct{ started []backend.Bundle }

func (f *fakeAgentd) Start(_ context.Context, b backend.Bundle) (backend.Status, error) {
	for _, s := range f.started {
		if s.Repo.URL == b.Repo.URL {
			return backend.Status{}, errors.New("agentd: repo is already being worked on")
		}
	}
	f.started = append(f.started, b)
	return backend.Status{Ticket: b.Ticket.Key, State: "preparing", Message: "queued", Branch: "agent/x"}, nil
}
func (f *fakeAgentd) List(context.Context) ([]backend.Status, error) {
	var out []backend.Status
	for _, b := range f.started {
		out = append(out, backend.Status{Ticket: b.Ticket.Key, State: "coding", Step: 2})
	}
	return out, nil
}
func (f *fakeAgentd) Status(_ context.Context, k string) (backend.Status, error) {
	return backend.Status{Ticket: k, State: "pushed", RunDir: "C:/runs/" + k}, nil
}
func (f *fakeAgentd) Logs(_ context.Context, k string, _ int) ([]string, error) {
	return []string{"12:00:00  tool read go.mod"}, nil
}

func TestStartTwoTickets(t *testing.T) {
	mock := jira.NewMock()
	mock.Delay = 0
	fa := &fakeAgentd{}
	var m tea.Model = New(Deps{User: "ash", Jira: mock, Epics: repo.DefaultEpicMap(), Branches: repo.Placeholder{},
		Agentd: fa, Test: []string{"go", "test", "./..."}})

	m = typeCmd(t, m, "start PAY-101")
	m = typeCmd(t, m, "start LED-220")
	if len(fa.started) != 2 || fa.started[0].Repo.URL == fa.started[1].Repo.URL {
		t.Fatalf("want two tickets on two repos: %+v", fa.started)
	}
	b := fa.started[0]
	if !b.Tools.AllowBash || !b.Tools.AllowWrite || strings.Join(b.Tools.Test, " ") != "go test ./..." || b.Ticket.Description == "" {
		t.Fatalf("bundle: %+v", b)
	}
	// A second ticket on the same repo is reported, not hidden.
	m = typeCmd(t, m, "start PAY-104")
	if !strings.Contains(out(m), "already being worked on") {
		t.Fatalf("no repo busy message:\n%s", out(m))
	}
	m = typeCmd(t, m, "agents")
	m = typeCmd(t, m, "status PAY-101")
	m = typeCmd(t, m, "logs PAY-101")
	for _, want := range []string{"PAY-101", "LED-220", "pushed", "tool read go.mod"} {
		if !strings.Contains(out(m), want) {
			t.Fatalf("output missing %q:\n%s", want, out(m))
		}
	}
	m = typeCmd(t, m, "start NEW-1") // epic has no repo
	if !strings.Contains(out(m), "no git repo mapped") {
		t.Fatalf("unmapped epic:\n%s", out(m))
	}
}
