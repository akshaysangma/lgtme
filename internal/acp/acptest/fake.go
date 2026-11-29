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
//	                ALLOWED or DENIED; [perm-tool:T {JSON}] sends that input
//	[authfail]      fail with ACP's auth_required error
//	[ratelimit]     fail like a provider rate limit
//	[model]         answer "model: <the session's model>"
//	[mode]          answer "mode: <the session's mode>"
//	[recall]        answer "history: <earlier prompts of the session, joined by |>"
//	                (the history survives a restart and resume, like a real agent's)
//	[fallback]      switch the model to fake/small itself (config_option_update)
//	anything else   answer "echo: <prompt>"
//
// Models: the OpenCode flavour reports them as a "model" config option
// (default fake/default; also fake/small and fake/large) set with
// session/set_config_option, which refuses other values. The Gemini flavour
// reports a "models" object (default "auto", or the --model flag) and takes
// session/set_model with any name.
//
// Modes (OpenCode flavour): a "mode" config option lists build, plan and
// the primary agents in OPENCODE_CONFIG_CONTENT; a new session starts in
// its default_agent (else build), keeps its mode across resumes, and
// session/set_config_option switches it. [mode] answers "mode: <mode>".
// FAKE_ACP_IGNORE_DEFAULT_AGENT=1 starts new sessions in build anyway;
// FAKE_ACP_MODE_STUCK=1 accepts a mode switch but stays in build.
//
// Environment: FAKE_ACP_FLAVOR=opencode|gemini (what the agent advertises
// and how it shapes tool calls), FAKE_ACP_STATE (folder for saved sessions
// and log.jsonl, a record of everything the agent received),
// FAKE_ACP_NO_ACP_FLAG=1 (--help doesn't list --acp), FAKE_ACP_NO_SET_MODEL=1
// (no session/set_model, like older Gemini CLIs), FAKE_ACP_NO_MODELS=1 (no
// models reported and no way to switch), FAKE_ACP_NO_RESUME=1 (neither
// session/resume nor session/load).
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
				fmt.Println("Options:\n  --acp  Starts the agent in ACP mode\n  --experimental-acp  deprecated\n  --approval-mode\n  --allowed-mcp-server-names\n  --include-directories\n  --skip-trust\n  --model")
			}
			os.Exit(0)
		}
	}
	f := &fake{flavor: os.Getenv("FAKE_ACP_FLAVOR"), state: os.Getenv("FAKE_ACP_STATE"), out: json.NewEncoder(os.Stdout),
		waiting: map[string]chan json.RawMessage{}, cancels: map[string]chan struct{}{}, models: map[string]string{}}
	if f.flavor == "" {
		f.flavor = "opencode"
	}
	for i, a := range os.Args {
		if a == "--model" && i+1 < len(os.Args) {
			f.flagModel = os.Args[i+1]
		}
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
	models        map[string]string // session → model (Gemini flavour: this process only)
	flagModel     string            // --model
}

var fakeModels = []map[string]any{
	{"value": "fake/default", "name": "Fake Default"},
	{"value": "fake/small", "name": "Fake Small", "description": "Fast"},
	{"value": "fake/large", "name": "Fake Large"},
}

// model returns a session's model. OpenCode keeps it with the session (it
// survives a resume); Gemini CLI takes it from --model on every start.
func (f *fake) model(session string) string {
	f.mu.Lock()
	m := f.models[session]
	f.mu.Unlock()
	if m != "" {
		return m
	}
	if f.flavor == "opencode" {
		if b, err := os.ReadFile(f.sessionFile(session) + ".model"); err == nil {
			return string(b)
		}
		return "fake/default"
	}
	if f.flagModel != "" {
		return f.flagModel
	}
	return "auto"
}

func (f *fake) setModel(session, m string) {
	f.mu.Lock()
	f.models[session] = m
	f.mu.Unlock()
	if f.flavor == "opencode" {
		_ = os.WriteFile(f.sessionFile(session)+".model", []byte(m), 0o600)
	}
}

// openCodeConfig is the inline config the agent was started with.
func openCodeConfig() (agents []string, defaultAgent string) {
	var c struct {
		Agent        map[string]struct{ Mode string } `json:"agent"`
		DefaultAgent string                           `json:"default_agent"`
	}
	_ = json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &c)
	for name, a := range c.Agent {
		if a.Mode == "primary" {
			agents = append(agents, name)
		}
	}
	return agents, c.DefaultAgent
}

// modes lists the session modes: build, plan and the config's primary agents.
func modes() []string {
	agents, _ := openCodeConfig()
	return append([]string{"build", "plan"}, agents...)
}

// mode returns a session's mode, kept with the session.
func (f *fake) mode(session string) string {
	if b, err := os.ReadFile(f.sessionFile(session) + ".mode"); err == nil {
		return string(b)
	}
	return "build"
}

func (f *fake) setMode(session, m string) {
	_ = os.WriteFile(f.sessionFile(session)+".mode", []byte(m), 0o600)
}

func (f *fake) configOptions(session string) []map[string]any {
	var opts []map[string]any
	for _, m := range modes() {
		opts = append(opts, map[string]any{"value": m, "name": m})
	}
	return []map[string]any{
		{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": f.model(session), "options": fakeModels},
		{"id": "mode", "name": "Session Mode", "category": "mode", "type": "select", "currentValue": f.mode(session),
			"options": []map[string]any{{"group": "modes", "name": "Modes", "options": opts}}},
	}
}

// sessionResult is what session/new, load and resume report about models.
func (f *fake) sessionResult(session string) map[string]any {
	r := map[string]any{}
	switch {
	case os.Getenv("FAKE_ACP_NO_MODELS") == "1":
	case f.flavor == "opencode":
		r["configOptions"] = f.configOptions(session)
	default:
		r["models"] = map[string]any{"currentModelId": f.model(session), "availableModels": []map[string]any{
			{"modelId": "auto", "name": "Auto", "description": "Picks a model for each request"},
			{"modelId": "gemini-pro", "name": "Gemini Pro"},
			{"modelId": "gemini-flash", "name": "Gemini Flash"},
		}}
	}
	return r
}

func (f *fake) history(session string) []string {
	b, _ := os.ReadFile(f.sessionFile(session) + ".history")
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func (f *fake) remember(session, text string) {
	fh, err := os.OpenFile(f.sessionFile(session)+".history", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer fh.Close()
	_, _ = fh.WriteString(strings.ReplaceAll(text, "\n", " ") + "\n")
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
		if os.Getenv("FAKE_ACP_NO_RESUME") == "1" {
			caps = map[string]any{"loadSession": false}
		}
		f.reply(m.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": caps, "agentInfo": map[string]any{"name": "fake-" + f.flavor}})
	case "session/new":
		id := fmt.Sprintf("ses_%d", time.Now().UnixNano())
		_ = os.WriteFile(f.sessionFile(id), []byte(p.Cwd), 0o600)
		if _, def := openCodeConfig(); def != "" && os.Getenv("FAKE_ACP_IGNORE_DEFAULT_AGENT") != "1" {
			f.setMode(id, def)
		}
		r := f.sessionResult(id)
		r["sessionId"] = id
		f.reply(m.ID, r)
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
		f.reply(m.ID, f.sessionResult(p.SessionID))
	case "session/set_config_option":
		if f.flavor == "gemini" || os.Getenv("FAKE_ACP_NO_MODELS") == "1" {
			f.fail(m.ID, -32601, "Method not found", nil)
			return
		}
		var v struct {
			Value string `json:"value"`
		}
		_ = json.Unmarshal(m.Params, &v)
		if p.ConfigID == "mode" {
			ok := false
			for _, md := range modes() {
				ok = ok || md == v.Value
			}
			if !ok {
				f.fail(m.ID, -32602, "Invalid params: unknown mode: "+v.Value, nil)
				return
			}
			if os.Getenv("FAKE_ACP_MODE_STUCK") != "1" {
				f.setMode(p.SessionID, v.Value)
			}
			f.reply(m.ID, map[string]any{"configOptions": f.configOptions(p.SessionID)})
			return
		}
		known := false
		for _, o := range fakeModels {
			known = known || o["value"] == v.Value
		}
		if p.ConfigID != "model" || !known {
			f.fail(m.ID, -32602, "Invalid params: model not found: "+v.Value, map[string]any{"modelId": v.Value})
			return
		}
		f.setModel(p.SessionID, v.Value)
		f.reply(m.ID, map[string]any{"configOptions": f.configOptions(p.SessionID)})
	case "session/set_model":
		if f.flavor == "opencode" || os.Getenv("FAKE_ACP_NO_SET_MODEL") == "1" || os.Getenv("FAKE_ACP_NO_MODELS") == "1" {
			f.fail(m.ID, -32601, "Method not found", nil)
			return
		}
		var v struct {
			ModelID string `json:"modelId"`
		}
		_ = json.Unmarshal(m.Params, &v)
		f.setModel(p.SessionID, v.ModelID)
		f.reply(m.ID, map[string]any{})
	case "session/prompt":
		text := p.Prompt[len(p.Prompt)-1].Text
		f.prompt(m.ID, p.SessionID, text)
		f.remember(p.SessionID, text)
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
		tool = tool[:strings.LastIndex(tool, "]")]
		input := map[string]any{}
		if name, raw, ok := strings.Cut(tool, " "); ok {
			tool = name
			_ = json.Unmarshal([]byte(raw), &input)
		}
		call := map[string]any{"toolCallId": "call_t", "name": tool, "title": tool, "kind": "other", "status": "pending", "locations": []any{}, "rawInput": input}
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
	case strings.Contains(text, "[mode]"):
		f.text(session, "mode: "+f.mode(session))
		done("end_turn")
	case strings.Contains(text, "[model]"):
		f.text(session, "model: "+f.model(session))
		done("end_turn")
	case strings.Contains(text, "[recall]"):
		f.text(session, "history: "+strings.Join(f.history(session), "|"))
		done("end_turn")
	case strings.Contains(text, "[fallback]"):
		f.setModel(session, "fake/small")
		f.update(session, map[string]any{"sessionUpdate": "config_option_update", "configOptions": f.configOptions(session)})
		f.text(session, "fell back")
		done("end_turn")
	default:
		f.text(session, "echo: "+text)
		done("end_turn")
	}
}
