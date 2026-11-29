package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/paths"
	"github.com/akshaysangma/lgtme/internal/store"
	"github.com/akshaysangma/lgtme/internal/workspace"
)

// newCodexEnv runs the app with the Codex harness driving the fake app-server
// (this test binary; see codextest).
func newCodexEnv(t *testing.T) *env {
	t.Helper()
	t.Setenv("FAKE_CODEX_APP_SERVER", "1")
	dir, head := remote(t)
	var ghHead atomic.Value
	ghHead.Store(head)
	gh := fakeGitHub(t, &ghHead, "someone")
	l := paths.Layout{Root: filepath.Join(t.TempDir(), "lgtme")}
	if err := l.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(l.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := New(context.Background(), Config{
		Store: st, GitHub: github.NewWithBaseURL("tok", gh.URL),
		Workspace:     &workspace.Workspace{Layout: l, RemoteURL: func(string, string) string { return dir }},
		Harness:       &agent.Codex{Binary: os.Args[0]},
		BridgeCommand: func(s string) []string { return []string{"lgtme", "mcp-bridge", "--session", s} },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &env{app: a, ref: github.PRRef{Owner: "o", Repo: "r", Number: 1}, head: head, ghHead: &ghHead}
}

// Codex's approval requests become Permission cards like every other
// agent's, and the mode shows what Codex reports.
func TestCodexPermissionRoundTrip(t *testing.T) {
	e := newCodexEnv(t)
	ctx := context.Background()
	if v := e.view(t); v.Agent.Name != "Codex" {
		t.Fatalf("agent = %+v", v.Agent)
	}
	for _, c := range []struct{ decision, want string }{{"allow", "decision: accept"}, {"deny", "decision: decline"}} {
		th, err := e.app.CreateThread(ctx, e.ref, nil, "[approve]", "")
		if err != nil {
			t.Fatal(err)
		}
		var p *Permission
		waitFor(t, "permission prompt", func() bool {
			e.app.permMu.Lock()
			defer e.app.permMu.Unlock()
			for _, q := range e.app.perms {
				if q.State == "pending" {
					p = q
				}
			}
			return p != nil
		})
		if p.Tool != "Bash" || !strings.Contains(p.Summary, "go test") || p.ThreadID != th.ID {
			t.Fatalf("permission = %+v", p)
		}
		if _, err := e.app.AnswerPermission(p.ID, c.decision); err != nil {
			t.Fatal(err)
		}
		var msg store.Message
		waitFor(t, "answer", func() bool {
			got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
			if len(got.Messages) == 2 && got.Messages[1].Status == "done" {
				msg = got.Messages[1]
				return true
			}
			return false
		})
		if !strings.Contains(msg.Text, c.want) {
			t.Fatalf("%s: answer %q", c.decision, msg.Text)
		}
	}
	if v := e.view(t); v.Agent.PermissionMode != "approval on-request, sandbox read-only" {
		t.Errorf("permission mode = %q", v.Agent.PermissionMode)
	}
	// The home page shows the mode the agent last reported, also after a
	// restart.
	if m, err := e.app.cfg.Store.Setting(ctx, modeKey("codex")); err != nil || m != "approval on-request, sandbox read-only" || e.app.Agent().PermissionMode != m {
		t.Errorf("saved mode = %q, %v; home shows %q", m, err, e.app.Agent().PermissionMode)
	}
}

func TestFriendlyCodexLoginError(t *testing.T) {
	if got := friendlyAgentError("Codex", "auth", ""); !strings.Contains(got, "`codex login`") {
		t.Errorf("message = %q", got)
	}
}

// Choosing a model for a Codex PR switches on the next turn, in the same
// thread and process.
func TestCodexModelSwitchKeepsThread(t *testing.T) {
	e := newCodexEnv(t)
	ctx := context.Background()
	th, msg := answerIn(t, e, 0, "First question")
	if msg.Status != "done" || msg.Model != "gpt-default" {
		t.Fatalf("first answer = %+v", msg)
	}
	m := e.model(t)
	if len(m.Available) != 3 || m.AgentDefault != "gpt-default" || m.Active != "gpt-default" || m.Switch != agent.SwitchLive || !m.Custom {
		t.Fatalf("model state = %+v", m)
	}
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("gpt-mini"), false); err != nil {
		t.Fatal(err)
	}
	_, msg = answerIn(t, e, th, "[model]")
	if !strings.Contains(msg.Text, "model: gpt-mini") || msg.Model != "gpt-mini" {
		t.Fatalf("after switch = %+v", msg)
	}
	_, msg = answerIn(t, e, th, "[recall]")
	if !strings.Contains(msg.Text, "First question") {
		t.Fatalf("thread lost: %q", msg.Text)
	}
	// A model Codex doesn't have fails that answer and is shown on the chip.
	if _, err := e.app.ChooseModel(ctx, e.ref, strp("bogus-2"), false); err != nil {
		t.Fatal(err)
	}
	_, msg = answerIn(t, e, th, "hello")
	if msg.Status != "error" || !strings.Contains(msg.Error, "couldn't use that model") {
		t.Fatalf("refused model = %+v", msg)
	}
	if m := e.model(t); m.Error == "" {
		t.Fatalf("no model error shown: %+v", m)
	}
}
