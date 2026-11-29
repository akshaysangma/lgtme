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

// Every permission request an ACP agent sends becomes a card, whatever it
// is (a read of the PR, a write outside LGTMe's folders, another MCP
// server's tool), and the agent gets the user's answer.
func TestACPPermissionRoundTrip(t *testing.T) {
	e := newACPEnv(t)
	ctx := context.Background()
	if v := e.view(t); v.Agent.Name != "OpenCode" {
		t.Fatalf("agent = %+v", v.Agent)
	}
	wt := e.view(t).Workspace.Worktree
	for _, c := range []struct{ prompt, decision, tool, summary, detail, want string }{
		{"[perm:go test ./...]", "allow", "Bash", "Run: ", "go test ./...", "ALLOWED"},
		{"[perm:go test ./...]", "deny", "Bash", "Run: ", "go test ./...", "DENIED"},
		{"[perm:git -C " + wt + " log]", "allow", "Bash", "Run: git -C", "log", "ALLOWED"},
		{`[perm-tool:edit {"filePath":"/etc/hosts","oldString":"a","newString":"b"}]`, "allow", "Edit", "Edit /etc/hosts", "/etc/hosts", "ALLOWED"},
		{"[perm-tool:notes_search]", "deny", "notes_search", "Use notes_search", "", "DENIED"},
		{`[perm-tool:github_add_issue_comment {"body":"LGTM"}]`, "deny", "github_add_issue_comment", "Use github_add_issue_comment", `"body": "LGTM"`, "DENIED"},
	} {
		th, err := e.app.CreateThread(ctx, e.ref, nil, c.prompt, "")
		if err != nil {
			t.Fatal(err)
		}
		var p *Permission
		waitFor(t, "permission card for "+c.prompt, func() bool {
			e.app.permMu.Lock()
			defer e.app.permMu.Unlock()
			for _, q := range e.app.perms {
				p = q
			}
			return p != nil
		})
		if p.Tool != c.tool || !strings.HasPrefix(p.Summary, c.summary) || !strings.Contains(p.Detail, c.detail) || p.ThreadID != th.ID {
			t.Fatalf("%s: permission = %+v", c.prompt, p)
		}
		if _, err := e.app.AnswerPermission(p.ID, c.decision); err != nil {
			t.Fatal(err)
		}
		waitFor(t, c.want+" for "+c.prompt, func() bool {
			got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
			return len(got.Messages) == 2 && got.Messages[1].Status == "done" && strings.Contains(got.Messages[1].Text, c.want)
		})
	}
}
