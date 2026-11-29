//go:build live

// Live tests run the real `codex` CLI with your own login and use its quota.
// They skip when Codex isn't installed or isn't logged in. Run with:
//
//	go test -tags live -count=1 -run LiveCodex -v ./internal/agent/
//
// LGTME_CODEX_BIN picks another binary; LGTME_AGENT_MODEL another model.
package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/policy"
)

func TestLiveCodex(t *testing.T) {
	bin := os.Getenv("LGTME_CODEX_BIN")
	if bin == "" {
		bin = "codex"
	}
	if _, err := exec.LookPath(bin); err != nil {
		t.Skipf("codex is not installed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	home, wt := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, "NOTE.txt"), []byte("The secret fruit is MANGO-7.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := Spec{
		Cwd: home, Worktree: wt, Model: os.Getenv("LGTME_AGENT_MODEL"),
		Instructions: "You are helping test a tool. Answer in as few words as possible.",
		// LGTMe's policy decides; anything it would ask about is declined.
		Approve: func(_ context.Context, tool string, input map[string]any) (bool, string) {
			v := policy.Evaluate(policy.Request{Tool: tool, Input: input, Worktree: wt, Home: home})
			t.Logf("approval: %s %v → %s (%s)", tool, input, v.Decision, v.Reason)
			return v.Decision == policy.Allow, v.Reason
		},
	}
	c := &Codex{Binary: bin}
	sess, err := c.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !sess.(*codexSession).loggedIn {
		_ = sess.Close()
		t.Skip("codex isn't logged in (run `codex login`)")
	}
	t.Logf("thread %s, mode %s", sess.ID(), sess.(ModeReporter).PermissionMode())

	deltas := 0
	res, err := sess.Ask(ctx, "Remember this codeword: PINEAPPLE-42. Reply with just OK.", func(ev Event) {
		if ev.Kind == TextDelta {
			deltas++
		}
	})
	if err != nil || res.IsError {
		t.Fatalf("turn 1: %+v, %v", res, err)
	}
	t.Logf("turn 1: %q (%d text deltas)", res.Text, deltas)
	if deltas == 0 || strings.TrimSpace(res.Text) == "" {
		t.Error("expected streamed text")
	}

	// The PR worktree is readable, though it isn't the working folder.
	res, err = sess.Ask(ctx, "Read the file "+filepath.Join(wt, "NOTE.txt")+" and reply with only the secret fruit.", func(ev Event) {
		if ev.Kind == ToolStart {
			t.Logf("tool: %s %s", ev.ToolName, ev.Summary)
		}
	})
	if err != nil || res.IsError || !strings.Contains(res.Text, "MANGO-7") {
		t.Errorf("read the worktree: %+v, %v", res, err)
	}
	id := sess.ID()
	_ = sess.Close()

	// A new process resumes the same thread.
	spec.ResumeID = id
	sess, err = c.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	res, err = sess.Ask(ctx, "What was the codeword? Reply with only the codeword.", func(Event) {})
	if err != nil || res.IsError || !strings.Contains(res.Text, "PINEAPPLE-42") {
		t.Errorf("after resume: %+v, %v", res, err)
	}

	// Stopping a turn interrupts it cleanly.
	sctx, stop := context.WithCancel(ctx)
	go func() { time.Sleep(2 * time.Second); stop() }()
	res, err = sess.Ask(sctx, "Count slowly from 1 to 500, one number per line.", func(Event) {})
	if err != nil || res.ErrorKind != "cancelled" {
		t.Errorf("interrupt: %+v, %v", res, err)
	}
}
