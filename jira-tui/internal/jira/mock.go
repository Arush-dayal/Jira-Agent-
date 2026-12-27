package jira

import (
	"context"
	"fmt"
	"time"
)

// Mock is an in-memory stand-in for the Jira REST API.
type Mock struct {
	Delay   time.Duration // simulates network latency
	tickets []Ticket
}

func NewMock() *Mock {
	return &Mock{Delay: 300 * time.Millisecond, tickets: []Ticket{
		{
			Key: "PAY-101", Summary: "Add idempotency key to payment create API", Status: StatusAccepted,
			Assignee: "ash", EpicID: "PAY-EPIC-1",
			Description: "Clients retry POST /v1/payments on timeouts, which can create duplicate payments.\n\n" +
				"Task:\n- Accept an Idempotency-Key header on POST /v1/payments.\n" +
				"- Store the key with the response for 24 hours.\n- Return the stored response on a repeated key.\n\n" +
				"Acceptance criteria:\n- Two requests with the same key create one payment.\n- Unit tests cover the replay path.",
			Documents: []Document{
				{"Payments API spec", "https://docs.example.internal/payments/openapi.yaml"},
				{"Idempotency design note", "https://wiki.example.internal/pay/idempotency"},
			},
		},
		{
			Key: "PAY-104", Summary: "Validate currency codes against ISO 4217", Status: StatusAccepted,
			Assignee: "ash", EpicID: "PAY-EPIC-1",
			Description: "Reject payments whose currency is not a valid ISO 4217 code with HTTP 400.",
			Documents:   []Document{{"Payments API spec", "https://docs.example.internal/payments/openapi.yaml"}},
		},
		{
			Key: "LED-220", Summary: "Expose ledger balance snapshot endpoint", Status: StatusInDev,
			Assignee: "ash", EpicID: "LED-EPIC-7",
			Description: "Add GET /v1/accounts/{id}/balance returning the latest snapshot and its timestamp.",
			Documents:   []Document{{"Ledger service API", "https://docs.example.internal/ledger/api"}},
		},
		{
			Key: "OPS-12", Summary: "Rotate gateway TLS certificates", Status: StatusDone,
			Assignee: "ash", EpicID: "OPS-EPIC-2",
			Description: "Rotate certificates on the NGINX gateway before expiry.",
		},
		{
			Key: "PAY-110", Summary: "Refund webhook retries", Status: StatusInDev,
			Assignee: "ravi", EpicID: "PAY-EPIC-1",
			Description: "Assigned to someone else; must not appear in ash's list.",
		},
		{
			Key: "NEW-1", Summary: "Ticket whose epic has no repo mapping", Status: StatusAccepted,
			Assignee: "ash", EpicID: "UNMAPPED-EPIC",
			Description: "Shows how the TUI handles a missing epic-to-repo mapping.",
		},
	}}
}

func (m *Mock) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(m.Delay):
		return nil
	}
}

func (m *Mock) AssignedTo(ctx context.Context, user string) ([]Ticket, error) {
	if err := m.wait(ctx); err != nil {
		return nil, err
	}
	var out []Ticket
	for _, t := range m.tickets {
		if t.Assignee == user {
			out = append(out, t)
		}
	}
	SortByStatus(out)
	return out, nil
}

func (m *Mock) Ticket(ctx context.Context, key string) (Ticket, error) {
	if err := m.wait(ctx); err != nil {
		return Ticket{}, err
	}
	for _, t := range m.tickets {
		if t.Key == key {
			return t, nil
		}
	}
	return Ticket{}, fmt.Errorf("ticket %s not found", key)
}
