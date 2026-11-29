package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/agent"
)

// agentCLI is an agent CLI LGTMe knows about. Add a row to support another.
type agentCLI struct {
	id      string   // LGTME_AGENT value
	aliases []string // other accepted LGTME_AGENT values
	name    string   // display name
	binEnv  string   // variable overriding the binary
	bin     string   // default binary
	// fallback is where the official installer puts the binary when it
	// isn't on PATH (relative to the home folder), if anywhere.
	fallback string
	// loginStatus, if set, are arguments that make the CLI exit 0 only when
	// it is logged in; login is the command that logs in.
	loginStatus []string
	login       string
	// harness builds the adapter; nil means LGTMe can't drive it yet.
	harness func(bin string, log *slog.Logger) agent.Harness
}

var agentCLIs = []agentCLI{
	{id: "claude", aliases: []string{"claude-code"}, name: "Claude Code", binEnv: "LGTME_AGENT_BIN", bin: "claude",
		harness: func(bin string, log *slog.Logger) agent.Harness {
			return &agent.Claude{Binary: bin, Log: log}
		}},
	{id: "opencode", name: "OpenCode", binEnv: "LGTME_OPENCODE_BIN", bin: "opencode", fallback: ".opencode/bin/opencode",
		harness: func(bin string, log *slog.Logger) agent.Harness {
			return &agent.OpenCode{Binary: bin, Log: log}
		}},
	{id: "codex", name: "Codex", binEnv: "LGTME_CODEX_BIN", bin: "codex",
		loginStatus: []string{"login", "status"}, login: "codex login",
		harness: func(bin string, log *slog.Logger) agent.Harness {
			return &agent.Codex{Binary: bin, Log: log}
		}},
}

// lookupAgent finds the agent selected by LGTME_AGENT (default claude).
func lookupAgent(id string) (agentCLI, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		id = "claude"
	}
	var ids []string
	for _, a := range agentCLIs {
		if a.harness == nil {
			continue
		}
		ids = append(ids, a.id)
		if a.id == id {
			return a, nil
		}
		for _, al := range a.aliases {
			if al == id {
				return a, nil
			}
		}
	}
	if id == "gemini" {
		return agentCLI{}, fmt.Errorf("LGTMe no longer supports Gemini CLI, which is being replaced by Antigravity CLI; use one of: %s", strings.Join(ids, ", "))
	}
	return agentCLI{}, fmt.Errorf("%q isn't an agent LGTMe supports; use one of: %s", id, strings.Join(ids, ", "))
}

// path resolves the binary: the override variable, then PATH, then the
// installer's location. "" if it isn't installed.
func (a agentCLI) path() string {
	bin := a.bin
	if v := os.Getenv(a.binEnv); v != "" {
		bin = v
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	if a.fallback != "" && os.Getenv(a.binEnv) == "" {
		if home, err := os.UserHomeDir(); err == nil {
			p := filepath.Join(home, a.fallback)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
	}
	return ""
}

// build makes the agent's adapter.
func (a agentCLI) build(log *slog.Logger) agent.Harness {
	bin := os.Getenv(a.binEnv)
	if bin == "" {
		bin = a.path() // "" lets the adapter report it as not installed
	}
	return a.harness(bin, log)
}

// newHarnesses builds the agent LGTME_AGENT names (else Claude Code) and
// every installed agent that can be chosen instead; fixed: LGTME_AGENT is set.
func newHarnesses(log *slog.Logger) (def agent.Harness, all []agent.Harness, fixed bool, err error) {
	env := os.Getenv("LGTME_AGENT")
	a, err := lookupAgent(env)
	if err != nil {
		return nil, nil, false, fmt.Errorf("LGTME_AGENT=%s: %w", env, err)
	}
	def = a.build(log)
	for _, c := range agentCLIs {
		switch {
		case c.id == a.id:
			all = append(all, def)
		case c.harness != nil && c.path() != "":
			all = append(all, c.build(log))
		}
	}
	return def, all, strings.TrimSpace(env) != "", nil
}

// version runs `<bin> --version` briefly.
func (a agentCLI) version(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output() // #nosec G204 -- an agent CLI found on PATH or named by the user
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	if i := strings.IndexByte(v, '\n'); i >= 0 {
		v = v[:i]
	}
	return v
}

// loggedIn reports whether the CLI says it is logged in; true when it has no
// way to say.
func (a agentCLI) loggedIn(ctx context.Context, path string) bool {
	if len(a.loginStatus) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, path, a.loginStatus...).Run() == nil // #nosec G204 -- an agent CLI found on PATH or named by the user, fixed arguments
}
