// Package orchestrator owns the running agents: one goroutine per ticket, at most Max
// at once, and at most one ticket per repo. It runs every git command that talks to
// the remote: it clones the repo and creates the ticket's branch, the agent adds and
// commits on that branch, then the orchestrator pushes it and frees the repo.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"agentd/internal/agent"
	"agentd/internal/api"
	"agentd/internal/workspace"
)

var (
	ErrNotFound = errors.New("no agent for this ticket")
	ErrBusy     = errors.New("an agent is already running for this ticket")
	ErrFull     = errors.New("maximum number of running agents reached")
	ErrRepo     = errors.New("repo is not in the backend's allowed_repos")
	ErrRepoBusy = errors.New("repo is already being worked on")
)

type Orchestrator struct {
	Max         int
	RunsDir     string
	Deps        agent.Deps
	RepoAllowed func(url string) bool
	BaseBranch  string // branch the orchestrator clones

	mu     sync.Mutex
	agents map[string]*agent.Agent // latest run per ticket
	repos  map[string]string       // repo URL → ticket working on it
	wg     sync.WaitGroup
}

func New(max int, runsDir string, deps agent.Deps, repoAllowed func(string) bool, baseBranch string) *Orchestrator {
	return &Orchestrator{Max: max, RunsDir: runsDir, Deps: deps, RepoAllowed: repoAllowed, BaseBranch: baseBranch,
		agents: map[string]*agent.Agent{}, repos: map[string]string{}}
}

// repoKey compares repo URLs ignoring a trailing slash or .git.
func repoKey(url string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(url), "/"), ".git")
}

// release frees the ticket's repo. With cleanup it also deletes the clone.
func (o *Orchestrator) release(a *agent.Agent, cleanup bool) {
	r := a.Result()
	o.mu.Lock()
	if o.repos[repoKey(r.RepoURL)] == r.Ticket.Key {
		delete(o.repos, repoKey(r.RepoURL))
	}
	o.mu.Unlock()
	if cleanup && r.WorkDir != "" {
		if err := workspace.Remove(r.WorkDir); err == nil {
			a.Log("orchestrator freed %s and deleted its clone", r.RepoURL)
			return
		}
	}
	a.Log("orchestrator freed %s", r.RepoURL)
}

// finish frees the repo once a run has ended for good. A push_failed run keeps
// its repo and clone so the push can be retried (or stopped to give up).
func (o *Orchestrator) finish(a *agent.Agent) {
	switch a.Status().State {
	case api.StatePushed, api.StateDone:
		o.release(a, true)
	case api.StateFailed, api.StateStopped:
		o.release(a, false) // keep the clone for inspection
	}
}

func (o *Orchestrator) running() int {
	n := 0
	for _, a := range o.agents {
		if !api.Finished(a.Status().State) {
			n++
		}
	}
	return n
}

// Start launches an agent for the bundle's ticket. A finished ticket can be started again.
func (o *Orchestrator) Start(b api.Bundle) (api.Status, error) {
	if err := b.Validate(); err != nil {
		return api.Status{}, err
	}
	if !o.RepoAllowed(b.Repo.URL) {
		return api.Status{}, ErrRepo
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if a, ok := o.agents[b.Ticket.Key]; ok && !api.Finished(a.Status().State) {
		return api.Status{}, ErrBusy
	}
	if owner, ok := o.repos[repoKey(b.Repo.URL)]; ok {
		return api.Status{}, fmt.Errorf("%w: %s is being worked on by %s", ErrRepoBusy, b.Repo.URL, owner)
	}
	if o.running() >= o.Max {
		return api.Status{}, ErrFull
	}
	a, err := agent.New(b, o.Deps, o.RunsDir)
	if err != nil {
		return api.Status{}, err
	}
	o.agents[b.Ticket.Key] = a
	o.repos[repoKey(b.Repo.URL)] = b.Ticket.Key
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		a.Run(o.prepare(a, b.Repo.URL))
		if a.Status().State == api.StateCommitted {
			o.push(a)
		}
		o.finish(a)
	}()
	return a.Status(), nil
}

// prepare is the orchestrator's clone step, handed to the agent as its first step.
func (o *Orchestrator) prepare(a *agent.Agent, url string) agent.Prepare {
	return func(ctx context.Context, dir, branch string) (string, error) {
		a.SetState(api.StatePreparing, "orchestrator cloning "+url+" ("+o.BaseBranch+")")
		base, err := workspace.Clone(ctx, url, o.BaseBranch, dir)
		if err != nil {
			return "", err
		}
		if err := workspace.NewBranch(ctx, dir, branch); err != nil {
			return "", err
		}
		a.Log("orchestrator cloned %s into %s, branch %s from %s@%.8s", url, dir, branch, o.BaseBranch, base)
		return base, nil
	}
}

func (o *Orchestrator) get(ticket string) (*agent.Agent, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	a, ok := o.agents[ticket]
	if !ok {
		return nil, ErrNotFound
	}
	return a, nil
}

func (o *Orchestrator) List() []api.Status {
	o.mu.Lock()
	out := make([]api.Status, 0, len(o.agents))
	for _, a := range o.agents {
		out = append(out, a.Status())
	}
	o.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

func (o *Orchestrator) Status(ticket string) (api.Status, error) {
	a, err := o.get(ticket)
	if err != nil {
		return api.Status{}, err
	}
	return a.Status(), nil
}

func (o *Orchestrator) Pause(ticket string) (api.Status, error) {
	return o.act(ticket, (*agent.Agent).Pause)
}

func (o *Orchestrator) Resume(ticket string) (api.Status, error) {
	return o.act(ticket, (*agent.Agent).Resume)
}

// Publish retries the push of a run in state push_failed.
func (o *Orchestrator) Publish(ticket string) (api.Status, error) {
	return o.act(ticket, func(a *agent.Agent) error {
		if err := a.BeginRepush(); err != nil {
			return err
		}
		o.wg.Add(1)
		go func() {
			defer o.wg.Done()
			o.push(a)
			o.finish(a)
		}()
		return nil
	})
}

// push pushes a committed agent branch to the remote repo.
// It runs after the agent's goroutine has finished its work.
func (o *Orchestrator) push(a *agent.Agent) {
	defer func() {
		if r := recover(); r != nil {
			a.SetState(api.StatePushFailed, fmt.Sprint("internal error: ", r))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r := a.Result()
	a.SetState(api.StatePushing, "orchestrator pushing "+r.Branch)
	if err := workspace.Push(ctx, r.WorkDir, r.Branch); err != nil {
		a.SetState(api.StatePushFailed, "push failed: "+err.Error())
		return
	}
	a.SetState(api.StatePushed, fmt.Sprintf("pushed %s (%d files) to %s", r.Branch, len(r.Files), r.RepoURL))
}

func (o *Orchestrator) Stop(ticket string) (api.Status, error) {
	return o.act(ticket, func(a *agent.Agent) error {
		if a.Status().State == api.StatePushFailed { // give up on pushing: free the repo, keep the clone
			a.SetState(api.StateStopped, "push abandoned by user")
			o.release(a, false)
			return nil
		}
		if api.Finished(a.Status().State) {
			return errors.New("agent has finished")
		}
		a.Stop()
		select { // give it a moment so the reply shows the final state
		case <-a.Done():
		case <-time.After(3 * time.Second):
		}
		return nil
	})
}

func (o *Orchestrator) act(ticket string, f func(*agent.Agent) error) (api.Status, error) {
	a, err := o.get(ticket)
	if err != nil {
		return api.Status{}, err
	}
	if err := f(a); err != nil {
		return api.Status{}, err
	}
	return a.Status(), nil
}

func (o *Orchestrator) Logs(ticket string, n int) ([]string, error) {
	a, err := o.get(ticket)
	if err != nil {
		return nil, err
	}
	return agent.Logs(a.Status().RunDir, n)
}

// Shutdown stops every agent and waits up to timeout for them to exit.
func (o *Orchestrator) Shutdown(timeout time.Duration) {
	o.mu.Lock()
	for _, a := range o.agents {
		a.Stop()
	}
	o.mu.Unlock()
	done := make(chan struct{})
	go func() { o.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}
