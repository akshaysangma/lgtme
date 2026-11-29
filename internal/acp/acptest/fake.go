// Package acptest is a scripted fake ACP agent for tests. A test binary
// becomes the agent when it is started with FAKE_ACP_AGENT=1: call Run first
// thing in TestMain and return if it reports true.
//
// The prompt's text picks the behaviour:
//
//	[crash]         exit at once (status 3)
//	[slow]          stream text until cancelled, then stop with "cancelled"
//	[hang]          ignore everything, never answer
//	[tool]          a tool call (LGTMe's pr_diff), plus a hidden child-session one
//	[perm:CMD]      ask permission to run the shell command CMD and report
//	                ALLOWED, DENIED or CANCELLED
//	[mcpperm]       ask permission for LGTMe's propose_comment (Gemini style)
//	[perm-tool:T]   ask permission for tool T (OpenCode style, empty input), as
//	                OpenCode does for another MCP server's tool, and report
//	                ALLOWED or DENIED
//	[authfail]      fail with ACP's auth_required error
//	[ratelimit]     fail like a provider rate limit
//	anything else   answer "echo: <prompt>"
//
// Environment: FAKE_ACP_FLAVOR=opencode|gemini (what the agent advertises
// and how it shapes tool calls), FAKE_ACP_STATE (folder for saved sessions
// and log.jsonl, a record of everything the agent received),
// FAKE_ACP_NO_ACP_FLAG=1 (--help doesn't list --acp).
package acptest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Run turns the process into the fake agent if FAKE_ACP_AGENT=1. It returns
// false otherwise; when it is the agent, it exits instead of returning.
func Run() bool {
	if os.Getenv("FAKE_ACP_AGENT") != "1" {
		return false
	}
	for _, a := range os.Args[1:] {
		if a == "--help" {
			if os.Getenv("FAKE_ACP_NO_ACP_FLAG") == "1" {
				fmt.Println("Options:\n  --experimental-acp  Starts the agent in ACP mode")
			} else {
				fmt.Println("Options:\n  --acp  Starts the agent in ACP mode\n  --experimental-acp  deprecated\n  --approval-mode\n  --allowed-mcp-server-names\n  --include-directories\n  --skip-trust")
			}
			os.Exit(0)
		}
	}
	f := &fake{flavor: os.Getenv("FAKE_ACP_FLAVOR"), state: os.Getenv("FAKE_ACP_STATE"), out: json.NewEncoder(os.Stdout),
		waiting: map[string]chan json.RawMessage{}, cancels: map[string]chan struct{}{}}
	if f.flavor == "" {
		f.flavor = "opencode"
	}
	cwd, _ := os.Getwd()
	f.record(map[string]any{"start": true, "args": os.Args[1:], "cwd": cwd, "config": os.Getenv("OPENCODE_CONFIG_CONTENT"), "ghToken": os.Getenv("GH_TOKEN")})
	f.serve()
	os.Exit(0)
	return true
}

type fake struct {
	flavor, state string
	mu            sync.Mutex
	out           *json.Encoder
	nextID        int
	waiting       map[string]chan json.RawMessage // our requests' ids → result
	cancels       map[string]chan struct{}        // session → cancel signal
	cost          float64
}

type msg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func (f *fake) send(v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.out.Encode(v)
}

func (f *fake) record(v any) {
	if f.state == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	fh, err := os.OpenFile(filepath.Join(f.state, "log.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer fh.Close()
	b, _ := json.Marshal(v)
	_, _ = fh.Write(append(b, '\n'))
}

func (f *fake) reply(id json.RawMessage, result any) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (f *fake) fail(id json.RawMessage, code int, message string, data any) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message, "data": data}})
}

func (f *fake) update(session string, u map[string]any) {
	f.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": session, "update": u}})
}

// request sends a request to the client and waits for its result.
func (f *fake) request(method string, params any) json.RawMessage {
	f.mu.Lock()
	f.nextID++
	// Ids start at 0, as OpenCode's do: clients must not treat 0 as "no id".
	id := fmt.Sprint(f.nextID - 1)
	ch := make(chan json.RawMessage, 1)
	f.waiting[id] = ch
	f.mu.Unlock()
	f.send(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": params})
	return <-ch
}

func (f *fake) serve() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		f.record(json.RawMessage(append([]byte(nil), sc.Bytes()...)))
		switch {
		case m.Method == "session/cancel":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(m.Params, &p)
			f.mu.Lock()
			if ch, ok := f.cancels[p.SessionID]; ok {
				close(ch)
				delete(f.cancels, p.SessionID)
			}
			f.mu.Unlock()
		case m.Method != "":
			go f.handle(m)
		case len(m.ID) > 0:
			f.mu.Lock()
			ch := f.waiting[string(m.ID)]
			delete(f.waiting, string(m.ID))
			f.mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
		}
	}
}

func (f *fake) sessionFile(id string) string { return filepath.Join(f.state, "session-"+id) }

func (f *fake) handle(m msg) {
	var p struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
		Prompt    []struct {
			Text string `json:"text"`
		} `json:"prompt"`
		ConfigID string `json:"configId"`
	}
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "initialize":
		caps := map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"resume": map[string]any{}, "additionalDirectories": map[string]any{}}}
		if f.flavor == "gemini" {
			caps = map[string]any{"loadSession": true}
		}
		f.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": caps, "agentInfo": map[string]any{"name": "fake-" + f.flavor}})
	case "session/new":
		id := fmt.Sprintf("ses_%d", time.Now().UnixNano())
		_ = os.WriteFile(f.sessionFile(id), []byte(p.Cwd), 0o600)
		f.reply(m.ID, map[string]any{"sessionId": id})
	case "session/resume", "session/load":
		b, err := os.ReadFile(f.sessionFile(p.SessionID))
		if err != nil || string(b) != p.Cwd {
			f.fail(m.ID, -32602, "Invalid params: session not found: "+p.SessionID, map[string]any{"sessionId": p.SessionID})
			return
		}
		if m.Method == "session/load" {
			// Replayed history must not reach the next answer.
			f.update(p.SessionID, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "REPLAYED"}})
		}
		f.reply(m.ID, map[string]any{})
	case "session/set_config_option":
		if f.flavor == "gemini" {
			f.fail(m.ID, -32601, "Method not found", nil)
			return
		}
		f.reply(m.ID, map[string]any{})
	case "session/set_model":
		f.reply(m.ID, map[string]any{})
	case "session/prompt":
		f.prompt(m.ID, p.SessionID, p.Prompt[len(p.Prompt)-1].Text)
	default:
		f.fail(m.ID, -32601, "Method not found", nil)
	}
}

func (f *fake) text(session, s string) {
	f.update(session, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": s}})
}

func (f *fake) prompt(id json.RawMessage, session, text string) {
	cancel := make(chan struct{})
	f.mu.Lock()
	f.cancels[session] = cancel
	f.cost += 0.01
	cost := f.cost
	f.mu.Unlock()
	done := func(stop string) {
		f.update(session, map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 100, "cost": map[string]any{"amount": cost, "currency": "USD"}})
		f.mu.Lock()
		delete(f.cancels, session)
		f.mu.Unlock()
		f.reply(id, map[string]any{"stopReason": stop})
	}
	switch {
	case strings.Contains(text, "[crash]"):
		os.Exit(3)
	case strings.Contains(text, "[hang]"):
		select {}
	case strings.Contains(text, "[slow]"):
		for {
			select {
			case <-cancel:
				done("cancelled")
				return
			case <-time.After(20 * time.Millisecond):
				f.text(session, ".")
			}
		}
	case strings.Contains(text, "[authfail]"):
		f.fail(id, -32000, "Authentication required", nil)
	case strings.Contains(text, "[ratelimit]"):
		f.fail(id, -32603, "Rate limit exceeded", map[string]any{"errorName": "RateLimitError", "status": 429})
	case strings.Contains(text, "[tool]"):
		f.text(session, "Looking. ")
		tc := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_1", "title": "lgtme_pr_diff", "kind": "other", "status": "pending", "rawInput": map[string]any{}}
		if f.flavor == "opencode" {
			tc["name"] = "lgtme_pr_diff"
		} else {
			tc["title"] = "pr_diff (lgtme MCP Server)"
		}
		f.update(session, tc)
		f.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "ses_child:call_9", "name": "read", "title": "Explore: read", "kind": "read", "status": "in_progress",
			"_meta": map[string]any{"opencode/child-session": map[string]any{"id": "ses_child", "parentID": session, "depth": 1}}})
		f.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "status": "in_progress", "rawInput": map[string]any{"path": "a.go"}})
		f.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "status": "completed"})
		f.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_2", "name": "shell", "title": "go vet", "kind": "execute", "status": "pending"})
		f.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_2", "status": "failed", "rawInput": map[string]any{"command": "go vet"}})
		f.text(session, "Done.")
		done("end_turn")
	case strings.Contains(text, "[perm:"):
		cmd := text[strings.Index(text, "[perm:")+6:]
		cmd = cmd[:strings.Index(cmd, "]")]
		call := map[string]any{"toolCallId": "call_p", "title": cmd, "kind": "execute", "status": "pending", "locations": []any{}}
		opts := []map[string]any{{"optionId": "once", "kind": "allow_once", "name": "Allow once"}, {"optionId": "always", "kind": "allow_always", "name": "Always allow"}, {"optionId": "reject", "kind": "reject_once", "name": "Reject"}}
		if f.flavor == "opencode" {
			call["name"] = "shell"
			call["rawInput"] = map[string]any{"command": cmd, "cwd": os.Getenv("FAKE_ACP_SHELL_CWD")}
		} else {
			opts = []map[string]any{{"optionId": "proceed_always", "kind": "allow_always", "name": "Allow for this session"}, {"optionId": "proceed_once", "kind": "allow_once", "name": "Allow"}, {"optionId": "cancel", "kind": "reject_once", "name": "Reject"}}
		}
		f.update(session, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_p", "title": cmd, "kind": "execute", "status": "pending"})
		res := f.request("session/request_permission", map[string]any{"sessionId": session, "toolCall": call, "options": opts})
		var out struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(res, &out)
		switch {
		case out.Outcome.Outcome == "cancelled":
			f.text(session, "CANCELLED")
			<-cancel
			done("cancelled")
		case out.Outcome.OptionID == "once" || out.Outcome.OptionID == "proceed_once":
			f.text(session, "ALLOWED")
			done("end_turn")
		case out.Outcome.OptionID == "always" || out.Outcome.OptionID == "proceed_always":
			f.text(session, "ALWAYS")
			done("end_turn")
		default:
			f.update(session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_p", "status": "failed"})
			f.text(session, "DENIED")
			if f.flavor == "opencode" {
				// OpenCode ends the turn when a permission is rejected.
				done("cancelled")
				return
			}
			done("end_turn")
		}
	case strings.Contains(text, "[perm-tool:"):
		tool := text[strings.Index(text, "[perm-tool:")+11:]
		tool = tool[:strings.Index(tool, "]")]
		call := map[string]any{"toolCallId": "call_t", "name": tool, "title": tool, "kind": "other", "status": "pending", "locations": []any{}, "rawInput": map[string]any{}}
		opts := []map[string]any{{"optionId": "once", "kind": "allow_once", "name": "Allow once"}, {"optionId": "always", "kind": "allow_always", "name": "Always allow"}, {"optionId": "reject", "kind": "reject_once", "name": "Reject"}}
		res := f.request("session/request_permission", map[string]any{"sessionId": session, "toolCall": call, "options": opts})
		if strings.Contains(string(res), `"once"`) {
			f.text(session, "ALLOWED")
		} else {
			f.text(session, "DENIED")
		}
		done("end_turn")
	case strings.Contains(text, "[mcpperm]"):
		call := map[string]any{"toolCallId": "call_m", "title": "propose_comment (lgtme MCP Server)", "kind": "other", "status": "pending",
			"_meta": map[string]any{"gemini-cli": map[string]any{"mcp": map[string]any{"server_name": "lgtme", "tool_name": "propose_comment"}}}}
		opts := []map[string]any{{"optionId": "proceed_once", "kind": "allow_once", "name": "Allow"}, {"optionId": "cancel", "kind": "reject_once", "name": "Reject"}}
		res := f.request("session/request_permission", map[string]any{"sessionId": session, "toolCall": call, "options": opts})
		f.text(session, "outcome: "+string(res))
		done("end_turn")
	default:
		f.text(session, "echo: "+text)
		done("end_turn")
	}
}
