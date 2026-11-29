package agent

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/akshaysangma/lgtme/internal/claude"
)

// OpenCode drives OpenCode (https://opencode.ai) through `opencode acp`.
//
// The agent's working folder is spec.Cwd; the PR worktree is attached with
// ACP's additionalDirectories, which grants file access only (OpenCode loads
// config, commands and skills from the working folder, not from additional
// directories). The user's own OpenCode config and agents decide what asks;
// each permission request goes to the user (spec.Approve).
type OpenCode struct {
	Binary string // default "opencode" on PATH, then ~/.opencode/bin/opencode
	Log    *slog.Logger
}

func (o *OpenCode) Name() string { return "OpenCode" }
func (o *OpenCode) ID() string   { return "opencode" }

func (o *OpenCode) binary() string {
	if o.Binary != "" {
		return o.Binary
	}
	if _, err := exec.LookPath("opencode"); err == nil {
		return "opencode"
	}
	// The official installer's default location, often not on PATH.
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".opencode", "bin", "opencode")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "opencode"
}

// BinaryPath returns the path LGTMe would run.
func (o *OpenCode) BinaryPath() string { return o.binary() }

func (o *OpenCode) Open(ctx context.Context, spec Spec) (Session, error) {
	return openACP(ctx, acpAgent{
		name:       o.Name(),
		binary:     o.binary(),
		args:       []string{"acp"},
		env:        claude.AgentEnv(os.Environ()),
		log:        o.Log,
		toolPrefix: "lgtme_",
	}, spec)
}
