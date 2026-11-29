//go:build live

package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestLiveClaudeModelSwitch switches a real Claude Code session from haiku to
// sonnet the way LGTMe does (reopen with --resume and --model): the second
// answer comes from the new model and still knows the first.
//
//	go test -tags live -run TestLiveClaudeModelSwitch ./internal/agent/
func TestLiveClaudeModelSwitch(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude isn't installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	c := &Claude{}
	spec := Spec{Key: "live", Cwd: t.TempDir(), Worktree: t.TempDir(), Bridge: []string{"true"}, Model: "haiku"}
	s, err := c.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Ask(ctx, "Remember the code word PAPAYA-42. Reply with just OK.", func(Event) {})
	s.Close()
	if err != nil || res.IsError || !strings.Contains(res.Model, "haiku") {
		t.Fatalf("first answer: %+v, %v", res, err)
	}
	t.Logf("first answer (%s): %q", res.Model, res.Text)

	spec.ResumeID, spec.Model = s.ID(), "sonnet"
	s, err = c.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err = s.Ask(ctx, "What was the code word? Reply with just the word.", func(Event) {})
	if err != nil || res.IsError || !strings.Contains(res.Model, "sonnet") || !strings.Contains(res.Text, "PAPAYA-42") {
		t.Fatalf("after the switch: %+v, %v", res, err)
	}
	t.Logf("second answer (%s): %q", res.Model, res.Text)
}

// TestLiveOpenCodeModelSwitch switches a real OpenCode session in place
// (session/set_config_option): same process, same conversation.
// LGTME_LIVE_OPENCODE_SWITCH_TO picks the second model (default: another
// one from OpenCode's list).
func TestLiveOpenCodeModelSwitch(t *testing.T) {
	o := &OpenCode{}
	if _, err := exec.LookPath(o.BinaryPath()); err != nil {
		t.Skip("opencode isn't installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	s, err := o.Open(ctx, Spec{Key: "live", Cwd: t.TempDir(), Worktree: t.TempDir(), Bridge: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := s.(ModelLister).Models()
	t.Logf("OpenCode lists %d models; current %q, default %q, switch %q", len(m.Available), m.Current, m.Default, m.Switch)
	if len(m.Available) == 0 || m.Current == "" || m.Switch != SwitchLive {
		t.Fatalf("models = %+v", m)
	}
	res, err := s.Ask(ctx, "Remember the code word PAPAYA-42. Reply with just OK.", func(Event) {})
	if err != nil || res.IsError {
		t.Fatalf("first answer: %+v, %v", res, err)
	}
	to := os.Getenv("LGTME_LIVE_OPENCODE_SWITCH_TO")
	for _, a := range m.Available {
		if to == "" && a.ID != m.Current && strings.HasPrefix(a.ID, "opencode/") {
			to = a.ID
		}
	}
	if err := s.(ModelSetter).SetModel(ctx, to); err != nil {
		t.Fatal(err)
	}
	res, err = s.Ask(ctx, "What was the code word? Reply with just the word.", func(Event) {})
	if err != nil || res.IsError || res.Model != to || !strings.Contains(res.Text, "PAPAYA-42") {
		t.Fatalf("after switching to %s: %+v, %v", to, res, err)
	}
	t.Logf("second answer (%s): %q", res.Model, res.Text)
	var me *ModelError
	if err := s.(ModelSetter).SetModel(ctx, "nope/not-a-model"); !errors.As(err, &me) {
		t.Fatalf("unknown model: %v", err)
	}
}
