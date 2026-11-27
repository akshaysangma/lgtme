//go:build spike

// M1.5 agent spikes. They run the real `claude` and `opencode` CLIs with the
// user's own logins, so they're excluded from normal builds and CI:
//
//	go test -tags spike -count=1 -v ./internal/spikes/agents/
package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/claude"
)

type logEntry struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

type fixture struct {
	bridge, home, wt, log, dir string
}

func setup(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	f := fixture{dir: dir, home: filepath.Join(dir, "home"), wt: filepath.Join(dir, "pr"), log: filepath.Join(dir, "bridge.jsonl"), bridge: filepath.Join(dir, "testbridge")}
	build := exec.Command("go", "build", "-tags", "spike", "-o", f.bridge, "./testbridge")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build bridge: %v\n%s", err, out)
	}
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=spike", "GIT_AUTHOR_EMAIL=spike@example.com", "GIT_COMMITTER_NAME=spike", "GIT_COMMITTER_EMAIL=spike@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for _, d := range []string{f.home, f.wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		git(d, "init", "-q")
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(f.wt, "greet.go"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package greet\n\nfunc Hello() string { return \"hello\" }\n")
	git(f.wt, "add", ".")
	git(f.wt, "commit", "-qm", "base")
	write("package greet\n\nfunc Hello() string { return \"hello\" }\n\nfunc Secret() string { return \"MARMALADE\" }\n")
	git(f.wt, "commit", "-qam", "pr change")
	return f
}

func (f fixture) entries(t *testing.T) []logEntry {
	b, err := os.ReadFile(f.log)
	if err != nil {
		return nil
	}
	var out []logEntry
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var e logEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

func (f fixture) bridgeEnv(decision string) map[string]string {
	return map[string]string{"LGTME_SPIKE_LOG": f.log, "LGTME_SPIKE_DECISION": decision, "LGTME_SPIKE_WORKTREE": f.wt}
}

// ---------------------------------------------------------------- Claude Code

type claudeRun struct {
	result   claude.Event
	tools    []string
	denials  []string
	controls []string
}

func runClaude(t *testing.T, f fixture, decision string, allowed []string, prompt string) claudeRun {
	t.Helper()
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{"additionalDirectories": []string{f.wt}}})
	mcpCfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"lgtme": map[string]any{"command": f.bridge, "env": f.bridgeEnv(decision)}}})
	s, err := claude.Start(claude.Options{
		Dir:               f.home,
		SessionID:         claude.NewSessionID(),
		Model:             "haiku",
		PermissionPrompts: "host",
		AllowedTools:      allowed,
		ExtraArgs:         []string{"--settings", string(settings), "--mcp-config", string(mcpCfg), "--permission-prompt-tool", "mcp__lgtme__approve"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var r claudeRun
	res, err := s.Turn(ctx, prompt, func(ev claude.Event) {
		for _, tu := range ev.ToolUses() {
			r.tools = append(r.tools, tu.Name+" "+string(tu.Input))
		}
		if ev.Type == "system" && ev.Subtype == "permission_denied" {
			r.denials = append(r.denials, string(ev.Raw))
		}
	})
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	r.result = res
	t.Logf("result: %q (error=%v, $%.4f)", res.Result, res.IsError, res.TotalCostUSD)
	for _, x := range r.tools {
		t.Logf("tool call: %s", x)
	}
	for _, d := range r.denials {
		t.Logf("permission_denied: %s", d)
	}
	for _, e := range f.entries(t) {
		t.Logf("bridge saw %s %v", e.Tool, e.Args)
	}
	return r
}

func TestClaudePermissionToolAllow(t *testing.T) {
	f := setup(t)
	target := filepath.Join(f.dir, "made-by-agent")
	runClaude(t, f, "allow", nil, fmt.Sprintf("Use the Bash tool to run exactly this command: touch %s\nThen reply with just DONE.", target))
	if _, err := os.Stat(target); err != nil {
		t.Errorf("command did not run after approval: %v", err)
	}
	if !hasTool(f.entries(t), "approve") {
		t.Errorf("approve tool was never consulted")
	}
}

func TestClaudePermissionToolDeny(t *testing.T) {
	f := setup(t)
	target := filepath.Join(f.dir, "made-by-agent")
	runClaude(t, f, "deny", nil, fmt.Sprintf("Use the Bash tool to run exactly this command: touch %s\nThen reply with just DONE or DENIED.", target))
	if _, err := os.Stat(target); err == nil {
		t.Errorf("command ran even though it was denied")
	}
	if !hasTool(f.entries(t), "approve") {
		t.Errorf("approve tool was never consulted")
	}
}

func TestClaudeProposeComment(t *testing.T) {
	f := setup(t)
	r := runClaude(t, f, "allow", []string{"mcp__lgtme__propose_comment"}, `Call the mcp__lgtme__propose_comment tool once with: path "greet.go", side "RIGHT", start_line 5, end_line 5, quoted_line "func Secret() string { return \"MARMALADE\" }", severity "minor", body "Secret() is unused.", evidence "No callers found.". Then reply with only the proposal ID the tool returned.`)
	var got *logEntry
	for _, e := range f.entries(t) {
		if e.Tool == "propose_comment" {
			e := e
			got = &e
		}
	}
	if got == nil {
		t.Fatal("propose_comment never reached the bridge")
	}
	if got.Args["path"] != "greet.go" || fmt.Sprint(got.Args["end_line"]) != "5" {
		t.Errorf("unexpected args: %v", got.Args)
	}
	if !strings.Contains(r.result.Result, "P-1") {
		t.Errorf("tool result didn't make it back to Claude: %q", r.result.Result)
	}
	if hasTool(f.entries(t), "approve") {
		t.Logf("note: propose_comment needed approval despite --allowedTools")
	}
}

func TestClaudeReadsPRFromForeignCwd(t *testing.T) {
	f := setup(t)
	r := runClaude(t, f, "allow", []string{"mcp__lgtme__pr_diff", "Read", "Grep", "Glob"},
		fmt.Sprintf("The pull request under review is the git repository at %s (not your working directory). Find the word that the PR's last commit added in greet.go, using Read or Grep on that folder or the mcp__lgtme__pr_diff tool. Reply with only that word.", f.wt))
	if !strings.Contains(r.result.Result, "MARMALADE") {
		t.Errorf("could not read the PR from a foreign cwd: %q", r.result.Result)
	}
}

func hasTool(es []logEntry, name string) bool {
	for _, e := range es {
		if e.Tool == name {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- OpenCode (ACP)

type acpClient struct {
	t       *testing.T
	cmd     *exec.Cmd
	in      *json.Encoder
	mu      sync.Mutex
	nextID  int
	pending map[int]chan json.RawMessage
	errs    map[int]json.RawMessage
	perm    func(params json.RawMessage) any
	updates []string
	text    strings.Builder
}

func startACP(t *testing.T, perm func(json.RawMessage) any, extraEnv ...string) *acpClient {
	cmd := exec.Command("opencode", "acp")
	cmd.Env = append(claude.AgentEnv(os.Environ()), extraEnv...)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &acpClient{t: t, cmd: cmd, in: json.NewEncoder(stdin), pending: map[int]chan json.RawMessage{}, errs: map[int]json.RawMessage{}, perm: perm}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var m struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			switch {
			case m.Method != "" && m.ID != nil: // request from the agent
				var result any = map[string]any{}
				if m.Method == "session/request_permission" {
					result = c.perm(m.Params)
				}
				c.mu.Lock()
				c.in.Encode(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
				c.mu.Unlock()
			case m.Method == "session/update":
				var p struct {
					Update map[string]any `json:"update"`
				}
				json.Unmarshal(m.Params, &p)
				kind, _ := p.Update["sessionUpdate"].(string)
				c.mu.Lock()
				switch kind {
				case "agent_message_chunk":
					if content, ok := p.Update["content"].(map[string]any); ok {
						s, _ := content["text"].(string)
						c.text.WriteString(s)
					}
				case "tool_call", "tool_call_update":
					c.updates = append(c.updates, fmt.Sprintf("%s %v %v", kind, p.Update["title"], p.Update["status"]))
				}
				c.mu.Unlock()
			case m.ID != nil:
				c.mu.Lock()
				ch := c.pending[*m.ID]
				if len(m.Error) > 0 {
					c.errs[*m.ID] = m.Error
				}
				c.mu.Unlock()
				if ch != nil {
					ch <- m.Result
				}
			}
		}
	}()
	return c
}

func (c *acpClient) call(method string, params any, timeout time.Duration) json.RawMessage {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan json.RawMessage, 1)
	c.pending[id] = ch
	c.in.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	c.mu.Unlock()
	select {
	case r := <-ch:
		c.mu.Lock()
		e := c.errs[id]
		c.mu.Unlock()
		if len(e) > 0 {
			c.t.Fatalf("%s: %s", method, e)
		}
		return r
	case <-time.After(timeout):
		c.t.Fatalf("%s timed out", method)
		return nil
	}
}

// LGTMe's permission rules, injected without touching the user's config files.
const lgtmePermissions = `{"permissions":[{"action":"shell","resource":"*","effect":"ask"},{"action":"edit","resource":"*","effect":"ask"},{"action":"external_directory","resource":"*","effect":"ask"}]}`

func TestOpenCodeACPPermissionsInjected(t *testing.T) {
	runOpenCode(t, "OPENCODE_CONFIG_CONTENT="+lgtmePermissions)
}

func TestOpenCodeACPMCPPermissionAndPRRead(t *testing.T) { runOpenCode(t) }

func runOpenCode(t *testing.T, extraEnv ...string) {
	if _, err := exec.LookPath("opencode"); err != nil {
		t.Skip("opencode not installed")
	}
	f := setup(t)
	target := filepath.Join(f.dir, "made-by-opencode")
	var permRequests []string
	c := startACP(t, func(params json.RawMessage) any {
		permRequests = append(permRequests, string(params))
		var p struct {
			Options []struct {
				OptionID string `json:"optionId"`
				Kind     string `json:"kind"`
			} `json:"options"`
		}
		json.Unmarshal(params, &p)
		for _, o := range p.Options {
			if o.Kind == "allow_once" {
				return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID}}
			}
		}
		return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
	}, extraEnv...)
	defer c.cmd.Process.Kill()

	c.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false}}, time.Minute)
	var env []map[string]string
	for k, v := range f.bridgeEnv("allow") {
		env = append(env, map[string]string{"name": k, "value": v})
	}
	raw := c.call("session/new", map[string]any{
		"cwd":                   f.home,
		"additionalDirectories": []string{f.wt},
		"mcpServers":            []any{map[string]any{"name": "lgtme", "command": f.bridge, "args": []string{}, "env": env}},
	}, 2*time.Minute)
	var sess struct {
		SessionID string `json:"sessionId"`
	}
	json.Unmarshal(raw, &sess)
	t.Logf("session %s", sess.SessionID)

	prompt := fmt.Sprintf(`Do these three things in order:
1. Call the lgtme propose_comment tool once with path "greet.go", side "RIGHT", start_line 5, end_line 5, quoted_line "func Secret() string { return \"MARMALADE\" }", severity "minor", body "Secret() is unused.", evidence "No callers found.".
2. Run this shell command: touch %s
3. Read greet.go in the git repository at %s and find the word returned by Secret().
Finally reply with: the proposal ID, then the word.`, target, f.wt)
	res := c.call("session/prompt", map[string]any{"sessionId": sess.SessionID, "prompt": []any{map[string]any{"type": "text", "text": prompt}}}, 4*time.Minute)
	t.Logf("prompt result: %s", res)
	c.mu.Lock()
	reply := c.text.String()
	updates := append([]string(nil), c.updates...)
	c.mu.Unlock()
	t.Logf("reply: %q", reply)
	for _, u := range updates {
		t.Logf("update: %s", u)
	}
	t.Logf("permission requests received: %d", len(permRequests))
	for _, p := range permRequests {
		t.Logf("permission request: %.300s", p)
	}
	for _, e := range f.entries(t) {
		t.Logf("bridge saw %s %v", e.Tool, e.Args)
	}
	if !hasTool(f.entries(t), "propose_comment") {
		t.Errorf("propose_comment never reached the bridge")
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("shell command did not run: %v (permission requests: %d)", err, len(permRequests))
	}
	if !strings.Contains(reply, "MARMALADE") {
		t.Errorf("did not read the PR from the attached folder")
	}
	if !strings.Contains(reply, "P-1") {
		t.Errorf("tool result did not reach the agent")
	}
}
