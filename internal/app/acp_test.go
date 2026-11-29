package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/akshaysangma/lgtme/internal/acp/acptest"
	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/codexapp/codextest"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/paths"
	"github.com/akshaysangma/lgtme/internal/store"
	"github.com/akshaysangma/lgtme/internal/workspace"
)

func TestMain(m *testing.M) {
	if acptest.Run() || codextest.Run() {
		return
	}
	os.Exit(m.Run())
}

// newACPEnv runs the app with the OpenCode harness driving the fake ACP
// agent (this test binary).
func newACPEnv(t *testing.T) *env {
	t.Helper()
	t.Setenv("FAKE_ACP_AGENT", "1")
	t.Setenv("FAKE_ACP_FLAVOR", "opencode")
	t.Setenv("FAKE_ACP_STATE", t.TempDir())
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
		Harness:       &agent.OpenCode{Binary: os.Args[0]},
		BridgeCommand: func(s string) []string { return []string{"lgtme", "mcp-bridge", "--session", s} },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return &env{app: a, ref: github.PRRef{Owner: "o", Repo: "r", Number: 1}, head: head, ghHead: &ghHead}
}

// An ACP agent's permission request goes through the same approval as
// Claude Code's: the policy, then a Permission card the user answers.
func TestACPPermissionRoundTrip(t *testing.T) {
	e := newACPEnv(t)
	ctx := context.Background()
	if v := e.view(t); v.Agent.Name != "OpenCode" {
		t.Fatalf("agent = %+v", v.Agent)
	}
	for _, c := range []struct{ decision, want string }{{"allow", "ALLOWED"}, {"deny", "DENIED"}} {
		th, err := e.app.CreateThread(ctx, e.ref, nil, "[perm:go test ./...]", "")
		if err != nil {
			t.Fatal(err)
		}
		var p *Permission
		waitFor(t, "permission prompt", func() bool {
			e.app.permMu.Lock()
			defer e.app.permMu.Unlock()
			for _, q := range e.app.perms {
				p = q
			}
			return p != nil
		})
		if p.Tool != "Bash" || !strings.Contains(p.Summary, "go test") || !p.RunsCode || !p.CanRemember || p.ThreadID != th.ID {
			t.Fatalf("permission = %+v", p)
		}
		if _, err := e.app.AnswerPermission(ctx, p.ID, c.decision); err != nil {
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
	// Read-only inspection of the PR is allowed without asking.
	v := e.view(t)
	wt := v.Workspace.Worktree
	th, err := e.app.CreateThread(ctx, e.ref, nil, "[perm:git -C "+wt+" log]", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "silent allow", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && strings.Contains(got.Messages[1].Text, "ALLOWED")
	})

	// Another MCP server's tool (OpenCode asks for it under LGTMe's
	// catch-all rule) reaches the policy, which asks the user.
	th, err = e.app.CreateThread(ctx, e.ref, nil, "[perm-tool:notes_search]", "")
	if err != nil {
		t.Fatal(err)
	}
	var p *Permission
	waitFor(t, "permission prompt for another server's tool", func() bool {
		e.app.permMu.Lock()
		defer e.app.permMu.Unlock()
		for _, q := range e.app.perms {
			p = q
		}
		return p != nil
	})
	if p.Tool != "notes_search" || p.ThreadID != th.ID {
		t.Fatalf("permission = %+v", p)
	}
	if _, err := e.app.AnswerPermission(ctx, p.ID, "deny"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "denied", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && strings.Contains(got.Messages[1].Text, "DENIED")
	})
}

// A call whose input LGTMe can't see (OpenCode sends other MCP servers'
// tools with no arguments) can only be allowed once: the card says so, the
// server refuses "Allow for this PR", and the next call asks again. A call
// to the same tool with arguments shows them and may be remembered.
func TestACPUnseenInputIsNeverRemembered(t *testing.T) {
	e := newACPEnv(t)
	ctx := context.Background()
	e.view(t)
	pending := func(what string) *Permission {
		t.Helper()
		var p *Permission
		waitFor(t, what, func() bool {
			e.app.permMu.Lock()
			defer e.app.permMu.Unlock()
			for _, q := range e.app.perms {
				p = q
			}
			return p != nil
		})
		return p
	}
	answered := func(th int64, want string) {
		t.Helper()
		waitFor(t, want, func() bool {
			got, _ := e.app.cfg.Store.Thread(ctx, th)
			return len(got.Messages) == 2 && strings.Contains(got.Messages[1].Text, want)
		})
	}
	for i := 0; i < 2; i++ {
		th, err := e.app.CreateThread(ctx, e.ref, nil, "[perm-tool:github_add_issue_comment]", "")
		if err != nil {
			t.Fatal(err)
		}
		p := pending("permission prompt for a call without input")
		if !p.Unseen || p.CanRemember || p.Tool != "github_add_issue_comment" {
			t.Fatalf("permission = %+v", p)
		}
		if _, err := e.app.AnswerPermission(ctx, p.ID, "always"); err == nil {
			t.Fatal(`"Allow for this PR" was accepted for a call without input`)
		}
		if _, err := e.app.AnswerPermission(ctx, p.ID, "allow"); err != nil {
			t.Fatal(err)
		}
		answered(th.ID, "ALLOWED")
	}

	th, err := e.app.CreateThread(ctx, e.ref, nil, `[perm-tool:github_add_issue_comment {"body":"LGTM","issue_number":7}]`, "")
	if err != nil {
		t.Fatal(err)
	}
	p := pending("permission prompt for a call with input")
	if p.Unseen || !p.CanRemember || !strings.Contains(p.Detail, `"body": "LGTM"`) {
		t.Fatalf("permission = %+v", p)
	}
	if _, err := e.app.AnswerPermission(ctx, p.ID, "deny"); err != nil {
		t.Fatal(err)
	}
	answered(th.ID, "DENIED")
}
