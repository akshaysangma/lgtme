// Package codextest is a fake `codex app-server` for tests. A test binary
// becomes the server when it is started with FAKE_CODEX_APP_SERVER set: call
// Run first thing in TestMain and return if it reports true.
//
// It speaks the app-server protocol (JSON-RPC without "jsonrpc", one message
// per line) and plays a scenario picked by a marker in the turn's text:
//
//	[stream]          two agent messages (deltas, then one without), a retry
//	                  error, and a sub-agent thread's text that must stay hidden
//	[approve]         ask to run `go test ./...` (in the server's folder, or in
//	[approve:DIR]     DIR) and report "decision: <answer>"
//	[network]         ask for network access to example.com
//	[edit:FILES]      propose a change to each of FILES (comma-separated) and
//	                  ask to apply them
//	[permissions:DIR] ask for network, read DIR, write /etc and a special
//	                  entry; report the grant
//	[mcp]             LGTMe tool calls: propose_comment (ok), pr_file (failed)
//	[hang]            stream, then wait for turn/interrupt
//	[stuck]           stream, then ignore everything
//	[crash]           stream, then exit 101 with a panic on stderr
//	[unauthorized]    fail the turn with HTTP 401
//	[limit]           fail the turn with usageLimitExceeded
//	[model]           answer "model: <the thread's model>"
//	[recall]          answer "history: <the thread's earlier prompts, joined by |>"
//	[reroute]         reroute the turn to gpt-safe (model/rerouted)
//	anything else     answer "echo: <text>"
//
// Models: model/list pages through gpt-default (the default), gpt-mini and
// gpt-big. A thread starts on thread/start's model (else gpt-default) and
// keeps it across resumes; turn/start's model switches it for this and later
// turns. A model with "bogus" in its name fails the turn with modelNotFound.
//
// Settings:
//
//	FAKE_CODEX_LOG        file that receives every line the client sends
//	FAKE_CODEX_ARGS       file that receives the command-line arguments
//	FAKE_CODEX_LOGGED_OUT account/read reports no login
//	FAKE_CODEX_APPROVAL   the user's approval_policy (default on-request), used
//	                      when thread/start names none
//	FAKE_CODEX_SANDBOX    the user's sandbox_mode (default read-only), likewise
//
// Unknown thread "missing" can't be resumed.
package codextest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// Run turns the process into the fake server if FAKE_CODEX_APP_SERVER is
// set. It returns false otherwise; when it is the server, it exits instead of
// returning.
func Run() bool {
	if os.Getenv("FAKE_CODEX_APP_SERVER") == "" {
		return false
	}
	serve()
	os.Exit(0)
	return true
}

func serve() {
	f := &fakeCodex{replies: map[string]chan json.RawMessage{}, out: bufio.NewWriter(os.Stdout)}
	if p := os.Getenv("FAKE_CODEX_ARGS"); p != "" {
		_ = os.WriteFile(p, []byte(strings.Join(os.Args[1:], "\n")), 0o600) // #nosec G304 G703 -- a test's temp file
	}
	if p := os.Getenv("FAKE_CODEX_LOG"); p != "" {
		f.log, _ = os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 G703 -- a test's temp file
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if f.log != nil {
			_, _ = f.log.Write(append(append([]byte(nil), line...), '\n'))
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if m.Method == "" {
			f.mu.Lock()
			ch := f.replies[string(m.ID)]
			f.mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		if len(m.ID) == 0 || string(m.ID) == "null" {
			continue // a notification (e.g. initialized): nothing to answer
		}
		f.request(m.ID, m.Method, m.Params)
	}
}

type fakeCodex struct {
	mu      sync.Mutex
	out     *bufio.Writer
	log     *os.File
	replies map[string]chan json.RawMessage
	seq     int
	thread  string
	history []string
	// interrupt receives turn/interrupt requests for the running turn.
	interrupt chan struct{}
}

func (f *fakeCodex) send(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = f.out.Write(append(b, '\n'))
	_ = f.out.Flush()
}

func (f *fakeCodex) reply(id json.RawMessage, result any) {
	f.send(map[string]any{"id": id, "result": result})
}

func (f *fakeCodex) notify(method string, params map[string]any) {
	f.send(map[string]any{"method": method, "params": params})
}

// ask sends a server request and waits for the client's answer.
func (f *fakeCodex) ask(method string, params map[string]any) json.RawMessage {
	f.mu.Lock()
	f.seq++
	id := fmt.Sprintf("%d", 1000+f.seq)
	ch := make(chan json.RawMessage, 1)
	f.replies[id] = ch
	f.mu.Unlock()
	f.send(map[string]any{"id": 1000 + f.seq, "method": method, "params": params})
	return <-ch
}

func (f *fakeCodex) request(id json.RawMessage, method string, raw json.RawMessage) {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	str := func(k string) string { s, _ := p[k].(string); return s }
	switch method {
	case "initialize":
		f.reply(id, map[string]any{"userAgent": "lgtme/0.172.0 (fake)", "codexHome": "/tmp", "platformFamily": "unix", "platformOs": "linux"})
	case "account/read":
		if os.Getenv("FAKE_CODEX_LOGGED_OUT") != "" {
			f.reply(id, map[string]any{"account": nil, "requiresOpenaiAuth": true})
			return
		}
		f.reply(id, map[string]any{"account": map[string]any{"type": "chatgpt", "email": "me@example.com"}, "requiresOpenaiAuth": true})
	case "thread/start", "thread/resume":
		thread := "thr-new"
		if method == "thread/resume" {
			thread = str("threadId")
			if thread == "missing" {
				f.send(map[string]any{"id": id, "error": map[string]any{"code": -32600, "message": "no rollout found for thread id missing"}})
				return
			}
		}
		f.thread = thread
		if m := str("model"); m != "" {
			setThreadModel(thread, m)
		}
		approval := p["approvalPolicy"]
		if approval == nil {
			approval = os.Getenv("FAKE_CODEX_APPROVAL")
		}
		if approval == "" {
			approval = "on-request"
		}
		mode := str("sandbox")
		if mode == "" {
			mode = os.Getenv("FAKE_CODEX_SANDBOX")
		}
		sandbox := map[string]string{"read-only": "readOnly", "workspace-write": "workspaceWrite", "danger-full-access": "dangerFullAccess"}[mode]
		if sandbox == "" {
			sandbox = "readOnly"
		}
		f.reply(id, map[string]any{"thread": map[string]any{"id": thread}, "approvalPolicy": approval, "sandbox": map[string]any{"type": sandbox}, "instructionSources": []string{}, "model": threadModel(thread)})
	case "model/list":
		all := []map[string]any{
			{"id": "gpt-default", "model": "gpt-default", "displayName": "GPT Default", "description": "Balanced", "hidden": false, "isDefault": true},
			{"id": "gpt-mini", "model": "gpt-mini", "displayName": "GPT Mini", "description": "Fast", "hidden": false, "isDefault": false},
			{"id": "gpt-big", "model": "gpt-big", "displayName": "GPT Big", "description": "", "hidden": false, "isDefault": false},
		}
		if str("cursor") == "p2" {
			f.reply(id, map[string]any{"data": all[2:], "nextCursor": nil})
			return
		}
		f.reply(id, map[string]any{"data": all[:2], "nextCursor": "p2"})
	case "turn/start":
		f.mu.Lock()
		f.seq++
		turn := fmt.Sprintf("turn-%d", f.seq)
		f.mu.Unlock()
		f.interrupt = make(chan struct{}, 1)
		f.reply(id, map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress", "items": []any{}}})
		input, _ := p["input"].([]any)
		first, _ := input[0].(map[string]any)
		text, _ := first["text"].(string)
		model := str("model")
		if model != "" && !strings.Contains(model, "bogus") {
			setThreadModel(f.thread, model) // kept for later turns
		}
		f.mu.Lock()
		history := strings.Join(f.history, "|")
		f.history = append(f.history, text)
		f.mu.Unlock()
		if strings.Contains(model, "bogus") {
			go func() {
				f.notify("turn/started", map[string]any{"threadId": f.thread, "turn": map[string]any{"id": turn, "status": "inProgress"}})
				f.done(turn, "failed", map[string]any{"message": "The model `" + model + "` does not exist or you do not have access to it.", "codexErrorInfo": "modelNotFound"})
			}()
			return
		}
		go f.scenario(turn, text, history, f.interrupt)
	case "turn/interrupt":
		f.reply(id, map[string]any{})
		select {
		case f.interrupt <- struct{}{}:
		default:
		}
	default:
		f.send(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "unknown method " + method}})
	}
}

func (f *fakeCodex) item(event, turn string, item map[string]any) {
	f.notify(event, map[string]any{"threadId": f.thread, "turnId": turn, "item": item})
}

func (f *fakeCodex) delta(turn, item, text string) {
	f.notify("item/agentMessage/delta", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": item, "delta": text})
}

func (f *fakeCodex) done(turn, status string, turnErr any) {
	f.notify("turn/completed", map[string]any{"threadId": f.thread, "turn": map[string]any{"id": turn, "status": status, "error": turnErr, "items": []any{}}})
}

// marker returns the first [verb] or [verb:arg] in text.
func marker(text string) (verb, arg string) {
	for rest := text; ; {
		i := strings.IndexByte(rest, '[')
		if i < 0 {
			return "", ""
		}
		rest = rest[i+1:]
		j := strings.IndexByte(rest, ']')
		if j < 0 {
			return "", ""
		}
		verb, arg, _ = strings.Cut(rest[:j], ":")
		switch verb {
		case "stream", "approve", "network", "edit", "permissions", "mcp", "hang", "stuck", "crash", "unauthorized", "limit", "model", "recall", "reroute":
			return verb, arg
		}
	}
}

// Threads' models, kept in a file next to FAKE_CODEX_LOG so they survive a
// restart (as Codex keeps them in the thread's rollout); in memory otherwise.
var threadModels sync.Map

func modelFile(thread string) string {
	if p := os.Getenv("FAKE_CODEX_LOG"); p != "" {
		return p + ".model-" + thread
	}
	return ""
}

func setThreadModel(thread, model string) {
	threadModels.Store(thread, model)
	if p := modelFile(thread); p != "" {
		_ = os.WriteFile(p, []byte(model), 0o600) // #nosec G306 G703 -- a test's temp file
	}
}

func threadModel(thread string) string {
	if m, ok := threadModels.Load(thread); ok {
		return m.(string)
	}
	if p := modelFile(thread); p != "" {
		if b, err := os.ReadFile(p); err == nil { // #nosec G304 G703 -- a test's temp file
			return string(b)
		}
	}
	return "gpt-default"
}

func (f *fakeCodex) scenario(turn, prompt, history string, interrupt chan struct{}) {
	verb, arg := marker(prompt)
	f.notify("turn/started", map[string]any{"threadId": f.thread, "turn": map[string]any{"id": turn, "status": "inProgress"}})
	switch verb {
	case "stream":
		// Another thread's (a sub-agent's) text must not leak in.
		f.notify("item/agentMessage/delta", map[string]any{"threadId": "thr-sub", "turnId": "t-sub", "itemId": "x", "delta": "HIDDEN"})
		f.item("item/started", turn, map[string]any{"type": "agentMessage", "id": "m1", "text": ""})
		f.delta(turn, "m1", "Hel")
		f.delta(turn, "m1", "lo")
		f.item("item/completed", turn, map[string]any{"type": "agentMessage", "id": "m1", "text": "Hello"})
		f.notify("error", map[string]any{"threadId": f.thread, "turnId": turn, "willRetry": true, "error": map[string]any{"message": "Reconnecting... 1/5"}})
		// A second message without deltas (only its final text).
		f.item("item/completed", turn, map[string]any{"type": "agentMessage", "id": "m2", "text": "World"})
		f.done(turn, "completed", nil)
	case "approve":
		cmd := "/bin/bash -lc 'go test ./...'"
		cwd := arg
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		f.item("item/started", turn, map[string]any{"type": "commandExecution", "id": "c1", "command": "go test ./...", "cwd": cwd, "status": "inProgress", "commandActions": []any{}})
		res := f.ask("item/commandExecution/requestApproval", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "c1", "startedAtMs": 1, "command": cmd, "cwd": cwd, "reason": "run the tests"})
		var d struct{ Decision string }
		_ = json.Unmarshal(res, &d)
		status := "completed"
		if d.Decision != "accept" {
			status = "declined"
		}
		f.item("item/completed", turn, map[string]any{"type": "commandExecution", "id": "c1", "command": "go test ./...", "cwd": cwd, "status": status, "commandActions": []any{}})
		f.delta(turn, "m1", "decision: "+d.Decision)
		f.done(turn, "completed", nil)
	case "network":
		res := f.ask("item/commandExecution/requestApproval", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "c1", "startedAtMs": 1, "networkApprovalContext": map[string]any{"host": "example.com", "protocol": "https"}})
		var d struct{ Decision string }
		_ = json.Unmarshal(res, &d)
		f.delta(turn, "m1", "decision: "+d.Decision)
		f.done(turn, "completed", nil)
	case "edit":
		var changes []any
		for _, path := range strings.Split(arg, ",") {
			changes = append(changes, map[string]any{"path": path, "kind": map[string]any{"type": "update", "move_path": nil}, "diff": "@@ -1 +1 @@\n-a\n+b\n"})
		}
		f.item("item/started", turn, map[string]any{"type": "fileChange", "id": "f1", "status": "inProgress", "changes": changes})
		res := f.ask("item/fileChange/requestApproval", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "f1", "startedAtMs": 1})
		var d struct{ Decision string }
		_ = json.Unmarshal(res, &d)
		f.item("item/completed", turn, map[string]any{"type": "fileChange", "id": "f1", "status": "completed", "changes": []any{}})
		f.delta(turn, "m1", "decision: "+d.Decision)
		f.done(turn, "completed", nil)
	case "permissions":
		res := f.ask("item/permissions/requestApproval", map[string]any{"threadId": f.thread, "turnId": turn, "itemId": "p1", "startedAtMs": 1, "cwd": "/", "permissions": map[string]any{
			"network": map[string]any{"enabled": true},
			"fileSystem": map[string]any{"read": []string{arg}, "write": []string{"/etc"}, "entries": []any{
				map[string]any{"access": "read", "path": map[string]any{"type": "special", "value": ":minimal"}},
			}},
		}})
		f.delta(turn, "m1", string(res))
		f.done(turn, "completed", nil)
	case "mcp":
		args := map[string]any{"path": "a.go", "end_line": 3, "body": "x"}
		f.item("item/started", turn, map[string]any{"type": "mcpToolCall", "id": "t1", "server": "lgtme", "tool": "propose_comment", "status": "inProgress", "arguments": args})
		f.item("item/completed", turn, map[string]any{"type": "mcpToolCall", "id": "t1", "server": "lgtme", "tool": "propose_comment", "status": "completed", "arguments": args, "result": map[string]any{"content": []any{}}, "error": nil})
		f.item("item/started", turn, map[string]any{"type": "mcpToolCall", "id": "t2", "server": "lgtme", "tool": "pr_file", "status": "inProgress", "arguments": map[string]any{"path": "b.go"}})
		f.item("item/completed", turn, map[string]any{"type": "mcpToolCall", "id": "t2", "server": "lgtme", "tool": "pr_file", "status": "failed", "arguments": map[string]any{"path": "b.go"}, "error": map[string]any{"message": "no such file"}})
		f.delta(turn, "m1", "done")
		f.done(turn, "completed", nil)
	case "hang":
		f.delta(turn, "m1", "thinking")
		<-interrupt
		f.done(turn, "interrupted", nil)
	case "stuck": // ignores interrupts
		f.delta(turn, "m1", "thinking")
		select {}
	case "crash":
		f.delta(turn, "m1", "partial")
		time.Sleep(50 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "thread 'main' panicked: boom")
		os.Exit(101)
	case "unauthorized":
		f.done(turn, "failed", map[string]any{"message": "unexpected status 401 Unauthorized", "codexErrorInfo": map[string]any{"httpConnectionFailed": map[string]any{"httpStatusCode": 401}}})
	case "limit":
		f.done(turn, "failed", map[string]any{"message": "You've hit your usage limit", "codexErrorInfo": "usageLimitExceeded"})
	case "model":
		f.delta(turn, "m1", "model: "+threadModel(f.thread))
		f.done(turn, "completed", nil)
	case "recall":
		f.delta(turn, "m1", "history: "+history)
		f.done(turn, "completed", nil)
	case "reroute":
		from := threadModel(f.thread)
		setThreadModel(f.thread, "gpt-safe")
		f.notify("model/rerouted", map[string]any{"threadId": f.thread, "turnId": turn, "fromModel": from, "toModel": "gpt-safe", "reason": "highRiskCyberActivity"})
		f.delta(turn, "m1", "rerouted")
		f.done(turn, "completed", nil)
	default:
		f.delta(turn, "m1", "echo: "+prompt)
		f.done(turn, "completed", nil)
	}
}
