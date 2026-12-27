package agent

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentd/internal/workspace"
)

// diffLog writes <run dir>/diff.log: one entry each time files in the clone changed, then
// one final entry saying whether the work was committed. Only the agent's goroutine uses it.
type diffLog struct {
	path   string // diff.log
	dir    string // the clone
	index  string // private git index for snapshots, outside the clone
	base   string // commit the run started from
	last   string // snapshot (or base) the next entry is compared with
	branch string
	seen   map[string]stamp // files at the previous check; nil means unknown, so ask git
}

// stamp is what a changed file is recognised by without opening it.
type stamp struct {
	size, modified int64
	mode           fs.FileMode
}

// scan lists the clone's files with their stamps, skipping .git. It returns nil if any
// part could not be read, which makes the caller fall back to git.
func scan(dir string) map[string]stamp {
	files := map[string]stamp{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if e.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		files[p] = stamp{fi.Size(), fi.ModTime().UnixNano(), fi.Mode()}
		return nil
	})
	if err != nil {
		return nil
	}
	return files
}

// newDiffLog must be called before anything changes the fresh clone.
func newDiffLog(runDir, wsDir, base, branch string) *diffLog {
	return &diffLog{
		path: filepath.Join(runDir, "diff.log"), index: filepath.Join(runDir, "diff.index"),
		dir: wsDir, base: base, last: base, branch: branch, seen: scan(wsDir),
	}
}

// change appends what changed since the previous entry, or nothing if nothing did. It
// compares the files themselves, so edits made by bash commands are caught as well.
// Starting git is slow on Windows, so it runs only if a file's size, time or mode changed.
func (d *diffLog) change(ctx context.Context, what string) error {
	files := scan(d.dir) // before the snapshot: a later edit then shows up in the next scan
	if files != nil && d.seen != nil && maps.Equal(files, d.seen) {
		return nil
	}
	d.seen = nil // until this change is logged, so a failure below is retried next time
	tree, err := workspace.Snapshot(ctx, d.dir, d.index)
	if err != nil {
		return err
	}
	if tree == d.last {
		d.seen = files
		return nil
	}
	diff, err := workspace.Diff(ctx, d.dir, d.last, tree, "--stat", "--patch")
	if err != nil {
		return err
	}
	d.last, d.seen = tree, files
	if diff == "" {
		return nil
	}
	return d.write("changed after "+what, diff)
}

// outcome appends the final entry. It looks at the branch itself rather than at how the
// run ended: a run stopped just after its commit did commit.
func (d *diffLog) outcome(ctx context.Context, runErr error) error {
	defer os.Remove(d.index)
	head, err := workspace.Head(ctx, d.dir)
	if err != nil {
		return err
	}
	if head != d.base {
		show, err := workspace.ShowHead(ctx, d.dir)
		if err != nil {
			return err
		}
		return d.write("COMMITTED on "+d.branch, show)
	}
	// Pick up what a command that was cut short left behind. Always ask git here, and with a
	// fresh index: an edit that kept a file's size and time fools both scan and the old index.
	d.seen = nil
	os.Remove(d.index)
	if err := d.change(ctx, "the last logged change (found at the end of the run)"); err != nil {
		return err
	}
	stat, err := workspace.Diff(ctx, d.dir, d.base, d.last, "--stat")
	if err != nil {
		return err
	}
	reason := "the run finished without changing any files"
	if runErr != nil {
		reason = runErr.Error()
	}
	if stat == "" {
		return d.write("NOT COMMITTED: "+reason, "No uncommitted changes.")
	}
	return d.write("NOT COMMITTED: "+reason, "Uncommitted changes left in "+d.dir+":\n"+stat)
}

// write opens the file per entry so no handle blocks deleting the run folder.
func (d *diffLog) write(title, body string) error {
	f, err := os.OpenFile(d.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "=== %s %s\n%s\n\n", time.Now().Format("2006-01-02 15:04:05"), strings.ReplaceAll(title, "\n", " "), body)
	return err
}

// logChange and logOutcome never fail the run; a problem is noted in agent.log. They keep
// working after Stop, because a stopped run still needs its last entries.
func (a *Agent) logChange(what string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), time.Minute)
	defer cancel()
	if err := a.diffs.change(ctx, what); err != nil {
		a.log("diff.log: change not recorded: %v", err)
	}
}

func (a *Agent) logOutcome(runErr error) {
	if a.diffs == nil {
		return // the clone failed, so there was nothing to change or commit
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), time.Minute)
	defer cancel()
	if err := a.diffs.outcome(ctx, runErr); err != nil {
		a.log("diff.log: outcome not recorded: %v", err)
	}
}

// readOnlyTool reports tools that cannot change files, so no snapshot is needed after them.
func readOnlyTool(name string) bool {
	switch name {
	case "list_files", "read_file", "grep", "lsp":
		return true
	}
	return false
}
