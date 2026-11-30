package app

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/store"
)

// otherHarness is a second agent that records its sessions in the same fake.
type otherHarness struct{ *fakeHarness }

func (otherHarness) ID() string   { return "other" }
func (otherHarness) Name() string { return "Other Agent" }

func (f *fakeHarness) PermissionModes(context.Context) []string { return []string{"ask", "auto"} }

// ask asks a PR-level question and waits for the answer.
func (e *env) ask(t *testing.T, q string) {
	t.Helper()
	ctx := context.Background()
	th, err := e.app.CreateThread(ctx, e.ref, nil, q, "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answer to "+q, func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && got.Messages[1].Status == "done"
	})
}

func (e *env) spec(t *testing.T, i int) agent.Spec {
	t.Helper()
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if i >= len(e.h.specs) {
		t.Fatalf("only %d sessions opened, want #%d", len(e.h.specs), i+1)
	}
	return e.h.specs[i]
}

// A chosen permission mode is passed when the session opens; a change
// reopens it on the next question, resuming the conversation.
func TestChosenModeReopensAndResumes(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	e.ask(t, "first")
	if s := e.spec(t, 0); s.PermissionMode != "" {
		t.Fatalf("no mode chosen, but %q passed", s.PermissionMode)
	}
	if _, err := e.app.ChooseMode(ctx, "auto"); err != nil {
		t.Fatal(err)
	}
	if o := e.app.Agent(); o.ModeChoice != "auto" || len(o.Modes) != 2 {
		t.Errorf("overview %+v", o)
	}
	e.ask(t, "second")
	first, second := e.spec(t, 0), e.spec(t, 1)
	if second.PermissionMode != "auto" || second.ResumeID == "" || e.h.closes.Load() != 1 {
		t.Fatalf("want the session reopened in auto, resuming; specs %+v, %+v, closes %d", first, second, e.h.closes.Load())
	}
	e.ask(t, "third")
	if n := e.h.opens.Load(); n != 2 {
		t.Errorf("the same mode reopened the session (%d opens)", n)
	}
	var ae *Error
	if _, err := e.app.ChooseMode(ctx, "bogus"); !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		t.Errorf("unknown mode: %v", err)
	}
	if _, err := e.app.ChooseMode(ctx, ""); err != nil {
		t.Fatal(err)
	}
	e.ask(t, "fourth")
	if s := e.spec(t, 2); s.PermissionMode != "" || s.ResumeID == "" {
		t.Errorf("back to the CLI's own settings: %+v", s)
	}
}

// Choosing another agent moves the PR's next question to it, without the
// model chosen for the first agent; its own conversation is resumed when
// switching back. LGTME_AGENT ignores the choice.
func TestChosenAgent(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.app.cfg.Harnesses = []agent.Harness{e.h, otherHarness{e.h}}
	e.view(t)
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("haiku"), false); err != nil {
		t.Fatal(err)
	}
	e.ask(t, "first")
	if s := e.spec(t, 0); s.Model != "haiku" {
		t.Fatalf("model %q", s.Model)
	}
	if _, err := e.app.ChooseAgent(ctx, "nope"); err == nil {
		t.Error("an unknown agent was chosen")
	}
	o, err := e.app.ChooseAgent(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if o.ID != "other" || o.Name != "Other Agent" || len(o.Agents) != 2 {
		t.Errorf("overview %+v", o)
	}
	e.ask(t, "second")
	if s := e.spec(t, 1); s.ResumeID != "" || s.Model != "" {
		t.Errorf("the other agent resumed %q with the first agent's model %q", s.ResumeID, s.Model)
	}
	if _, err := e.app.ChooseAgent(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	e.ask(t, "third")
	if s := e.spec(t, 2); s.ResumeID == "" || s.Model != "haiku" {
		t.Errorf("switching back didn't resume the first agent's conversation and model: %+v", s)
	}

	if _, err := e.app.ChooseAgent(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	e.app.cfg.AgentFixed = true
	if h := e.app.harness(); h.ID() != "fake" {
		t.Errorf("LGTME_AGENT ignored: %s", h.ID())
	}
	var ae *Error
	if _, err := e.app.ChooseAgent(ctx, "other"); !errors.As(err, &ae) || ae.Status != http.StatusConflict {
		t.Errorf("choosing with LGTME_AGENT set: %v", err)
	}
}

// `lgtme agent` writes the choice while the server runs: the PR page and the
// next question pick it up.
func TestAgentChosenOutsideTheServer(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.app.cfg.Harnesses = []agent.Harness{e.h, otherHarness{e.h}}
	e.view(t)
	e.ask(t, "first")
	if err := e.app.cfg.Store.PutSetting(ctx, AgentSetting, "other"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.cfg.Store.PutSetting(ctx, ModeSetting("other"), "auto"); err != nil {
		t.Fatal(err)
	}
	if v := e.view(t); v.Agent.Name != "Other Agent" || v.Agent.SessionID != "" {
		t.Errorf("PR page agent %q, session %q (the other agent has none)", v.Agent.Name, v.Agent.SessionID)
	}
	e.ask(t, "second")
	if s := e.spec(t, 1); s.ResumeID != "" || s.PermissionMode != "auto" {
		t.Errorf("second session %+v", s)
	}
}

// Choosing another agent while one answers leaves the other agent's stored
// conversation alone: the answer is filed under the agent that gave it.
func TestAgentChosenMidAnswer(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.app.cfg.Harnesses = []agent.Harness{e.h, otherHarness{e.h}}
	e.view(t)
	if err := e.app.cfg.Store.PutAgentSession(ctx, store.AgentSession{PRKey: e.ref.Key(), Harness: "other", SessionID: "other-sess"}); err != nil {
		t.Fatal(err)
	}
	e.h.script = func(on func(agent.Event)) {
		if _, err := e.app.ChooseAgent(ctx, "other"); err != nil {
			t.Error(err)
		}
		on(agent.Event{Kind: agent.TextDelta, Text: "ok"})
	}
	e.ask(t, "first")
	if s, err := e.app.cfg.Store.AgentSession(ctx, e.ref.Key(), "other"); err != nil || s.SessionID != "other-sess" {
		t.Errorf("the other agent's session = %+v, %v", s, err)
	}
	if s, err := e.app.cfg.Store.AgentSession(ctx, e.ref.Key(), "fake"); err != nil || s.SessionID == "" || s.SessionID == "other-sess" {
		t.Errorf("the answering agent's session = %+v, %v", s, err)
	}
}
