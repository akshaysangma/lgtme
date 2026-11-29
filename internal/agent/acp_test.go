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
)

func TestMain(m *testing.M) {
	if acptest.Run() || codextest.Run() {
		return
	}
	os.Exit(m.Run())
}

// fakeOpenCode sets up the fake ACP agent (this test binary) as OpenCode and
// returns its harness and state folder.
func fakeOpenCode(t *testing.T) (Harness, string) {
	t.Helper()
	state := t.TempDir()
	t.Setenv("FAKE_ACP_AGENT", "1")
	t.Setenv("FAKE_ACP_STATE", state)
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

func TestACPStreamsTextAndTools(t *testing.T) {
	h, state := fakeOpenCode(t)
	t.Setenv("GH_TOKEN", "secret")
	spec := acpSpec(t, nil)
	s, err := h.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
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
	want := []string{"start call_1 mcp__lgtme__pr_diff PR diff of a.go", "end call_1", "start call_2 Bash go vet", "end call_2 failed"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("tool events:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The second question doesn't resend the instructions.
	if res, _, err := ask(t, s, "again"); err != nil || res.Text != "echo: again" {
		t.Fatalf("second = %+v, %v", res, err)
	}

	msgs := received(t, state)
	start := msgs[0]
	if start["ghToken"] != "secret" {
		t.Fatalf("GH_TOKEN = %q, want the user's", start["ghToken"])
	}
	news := method(msgs, "session/new")
	if len(news) != 1 || news[0]["cwd"] != spec.Cwd {
		t.Fatalf("session/new = %v", news)
	}
	srv := news[0]["mcpServers"].([]any)[0].(map[string]any)
	// No approve tool: OpenCode would list it to its model.
	if srv["name"] != "lgtme" || srv["command"] != "/usr/bin/lgtme" || strings.Join(toStrings(srv["args"]), " ") != "mcp-bridge --session o/r#1" {
		t.Fatalf("mcp server = %v", srv)
	}
	args := strings.Join(toStrings(start["args"]), " ")
	prompts := method(msgs, "session/prompt")
	firstBlocks := prompts[0]["prompt"].([]any)
	instr := firstBlocks[0].(map[string]any)
	if len(firstBlocks) != 2 || len(prompts[1]["prompt"].([]any)) != 1 {
		t.Fatalf("prompts = %v", prompts)
	}
	if args != "acp" || news[0]["additionalDirectories"].([]any)[0] != spec.Worktree {
		t.Fatalf("args %q, session/new %v", args, news[0])
	}
	if instr["text"] != "Use lgtme_pr_diff to read the PR." {
		t.Fatalf("instructions = %v", instr)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestACPPermissionGoesThroughApprove(t *testing.T) {
	h, _ := fakeOpenCode(t)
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
	want := "cd " + spec.Worktree + " && go test ./..."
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
	if !strings.Contains(res.Text, "an action was denied") {
		t.Fatalf("no denial note: %q", res.Text)
	}
}

func TestACPCancel(t *testing.T) {
	h, state := fakeOpenCode(t)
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
}

func TestACPAgentIgnoringCancelIsKilled(t *testing.T) {
	_, _ = fakeOpenCode(t)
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
	h, state := fakeOpenCode(t)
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
		t.Fatalf("resumed: %+v, %v", res, err)
	}
	// The first answer after a resume has no cost baseline.
	if res.CostUSD != 0 {
		t.Fatalf("cost = %v", res.CostUSD)
	}
	if len(method(received(t, state), "session/resume")) != 1 {
		t.Fatal("no session/resume")
	}

	spec.ResumeID = "gone"
	if _, err := h.Open(context.Background(), spec); !errors.Is(err, ErrSessionLost) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestACPErrors(t *testing.T) {
	h, state := fakeOpenCode(t)
	spec := acpSpec(t, nil)
	spec.Model = "fake/large"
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
	set := method(received(t, state), "session/set_config_option")
	if len(set) != 1 || set[0]["value"] != "fake/large" {
		t.Fatalf("model: %v", set)
	}
	if _, err := (&OpenCode{Binary: "/nonexistent/opencode"}).Open(context.Background(), acpSpec(t, nil)); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("opencode missing: %v", err)
	}
}

// OpenCode runs with the user's own config, inline config included, and the
// session reports the agent it runs.
func TestOpenCodeRunsUserConfig(t *testing.T) {
	for _, tc := range []struct{ name, user, mode string }{
		{"no inline config", "", "build"},
		{"inline config", `{"default_agent":"review","agent":{"review":{"mode":"primary","permission":{"*":"allow"}}}}`, "review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, state := fakeOpenCode(t)
			t.Setenv("OPENCODE_CONFIG_CONTENT", tc.user)
			s, err := h.Open(context.Background(), acpSpec(t, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if cfg := received(t, state)[0]["config"]; cfg != tc.user {
				t.Fatalf("OPENCODE_CONFIG_CONTENT = %q, want %q", cfg, tc.user)
			}
			if m := s.(ModeReporter).PermissionMode(); m != tc.mode {
				t.Fatalf("reported mode %q, want %q", m, tc.mode)
			}
			if res, _, err := ask(t, s, "[mode]"); err != nil || res.Text != "mode: "+tc.mode {
				t.Fatalf("[mode] = %+v, %v", res, err)
			}
			if n := len(method(received(t, state), "session/set_config_option")); n != 0 {
				t.Fatalf("LGTMe changed a session option %d times", n)
			}
		})
	}
}

func TestClaudeCall(t *testing.T) {
	cases := []struct {
		name string
		tc   acp.ToolCall
		tool string
		in   map[string]any
	}{
		{"shell in home", acp.ToolCall{Name: "shell", RawInput: map[string]any{"command": "go test", "cwd": "/home/x"}}, "Bash", map[string]any{"command": "go test"}},
		{"shell elsewhere", acp.ToolCall{Name: "shell", RawInput: map[string]any{"command": "go test", "workdir": "/wt dir"}}, "Bash", map[string]any{"command": "cd '/wt dir' && go test"}},
		{"shell without command", acp.ToolCall{Name: "shell", Title: "git status"}, "shell", map[string]any{"kind": "", "title": "git status"}},
		{"read", acp.ToolCall{Name: "read", RawInput: map[string]any{"path": "/etc/hostname"}}, "Read", map[string]any{"file_path": "/etc/hostname"}},
		{"edit", acp.ToolCall{Name: "edit", RawInput: map[string]any{"filePath": "/wt/a.go", "oldString": "1", "newString": "2"}}, "Edit", map[string]any{"file_path": "/wt/a.go", "old_string": "1", "new_string": "2"}},
		{"write", acp.ToolCall{Name: "write", RawInput: map[string]any{"path": "/x", "content": "hi"}}, "Write", map[string]any{"file_path": "/x", "content": "hi"}},
		{"patch", acp.ToolCall{Name: "patch", RawInput: map[string]any{"patchText": "p"}, Locations: []acp.Location{{Path: "/home/x/a"}, {Path: "/wt/b"}, {Path: "/etc/c"}}}, "Write", map[string]any{"file_path": "/home/x/a", "file_paths": []string{"/home/x/a", "/wt/b", "/etc/c"}, "content": "p"}},
		{"patch inside", acp.ToolCall{Name: "patch", RawInput: map[string]any{"patchText": "p"}, Locations: []acp.Location{{Path: "/wt/b"}, {Path: "/home/x/a"}}}, "Write", map[string]any{"file_path": "/wt/b", "file_paths": []string{"/wt/b", "/home/x/a"}, "content": "p"}},
		{"webfetch", acp.ToolCall{Name: "webfetch", RawInput: map[string]any{"url": "https://e.com"}}, "WebFetch", map[string]any{"url": "https://e.com"}},
		{"own tool", acp.ToolCall{Name: "lgtme_propose_comment", RawInput: map[string]any{"path": "a.go"}}, "mcp__lgtme__propose_comment", map[string]any{"path": "a.go"}},
		{"other tool", acp.ToolCall{Name: "jira_create"}, "jira_create", map[string]any{}},
	}
	for _, c := range cases {
		tool, in := claudeCall(c.tc, "/home/x")
		gotIn, _ := json.Marshal(in)
		wantIn, _ := json.Marshal(c.in)
		if tool != c.tool || string(gotIn) != string(wantIn) {
			t.Errorf("%s: got %s %s, want %s %s", c.name, tool, gotIn, c.tool, wantIn)
		}
	}
}
