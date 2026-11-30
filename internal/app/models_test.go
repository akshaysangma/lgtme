package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/store"
)

func strp(s string) *string { return &s }

// answerIn asks q (in a new PR-level thread if threadID is 0) and waits for
// the agent's reply to finish.
func answerIn(t *testing.T, e *env, threadID int64, q string) (int64, store.Message) {
	t.Helper()
	ctx := context.Background()
	if threadID == 0 {
		th, err := e.app.CreateThread(ctx, e.ref, nil, q, "")
		if err != nil {
			t.Fatal(err)
		}
		threadID = th.ID
	} else if _, err := e.app.Ask(ctx, threadID, q); err != nil {
		t.Fatal(err)
	}
	var last store.Message
	waitFor(t, "answer to "+q, func() bool {
		th, _ := e.app.cfg.Store.Thread(ctx, threadID)
		if th == nil || len(th.Messages) == 0 {
			return false
		}
		last = th.Messages[len(th.Messages)-1]
		return last.Role == "agent" && last.Status != "queued" && last.Status != "streaming"
	})
	return threadID, last
}

// restart replaces the app with a new one on the same store, as after
// `lgtme serve` restarts.
func (e *env) restart(t *testing.T) {
	t.Helper()
	cfg := e.app.cfg
	e.app.Close()
	a, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	e.app = a
	if e.h != nil {
		e.h.app = a
		autoAnswer(a)
	}
}

func (e *env) model(t *testing.T) ModelState {
	t.Helper()
	m := e.view(t).Agent.Model
	if m == nil {
		t.Fatal("the view has no model state")
	}
	return *m
}

// The PR's choice and LGTMe's default are saved; a switch reopens a session
// that can't switch in place, resuming the same conversation with the new model.
func TestModelChoicePersistsAndResumes(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	if m := e.model(t); m.Model != "" || m.Source != "agent" || !m.Custom || len(m.Available) != 0 {
		t.Fatalf("initial model state = %+v", m)
	}
	th, msg := answerIn(t, e, 0, "First question")
	if msg.Status != "done" || msg.Model != "" {
		t.Fatalf("first answer = %+v", msg)
	}
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("haiku"), false); err != nil {
		t.Fatal(err)
	}
	if m := e.model(t); m.Model != "haiku" || m.Source != "pr" {
		t.Fatalf("after choosing = %+v", m)
	}
	_, msg = answerIn(t, e, th, "Second question")
	e.h.mu.Lock()
	specs := append([]agent.Spec(nil), e.h.specs...)
	e.h.mu.Unlock()
	if len(specs) != 2 || specs[0].Model != "" || specs[1].Model != "haiku" || specs[1].ResumeID == "" {
		t.Fatalf("opens = %+v", specs)
	}
	if msg.Status != "done" || msg.Model != "haiku" {
		t.Fatalf("second answer = %+v", msg)
	}
	sessID := specs[1].ResumeID

	// Use as default: saved for the agent; the PR follows it.
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("sonnet"), true); err != nil {
		t.Fatal(err)
	}
	if m := e.model(t); m.Model != "sonnet" || m.Source != "default" || m.Default != "sonnet" {
		t.Fatalf("after use as default = %+v", m)
	}
	if v, _ := e.app.cfg.Store.Setting(ctx, "model.default.fake"); v != "sonnet" {
		t.Fatalf("saved default = %q", v)
	}
	// The agent's own default, explicitly, for this PR.
	if _, err := e.app.ChooseModel(ctx, e.ref, strp(""), false); err != nil {
		t.Fatal(err)
	}
	if m := e.model(t); m.Model != "" || m.Source != "pr" {
		t.Fatalf("agent default = %+v", m)
	}
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("opus"), false); err != nil {
		t.Fatal(err)
	}

	// After a restart the choice is still there and the conversation resumes on it.
	e.restart(t)
	if m := e.model(t); m.Model != "opus" || m.Source != "pr" || m.Default != "sonnet" {
		t.Fatalf("after restart = %+v", m)
	}
	_, msg = answerIn(t, e, th, "Third question")
	e.h.mu.Lock()
	last := e.h.specs[len(e.h.specs)-1]
	e.h.mu.Unlock()
	if last.Model != "opus" || last.ResumeID != sessID || msg.Model != "opus" {
		t.Fatalf("after restart: spec %+v, answer %+v", last, msg)
	}
	// Follow the default again.
	if _, err := e.app.ChooseModel(ctx, e.ref, nil, false); err != nil {
		t.Fatal(err)
	}
	if m := e.model(t); m.Model != "sonnet" || m.Source != "default" {
		t.Fatalf("follow default = %+v", m)
	}
	if _, ok, _ := e.app.cfg.Store.PRModel(ctx, e.ref.Key(), "fake"); ok {
		t.Fatal("the PR's choice wasn't cleared")
	}

	// Names that could be taken for flags or carry odd characters are refused.
	for _, bad := range []string{"-p", "a b", "x;y", strings.Repeat("a", 201)} {
		var ae *Error
		if _, err := e.app.ChooseModel(ctx, e.ref, strp(bad), false); !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
			t.Errorf("ChooseModel(%q) = %v", bad, err)
		}
	}
	var ae *Error
	if _, err := e.app.ChooseModel(ctx, e.ref, nil, true); !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		t.Errorf("use as default without a model = %v", err)
	}
}

// LGTME_AGENT_MODEL replaces the saved default; a PR's own choice still wins.
func TestEnvModelReplacesDefault(t *testing.T) {
	e := newEnv(t, "someone")
	e.app.cfg.Model = "opus"
	ctx := context.Background()
	if m := e.model(t); m.Model != "opus" || m.Source != "env" || m.Env != "opus" {
		t.Fatalf("model state = %+v", m)
	}
	_, _ = answerIn(t, e, 0, "Question")
	e.h.mu.Lock()
	first := e.h.specs[0]
	e.h.mu.Unlock()
	if first.Model != "opus" {
		t.Fatalf("spec model = %q", first.Model)
	}
	// Saving a default while the variable is set keeps the PR on its choice.
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("haiku"), true); err != nil {
		t.Fatal(err)
	}
	if m := e.model(t); m.Model != "haiku" || m.Source != "pr" || m.Default != "haiku" {
		t.Fatalf("after use as default = %+v", m)
	}
}

// OpenCode switches the running session; the next answer uses the new model
// with the same conversation, without restarting the agent.
func TestACPModelSwitchKeepsConversation(t *testing.T) {
	e := newACPEnv(t)
	ctx := context.Background()
	if m := e.model(t); len(m.Available) != 0 || !m.Custom {
		t.Fatalf("before any session: %+v", m)
	}
	th, msg := answerIn(t, e, 0, "First question")
	if msg.Status != "done" || msg.Model != "fake/default" {
		t.Fatalf("first answer = %+v", msg)
	}
	m := e.model(t)
	if len(m.Available) != 3 || m.AgentDefault != "fake/default" || m.Active != "fake/default" || m.Switch != agent.SwitchLive || m.Custom {
		t.Fatalf("after the first answer: %+v", m)
	}
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("fake/small"), false); err != nil {
		t.Fatal(err)
	}
	_, msg = answerIn(t, e, th, "[model]")
	if !strings.Contains(msg.Text, "model: fake/small") || msg.Model != "fake/small" {
		t.Fatalf("after switch = %+v", msg)
	}
	_, msg = answerIn(t, e, th, "[recall]")
	if !strings.Contains(msg.Text, "First question") {
		t.Fatalf("conversation lost: %q", msg.Text)
	}
	if n := agentStarts(t); n != 1 {
		t.Fatalf("the agent started %d times; a live switch shouldn't restart it", n)
	}

	// A model the agent refuses fails that answer clearly; the session stays.
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("nope/x"), false); err != nil {
		t.Fatal(err)
	}
	_, msg = answerIn(t, e, th, "[model]")
	if msg.Status != "error" || !strings.Contains(msg.Error, "couldn't use that model") || !strings.Contains(msg.Error, "model not found") {
		t.Fatalf("refused model answer = %+v", msg)
	}
	v := e.view(t)
	if v.Agent.State != "idle" || v.Agent.Model.Error == "" {
		t.Fatalf("agent after a refused model = %+v / %+v", v.Agent, v.Agent.Model)
	}
	// Following the default again names the agent's default explicitly.
	if _, err := e.app.ChooseModel(ctx, e.ref, nil, false); err != nil {
		t.Fatal(err)
	}
	if m := e.model(t); m.Error != "" {
		t.Fatalf("error not cleared: %+v", m)
	}
	_, msg = answerIn(t, e, th, "[model]")
	if msg.Model != "fake/default" || agentStarts(t) != 1 {
		t.Fatalf("back to default = %+v (starts %d)", msg, agentStarts(t))
	}

	// After a restart the menu lists the models before any question, and
	// the resumed session switches to the PR's choice.
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("fake/large"), false); err != nil {
		t.Fatal(err)
	}
	e.restart(t)
	if m := e.model(t); len(m.Available) != 3 || m.Model != "fake/large" || m.Active != "" {
		t.Fatalf("after restart: %+v", m)
	}
	_, msg = answerIn(t, e, th, "[recall]")
	if !strings.Contains(msg.Text, "First question") || msg.Model != "fake/large" {
		t.Fatalf("resumed = %+v", msg)
	}
}

// A switch made while an answer streams applies to the next question.
func TestModelSwitchWhileStreaming(t *testing.T) {
	e := newACPEnv(t)
	ctx := context.Background()
	th, err := e.app.CreateThread(ctx, e.ref, nil, "[slow]", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "streaming", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && strings.Contains(e.view(t).Threads[0].Messages[1].Text, ".")
	})
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("fake/large"), false); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Stop(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stopped", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return got.Messages[1].Status == "stopped"
	})
	got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
	if got.Messages[1].Model != "fake/default" {
		t.Fatalf("the streaming answer changed model: %+v", got.Messages[1])
	}
	_, msg := answerIn(t, e, th.ID, "[model]")
	if msg.Model != "fake/large" {
		t.Fatalf("next answer = %+v", msg)
	}
}

func agentStarts(t *testing.T) int {
	t.Helper()
	n := 0
	for _, m := range fakeLog(t) {
		if m["start"] == true {
			n++
		}
	}
	return n
}

// fakeLog reads what the fake ACP agent received (FAKE_ACP_STATE/log.jsonl).
func fakeLog(t *testing.T) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_ACP_STATE"), "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// The home page's Agent card sets the same default the PR page's "Use as
// default" does: PRs that don't choose a model follow it.
func TestHomeDefaultModel(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	if o := e.app.Agent(); o.Name != e.app.cfg.Harness.Name() || o.Model.Model != "" || o.Model.Source != "agent" {
		t.Fatalf("agent = %+v / %+v", o, o.Model)
	}
	o, err := e.app.SetDefaultModel(ctx, "opus")
	if err != nil || o.Model.Model != "opus" || o.Model.Source != "default" || o.Model.Default != "opus" {
		t.Fatalf("set = %+v, %v", o.Model, err)
	}
	if m := e.view(t).Agent.Model; m.Model != "opus" || m.Source != "default" {
		t.Fatalf("PR model = %+v", m)
	}
	e.restart(t)
	if o := e.app.Agent(); o.Model.Default != "opus" {
		t.Fatalf("after a restart = %+v", o.Model)
	}
	if o, err := e.app.SetDefaultModel(ctx, ""); err != nil || o.Model.Model != "" || o.Model.Source != "agent" {
		t.Fatalf("back to the agent's own = %+v, %v", o.Model, err)
	}
	var ae *Error
	if _, err := e.app.SetDefaultModel(ctx, "not a model"); !errors.As(err, &ae) || ae.Code != "bad_model" {
		t.Fatalf("bad name: %v", err)
	}
}

type modeSession struct {
	agent.Session
	mode string
}

func (s modeSession) PermissionMode() string { return s.mode }

// The home page shows the mode the agent reported last, after a restart
// too; a session that hasn't reported one yet (Claude Code before its first
// answer) doesn't erase it.
func TestNoteMode(t *testing.T) {
	e := newEnv(t, "someone")
	e.app.noteMode(e.h, modeSession{mode: "acceptEdits"})
	e.app.noteMode(e.h, modeSession{})
	e.restart(t)
	if m := e.app.Agent().PermissionMode; m != "acceptEdits" {
		t.Fatalf("mode = %q", m)
	}
}
