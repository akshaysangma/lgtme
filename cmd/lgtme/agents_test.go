package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akshaysangma/lgtme/internal/app"
	"github.com/akshaysangma/lgtme/internal/paths"
	"github.com/akshaysangma/lgtme/internal/store"
)

func TestLookupAgentGemini(t *testing.T) {
	_, err := lookupAgent("Gemini")
	if err == nil || !strings.Contains(err.Error(), "no longer supports Gemini CLI") || !strings.Contains(err.Error(), "Antigravity CLI") ||
		!strings.Contains(err.Error(), "claude, opencode, codex") {
		t.Fatalf("gemini: %v", err)
	}
}

func TestAgentCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("LGTME_AGENT", "")
	claude := filepath.Join(dir, "claude")
	help := "#!/bin/sh\necho '  --permission-mode <mode>  Permission mode (choices: \"auto\", \"manual\")'\n"
	if err := os.WriteFile(claude, []byte(help), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "lgtme.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	run := func(args ...string) (int, string, string) {
		var out, errOut strings.Builder
		code := agentCommand(ctx, st, args, &out, &errOut)
		return code, out.String(), errOut.String()
	}
	if code, out, _ := run(); code != 0 || out != "claude (Claude Code), permission mode: your Claude Code settings\n" {
		t.Errorf("show: %d %q", code, out)
	}
	if code, out, _ := run("-list"); code != 0 || out != "claude\n" {
		t.Errorf("list: %d %q", code, out)
	}
	if code, out, _ := run("claude", "-modes"); code != 0 || out != "auto\nmanual\n" {
		t.Errorf("modes: %d %q", code, out)
	}
	if code, out, _ := run("claude", "-mode", "auto"); code != 0 || out != "claude (Claude Code), permission mode: auto\n" {
		t.Errorf("set: %d %q", code, out)
	}
	if v, _ := st.Setting(ctx, app.AgentSetting); v != "claude-code" {
		t.Errorf("agent setting %q", v)
	}
	if v, _ := st.Setting(ctx, app.ModeSetting("claude-code")); v != "auto" {
		t.Errorf("mode setting %q", v)
	}
	if code, _, errOut := run("claude", "-mode", "bogus"); code != 1 || !strings.Contains(errOut, `doesn't take the permission mode "bogus" (it takes: auto, manual)`) {
		t.Errorf("bad mode: %d %q", code, errOut)
	}
	if code, _, errOut := run("codex"); code != 1 || !strings.Contains(errOut, "Codex isn't installed") {
		t.Errorf("not installed: %d %q", code, errOut)
	}
	if code, out, _ := run("claude", "-mode=settings"); code != 0 || !strings.HasSuffix(out, "your Claude Code settings\n") {
		t.Errorf("back to settings: %d %q", code, out)
	}
	t.Setenv("LGTME_AGENT", "claude")
	if code, _, errOut := run("claude"); code != 0 || !strings.Contains(errOut, "LGTME_AGENT=claude overrides the agent") {
		t.Errorf("override note: %d %q", code, errOut)
	}
}

// doctor checks the agent the server would use: LGTME_AGENT, else the saved
// choice if installed, else Claude Code.
func TestSelectedAgent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("LGTME_HOME", filepath.Join(dir, "home"))
	t.Setenv("LGTME_AGENT", "")
	ctx := context.Background()
	check := func(want, wantSource string) {
		t.Helper()
		c, source, err := selectedAgent(ctx)
		if err != nil || c.id != want || source != wantSource {
			t.Errorf("selectedAgent = %s, %q, %v; want %s, %q", c.id, source, err, want, wantSource)
		}
	}
	check("claude", "default")

	l, err := paths.Default()
	if err == nil {
		err = l.Ensure()
	}
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(l.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.PutSetting(ctx, app.AgentSetting, "opencode"); err != nil {
		t.Fatal(err)
	}
	check("claude", "default") // the saved agent isn't installed

	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte("#!/bin/sh\n"), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	check("opencode", "chosen")
	t.Setenv("LGTME_AGENT", "codex")
	check("codex", "LGTME_AGENT")
}
