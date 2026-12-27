package jira

import (
	"context"
	"testing"
)

func TestAssignedToFiltersAndSorts(t *testing.T) {
	m := NewMock()
	m.Delay = 0
	ts, err := m.AssignedTo(context.Background(), "ash")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"NEW-1", "PAY-101", "PAY-104", "LED-220", "OPS-12"}
	if len(ts) != len(want) {
		t.Fatalf("got %d tickets", len(ts))
	}
	for i, k := range want {
		if ts[i].Key != k {
			t.Fatalf("position %d: got %s, want %s", i, ts[i].Key, k)
		}
	}
}

func TestTicketNotFound(t *testing.T) {
	m := NewMock()
	m.Delay = 0
	if _, err := m.Ticket(context.Background(), "NOPE-1"); err == nil {
		t.Fatal("expected error")
	}
}
