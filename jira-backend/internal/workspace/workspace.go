// Package workspace runs the git commands. Every command goes through exec.Command.
//
// Orchestrator only (talks to the remote): Clone, NewBranch, Push, Remove.
// Agent only (local): Commit, and for diff.log Snapshot, Diff, Head, ShowHead.
package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// git runs one git command in dir with hooks disabled and no prompts. It uses the
// server user's own git credentials (SSH key or credential helper), like a shell would.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	return gitEnv(ctx, dir, nil, args...)
}

// gitEnv is git with extra environment variables.
func gitEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	full := append([]string{"-c", "core.hooksPath=NUL", "-c", "user.name=agentd", "-c", "user.email=agentd@localhost"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Clone clones only the base branch of url into dir and returns its commit.
func Clone(ctx context.Context, url, base, dir string) (string, error) {
	if _, err := git(ctx, "", "clone", "--single-branch", "--branch", base, "--", url, dir); err != nil {
		return "", err
	}
	return git(ctx, dir, "rev-parse", "HEAD")
}

// NewBranch creates and checks out the ticket's branch.
func NewBranch(ctx context.Context, dir, branch string) error {
	_, err := git(ctx, dir, "checkout", "-q", "-b", branch)
	return err
}

// Commit adds and commits everything on the current branch, writes the diff from
// base to patchPath, and returns the changed files.
func Commit(ctx context.Context, dir, base, message, patchPath string) ([]string, error) {
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return nil, err
	}
	if _, err := git(ctx, dir, "diff", "--cached", "--quiet"); err != nil {
		if _, err := git(ctx, dir, "commit", "-q", "-m", message); err != nil {
			return nil, err
		}
	}
	names, err := git(ctx, dir, "diff", "--name-only", base, "HEAD")
	if err != nil {
		return nil, err
	}
	patch, err := git(ctx, dir, "diff", "--binary", base, "HEAD")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(patchPath, []byte(patch+"\n"), 0o600); err != nil {
		return nil, err
	}
	if names == "" {
		return nil, nil
	}
	return strings.Split(names, "\n"), nil
}

// Snapshot stores the clone's current files (untracked included, ignored not) as a git
// tree and returns its id. It stages into its own index file, so the real index, the
// branch and the history are untouched; the extra objects are never pushed.
func Snapshot(ctx context.Context, dir, index string) (string, error) {
	if _, err := os.Stat(index); err != nil {
		// Start from the clone's index so unchanged files are not hashed again.
		data, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
		if err != nil && !os.IsNotExist(err) { // an empty repo has no index yet
			return "", err
		}
		if err == nil {
			if err := os.WriteFile(index, data, 0o600); err != nil {
				return "", err
			}
		}
	}
	os.Remove(index + ".lock") // left behind if an earlier snapshot timed out
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := gitEnv(ctx, dir, env, "add", "-A"); err != nil {
		return "", err
	}
	return gitEnv(ctx, dir, env, "write-tree")
}

// Diff compares two commits or snapshots. opts choose the format, such as --stat or --patch.
func Diff(ctx context.Context, dir, from, to string, opts ...string) (string, error) {
	args := append([]string{"diff", "--no-color", "--no-ext-diff"}, opts...)
	return git(ctx, dir, append(args, from, to)...)
}

// Head returns the current commit.
func Head(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "HEAD")
}

// ShowHead returns the last commit as text: hash, date, message, file stats and diff.
func ShowHead(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "show", "--no-color", "--no-ext-diff", "--stat", "--patch", "HEAD")
}

// Push pushes the branch to origin. Never forced.
func Push(ctx context.Context, dir, branch string) error {
	_, err := git(ctx, dir, "push", "--porcelain", "origin", "HEAD:refs/heads/"+branch)
	return err
}

// Remove deletes the clone to free its space.
func Remove(dir string) error { return os.RemoveAll(dir) }
