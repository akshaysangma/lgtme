// Package agent is LGTMe's tool-neutral interface to AI coding agent CLIs.
// The review core only uses these types; each harness (Claude Code over its
// stream-json protocol, OpenCode and Gemini CLI over ACP, Codex over its
// app-server protocol) adapts its own protocol to them.
package agent

import (
	"context"
	"errors"
)

// ErrSessionLost means the agent no longer has the session (e.g. its
// transcript was cleaned up); the caller should start a new one.
var ErrSessionLost = errors.New("the agent session no longer exists")

// ErrSessionDead means the agent process exited or was killed (it crashed, or
// it ignored a stop request and LGTMe killed it). The conversation itself is
// intact: open the session again with ResumeID set to the old session's ID to
// continue it. Discard the dead Session (Close is still safe to call).
var ErrSessionDead = errors.New("the agent process exited")

// ErrAgentNotFound means the agent's CLI binary doesn't exist or isn't on
// PATH (e.g. LGTME_AGENT_BIN points at a missing file). Open returns it; the
// error also wraps exec.ErrNotFound or fs.ErrNotExist.
var ErrAgentNotFound = errors.New("the agent CLI was not found")

// ErrBusy means a turn is already running in the session.
var ErrBusy = errors.New("the agent is still answering the previous question")

type EventKind string

const (
	TextDelta EventKind = "text"
	ToolStart EventKind = "tool_start"
	ToolEnd   EventKind = "tool_end"
	Notice    EventKind = "notice"
)

// Event is a normalized streaming event.
type Event struct {
	Kind     EventKind
	Text     string // TextDelta, Notice
	ToolID   string // ToolStart, ToolEnd
	ToolName string // ToolStart
	Summary  string // ToolStart: one line for the UI
	Failed   bool   // ToolEnd
}

// Result ends a turn.
type Result struct {
	Text      string
	CostUSD   float64
	IsError   bool
	ErrorKind string // auth | rate_limit | overloaded | session_lost | session_dead | cancelled | other
	Error     string
}

// Spec describes the session to open.
type Spec struct {
	Key          string   // stable per (PR, harness), used for display names
	ResumeID     string   // "" starts a new session
	Cwd          string   // agent working folder (your clone or LGTMe's clean folder)
	Worktree     string   // PR worktree, attached for reading (never the cwd)
	Instructions string   // stable system instructions
	Model        string   // optional
	Bridge       []string // command + args that start LGTMe's MCP bridge for this session

	// Approve asks LGTMe whether the agent may run a tool call (policy, remembered
	// "Allow for this PR" actions, then the user). tool uses LGTMe's policy vocabulary
	// (Bash, Read, Edit, Write, WebFetch, …); input follows Claude Code's shapes
	// (Bash: {"command": …}, Edit/Write: {"file_path": …, …}). message explains a denial
	// to the agent.
	Approve func(ctx context.Context, tool string, input map[string]any) (allow bool, message string)
}

type Session interface {
	ID() string
	// Ask sends one user message and streams events until the turn ends.
	// Cancelling ctx interrupts the agent.
	Ask(ctx context.Context, prompt string, on func(Event)) (Result, error)
	Close() error
}

// ModeReporter is implemented by sessions that know their permission mode
// ("default" asks before actions; others, e.g. "acceptEdits" or
// "bypassPermissions", ask less or never).
type ModeReporter interface {
	PermissionMode() string
}

type Harness interface {
	Name() string // display name, e.g. "Claude Code"
	ID() string   // stable id, e.g. "claude-code"
	Open(ctx context.Context, spec Spec) (Session, error)
}
