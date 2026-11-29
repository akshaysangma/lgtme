package claude

import (
	"encoding/json"
	"strings"
)

// Event is one line of `claude --output-format stream-json` output. Only the
// fields lgtme uses are decoded; Raw keeps the full line for logging.
type Event struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype,omitempty"`
	SessionID       string          `json:"session_id,omitempty"`
	ParentToolUseID *string         `json:"parent_tool_use_id,omitempty"`
	Message         *Message        `json:"message,omitempty"`
	Stream          *StreamEvent    `json:"event,omitempty"`
	Error           json.RawMessage `json:"error,omitempty"`

	// type=result
	Result       string  `json:"result,omitempty"`
	IsError      bool    `json:"is_error,omitempty"`
	TotalCostUSD float64 `json:"total_cost_usd,omitempty"`
	NumTurns     int     `json:"num_turns,omitempty"`
	DurationMS   int64   `json:"duration_ms,omitempty"`

	// type=system subtype=init
	Model          string `json:"model,omitempty"`
	PermissionMode string `json:"permissionMode,omitempty"`

	// type=system subtype=api_retry
	Attempt      int   `json:"attempt,omitempty"`
	MaxRetries   int   `json:"max_retries,omitempty"`
	RetryDelayMS int64 `json:"retry_delay_ms,omitempty"`

	// type=control_request (CLI asking the host something)
	RequestID string          `json:"request_id,omitempty"`
	Request   json.RawMessage `json:"request,omitempty"`

	Raw json.RawMessage `json:"-"`
}

// IsTopLevel reports whether the event belongs to the main conversation rather
// than a subagent.
func (e Event) IsTopLevel() bool {
	return e.ParentToolUseID == nil || *e.ParentToolUseID == ""
}

// ErrorString returns the error category when the event carries one.
func (e Event) ErrorString() string {
	if len(e.Error) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(e.Error, &s) == nil {
		return s
	}
	return string(e.Error)
}

type Message struct {
	Role    string  `json:"role"`
	Content Content `json:"content"`
}

// Content accepts both a plain string and an array of blocks.
type Content []Block

func (c *Content) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*c = Content{{Type: "text", Text: s}}
		return nil
	}
	var blocks []Block
	if err := json.Unmarshal(b, &blocks); err != nil {
		return err
	}
	*c = blocks
	return nil
}

// Text joins all text blocks.
func (c Content) Text() string {
	var sb strings.Builder
	for _, b := range c {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

type Block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text,omitempty"`
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	// ToolUseID links a tool_result block to its tool_use.
	ToolUseID string `json:"tool_use_id,omitempty"`
}

// ToolResults returns the tool_result blocks of a user message (tool outputs).
func (e Event) ToolResults() []Block {
	if e.Type != "user" || e.Message == nil {
		return nil
	}
	var out []Block
	for _, b := range e.Message.Content {
		if b.Type == "tool_result" {
			out = append(out, b)
		}
	}
	return out
}

// StreamEvent is the raw Anthropic streaming event carried by type=stream_event
// (only emitted with --include-partial-messages).
type StreamEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock *Block `json:"content_block,omitempty"`
	Delta        *struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	} `json:"delta,omitempty"`
}

// TextDelta returns streamed answer text, if this event carries any.
func (e Event) TextDelta() (string, bool) {
	if e.Type != "stream_event" || e.Stream == nil || e.Stream.Delta == nil {
		return "", false
	}
	if e.Stream.Delta.Type != "text_delta" {
		return "", false
	}
	return e.Stream.Delta.Text, true
}

// ToolUses returns tool calls in an assistant message.
func (e Event) ToolUses() []Block {
	if e.Type != "assistant" || e.Message == nil {
		return nil
	}
	var out []Block
	for _, b := range e.Message.Content {
		if b.Type == "tool_use" {
			out = append(out, b)
		}
	}
	return out
}
