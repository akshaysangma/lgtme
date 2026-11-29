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
		{"--mcp-config", `"alwaysLoad":true`},
		{"--settings", `"additionalDirectories"`},
		{"--permission-prompt-tool", "mcp__lgtme__approve"},
	} {
		if !has(want.flag, want.value) {
			t.Errorf("args lack %s %s:\n%s", want.flag, want.value, b)
		}
	}
	// Like a local session: the user's own MCP servers and connectors load,
	// and the worktree is only a file-access permission.
	for _, flag := range []string{"--add-dir", "--strict-mcp-config", "--setting-sources"} {
		if has(flag, "") {
			t.Errorf("args use %s:\n%s", flag, b)
		}
	}
	if strings.Contains(string(b), "disableClaudeAiConnectors") {
		t.Errorf("connectors turned off:\n%s", b)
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

// Claude Code: the aliases plus any name; the model of each turn comes from
// its init event; a switch reopens with --resume and --model.
func TestClaudeModels(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	c := &Claude{}
	m := c.Models()
	if len(m.Available) != 3 || m.Available[0].ID != "sonnet" || !m.Custom || m.Switch != SwitchResume {
		t.Fatalf("harness models = %+v", m)
	}
	argsFile := filepath.Join(t.TempDir(), "args")
	c.Binary = fakeClaude(t, `for a in "$@"; do echo "$a"; done > `+argsFile+`
while read line; do
  echo '{"type":"system","subtype":"init","model":"claude-haiku-5-5"}'
  echo '{"type":"result","subtype":"success","result":"ok","num_turns":1}'
done
`)
	spec := testSpec(t)
	spec.ResumeID, spec.Model = "7b0c6c1e-6f7e-4c43-9b1a-2a3f1c3e9d10", "haiku"
	sess, err := c.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, ok := sess.(ModelSetter); ok {
		t.Fatal("Claude Code sessions switch by reopening, not in place")
	}
	if cur := sess.(ModelLister).Models().Current; cur != "" {
		t.Fatalf("current before a turn = %q", cur)
	}
	res, err := sess.Ask(context.Background(), "hi", func(Event) {})
	if err != nil || res.Model != "claude-haiku-5-5" {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	if cur := sess.(ModelLister).Models().Current; cur != "claude-haiku-5-5" {
		t.Fatalf("current = %q", cur)
	}
	b, _ := os.ReadFile(argsFile) // #nosec G304 -- test temp file
	if !strings.Contains(string(b), "--resume\n"+spec.ResumeID+"\n") || !strings.Contains(string(b), "--model\nhaiku\n") {
		t.Fatalf("args lack --resume and --model:\n%s", b)
	}
}

// A model Claude Code doesn't know is reported as a model error, not a crash.
func TestClaudeUnknownModel(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	bin := fakeClaude(t, `read line
echo '{"type":"system","subtype":"init","model":"bogus"}'
echo '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"There'"'"'s an issue with the selected model (bogus)."}]},"error":"model_not_found"}'
echo '{"type":"result","subtype":"success","is_error":true,"result":"There'"'"'s an issue with the selected model (bogus). It may not exist or you may not have access to it.","num_turns":1}'
cat >/dev/null
`)
	spec := testSpec(t)
	spec.Model = "bogus"
	sess, err := (&Claude{Binary: bin}).Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	res, err := sess.Ask(context.Background(), "hi", func(Event) {})
	if err != nil || !res.IsError || res.ErrorKind != "model" || !strings.Contains(res.Error, "may not exist") {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
}

// A resumed Claude Code session keeps its last model unless given --model,
// so "the agent's own default" passes the configured default when known.
func TestClaudeAgentDefaultOnResume(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("ANTHROPIC_MODEL", "")
	argsFile := filepath.Join(t.TempDir(), "args")
	c := &Claude{Binary: fakeClaude(t, `for a in "$@"; do echo "$a"; done > `+argsFile+`
cat >/dev/null
`)}
	open := func(spec Spec) string {
		t.Helper()
		s, err := c.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		b, _ := os.ReadFile(argsFile) // #nosec G304 -- test temp file
		return string(b)
	}
	spec := testSpec(t)
	spec.ResumeID = "7b0c6c1e-6f7e-4c43-9b1a-2a3f1c3e9d10"
	if m := c.Models(); m.Default != "" || !m.ResumeKeepsModel {
		t.Fatalf("no settings: %+v", m)
	}
	if args := open(spec); strings.Contains(args, "--model") {
		t.Fatalf("no configured default, yet --model:\n%s", args)
	}
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), []byte(`{"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The project's setting wins over the user's.
	writeProject := filepath.Join(spec.Cwd, ".claude")
	os.MkdirAll(writeProject, 0o755)
	if err := os.WriteFile(filepath.Join(writeProject, "settings.json"), []byte(`{"model":"sonnet"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := c.Models(); m.Default != "opus" {
		t.Fatalf("user default = %q", m.Default)
	}
	if args := open(spec); !strings.Contains(args, "--model\nsonnet\n") {
		t.Fatalf("resume without a model should pass the configured default:\n%s", args)
	}
	spec.ResumeID = ""
	if args := open(spec); strings.Contains(args, "--model") {
		t.Fatalf("a new session needs no --model for the default:\n%s", args)
	}
	t.Setenv("ANTHROPIC_MODEL", "haiku")
	if UserModel(spec.Cwd) != "haiku" {
		t.Fatal("ANTHROPIC_MODEL should win over settings")
	}
}
