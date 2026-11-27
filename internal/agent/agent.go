// Package agent is LGTMe's tool-neutral interface to AI coding agent CLIs.
// The review core only uses these types; each harness (Claude Code now, ACP
// agents next) adapts its own protocol to them.
package agent

import (
	"context"
	"errors"
)

// ErrSessionLost means the agent no longer has the session (e.g. its
// transcript was cleaned up); the caller should start a new one.
var ErrSessionLost = errors.New("the agent session no longer exists")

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
	ErrorKind string // auth | rate_limit | overloaded | session_lost | cancelled | other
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
	BridgeEnv    map[string]string
}

type Session interface {
	ID() string
	// Ask sends one user message and streams events until the turn ends.
	// Cancelling ctx interrupts the agent.
	Ask(ctx context.Context, prompt string, on func(Event)) (Result, error)
	Close() error
}

type Harness interface {
	Name() string // display name, e.g. "Claude Code"
	ID() string   // stable id, e.g. "claude-code"
	Open(ctx context.Context, spec Spec) (Session, error)
}
