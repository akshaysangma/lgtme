package agent

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shArgs runs cmd in sh with its program replaced by a function that prints
// its arguments, one per line, and returns them.
func shArgs(t *testing.T, prog, cmd string) []string {
	t.Helper()
	out, err := exec.Command("sh", "-c", prog+`() { for a; do printf '%s\n' "$a"; done; }; `+cmd).Output() // #nosec G204 -- test input
	if err != nil {
		t.Fatalf("sh -c %q: %v", cmd, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

func TestShellQuote(t *testing.T) {
	for _, s := range []string{"/home/me/src/app", "/tmp/my repo", "/tmp/it's here", `/tmp/a"b$c` + "`d`\\e", "''", "-n"} {
		got := shArgs(t, "echoargs", "echoargs "+ShellQuote(s))
		if len(got) != 1 || got[0] != s {
			t.Errorf("ShellQuote(%q) = %s → %q", s, ShellQuote(s), got)
		}
	}
}

func TestClaudeResumeCommand(t *testing.T) {
	const id = "0b6f3c2e-6a51-4c39-9f0e-2d7a4c1b9e11"
	wt := `/tmp/lgtme work/o/r/pr-1 it's "here"`
	cmd := (&Claude{}).ResumeCommand(id, wt)
	if !strings.HasPrefix(cmd, "claude --resume "+id+" --settings '") || strings.Contains(cmd, "--add-dir") {
		t.Fatalf("command = %s", cmd)
	}
	args := shArgs(t, "claude", cmd)
	if len(args) != 4 || args[0] != "--resume" || args[1] != id || args[2] != "--settings" {
		t.Fatalf("args = %q", args)
	}
	var s struct {
		Permissions struct {
			AdditionalDirectories []string `json:"additionalDirectories"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(args[3]), &s); err != nil || len(s.Permissions.AdditionalDirectories) != 1 || s.Permissions.AdditionalDirectories[0] != wt {
		t.Fatalf("settings = %s (%v)", args[3], err)
	}
	for _, bad := range []string{"", "x; rm -rf /", "-p", "a b", "$(x)"} {
		if c := (&Claude{}).ResumeCommand(bad, wt); c != "" {
			t.Errorf("id %q gave %s", bad, c)
		}
	}
}

func TestOpenCodeResumeCommand(t *testing.T) {
	if got := (&OpenCode{}).ResumeCommand("ses_dd823523dffeARZG0HfNB538YZ", "/wt"); got != "opencode -s ses_dd823523dffeARZG0HfNB538YZ" {
		t.Fatalf("command = %s", got)
	}
	dir := t.TempDir()
	onPath := filepath.Join(dir, "opencode")
	if err := os.WriteFile(onPath, []byte("#!/bin/sh\n"), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := (&OpenCode{Binary: onPath}).ResumeCommand("ses_1", "/wt"); got != "opencode -s ses_1" {
		t.Errorf("the binary PATH finds: %q", got)
	}
	// Installed outside PATH (~/.opencode/bin), or LGTME_OPENCODE_BIN: that binary.
	if got := (&OpenCode{Binary: "/home/me/.opencode/bin/opencode"}).ResumeCommand("ses_1", "/wt"); got != "'/home/me/.opencode/bin/opencode' -s ses_1" {
		t.Errorf("command = %q", got)
	}
	if got := (&OpenCode{}).ResumeCommand("ses x", "/wt"); got != "" {
		t.Fatalf("unsafe id gave %s", got)
	}
}

// Only Claude Code and OpenCode can be continued in a terminal so far.
func TestTerminalResumers(t *testing.T) {
	for _, h := range []Harness{&Claude{}, &OpenCode{}, &Codex{}} {
		_, ok := h.(TerminalResumer)
		if want := h.ID() == "claude-code" || h.ID() == "opencode"; ok != want {
			t.Errorf("%s: TerminalResumer = %v", h.Name(), ok)
		}
	}
}
