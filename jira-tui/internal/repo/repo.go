// Package repo maps epics to git repositories and lists branches.
// Stage 1: both are placeholders. Later, BranchLister can run `git ls-remote --heads`.
package repo

import (
	"context"
	"fmt"
	"time"
)

// EpicMap maps a Jira epic ID to a git repo URL.
type EpicMap map[string]string

func DefaultEpicMap() EpicMap {
	return EpicMap{
		// Replace the two GitHub URLs with your own repos; they must also be in allowed_repos in jira-backend/config.yaml.
		"PAY-EPIC-1": "https://github.com/YOUR-ORG/payments-api.git",
		"LED-EPIC-7": "https://github.com/YOUR-ORG/ledger-service.git",
		"DL-EPIC-1":  "https://github.com/Arush-dayal/StyleTransferNet.git",
		"OPS-EPIC-2": "https://git.example.internal/ops/gateway-config.git",
	}
}

func (m EpicMap) RepoFor(epicID string) (string, bool) {
	url, ok := m[epicID]
	return url, ok
}

// BranchLister lists branches of a repo. Read-only.
type BranchLister interface {
	Branches(ctx context.Context, repoURL string) ([]string, error)
}

// Placeholder returns fixed branches so the TUI can be built before git access exists.
type Placeholder struct{ Delay time.Duration }

func (p Placeholder) Branches(ctx context.Context, repoURL string) ([]string, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(p.Delay):
	}
	if repoURL == "" {
		return nil, fmt.Errorf("no repo URL")
	}
	return []string{"main", "develop", "release/2026.12", "feature/placeholder"}, nil
}
