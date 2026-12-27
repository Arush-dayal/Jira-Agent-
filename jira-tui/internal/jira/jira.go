// Package jira holds the read-only ticket model and the client interface.
// Stage 1 uses the mock client; a real REST client implements the same interface later.
package jira

import (
	"context"
	"sort"
)

// Status values, in the order the TUI lists them.
const (
	StatusAccepted = "Accepted"
	StatusInDev    = "In Dev"
	StatusDone     = "Done"
)

var statusRank = map[string]int{StatusAccepted: 0, StatusInDev: 1, StatusDone: 2}

type Document struct {
	Title string
	URL   string
}

type Ticket struct {
	Key         string
	Summary     string
	Status      string
	Assignee    string
	EpicID      string
	Description string
	Documents   []Document // supporting docs such as API specs
}

// Client is read-only: no method changes anything in Jira.
type Client interface {
	AssignedTo(ctx context.Context, user string) ([]Ticket, error)
	Ticket(ctx context.Context, key string) (Ticket, error)
}

// SortByStatus orders tickets Accepted, In Dev, Done, then unknown statuses, then by key.
func SortByStatus(ts []Ticket) {
	rank := func(s string) int {
		if r, ok := statusRank[s]; ok {
			return r
		}
		return len(statusRank)
	}
	sort.SliceStable(ts, func(i, j int) bool {
		ri, rj := rank(ts[i].Status), rank(ts[j].Status)
		if ri != rj {
			return ri < rj
		}
		return ts[i].Key < ts[j].Key
	})
}
