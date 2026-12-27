package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newBroker(t *testing.T) *Broker {
	t.Helper()
	return &Broker{Dir: t.TempDir(), Home: t.TempDir(), Policy: Policy{
		AllowWrite: true, AllowBash: true, Timeout: 5 * time.Second,
	}}
}

func TestPaths(t *testing.T) {
	b := newBroker(t)
	os.Mkdir(filepath.Join(b.Dir, ".git"), 0o755)
	for _, p := range []string{`C:\Windows\win.ini`, "/etc/passwd", "../x", `a\..\..\x`, ".git/config", ".GIT/config"} {
		if _, err := b.resolve(p); err == nil {
			t.Errorf("%s should be refused", p)
		}
	}
	if _, err := b.resolve("new/dir/file.go"); err != nil {
		t.Fatal(err)
	}
}

func TestFileTools(t *testing.T) {
	b := newBroker(t)
	ctx := context.Background()
	b.Call(ctx, "write_file", `{"path":"a/x.go","content":"one\ntwo\nthree\n"}`)
	if out, _ := b.Call(ctx, "read_file", `{"path":"a/x.go","start":2,"end":2}`); !strings.Contains(out, "2: two") || strings.Contains(out, "one") {
		t.Fatalf("range read: %q", out)
	}
	if out, _ := b.Call(ctx, "grep", `{"pattern":"thr.e"}`); !strings.Contains(out, "a/x.go:3:three") {
		t.Fatalf("grep: %q", out)
	}
	if out, _ := b.Call(ctx, "edit_file", `{"path":"a/x.go","old":"two","new":"2"}`); out != "ok" {
		t.Fatalf("edit: %q", out)
	}
	if out, _ := b.Call(ctx, "edit_file", `{"path":"a/x.go","old":"nope","new":"2"}`); !strings.HasPrefix(out, "error") {
		t.Fatalf("edit without match: %q", out)
	}
	if out, _ := b.Call(ctx, "read_file", `{"path":"../x"}`); !strings.HasPrefix(out, "error") {
		t.Fatalf("escape: %q", out)
	}
}

func TestBash(t *testing.T) {
	b := newBroker(t)
	ctx := context.Background()
	t.Setenv("AGENTD_MODEL_KEY", "secret")
	out, _ := b.Call(ctx, "bash", `{"command":"echo key=[$AGENTD_MODEL_KEY]; exit 3"}`)
	if !strings.Contains(out, "exit code 3") || !strings.Contains(out, "key=[]") {
		t.Fatalf("bash: %q", out)
	}
	for _, c := range []string{"git push origin HEAD", "git commit -am x", "cd . && git checkout -b y"} {
		if out, _ := b.Call(ctx, "bash", `{"command":"`+c+`"}`); !strings.Contains(out, "git cannot change state") {
			t.Errorf("%q not refused: %q", c, out)
		}
	}
	if out, _ := b.Call(ctx, "bash", `{"command":"git status"}`); strings.Contains(out, "git cannot change state") {
		t.Errorf("git status refused: %q", out)
	}
	b.Policy.AllowBash = false
	if out, _ := b.Call(ctx, "bash", `{"command":"echo hi"}`); !strings.HasPrefix(out, "error") {
		t.Fatalf("bash allowed: %q", out)
	}
}

func TestTimeoutAndJobs(t *testing.T) {
	b := newBroker(t)
	defer b.Close()
	ctx := context.Background()
	b.Policy.Timeout = 500 * time.Millisecond
	if out, _ := b.Call(ctx, "bash", `{"command":"sleep 5"}`); !strings.Contains(out, "timed out") {
		t.Fatalf("timeout: %q", out)
	}
	out, _ := b.Call(ctx, "bash", `{"command":"echo started; sleep 30","background":true}`)
	if out != "started job 1" {
		t.Fatalf("job: %q", out)
	}
	time.Sleep(500 * time.Millisecond)
	if out, _ := b.Call(ctx, "job_kill", `{"id":1}`); !strings.Contains(out, "killed") || !strings.Contains(out, "started") {
		t.Fatalf("job_kill: %q", out)
	}
	if out, _ := b.Call(ctx, "job_kill", `{"id":1}`); !strings.HasPrefix(out, "error") {
		t.Fatalf("second kill: %q", out)
	}
}

func TestOutputKeepsTail(t *testing.T) {
	var c capped
	for i := 0; i < 5000; i++ {
		c.Write([]byte("line of noise\n"))
	}
	c.Write([]byte("FAIL at the end\n"))
	s := c.String()
	if len(s) > maxOutput+64 || !strings.HasSuffix(s, "FAIL at the end\n") {
		t.Fatalf("len %d, tail %q", len(s), s[len(s)-30:])
	}
}
