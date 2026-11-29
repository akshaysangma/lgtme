// Package agent is LGTMe's tool-neutral interface to AI coding agent CLIs.
// The review core only uses these types; each harness (Claude Code over its
// stream-json protocol, OpenCode over ACP, Codex over its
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
	Model     string // the model that answered, as the agent reported it ("" if it didn't)
	IsError   bool
	ErrorKind string // auth | rate_limit | overloaded | model | session_lost | session_dead | cancelled | other
	Error     string
}

// Model is a model an agent offers.
type Model struct {
	ID          string `json:"id"` // what the agent takes (e.g. "sonnet", "anthropic/claude-sonnet-4-5")
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// How changing the model affects the conversation (Models.Switch).
const (
	// SwitchLive: the running session changes model; the conversation goes on.
	SwitchLive = "live"
	// SwitchResume: the agent restarts with the new model and resumes the
	// conversation (Claude Code: --resume <session> --model <m>).
	SwitchResume = "resume"
	// SwitchNone: the agent doesn't let LGTMe change its model.
	SwitchNone = "none"
)

// Models describes the models an agent offers.
type Models struct {
	Available []Model
	Current   string // the model the session uses, as the agent reports it ("" if unknown)
	Default   string // the agent's own default model, if it says ("" if unknown)
	Custom    bool   // other model names may be typed in
	Switch    string // SwitchLive, SwitchResume or SwitchNone ("" if unknown)
	// ResumeKeepsModel: a resumed session given no model keeps the one it
	// last used, so "the agent's own default" only applies when Default is
	// known (Claude Code).
	ResumeKeepsModel bool
}

// ModelLister is implemented by harnesses and sessions that know which
// models their agent offers. A harness answers without a session (Claude
// Code's aliases); a session answers with what its agent reported.
type ModelLister interface {
	Models() Models
}

// ErrModelRestart is returned by ModelSetter.SetModel when the running
// session can't change model: close it and open it again with ResumeID and
// the new Spec.Model (the conversation is kept when the agent can resume).
var ErrModelRestart = errors.New("the agent must restart to change model")

// ModelError means the agent refused a model: a name it doesn't know, one
// the account can't use, or an agent that can't change models at all. The
// session (if any) is still usable with another model.
type ModelError struct {
	Model string
	Msg   string // says which agent and why
}

func (e *ModelError) Error() string { return e.Msg }

// ModelSetter is implemented by sessions whose model can change between
// turns without losing the conversation. A harness whose sessions don't
// implement it switches by reopening (ErrModelRestart). ACP agents switch
// over the protocol; Codex records the model for the next turn/start.
type ModelSetter interface {
	// SetModel makes the next turns use model ("" = the agent's own
	// default). It returns ErrModelRestart if the session must be reopened,
	// or an error if the agent refused the model (an unknown name, say).
	SetModel(ctx context.Context, model string) error
}

// Spec describes the session to open.
type Spec struct {
	Key          string // stable per (PR, harness), used for display names
	ResumeID     string // "" starts a new session
	Cwd          string // agent working folder (your clone or LGTMe's clean folder)
	Worktree     string // PR worktree, attached for reading (never the cwd)
	Instructions string // stable system instructions
	Model        string // the model to use; "" = the agent's own default
	// PermissionMode is the mode chosen in LGTMe, one of the harness's
	// PermissionModes; "" leaves it to the CLI's own settings.
	PermissionMode string
	Bridge         []string // command + args that start LGTMe's MCP bridge for this session

	// Approve asks the user whether the agent may run a tool call its CLI asks
	// about. tool uses Claude Code's names (Bash, Read, Edit, Write, WebFetch, …);
	// input follows Claude Code's shapes (Bash: {"command": …}, Edit/Write:
	// {"file_path": …, …}). message explains a denial to the agent.
	Approve func(ctx context.Context, tool string, input map[string]any) (allow bool, message string)
}

type Session interface {
	ID() string
	// Ask sends one user message and streams events until the turn ends.
	// Cancelling ctx interrupts the agent.
	Ask(ctx context.Context, prompt string, on func(Event)) (Result, error)
	Close() error
}

// ModeReporter is implemented by sessions that know their permission mode,
// as the agent CLI reports it (Claude Code: "default", "acceptEdits"…;
// Codex: its approval policy and sandbox; OpenCode: its agent).
type ModeReporter interface {
	PermissionMode() string
}

type Harness interface {
	Name() string // display name, e.g. "Claude Code"
	ID() string   // stable id, e.g. "claude-code"
	Open(ctx context.Context, spec Spec) (Session, error)
}

// ModeLister is implemented by harnesses whose CLI takes a permission mode
// from LGTMe (Spec.PermissionMode). nil means none could be read.
type ModeLister interface {
	PermissionModes(ctx context.Context) []string
}
