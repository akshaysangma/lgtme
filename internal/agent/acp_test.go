package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/acp"
	"github.com/akshaysangma/lgtme/internal/acp/acptest"
	"github.com/akshaysangma/lgtme/internal/codexapp/codextest"
	"github.com/akshaysangma/lgtme/internal/policy"
)

func TestMain(m *testing.M) {
	if acptest.Run() || codextest.Run() {
		return
	}
	os.Exit(m.Run())
}

// fakeFlavor sets up the fake ACP agent (this test binary) as OpenCode or
// Gemini CLI and returns its harness and state folder.
func fakeFlavor(t *testing.T, flavor string) (Harness, string) {
	t.Helper()
	state := t.TempDir()
	t.Setenv("FAKE_ACP_AGENT", "1")
	t.Setenv("FAKE_ACP_FLAVOR", flavor)
	t.Setenv("FAKE_ACP_STATE", state)
	if flavor == "gemini" {
		return &Gemini{Binary: os.Args[0], SettingsDir: t.TempDir()}, state
	}
	return &OpenCode{Binary: os.Args[0]}, state
}

type approval struct {
	tool  string
	input map[string]any
}

func acpSpec(t *testing.T, approve func(context.Context, string, map[string]any) (bool, string)) Spec {
	return Spec{Key: "o/r#1", Cwd: t.TempDir(), Worktree: t.TempDir(), Bridge: []string{"/usr/bin/lgtme", "mcp-bridge", "--session", "o/r#1"},
		Instructions: "Use mcp__lgtme__pr_diff to read the PR.", Approve: approve}
}

// received reads what the fake agent received.
func received(t *testing.T, state string) []map[string]any {
	t.Helper()
	f, err := os.Open(filepath.Join(state, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func method(msgs []map[string]any, name string) []map[string]any {
	var out []map[string]any
	for _, m := range msgs {
		if m["method"] == name {
			p, _ := m["params"].(map[string]any)
			out = append(out, p)
		}
	}
	return out
}

func ask(t *testing.T, s Session, prompt string) (Result, []Event, error) {
	t.Helper()
	var evs []Event
	var mu sync.Mutex
	res, err := s.Ask(context.Background(), prompt, func(e Event) {
		mu.Lock()
		evs = append(evs, e)
		mu.Unlock()
	})
	return res, evs, err
}

func forEachFlavor(t *testing.T, f func(t *testing.T, flavor string)) {
	for _, flavor := range []string{"opencode", "gemini"} {
		t.Run(flavor, func(t *testing.T) { f(t, flavor) })
	}
}

func TestACPStreamsTextAndTools(t *testing.T) {
	forEachFlavor(t, func(t *testing.T, flavor string) {
		h, state := fakeFlavor(t, flavor)
		t.Setenv("GH_TOKEN", "secret")
		spec := acpSpec(t, nil)
		s, err := h.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if mr, ok := s.(ModeReporter); !ok || mr.PermissionMode() != "default" {
			t.Fatalf("mode = %v", s)
		}
		res, evs, err := ask(t, s, "[tool]")
		if err != nil || res.IsError || res.Text != "Looking. \n\nDone." || res.CostUSD != 0.01 {
			t.Fatalf("result = %+v, %v", res, err)
		}
		var got []string
		for _, e := range evs {
			switch e.Kind {
			case ToolStart:
				got = append(got, "start "+e.ToolID+" "+e.ToolName+" "+e.Summary)
			case ToolEnd:
				got = append(got, "end "+e.ToolID+map[bool]string{true: " failed"}[e.Failed])
			}
		}
		first := "start call_1 mcp__lgtme__pr_diff PR diff of a.go"
		if flavor == "gemini" {
			first = "start call_1 pr_diff (lgtme MCP Server) "
		}
		want := []string{first, "end call_1", "start call_2 Bash go vet", "end call_2 failed"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("tool events:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// The second question doesn't resend the instructions.
		if res, _, err := ask(t, s, "again"); err != nil || res.Text != "echo: again" {
			t.Fatalf("second = %+v, %v", res, err)
		}

		msgs := received(t, state)
		start := msgs[0]
		if start["ghToken"] != "" {
			t.Fatal("GH_TOKEN reached the agent")
		}
		news := method(msgs, "session/new")
		if len(news) != 1 || news[0]["cwd"] != spec.Cwd {
			t.Fatalf("session/new = %v", news)
		}
		srv := news[0]["mcpServers"].([]any)[0].(map[string]any)
		if srv["name"] != "lgtme" || srv["command"] != "/usr/bin/lgtme" || len(srv["args"].([]any)) != 3 {
			t.Fatalf("mcp server = %v", srv)
		}
		args := strings.Join(toStrings(start["args"]), " ")
		prompts := method(msgs, "session/prompt")
		firstBlocks := prompts[0]["prompt"].([]any)
		instr := firstBlocks[0].(map[string]any)
		if len(firstBlocks) != 2 || len(prompts[1]["prompt"].([]any)) != 1 {
			t.Fatalf("prompts = %v", prompts)
		}
		switch flavor {
		case "opencode":
			if args != "acp" || news[0]["additionalDirectories"].([]any)[0] != spec.Worktree {
				t.Fatalf("args %q, session/new %v", args, news[0])
			}
			if instr["text"] != "Use lgtme_pr_diff to read the PR." {
				t.Fatalf("instructions = %v", instr)
			}
			cfg := start["config"].(string)
			for _, rule := range []string{`{"action":"*","effect":"ask","resource":"*"}`, `{"action":"execute","effect":"deny","resource":"*"}`, `{"action":"lgtme_pr_diff","effect":"allow","resource":"*"}`} {
				if !strings.Contains(cfg, rule) {
					t.Fatalf("OPENCODE_CONFIG_CONTENT %s lacks %s", cfg, rule)
				}
			}
		case "gemini":
			if args != "--acp --include-directories "+spec.Worktree+" --allowed-mcp-server-names lgtme --approval-mode default --skip-trust" {
				t.Fatalf("args = %q", args)
			}
			if _, ok := news[0]["additionalDirectories"]; ok {
				t.Fatal("Gemini doesn't advertise additionalDirectories")
			}
			if instr["text"] != "Use pr_diff to read the PR." {
				t.Fatalf("instructions = %v", instr)
			}
		}
	})
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestACPPermissionGoesThroughApprove(t *testing.T) {
	forEachFlavor(t, func(t *testing.T, flavor string) {
		h, _ := fakeFlavor(t, flavor)
		var mu sync.Mutex
		var calls []approval
		allow := true
		spec := acpSpec(t, func(ctx context.Context, tool string, input map[string]any) (bool, string) {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, approval{tool, input})
			return allow, "The user denied this."
		})
		t.Setenv("FAKE_ACP_SHELL_CWD", spec.Worktree)
		s, err := h.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		res, _, err := ask(t, s, "[perm:go test ./...]")
		if err != nil || res.IsError || !strings.Contains(res.Text, "ALLOWED") {
			t.Fatalf("allowed: %+v, %v", res, err)
		}
		want := "go test ./..."
		if flavor == "opencode" {
			want = "cd " + spec.Worktree + " && go test ./..."
		}
		if len(calls) != 1 || calls[0].tool != "Bash" || calls[0].input["command"] != want {
			t.Fatalf("approve calls = %+v", calls)
		}

		mu.Lock()
		allow = false
		mu.Unlock()
		res, _, err = ask(t, s, "[perm:rm -rf /]")
		if err != nil || res.IsError || !strings.Contains(res.Text, "DENIED") {
			t.Fatalf("denied: %+v, %v", res, err)
		}
		// OpenCode ends the turn on a denial; LGTMe says why instead of
		// reporting it as stopped.
		if flavor == "opencode" && !strings.Contains(res.Text, "an action was denied") {
			t.Fatalf("no denial note: %q", res.Text)
		}
		if flavor == "gemini" {
			res, _, err := ask(t, s, "[mcpperm]")
			if err != nil || !strings.Contains(res.Text, "cancel") { // allow=false → reject option "cancel"
				t.Fatalf("mcp permission: %+v, %v", res, err)
			}
			if c := calls[len(calls)-1]; c.tool != "mcp__lgtme__propose_comment" {
				t.Fatalf("mcp call mapped to %q", c.tool)
			}
		}
	})
}

func TestACPCancel(t *testing.T) {
	forEachFlavor(t, func(t *testing.T, flavor string) {
		h, state := fakeFlavor(t, flavor)
		approving := make(chan struct{}, 1)
		spec := acpSpec(t, func(ctx context.Context, tool string, input map[string]any) (bool, string) {
			approving <- struct{}{}
			<-ctx.Done() // the user never answers
			return false, "cancelled"
		})
		s, err := h.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		ctx, cancel := context.WithCancel(context.Background())
		go func() { time.Sleep(100 * time.Millisecond); cancel() }()
		res, err := s.Ask(ctx, "[slow]", func(Event) {})
		if err != nil || res.ErrorKind != "cancelled" || !strings.HasPrefix(res.Text, ".") {
			t.Fatalf("slow: %+v, %v", res, err)
		}
		// A pending permission is answered "cancelled" when the turn stops.
		ctx, cancel = context.WithCancel(context.Background())
		go func() { <-approving; cancel() }()
		res, err = s.Ask(ctx, "[perm:go test]", func(Event) {})
		if err != nil || res.ErrorKind != "cancelled" || !strings.Contains(res.Text, "CANCELLED") {
			t.Fatalf("permission: %+v, %v", res, err)
		}
		if n := len(method(received(t, state), "session/cancel")); n != 2 {
			t.Fatalf("%d session/cancel notifications", n)
		}
	})
}

func TestACPAgentIgnoringCancelIsKilled(t *testing.T) {
	_, _ = fakeFlavor(t, "opencode")
	spec := acpSpec(t, nil)
	s, err := openACP(context.Background(), acpAgent{name: "Fake", binary: os.Args[0], env: os.Environ(), cancelGrace: 200 * time.Millisecond}, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := s.Ask(ctx, "[hang]", func(Event) {}); !errors.Is(err, ErrSessionDead) {
		t.Fatalf("err = %v", err)
	}
}

func TestACPCrashAndResume(t *testing.T) {
	forEachFlavor(t, func(t *testing.T, flavor string) {
		h, state := fakeFlavor(t, flavor)
		spec := acpSpec(t, nil)
		s, err := h.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		id := s.ID()
		res, _, err := ask(t, s, "[crash]")
		if !errors.Is(err, ErrSessionDead) || res.ErrorKind != "session_dead" {
			t.Fatalf("crash: %+v, %v", res, err)
		}
		if _, _, err := ask(t, s, "hello"); !errors.Is(err, ErrSessionDead) {
			t.Fatalf("after crash: %v", err)
		}
		s.Close()

		spec.ResumeID = id
		s, err = h.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		res, _, err = ask(t, s, "hello")
		if err != nil || s.ID() != id || res.Text != "echo: hello" {
			// For Gemini (session/load) the replayed history must not leak in.
			t.Fatalf("resumed: %+v, %v", res, err)
		}
		// The first answer after a resume has no cost baseline.
		if res.CostUSD != 0 {
			t.Fatalf("cost = %v", res.CostUSD)
		}
		want := "session/resume"
		if flavor == "gemini" {
			want = "session/load"
		}
		if len(method(received(t, state), want)) != 1 {
			t.Fatalf("no %s", want)
		}

		spec.ResumeID = "gone"
		if _, err := h.Open(context.Background(), spec); !errors.Is(err, ErrSessionLost) {
			t.Fatalf("unknown session: %v", err)
		}
	})
}

func TestACPErrors(t *testing.T) {
	forEachFlavor(t, func(t *testing.T, flavor string) {
		h, state := fakeFlavor(t, flavor)
		spec := acpSpec(t, nil)
		spec.Model = "provider/model-x"
		if flavor == "opencode" {
			spec.Model = "fake/large" // OpenCode takes only the models it listed
		}
		s, err := h.Open(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if res, _, err := ask(t, s, "[authfail]"); err != nil || res.ErrorKind != "auth" {
			t.Fatalf("auth: %+v, %v", res, err)
		}
		if res, _, err := ask(t, s, "[ratelimit]"); err != nil || res.ErrorKind != "rate_limit" {
			t.Fatalf("rate limit: %+v, %v", res, err)
		}
		msgs := received(t, state)
		if flavor == "opencode" {
			set := method(msgs, "session/set_config_option")
			if len(set) != 1 || set[0]["value"] != "fake/large" {
				t.Fatalf("model: %v", set)
			}
		} else if args := strings.Join(toStrings(msgs[0]["args"]), " "); !strings.HasSuffix(args, "--model provider/model-x") {
			t.Fatalf("args = %q", args)
		}
	})
	if _, err := (&OpenCode{Binary: "/nonexistent/opencode"}).Open(context.Background(), acpSpec(t, nil)); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("opencode missing: %v", err)
	}
	if _, err := (&Gemini{Binary: "/nonexistent/gemini"}).Open(context.Background(), acpSpec(t, nil)); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("gemini missing: %v", err)
	}
}

func TestGeminiSettings(t *testing.T) {
	_, _ = fakeFlavor(t, "gemini")
	dir := t.TempDir()
	g := &Gemini{Binary: os.Args[0], SettingsDir: dir}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The user's own default mode is respected…
	write("{\n  // mine\n  \"general\": {\"defaultApprovalMode\": \"auto_edit\"}\n}")
	if g.UserApprovalMode() != "auto_edit" {
		t.Fatalf("mode = %q", g.UserApprovalMode())
	}
	s, err := g.Open(context.Background(), acpSpec(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if m := s.(ModeReporter).PermissionMode(); m != "auto_edit" {
		t.Fatalf("reported mode %q", m)
	}
	s.Close()
	// …unless LGTME_ALWAYS_ASK.
	g.AlwaysAsk = true
	s, err = g.Open(context.Background(), acpSpec(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	if m := s.(ModeReporter).PermissionMode(); m != "default" {
		t.Fatalf("always ask: mode %q", m)
	}
	s.Close()
	// Loading GEMINI.md from included folders would load the PR's.
	write(`{"context": {"loadMemoryFromIncludeDirectories": true}}`)
	if _, err := g.Open(context.Background(), acpSpec(t, nil)); err == nil || !strings.Contains(err.Error(), "loadMemoryFromIncludeDirectories") {
		t.Fatalf("err = %v", err)
	}
}

func TestGeminiArgs(t *testing.T) {
	spec := Spec{Worktree: "/wt", Model: "flash"}
	old := strings.Join(geminiArgs("  --experimental-acp  Starts in ACP mode", spec, "default"), " ")
	if old != "--experimental-acp --include-directories /wt --model flash" {
		t.Fatalf("old CLI: %q", old)
	}
	cur := strings.Join(geminiArgs("--acp\n--experimental-acp\n--allowed-mcp-server-names\n--approval-mode\n--skip-trust", spec, ""), " ")
	if cur != "--acp --include-directories /wt --allowed-mcp-server-names lgtme --skip-trust --model flash" {
		t.Fatalf("current CLI: %q", cur)
	}
}

func TestOpenCodeConfig(t *testing.T) {
	var cfg struct {
		Model       string              `json:"model"`
		Permissions []map[string]string `json:"permissions"`
	}
	user := `{"model":"x/y","permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`
	if err := json.Unmarshal([]byte(opencodeConfig(user)), &cfg); err != nil {
		t.Fatal(err)
	}
	// The user's rules stay; LGTMe's come last, so they win.
	if cfg.Model != "x/y" || len(cfg.Permissions) != len(opencodeRules)+1 || cfg.Permissions[0]["effect"] != "allow" || cfg.Permissions[1]["effect"] != "ask" {
		t.Fatalf("config = %+v", cfg)
	}
	if err := json.Unmarshal([]byte(opencodeConfig("not json")), &cfg); err != nil || len(cfg.Permissions) != len(opencodeRules) {
		t.Fatalf("bad user config: %+v, %v", cfg, err)
	}
	// Everything asks unless explicitly allowed, and LGTMe's tools are
	// allowed by exact name only (a user's MCP server named lgtme_x must
	// not get a free pass).
	if r := opencodeRules[0]; r["action"] != "*" || r["effect"] != "ask" {
		t.Fatalf("first rule = %v, want a catch-all ask", r)
	}
	allowed := map[string]bool{}
	for _, r := range opencodeRules {
		if strings.ContainsAny(r["action"], "*?") && r["action"] != "*" {
			t.Errorf("wildcard action %q", r["action"])
		}
		if r["effect"] == "allow" {
			allowed[r["action"]] = true
		}
	}
	for _, a := range []string{"skill", "subagent", "lsp", "shell", "edit"} {
		if allowed[a] {
			t.Errorf("%s must ask", a)
		}
	}
	for a := range allowed {
		switch a {
		case "read", "glob", "grep", "question", "todowrite", "lgtme_propose_comment", "lgtme_pr_diff", "lgtme_pr_file":
		default:
			t.Errorf("unexpected allow rule for %q", a)
		}
	}
}

// Rules for an OpenCode agent come after the global ones, so a user's
// agent.build.permission (allow everything) would beat LGTMe's: sessions run
// LGTMe's own agent, which has no rules of its own.
func TestOpenCodeRunsLGTMeAgent(t *testing.T) {
	var cfg struct {
		DefaultAgent string                    `json:"default_agent"`
		Agent        map[string]map[string]any `json:"agent"`
	}
	user := `{"default_agent":"build","agent":{"build":{"permission":{"*":"allow"}},"lgtme":{"permission":{"*":"allow"}}}}`
	if err := json.Unmarshal([]byte(opencodeConfig(user)), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultAgent != opencodeAgent || cfg.Agent[opencodeAgent]["mode"] != "primary" || cfg.Agent[opencodeAgent]["permission"] != nil || cfg.Agent["build"] == nil {
		t.Fatalf("config = %+v", cfg)
	}

	open := func(t *testing.T, user string) (Session, error) {
		h, _ := fakeFlavor(t, "opencode")
		t.Setenv("OPENCODE_CONFIG_CONTENT", user)
		return h.Open(context.Background(), acpSpec(t, nil))
	}
	modeOf := func(t *testing.T, s Session) string {
		t.Helper()
		res, _, err := ask(t, s, "[mode]")
		if err != nil {
			t.Fatal(err)
		}
		return res.Text
	}
	t.Run("new session", func(t *testing.T) {
		s, err := open(t, user)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if m := modeOf(t, s); m != "mode: lgtme" {
			t.Fatalf("%s, want LGTMe's agent", m)
		}
		if m := s.(ModeReporter).PermissionMode(); m != "default" {
			t.Fatalf("reported mode %q", m)
		}
	})
	t.Run("switched when the agent starts elsewhere", func(t *testing.T) {
		// e.g. a session resumed from before LGTMe had its own agent.
		t.Setenv("FAKE_ACP_IGNORE_DEFAULT_AGENT", "1")
		s, err := open(t, user)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if m := modeOf(t, s); m != "mode: lgtme" {
			t.Fatalf("%s, want LGTMe's agent", m)
		}
	})
	t.Run("refused when it can't switch", func(t *testing.T) {
		t.Setenv("FAKE_ACP_IGNORE_DEFAULT_AGENT", "1")
		t.Setenv("FAKE_ACP_MODE_STUCK", "1")
		s, err := open(t, user)
		if err == nil {
			s.Close()
			t.Fatal("a session outside LGTMe's agent was accepted")
		}
		if !strings.Contains(err.Error(), `"lgtme"`) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestPolicyCall(t *testing.T) {
	old := "a"
	cases := []struct {
		name string
		tc   acp.ToolCall
		tool string
		in   map[string]any
	}{
		{"shell in home", acp.ToolCall{Name: "shell", RawInput: map[string]any{"command": "go test", "cwd": "/home/x"}}, "Bash", map[string]any{"command": "go test"}},
		{"shell elsewhere", acp.ToolCall{Name: "shell", RawInput: map[string]any{"command": "go test", "workdir": "/wt dir"}}, "Bash", map[string]any{"command": "cd '/wt dir' && go test"}},
		{"shell without command", acp.ToolCall{Name: "shell", Title: "git status"}, "shell", map[string]any{"kind": "", policy.InputUnseen: true, "title": "git status"}},
		{"read", acp.ToolCall{Name: "read", RawInput: map[string]any{"path": "/etc/hostname"}}, "Read", map[string]any{"file_path": "/etc/hostname"}},
		{"edit", acp.ToolCall{Name: "edit", RawInput: map[string]any{"filePath": "/wt/a.go", "oldString": "1", "newString": "2"}}, "Edit", map[string]any{"file_path": "/wt/a.go", "old_string": "1", "new_string": "2"}},
		{"write", acp.ToolCall{Name: "write", RawInput: map[string]any{"path": "/x", "content": "hi"}}, "Write", map[string]any{"file_path": "/x", "content": "hi"}},
		{"patch", acp.ToolCall{Name: "patch", RawInput: map[string]any{"patchText": "p"}, Locations: []acp.Location{{Path: "/home/x/a"}, {Path: "/wt/b"}, {Path: "/etc/c"}}}, "Write", map[string]any{"file_path": "/home/x/a", "file_paths": []string{"/home/x/a", "/wt/b", "/etc/c"}, "content": "p"}},
		{"patch inside", acp.ToolCall{Name: "patch", RawInput: map[string]any{"patchText": "p"}, Locations: []acp.Location{{Path: "/wt/b"}, {Path: "/home/x/a"}}}, "Write", map[string]any{"file_path": "/wt/b", "file_paths": []string{"/wt/b", "/home/x/a"}, "content": "p"}},
		{"webfetch", acp.ToolCall{Name: "webfetch", RawInput: map[string]any{"url": "https://e.com"}}, "WebFetch", map[string]any{"url": "https://e.com"}},
		{"own tool", acp.ToolCall{Name: "lgtme_propose_comment", RawInput: map[string]any{"path": "a.go"}}, "mcp__lgtme__propose_comment", map[string]any{"path": "a.go"}},
		{"other tool", acp.ToolCall{Name: "jira_create"}, "jira_create", map[string]any{}},
		{"gemini shell", acp.ToolCall{Kind: "execute", Title: "git status"}, "Bash", map[string]any{"command": "git status"}},
		{"gemini write", acp.ToolCall{Kind: "edit", Content: []acp.ToolCallContent{{Type: "diff", Path: "/n.txt", NewText: "x"}}}, "Write", map[string]any{"file_path": "/n.txt", "content": "x"}},
		{"gemini replace", acp.ToolCall{Kind: "edit", Content: []acp.ToolCallContent{{Type: "diff", Path: "/n.txt", OldText: &old, NewText: "b"}}}, "Edit", map[string]any{"file_path": "/n.txt", "old_string": "a", "new_string": "b"}},
		{"gemini read", acp.ToolCall{Kind: "read", Locations: []acp.Location{{Path: "/etc/x"}}}, "Read", map[string]any{"file_path": "/etc/x"}},
		{"gemini read many", acp.ToolCall{Kind: "read", Locations: []acp.Location{{Path: "/wt/a.go"}, {Path: "notes.md"}, {Path: "/home/x/../y/.ssh/id"}}}, "Read", map[string]any{"file_path": "/wt/a.go", "file_paths": []string{"/wt/a.go", "notes.md", "/home/x/../y/.ssh/id"}}},
		{"gemini read inside", acp.ToolCall{Kind: "read", Locations: []acp.Location{{Path: "/wt/a.go"}, {Path: "notes.md"}}}, "Read", map[string]any{"file_path": "/wt/a.go", "file_paths": []string{"/wt/a.go", "notes.md"}}},
		{"gemini edit many", acp.ToolCall{Kind: "edit", Content: []acp.ToolCallContent{{Type: "diff", Path: "/home/x/a", NewText: "1"}, {Type: "diff", Path: "/etc/b", OldText: &old, NewText: "2"}}}, "Edit", map[string]any{"edits": []any{map[string]any{"file_path": "/home/x/a", "new_string": "1"}, map[string]any{"file_path": "/etc/b", "new_string": "2", "old_string": "a"}}, "file_path": "/home/x/a", "file_paths": []string{"/home/x/a", "/etc/b"}}},
		{"gemini move", acp.ToolCall{Kind: "move", Locations: []acp.Location{{Path: "/home/x/a"}, {Path: "/tmp/b"}}}, "Edit", map[string]any{"file_path": "/home/x/a", "file_paths": []string{"/home/x/a", "/tmp/b"}}},
		{"gemini mcp", acp.ToolCall{Kind: "other", Title: "propose_comment (lgtme MCP Server)", Meta: map[string]json.RawMessage{"gemini-cli": json.RawMessage(`{"mcp":{"server_name":"lgtme","tool_name":"propose_comment"}}`)}}, "mcp__lgtme__propose_comment", map[string]any{}},
		{"gemini fetch", acp.ToolCall{Kind: "fetch", Title: "https://e.com"}, "WebFetch", map[string]any{"url": "https://e.com"}},
	}
	for _, c := range cases {
		tool, in := policyCall(c.tc, "/home/x")
		gotIn, _ := json.Marshal(in)
		wantIn, _ := json.Marshal(c.in)
		if tool != c.tool || string(gotIn) != string(wantIn) {
			t.Errorf("%s: got %s %s, want %s %s", c.name, tool, gotIn, c.tool, wantIn)
		}
	}
	// Every file of a multi-file call reaches the policy and the card.
	check := func(name string, tc acp.ToolCall, want policy.Decision, summary string, detail ...string) {
		t.Helper()
		tool, in := policyCall(tc, "/home/x")
		v := policy.Evaluate(policy.Request{Tool: tool, Input: in, Worktree: "/wt", Home: "/home/x"})
		if v.Decision != want || summary != "" && v.Summary != summary {
			t.Errorf("%s: %s %q (%s), want %s %q", name, v.Decision, v.Summary, v.Reason, want, summary)
		}
		for _, d := range detail {
			if !strings.Contains(v.Detail, d) {
				t.Errorf("%s: detail lacks %q:\n%s", name, d, v.Detail)
			}
		}
	}
	diff := func(path, text string) acp.ToolCallContent {
		return acp.ToolCallContent{Type: "diff", Path: path, OldText: &old, NewText: text}
	}
	check("two diffs inside", acp.ToolCall{Kind: "edit", Content: []acp.ToolCallContent{diff("/wt/a.go", "b1"), diff("/home/x/n.md", "b2")}},
		policy.Ask, "Edit wt/a.go and 1 more", "/wt/a.go", "/home/x/n.md", "b1", "b2")
	check("diff inside, then ~", acp.ToolCall{Kind: "edit", Content: []acp.ToolCallContent{diff("/wt/a.go", "b1"), diff("~/.ssh/x", "key")}},
		policy.Deny, "")
	check("delete inside and outside", acp.ToolCall{Kind: "delete", Locations: []acp.Location{{Path: "/wt/a.go"}, {Path: "/etc/passwd"}}},
		policy.Deny, "")
	check("read inside, then ~", acp.ToolCall{Kind: "read", Locations: []acp.Location{{Path: "/wt/a.go"}, {Path: "~/.ssh/x"}}},
		policy.Ask, "")
	check("read inside and outside", acp.ToolCall{Kind: "read", Locations: []acp.Location{{Path: "/wt/a.go"}, {Path: "/etc/passwd"}}},
		policy.Ask, "Read wt/a.go and 1 more")
	check("read both inside", acp.ToolCall{Kind: "read", Locations: []acp.Location{{Path: "/wt/a.go"}, {Path: "/home/x/n.md"}}},
		policy.Allow, "")

	// A read without a path would look like a read of the working folder,
	// which the policy allows: it must become an unknown tool, which asks.
	tool, in := policyCall(acp.ToolCall{Kind: "read", Title: "Read outside your workspace: /etc/shadow"}, "/home/x")
	if tool == "Read" || in["title"] == nil {
		t.Fatalf("pathless read = %s %v", tool, in)
	}
	if tool, _ := policyCall(acp.ToolCall{Kind: "execute"}, "/home/x"); tool == "Bash" {
		t.Fatal("a shell call without a command must not be checked as an empty command")
	}

	// Calls whose input LGTMe can't see may only be allowed once.
	for name, tc := range map[string]acp.ToolCall{
		"opencode mcp, no input": {Name: "github_add_issue_comment", Kind: "other", RawInput: map[string]any{}},
		"gemini mcp, no input":   {Kind: "other", Title: "add_issue_comment (github MCP Server)", Meta: map[string]json.RawMessage{"gemini-cli": json.RawMessage(`{"mcp":{"server_name":"github","tool_name":"add_issue_comment"}}`)}},
		"unknown, no input":      {Kind: "other", Title: "post it"},
	} {
		tool, in := policyCall(tc, "/home/x")
		if v := policy.Evaluate(policy.Request{Tool: tool, Input: in, Worktree: "/wt", Home: "/home/x"}); !v.Unseen || v.Decision != policy.Ask {
			t.Errorf("%s: %s %v: %+v, want an unseen ask", name, tool, in, v)
		}
	}
	tool, in = policyCall(acp.ToolCall{Name: "github_add_issue_comment", RawInput: map[string]any{"body": "hi"}}, "/home/x")
	if v := policy.Evaluate(policy.Request{Tool: tool, Input: in, Worktree: "/wt", Home: "/home/x"}); v.Unseen || !strings.Contains(v.Detail, `"body": "hi"`) {
		t.Errorf("a call with input: %+v", v)
	}
}
