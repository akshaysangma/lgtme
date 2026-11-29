package acp

import (
	"encoding/json"
)

// Location is a file a tool call touches.
type Location struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

// ToolCallContent is content attached to a tool call: "content" (a content
// block), "diff" (Path, OldText, NewText) or "terminal".
type ToolCallContent struct {
	Type    string `json:"type"`
	Content *struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content,omitempty"`
	Path    string  `json:"path,omitempty"`
	OldText *string `json:"oldText,omitempty"`
	NewText string  `json:"newText,omitempty"`
}

// ToolCall is a tool call as reported by tool_call and tool_call_update
// updates and in permission requests. In updates, empty fields mean
// "unchanged". Name is an OpenCode extension (the tool's own id).
type ToolCall struct {
	ID        string                     `json:"toolCallId"`
	Name      string                     `json:"name,omitempty"`
	Title     string                     `json:"title,omitempty"`
	Kind      string                     `json:"kind,omitempty"`   // read, edit, delete, move, search, execute, think, fetch, other
	Status    string                     `json:"status,omitempty"` // pending, in_progress, completed, failed
	RawInput  map[string]any             `json:"rawInput,omitempty"`
	Locations []Location                 `json:"locations,omitempty"`
	Content   []ToolCallContent          `json:"content,omitempty"`
	Meta      map[string]json.RawMessage `json:"_meta,omitempty"`
}

// Update is one session/update notification.
type Update struct {
	SessionID string
	// Kind is the sessionUpdate discriminator: agent_message_chunk,
	// agent_thought_chunk, user_message_chunk, tool_call, tool_call_update,
	// plan, usage_update, session_info_update, available_commands_update, …
	Kind string
	Raw  json.RawMessage
	Meta map[string]json.RawMessage

	Text     string    // agent_message_chunk with text content
	ToolCall *ToolCall // tool_call, tool_call_update
	// Cost is usage_update's cost in USD: the total so far for the session.
	Cost *float64
}

func parseUpdate(sessionID string, raw json.RawMessage) (Update, error) {
	var u struct {
		Kind    string                     `json:"sessionUpdate"`
		Meta    map[string]json.RawMessage `json:"_meta"`
		Content json.RawMessage            `json:"content"`
		Cost    *struct {
			Amount   float64 `json:"amount"`
			Currency string  `json:"currency"`
		} `json:"cost"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return Update{}, err
	}
	out := Update{SessionID: sessionID, Kind: u.Kind, Raw: raw, Meta: u.Meta}
	switch u.Kind {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
		var c struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &c) == nil && c.Type == "text" {
			out.Text = c.Text
		}
	case "tool_call", "tool_call_update":
		var tc ToolCall
		if err := json.Unmarshal(raw, &tc); err != nil {
			return Update{}, err
		}
		out.ToolCall = &tc
	case "usage_update":
		if u.Cost != nil && (u.Cost.Currency == "" || u.Cost.Currency == "USD") {
			amt := u.Cost.Amount
			out.Cost = &amt
		}
	}
	return out, nil
}

// PermissionOption is one answer the agent offers.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once, allow_always, reject_once, reject_always
}

// PermissionRequest is session/request_permission.
type PermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCall           `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// Option returns the id of the first option of the given kind.
func (r PermissionRequest) Option(kind string) (string, bool) {
	for _, o := range r.Options {
		if o.Kind == kind {
			return o.OptionID, true
		}
	}
	return "", false
}

// PermissionOutcome answers a permission request: {"outcome":"selected",
// "optionId":…} or {"outcome":"cancelled"}.
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// Selected picks an option.
func Selected(optionID string) PermissionOutcome {
	return PermissionOutcome{Outcome: "selected", OptionID: optionID}
}

// Cancelled is the answer for a request that was cancelled (e.g. the turn
// was stopped).
var Cancelled = PermissionOutcome{Outcome: "cancelled"}
