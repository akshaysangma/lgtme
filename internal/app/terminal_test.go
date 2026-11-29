package app

import (
	"context"
	"errors"
	"testing"

	"github.com/akshaysangma/lgtme/internal/agent"
)

// resumeHarness is the fake agent with a terminal resume command.
type resumeHarness struct{ *fakeHarness }

func (h resumeHarness) ResumeCommand(id, worktree string) string {
	return "fake --resume " + id + " --dir " + agent.ShellQuote(worktree)
}

func TestResumeCommand(t *testing.T) {
	e := newEnv(t, "someone")
	e.app.cfg.Harness = resumeHarness{e.h}
	v := e.view(t)
	if v.Agent.SessionID != "" || v.Agent.ResumeCommand != "" {
		t.Fatalf("before any question: %+v", v.Agent)
	}
	answerIn(t, e, 0, "hi")
	v = e.view(t)
	w := v.Workspace
	want := "cd " + agent.ShellQuote(w.Home) + " && fake --resume " + v.Agent.SessionID + " --dir " + agent.ShellQuote(w.Worktree)
	if v.Agent.SessionID == "" || v.Agent.ResumeCommand != want {
		t.Fatalf("agent = %+v, want command %s", v.Agent, want)
	}

	// After a restart the stored conversation is shown before the agent starts again.
	id := v.Agent.SessionID
	e.restart(t)
	e.app.cfg.Harness = resumeHarness{e.h}
	waitFor(t, "workspace ready", func() bool { return e.view(t).Workspace.State == "ready" })
	if v = e.view(t); v.Agent.SessionID != id || v.Agent.ResumeCommand != want {
		t.Fatalf("after restart: %+v", v.Agent)
	}
}

// Agents without a resume command show the session but no command.
func TestNoResumeCommand(t *testing.T) {
	e := newEnv(t, "someone")
	e.view(t)
	answerIn(t, e, 0, "hi")
	if a := e.view(t).Agent; a.SessionID == "" || a.ResumeCommand != "" {
		t.Fatalf("agent = %+v", a)
	}
}

// Copying the command stops the idle agent process, so the next question
// resumes the conversation from what the agent saved.
func TestContinueInTerminal(t *testing.T) {
	e := newEnv(t, "someone")
	e.app.cfg.Harness = resumeHarness{e.h}
	ctx := context.Background()
	e.view(t)
	th, _ := answerIn(t, e, 0, "hi")
	id := e.view(t).Agent.SessionID
	info, err := e.app.ContinueInTerminal(ctx, e.ref)
	if err != nil || info.State != "idle" || info.SessionID != id || info.ResumeCommand == "" {
		t.Fatalf("ContinueInTerminal = %+v, %v", info, err)
	}
	answerIn(t, e, th, "back here")
	e.h.mu.Lock()
	specs := append([]agent.Spec(nil), e.h.specs...)
	e.h.mu.Unlock()
	if len(specs) != 2 || specs[1].ResumeID != id {
		t.Fatalf("opens = %d, last resume %q, want %q", len(specs), specs[len(specs)-1].ResumeID, id)
	}

	// Not while an answer is being written.
	e.h.block = true
	if _, err := e.app.Ask(ctx, th, "long one"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answering", func() bool { return e.view(t).Agent.State == "busy" })
	var ae *Error
	if _, err := e.app.ContinueInTerminal(ctx, e.ref); !errors.As(err, &ae) || ae.Code != "busy" {
		t.Fatalf("while busy: %v", err)
	}
	if err := e.app.Stop(ctx, th); err != nil {
		t.Fatal(err)
	}
}
