package repo

import (
	"context"
	"testing"
)

func TestEpicMap(t *testing.T) {
	m := DefaultEpicMap()
	if _, ok := m.RepoFor("PAY-EPIC-1"); !ok {
		t.Fatal("expected mapping")
	}
	if _, ok := m.RepoFor("UNMAPPED-EPIC"); ok {
		t.Fatal("unexpected mapping")
	}
}

func TestPlaceholderBranches(t *testing.T) {
	b, err := Placeholder{}.Branches(context.Background(), "x")
	if err != nil || len(b) == 0 {
		t.Fatal(b, err)
	}
	if _, err := (Placeholder{}).Branches(context.Background(), ""); err == nil {
		t.Fatal("expected error for empty URL")
	}
}
