package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffLog(t *testing.T) {
	ctx := context.Background()
	run := t.TempDir()
	ws := filepath.Join(run, "workspace")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", ws, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(ws, 0o755)
	git("init", "-q", "-b", "main")
	write("a.txt", "one\n")
	write(".gitignore", "*.exe\n")
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	d := newDiffLog(run, ws, git("rev-parse", "HEAD"), "agent/x")
	// step runs one change and returns only the text it added to diff.log.
	step := func(what string) string {
		t.Helper()
		before, _ := os.ReadFile(d.path)
		if err := d.change(ctx, what); err != nil {
			t.Fatal(err)
		}
		after, _ := os.ReadFile(d.path)
		return string(after[len(before):])
	}

	if got := step("nothing"); got != "" {
		t.Fatalf("entry without a change: %s", got)
	}
	if _, err := os.Stat(d.index); !os.IsNotExist(err) {
		t.Fatalf("git ran although no file changed: %v", err)
	}
	write("a.txt", "two\n")
	if got := step("step 1: edit a.txt"); !strings.Contains(got, "changed after step 1: edit a.txt") || !strings.Contains(got, "-one") || !strings.Contains(got, "+two") {
		t.Fatalf("edit: %s", got)
	}
	// A new untracked file is logged, without repeating the earlier edit; ignored files are not.
	write("b.txt", "new\n")
	write("tool.exe", "binary\n")
	if got := step("step 2"); !strings.Contains(got, "+new") || strings.Contains(got, "a.txt") || strings.Contains(got, "tool.exe") {
		t.Fatalf("new file: %s", got)
	}
	os.Remove(filepath.Join(ws, "b.txt"))
	if got := step("step 3"); !strings.Contains(got, "deleted file") {
		t.Fatalf("delete: %s", got)
	}
	// The clone's real index was never touched.
	if staged := git("diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("snapshot staged %q", staged)
	}

	// Not committed: says why and what is left, including a change nobody logged yet.
	write("late.txt", "late\n")
	step("step 4")
	// An edit that keeps size and time is invisible to the scan; the final check finds it.
	late := filepath.Join(ws, "late.txt")
	fi, err := os.Stat(late)
	if err != nil {
		t.Fatal(err)
	}
	write("late.txt", "LATE\n")
	if err := os.Chtimes(late, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := step("step 5"); got != "" {
		t.Fatalf("scan saw the hidden edit: %s", got)
	}
	if err := d.outcome(ctx, errors.New("tests still failing")); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(d.path)
	_, final, ok := strings.Cut(string(log), "NOT COMMITTED: tests still failing")
	if !ok || !strings.Contains(final, "a.txt") || !strings.Contains(final, "late.txt") || !strings.Contains(string(log), "+LATE") {
		t.Fatalf("outcome: %s", log)
	}

	// Committed, then stopped: the commit exists, so the log must say so.
	git("add", "-A")
	git("commit", "-q", "-m", "the work")
	if err := d.outcome(ctx, errors.New("stopped by user")); err != nil {
		t.Fatal(err)
	}
	log, _ = os.ReadFile(d.path)
	if !strings.Contains(string(log), " COMMITTED on agent/x") || !strings.Contains(string(log), "the work") {
		t.Fatalf("committed outcome: %s", log)
	}
}
