package agent

import (
	"regexp"
	"strings"
)

// TerminalResumer is implemented by harnesses whose sessions the user can
// continue in a terminal, with the agent's own CLI.
type TerminalResumer interface {
	// ResumeCommand returns the POSIX shell command that continues session
	// id when run in the session's working folder, with the PR worktree
	// reachable. "" if id can't be put in a command safely.
	ResumeCommand(id, worktree string) string
}

// safeID matches session ids that need no shell quoting (Claude Code's
// UUIDs, OpenCode's ses_… ids).
var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// ShellQuote quotes s as one word for a POSIX shell: inside single quotes
// nothing is special, so each single quote ends the quoting, is written as
// \' and starts it again.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ResumeCommand: `claude --resume <id>` with the worktree attached the way
// LGTMe attaches it (a permission, never --add-dir, which would load the
// PR's skills and agent config). Claude Code finds the session by the
// folder it runs in.
func (c *Claude) ResumeCommand(id, worktree string) string {
	settings, err := worktreeSettings(worktree)
	if !safeID.MatchString(id) || err != nil {
		return ""
	}
	return "claude --resume " + id + " --settings " + ShellQuote(settings)
}

// ResumeCommand: `opencode -s <id>`. The worktree isn't attached: OpenCode
// asks before reaching outside the folder it runs in.
func (o *OpenCode) ResumeCommand(id, _ string) string {
	if !safeID.MatchString(id) {
		return ""
	}
	return "opencode -s " + id
}
