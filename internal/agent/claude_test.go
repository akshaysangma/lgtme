package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// fakeClaude writes an executable `claude` script and returns its path.
func fakeClaude(t *testing.T, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	return bin
}

func testSpec(t *testing.T) Spec {
	return Spec{Cwd: t.TempDir(), Worktree: t.TempDir(), Bridge: []string{"lgtme", "mcp-bridge"}}
}

func TestOpenArgs(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	bin := fakeClaude(t, `for a in "$@"; do echo "$a"; done > `+argsFile+`
read line
echo '{"type":"result","subtype":"success","result":"ok","num_turns":1}'
cat >/dev/null
`)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()) // no user settings
	c := &Claude{Binary: bin}
	sess, err := c.Open(context.Background(), testSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	res, err := sess.Ask(context.Background(), "hi", func(Event) {})
	if err != nil || res.Text != "ok" {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	b, err := os.ReadFile(argsFile) // #nosec G304 -- test temp file
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(string(b), "\n")
	has := func(flag, value string) bool {
		for i, a := range args {
			if a == flag && (value == "" || i+1 < len(args) && strings.Contains(args[i+1], value)) {
				return true
			}
		}
		return false
	}
	for _, want := range []struct{ flag, value string }{
		{"--permission-mode", "default"},
		{"--strict-mcp-config", ""},
		{"--mcp-config", `"alwaysLoad":true`},
		{"--settings", `"disableClaudeAiConnectors":true`},
		{"--permission-prompt-tool", "mcp__lgtme__approve"},
	} {
		if !has(want.flag, want.value) {
			t.Errorf("args lack %s %s:\n%s", want.flag, want.value, b)
		}
	}
	if has("--add-dir", "") {
		t.Errorf("args use --add-dir:\n%s", b)
	}
}

func writeSettings(t *testing.T, dir, name, mode string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(`{"permissions":{"defaultMode":"`+mode+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUserPermissionMode(t *testing.T) {
	cfg, dir := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	if m := UserPermissionMode(dir); m != "" {
		t.Fatalf("no settings: %q", m)
	}
	writeSettings(t, cfg, "settings.json", "acceptEdits")
	if m := UserPermissionMode(dir); m != "acceptEdits" {
		t.Fatalf("user: %q", m)
	}
	writeSettings(t, filepath.Join(dir, ".claude"), "settings.json", "plan")
	writeSettings(t, filepath.Join(dir, ".claude"), "settings.local.json", "bypassPermissions")
	if m := UserPermissionMode(dir); m != "bypassPermissions" {
		t.Fatalf("local overrides project and user: %q", m)
	}
}

// The user's own mode applies; LGTMe pins "default" only when the user asks
// for it or has no mode that skips prompts.
func TestOpenRespectsUserPermissionMode(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	writeSettings(t, cfg, "settings.json", "bypassPermissions")
	for _, tc := range []struct {
		alwaysAsk bool
		wantFlag  bool
		wantMode  string
	}{{false, false, "bypassPermissions"}, {true, true, "default"}} {
		argsFile := filepath.Join(t.TempDir(), "args")
		bin := fakeClaude(t, `for a in "$@"; do echo "$a"; done > `+argsFile+`
cat >/dev/null
`)
		sess, err := (&Claude{Binary: bin, AlwaysAsk: tc.alwaysAsk}).Open(context.Background(), testSpec(t))
		if err != nil {
			t.Fatal(err)
		}
		if m := sess.(ModeReporter).PermissionMode(); m != tc.wantMode {
			t.Errorf("alwaysAsk=%v: mode %q, want %q", tc.alwaysAsk, m, tc.wantMode)
		}
		sess.Close()
		b, _ := os.ReadFile(argsFile) // #nosec G304 -- test temp file
		if got := strings.Contains(string(b), "--permission-mode\n"); got != tc.wantFlag {
			t.Errorf("alwaysAsk=%v: --permission-mode passed = %v:\n%s", tc.alwaysAsk, got, b)
		}
	}
}

func TestAskAfterCrashIsSessionDead(t *testing.T) {
	bin := fakeClaude(t, `read line
exit 1
`)
	sess, err := (&Claude{Binary: bin}).Open(context.Background(), testSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	res, err := sess.Ask(context.Background(), "hi", func(Event) {})
	if !errors.Is(err, ErrSessionDead) || res.ErrorKind != "session_dead" {
		t.Fatalf("Ask = %+v, %v; want ErrSessionDead", res, err)
	}
	if strings.HasSuffix(err.Error(), ": ") {
		t.Errorf("error ends with a dangling separator: %q", err)
	}
	if _, err := sess.Ask(context.Background(), "again", func(Event) {}); !errors.Is(err, ErrSessionDead) {
		t.Fatalf("second Ask err = %v, want ErrSessionDead", err)
	}
}

func TestOpenMissingBinary(t *testing.T) {
	for _, bin := range []string{filepath.Join(t.TempDir(), "nope"), "lgtme-no-such-agent-binary"} {
		_, err := (&Claude{Binary: bin}).Open(context.Background(), testSpec(t))
		if !errors.Is(err, ErrAgentNotFound) {
			t.Errorf("Open(%q) err = %v, want ErrAgentNotFound", bin, err)
		}
	}
}

func TestToolSummaryKeepsRunes(t *testing.T) {
	in := `{"command":"` + strings.Repeat("é", 100) + `"}`
	got := ToolSummary("Bash", []byte(in))
	if !utf8.ValidString(got) {
		t.Fatalf("ToolSummary split a rune: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len(got) > 160+len("…") {
		t.Fatalf("ToolSummary = %q (%d bytes)", got, len(got))
	}
}
