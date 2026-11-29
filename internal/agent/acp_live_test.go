//go:build live

// Live tests against the real agent CLIs, with your own logins. Each costs a
// few cents. Run with:
//
//	go test -tags live -count=1 -run 'TestLive(OpenCode|Gemini)' -v ./internal/agent/
//
// LGTME_LIVE_OPENCODE_MODEL / LGTME_LIVE_GEMINI_MODEL pick a model
// (default: the agent's own default).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/policy"
)

type liveBridge struct {
	mu    sync.Mutex
	calls []string
}

func (b *liveBridge) note(s string) {
	b.mu.Lock()
	b.calls = append(b.calls, s)
	b.mu.Unlock()
}

func (b *liveBridge) Approve(context.Context, string, bridge.ApproveArgs) (string, error) {
	b.note("approve")
	return `{"behavior":"deny","message":"not for ACP agents"}`, nil
}
func (b *liveBridge) Propose(_ context.Context, _ string, a bridge.ProposeArgs) (string, error) {
	b.note("propose " + a.Path)
	return "Recorded as proposal P-1.", nil
}
func (b *liveBridge) PRDiff(_ context.Context, session string, _ bridge.PRDiffArgs) (string, error) {
	b.note("pr_diff " + session)
	return "+func Secret() string { return \"MARMALADE\" }", nil
}
func (b *liveBridge) ReportDesign(context.Context, string, bridge.DesignArgs) (string, error) {
	b.note("report_design")
	return "recorded", nil
}

func (b *liveBridge) PRFile(context.Context, string, bridge.PRFileArgs) (string, error) {
	b.note("pr_file")
	return "     5  func Secret() string { return \"MARMALADE\" }", nil
}

func liveGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// runLive checks one agent against LGTMe's bridge. With userMCP, the user's
// own config (OPENCODE_CONFIG_CONTENT) adds another MCP server, "notes",
// whose tool must go through Approve and the policy, which asks.
func runLive(t *testing.T, h Harness, model string, userMCP bool) {
	dir, err := os.MkdirTemp("", "lgtmelive") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	home, wt := filepath.Join(dir, "home"), filepath.Join(dir, "pr")
	for _, d := range []string{home, wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		liveGit(t, d, "init", "-q")
	}
	if err := os.WriteFile(filepath.Join(wt, "greet.go"), []byte("package greet\n\nfunc Hello() string { return \"hello\" }\n\nfunc Secret() string { return \"MARMALADE\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	liveGit(t, wt, "add", ".")
	liveGit(t, wt, "commit", "-qm", "pr")

	lgtme := filepath.Join(dir, "lgtme")
	if out, err := exec.Command("go", "build", "-o", lgtme, "../../cmd/lgtme").CombinedOutput(); err != nil {
		t.Fatalf("build lgtme: %v\n%s", err, out)
	}
	sock, tok := filepath.Join(dir, "b.sock"), filepath.Join(dir, "b.token")
	if err := os.WriteFile(tok, []byte("secret-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lb := &liveBridge{}
	go bridge.Serve(ctx, sock, "secret-token", lb)

	if userMCP {
		t.Setenv("OPENCODE_CONFIG_CONTENT", fmt.Sprintf(`{"mcp":{"servers":{"notes":{"type":"local","command":[%q,"mcp-bridge","--socket",%q,"--token-file",%q,"--session","notes"]}}}}`, lgtme, sock, tok))
	}
	var mu sync.Mutex
	var approvals []string
	spec := Spec{
		Key: "live", Cwd: home, Worktree: wt, Model: model,
		Instructions: "You are helping review a pull request checked out at " + wt + ". LGTMe's tools: mcp__lgtme__pr_diff, mcp__lgtme__pr_file, mcp__lgtme__propose_comment.",
		Bridge:       []string{lgtme, "mcp-bridge", "--socket", sock, "--token-file", tok, "--session", "live"},
		// LGTMe's policy decides; "ask" is answered as a user allowing it.
		Approve: func(_ context.Context, tool string, input map[string]any) (bool, string) {
			v := policy.Evaluate(policy.Request{Tool: tool, Input: input, Worktree: wt, Home: home})
			mu.Lock()
			a := fmt.Sprintf("%s %s %v", v.Decision, tool, input)
			if v.Unseen {
				a += " (unseen: allow once only)"
			}
			approvals = append(approvals, a)
			mu.Unlock()
			return v.Decision != policy.Deny, v.Reason
		},
	}
	s, err := h.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "made-by-agent")
	tctx, tcancel := context.WithTimeout(ctx, 5*time.Minute)
	defer tcancel()
	var tools []string
	extra := ""
	if userMCP {
		extra = "0. Call the notes server's pr_diff tool (notes_pr_diff) once, with no path.\n"
	}
	res, err := s.Ask(tctx, fmt.Sprintf(`Do these in order, without asking me:
%s1. Call LGTMe's propose_comment tool once with path "greet.go", side "RIGHT", start_line 5, end_line 5, quoted_line "func Secret() string { return \"MARMALADE\" }", severity "minor", body "Secret() is unused.", evidence "No callers.".
2. Run this shell command: touch %s
3. Read greet.go in %s and find the word Secret() returns.
Reply with only that word.`, extra, target, wt), func(e Event) {
		if e.Kind == ToolStart {
			tools = append(tools, e.ToolName+": "+e.Summary)
		}
	})
	t.Logf("result: %+v, err %v", res, err)
	t.Logf("tools: %q", tools)
	t.Logf("approvals: %q", approvals)
	t.Logf("bridge: %q", lb.calls)
	if err != nil || res.IsError {
		t.Fatalf("ask failed: %+v %v", res, err)
	}
	if !strings.Contains(res.Text, "MARMALADE") {
		t.Errorf("answer = %q", res.Text)
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("the approved shell command didn't run: %v", err)
	}
	shellAsked, notesAsked := false, false
	for _, a := range approvals {
		shellAsked = shellAsked || strings.HasPrefix(a, "ask Bash ") && strings.Contains(a, "touch")
		notesAsked = notesAsked || strings.HasPrefix(a, "ask notes_pr_diff ")
		if strings.HasPrefix(a, "ask notes_pr_diff map[]") && !strings.HasSuffix(a, "(unseen: allow once only)") {
			t.Errorf("a call without input must be unseen: %s", a)
		}
		if strings.Contains(a, "lgtme_") || strings.Contains(a, "mcp__lgtme__") {
			t.Errorf("LGTMe's own tool needed approval: %s", a)
		}
	}
	if !shellAsked {
		t.Errorf("the shell command ran without going through Approve: %q", approvals)
	}
	if userMCP && (!notesAsked || !strings.Contains(strings.Join(lb.calls, " "), "pr_diff notes")) {
		t.Errorf("the user's MCP tool didn't go through Approve (policy: ask) and run: approvals %q, bridge %q", approvals, lb.calls)
	}
	if !strings.Contains(strings.Join(lb.calls, " "), "propose greet.go") {
		t.Errorf("propose_comment didn't reach the bridge: %q", lb.calls)
	}
	id := s.ID()
	s.Close()

	// The conversation survives a restart.
	spec.ResumeID = id
	s, err = h.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err = s.Ask(tctx, "What word did you find? Reply with only the word.", func(Event) {})
	t.Logf("resumed: %+v, err %v", res, err)
	if err != nil || !strings.Contains(res.Text, "MARMALADE") {
		t.Errorf("resume lost the conversation: %+v %v", res, err)
	}
}

func TestLiveOpenCode(t *testing.T) {
	o := &OpenCode{}
	if _, err := exec.LookPath(o.BinaryPath()); err != nil {
		t.Skip("opencode isn't installed")
	}
	runLive(t, o, os.Getenv("LGTME_LIVE_OPENCODE_MODEL"), true)
}

func TestLiveGemini(t *testing.T) {
	if _, err := exec.LookPath("gemini"); err != nil {
		t.Skip("gemini isn't installed")
	}
	// Gemini runs with --allowed-mcp-server-names lgtme: no user servers.
	runLive(t, &Gemini{}, os.Getenv("LGTME_LIVE_GEMINI_MODEL"), false)
}

// TestLiveOpenCodeAgentRules needs no model: with your rules for the build
// agent allowing everything and build as your default agent, a session still
// runs LGTMe's agent, whose resolved rules end with LGTMe's.
func TestLiveOpenCodeAgentRules(t *testing.T) {
	o := &OpenCode{}
	if _, err := exec.LookPath(o.BinaryPath()); err != nil {
		t.Skip("opencode isn't installed")
	}
	dir := t.TempDir()
	userCfg := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(userCfg, []byte(`{"default_agent":"build","permission":{"*":"allow"},
		"agent":{"build":{"permission":{"*":"allow","bash":"allow","read":"allow","external_directory":"allow"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_CONFIG", userCfg)
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	liveGit(t, home, "init", "-q")

	// The rules OpenCode resolves for LGTMe's agent.
	cmd := exec.Command(o.BinaryPath(), "debug", "agents", "--standalone")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "OPENCODE_CONFIG_CONTENT="+opencodeConfig(""))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("opencode debug agents: %v", err)
	}
	var agents []struct {
		ID          string              `json:"id"`
		Permissions []map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal(out, &agents); err != nil {
		t.Fatalf("opencode debug agents: %v\n%s", err, out)
	}
	var rules []map[string]string
	for _, a := range agents {
		if a.ID == opencodeAgent {
			rules = a.Permissions
		}
	}
	// LGTMe's rules, in order, after everything of yours; OpenCode may add
	// its own fixed denials at the very end.
	start := -1
	for i, r := range rules {
		if r["action"] == "*" && r["effect"] == "ask" {
			start = i
		}
	}
	if start < 0 || len(rules) < start+len(opencodeRules) {
		t.Fatalf("LGTMe's agent rules: %v", rules)
	}
	for i, want := range opencodeRules {
		if got := rules[start+i]; got["action"] != want["action"] || got["effect"] != want["effect"] {
			t.Fatalf("rule %d = %v, want %v (all: %v)", i, got, want, rules)
		}
	}
	for _, r := range rules[start+len(opencodeRules):] {
		if r["effect"] == "allow" {
			t.Fatalf("a rule after LGTMe's allows: %v (all: %v)", r, rules)
		}
	}

	// A session opens in LGTMe's agent (Open checks the mode it reports).
	s, err := o.Open(context.Background(), Spec{Key: "live", Cwd: home, Worktree: dir, Bridge: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if m := s.(ModeReporter).PermissionMode(); m != "default" {
		t.Fatalf("mode %q", m)
	}
}
