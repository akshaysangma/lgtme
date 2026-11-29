//go:build live

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveClaudeMCPServers needs no model (its API calls go nowhere): like a
// local session, the user's own MCP servers load next to LGTMe's, and the PR
// worktree's .mcp.json doesn't. Claude Code reports its servers in the
// stream's init event, before calling the model.
func TestLiveClaudeMCPServers(t *testing.T) {
	real, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude isn't installed")
	}
	dir := t.TempDir()
	cfg, home, wt := filepath.Join(dir, "cfg"), filepath.Join(dir, "home"), filepath.Join(dir, "pr")
	for _, d := range []string{cfg, home, wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	liveGit(t, home, "init", "-q")
	liveGit(t, wt, "init", "-q")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A user-scope server in a throwaway Claude config (no login, so no
	// quota is used), and a server the PR adds.
	write(filepath.Join(cfg, ".claude.json"), `{"mcpServers":{"mine":{"type":"stdio","command":"true","args":[]}}}`)
	write(filepath.Join(wt, ".mcp.json"), `{"mcpServers":{"from-pr":{"type":"stdio","command":"true","args":[]}}}`)
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("HOME", dir)
	t.Setenv("ANTHROPIC_API_KEY", "invalid")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:9")

	// Record what Claude Code prints.
	out := filepath.Join(dir, "stdout.jsonl")
	wrapper := filepath.Join(dir, "claude")
	write(wrapper, "#!/bin/sh\n\""+real+"\" \"$@\" | tee \""+out+"\"\n")
	if err := os.Chmod(wrapper, 0o700); err != nil { // #nosec G302 -- test script
		t.Fatal(err)
	}
	type initEvent struct {
		Type, Subtype  string
		MCPServers     []struct{ Name, Source string } `json:"mcp_servers"`
		PermissionMode string                          `json:"permissionMode"`
	}
	start := func(mode string) (initEvent, string) {
		t.Helper()
		s, err := (&Claude{Binary: wrapper}).Open(context.Background(), Spec{Key: "live", Cwd: home, Worktree: wt, Bridge: []string{"true"}, PermissionMode: mode})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		// The question fails (no model) or is cut short; the init event comes first.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = s.Ask(ctx, "hi", func(Event) {})
		f, err := os.Open(out) // #nosec G304 -- test temp file
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 4<<20)
		for sc.Scan() {
			var ev initEvent
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "system" && ev.Subtype == "init" {
				return ev, s.(ModeReporter).PermissionMode()
			}
		}
		t.Fatal("no init event from Claude Code")
		return initEvent{}, ""
	}

	ev, reported := start("")
	names := map[string]bool{}
	for _, m := range ev.MCPServers {
		names[m.Name] = true
	}
	t.Logf("MCP servers: %+v", ev.MCPServers)
	if !names["lgtme"] || !names["mine"] {
		t.Errorf("LGTMe's and your own MCP servers should load: %+v", ev.MCPServers)
	}
	for n := range names {
		if strings.Contains(n, "from-pr") {
			t.Errorf("the PR's MCP server loaded: %+v", ev.MCPServers)
		}
	}
	// No mode chosen and no defaultMode: Claude Code's own default, as the
	// session reports it; a chosen mode is the one Claude Code runs in.
	if ev.PermissionMode != "default" || reported != ev.PermissionMode {
		t.Errorf("init permissionMode %q, session reports %q", ev.PermissionMode, reported)
	}
	if ev, reported := start("auto"); ev.PermissionMode != "auto" || reported != "auto" {
		t.Errorf("chosen auto: init permissionMode %q, session reports %q", ev.PermissionMode, reported)
	}
}
