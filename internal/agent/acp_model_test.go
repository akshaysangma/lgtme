package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func answer(t *testing.T, s Session, prompt string) Result {
	t.Helper()
	res, _, err := ask(t, s, prompt)
	if err != nil || res.IsError {
		t.Fatalf("ask %q: %+v, %v", prompt, res, err)
	}
	return res
}

// OpenCode reports its models as a config option and switches a running
// session with session/set_config_option; the model stays with the session.
func TestOpenCodeModels(t *testing.T) {
	h, state := fakeFlavor(t, "opencode")
	spec := acpSpec(t, nil)
	s, err := h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	m := s.(ModelLister).Models()
	if len(m.Available) != 3 || m.Available[1] != (Model{ID: "fake/small", Name: "Fake Small", Description: "Fast"}) ||
		m.Current != "fake/default" || m.Default != "fake/default" || m.Switch != SwitchLive || m.Custom {
		t.Fatalf("models = %+v", m)
	}
	answer(t, s, "first question")
	if err := s.(ModelSetter).SetModel(context.Background(), "fake/small"); err != nil {
		t.Fatal(err)
	}
	if got := s.(ModelLister).Models().Current; got != "fake/small" {
		t.Fatalf("current after switch = %q", got)
	}
	// The same session answers with the new model and still has the history.
	if res := answer(t, s, "[model]"); res.Text != "model: fake/small" || res.Model != "fake/small" {
		t.Fatalf("after switch: %+v", res)
	}
	if res := answer(t, s, "[recall]"); !strings.Contains(res.Text, "first question") {
		t.Fatalf("history lost: %q", res.Text)
	}
	// An unknown model is refused with the agent's reason; nothing changes.
	err = s.(ModelSetter).SetModel(context.Background(), "nope/x")
	var me *ModelError
	if !errors.As(err, &me) || me.Model != "nope/x" || !strings.Contains(err.Error(), "refused the model \"nope/x\"") || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("unknown model: %v", err)
	}
	// "" is the agent's own default, which OpenCode reported for the new session.
	if err := s.(ModelSetter).SetModel(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if res := answer(t, s, "[model]"); res.Model != "fake/default" {
		t.Fatalf("back to default: %+v", res)
	}
	// The agent may change the model itself (config_option_update).
	if res := answer(t, s, "[fallback]"); res.Model != "fake/small" || s.(ModelLister).Models().Current != "fake/small" {
		t.Fatalf("fallback: %+v", res)
	}
	id := s.ID()
	s.Close()

	// Resumed with another model: switched right after the resume, same conversation.
	spec.ResumeID, spec.Model = id, "fake/large"
	s, err = h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if res := answer(t, s, "[model]"); res.Model != "fake/large" {
		t.Fatalf("resumed: %+v", res)
	}
	if res := answer(t, s, "[recall]"); !strings.Contains(res.Text, "first question") {
		t.Fatalf("history lost on resume: %q", res.Text)
	}
	// Resuming on the model the session already has sends no switch.
	set := method(received(t, state), "session/set_config_option")
	s.Close()
	spec.Model = "fake/large"
	s, err = h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if n := len(method(received(t, state), "session/set_config_option")); n != len(set) {
		t.Fatalf("set_config_option sent again: %d → %d", len(set), n)
	}
	// An unknown model when opening fails the open, with the agent's reason.
	spec.Model = "nope/x"
	if _, err := h.Open(context.Background(), spec); !errors.As(err, &me) || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("open with unknown model: %v", err)
	}
}

// Gemini CLI reports a "models" object and switches with session/set_model;
// older versions without it are restarted with --model and resumed.
func TestGeminiModels(t *testing.T) {
	h, state := fakeFlavor(t, "gemini")
	spec := acpSpec(t, nil)
	s, err := h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	m := s.(ModelLister).Models()
	if len(m.Available) != 3 || m.Current != "auto" || m.Default != "auto" || m.Switch != SwitchLive || !m.Custom {
		t.Fatalf("models = %+v", m)
	}
	answer(t, s, "first question")
	if err := s.(ModelSetter).SetModel(context.Background(), "gemini-pro"); err != nil {
		t.Fatal(err)
	}
	if res := answer(t, s, "[model]"); res.Text != "model: gemini-pro" || res.Model != "gemini-pro" {
		t.Fatalf("after switch: %+v", res)
	}
	if set := method(received(t, state), "session/set_model"); len(set) != 1 || set[0]["modelId"] != "gemini-pro" {
		t.Fatalf("set_model = %v", set)
	}
	id := s.ID()
	s.Close()

	// No session/set_model: the session must restart with --model.
	t.Setenv("FAKE_ACP_NO_SET_MODEL", "1")
	spec.ResumeID = id
	s, err = h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.(ModelSetter).SetModel(context.Background(), "gemini-flash"); !errors.Is(err, ErrModelRestart) {
		t.Fatalf("SetModel without set_model = %v", err)
	}
	if sw := s.(ModelLister).Models().Switch; sw != SwitchResume {
		t.Fatalf("switch = %q", sw)
	}
	s.Close()
	spec.Model = "gemini-flash"
	s, err = h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if res := answer(t, s, "[model]"); res.Model != "gemini-flash" {
		t.Fatalf("restarted: %+v", res)
	}
	if res := answer(t, s, "[recall]"); !strings.Contains(res.Text, "first question") {
		t.Fatalf("history lost: %q", res.Text)
	}
	msgs := received(t, state)
	var last []string
	for _, m := range msgs {
		if m["start"] == true {
			last = toStrings(m["args"])
		}
	}
	if !strings.HasSuffix(strings.Join(last, " "), "--model gemini-flash") {
		t.Fatalf("args = %q", last)
	}
	// The default of a resumed Gemini session isn't known: "" restarts it without --model.
	if err := s.(ModelSetter).SetModel(context.Background(), ""); !errors.Is(err, ErrModelRestart) {
		t.Fatalf("SetModel(\"\") = %v", err)
	}
}

// Agents that can't switch say so instead of starting a new conversation silently.
func TestACPModelSwitchLimits(t *testing.T) {
	t.Run("no model support", func(t *testing.T) {
		h, _ := fakeFlavor(t, "opencode")
		t.Setenv("FAKE_ACP_NO_MODELS", "1")
		s, err := h.Open(context.Background(), acpSpec(t, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if m := s.(ModelLister).Models(); m.Switch != "" || len(m.Available) != 0 || !m.Custom {
			t.Fatalf("before trying: %+v", m)
		}
		err = s.(ModelSetter).SetModel(context.Background(), "fake/small")
		var me *ModelError
		if !errors.As(err, &me) || !strings.Contains(err.Error(), "can't change models") {
			t.Fatalf("SetModel = %v", err)
		}
		if m := s.(ModelLister).Models(); m.Switch != SwitchNone || m.Custom {
			t.Fatalf("after trying: %+v", m)
		}
	})
	t.Run("gemini without resume", func(t *testing.T) {
		h, _ := fakeFlavor(t, "gemini")
		t.Setenv("FAKE_ACP_NO_SET_MODEL", "1")
		t.Setenv("FAKE_ACP_NO_RESUME", "1")
		s, err := h.Open(context.Background(), acpSpec(t, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.(ModelSetter).SetModel(context.Background(), "gemini-pro"); !errors.Is(err, ErrModelRestart) {
			t.Fatalf("SetModel = %v", err)
		}
		if sw := s.(ModelLister).Models().Switch; sw != SwitchNew {
			t.Fatalf("switch = %q", sw)
		}
	})
}
