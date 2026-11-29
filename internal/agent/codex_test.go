package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCodexEnv points the Codex harness at the fake app-server in this test
// binary (see codextest) and returns the file that logs what LGTMe sent it.
func fakeCodexEnv(t *testing.T) (bin, sent string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sent = filepath.Join(dir, "sent.jsonl")
	t.Setenv("FAKE_CODEX_APP_SERVER", "1")
	t.Setenv("FAKE_CODEX_LOG", sent)
	t.Setenv("FAKE_CODEX_ARGS", filepath.Join(dir, "args"))
	return exe, sent
}

// sentMessages returns the client's messages with the given method.
func sentMessages(t *testing.T, path, method string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- test temp file
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["method"] == method {
			p, _ := m["params"].(map[string]any)
			out = append(out, p)
		}
	}
	return out
}

type approver struct {
	mu    sync.Mutex
	calls []approval
	allow bool
}

func (a *approver) approve(_ context.Context, tool string, input map[string]any) (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, approval{tool, input})
	if a.allow {
		return true, ""
	}
	return false, "denied in test"
}

// got returns a copy of the approvals so far. The approver runs on the
// client's reader goroutine; tests must read its calls under the lock.
func (a *approver) got() []approval {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]approval(nil), a.calls...)
}

func codexSpec(t *testing.T) Spec {
	return Spec{
		Cwd: t.TempDir(), Worktree: t.TempDir(), Instructions: "Review carefully.", Model: "gpt-test",
		Bridge: []string{"/opt/lgtme bin/lgtme", "mcp-bridge", "--socket", "/s.sock", "--session", `o/r#1 "x"`},
	}
}

func openCodex(t *testing.T, c *Codex, spec Spec) Session {
	t.Helper()
	sess, err := c.Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func codexAsk(t *testing.T, sess Session, prompt string) (Result, []Event, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var evs []Event
	res, err := sess.Ask(ctx, prompt, func(ev Event) { evs = append(evs, ev) })
	return res, evs, err
}

func TestCodexHandshakeAndStart(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	spec := codexSpec(t)
	sess := openCodex(t, &Codex{Binary: bin}, spec)
	if sess.ID() != "thr-new" {
		t.Errorf("ID = %q", sess.ID())
	}
	if m := sess.(ModeReporter).PermissionMode(); m != "default" {
		t.Errorf("mode = %q, want default", m)
	}
	if got := sentMessages(t, sent, "initialize"); len(got) != 1 || got[0]["clientInfo"].(map[string]any)["name"] != "lgtme" {
		t.Errorf("initialize = %v", got)
	}
	if got := sentMessages(t, sent, "initialized"); len(got) != 1 {
		t.Errorf("initialized sent %d times", len(got))
	}
	starts := sentMessages(t, sent, "thread/start")
	if len(starts) != 1 {
		t.Fatalf("thread/start sent %d times", len(starts))
	}
	p := starts[0]
	for k, want := range map[string]any{
		"cwd": spec.Cwd, "approvalPolicy": "untrusted", "sandbox": "read-only",
		"developerInstructions": "Review carefully.", "model": "gpt-test",
	} {
		if p[k] != want {
			t.Errorf("thread/start %s = %v, want %v", k, p[k], want)
		}
	}
	// The PR worktree is never the cwd and never made writable.
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), spec.Worktree) {
		t.Errorf("thread/start mentions the worktree: %s", b)
	}

	args, err := os.ReadFile(os.Getenv("FAKE_CODEX_ARGS"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(string(args), "\n")
	want := []string{
		"app-server",
		"-c", `mcp_servers.lgtme.command="/opt/lgtme bin/lgtme"`,
		"-c", `mcp_servers.lgtme.args=["mcp-bridge", "--socket", "/s.sock", "--session", "o/r#1 \"x\""]`,
		"-c", `mcp_servers.lgtme.enabled_tools=["propose_comment", "pr_diff", "pr_file", "report_design"]`,
		"-c", `mcp_servers.lgtme.default_tools_approval_mode="approve"`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("args =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCodexResume(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	spec := codexSpec(t)
	spec.ResumeID = "thr-old"
	sess := openCodex(t, &Codex{Binary: bin}, spec)
	if sess.ID() != "thr-old" {
		t.Errorf("ID = %q", sess.ID())
	}
	res := sentMessages(t, sent, "thread/resume")
	if len(res) != 1 || res[0]["threadId"] != "thr-old" || res[0]["excludeTurns"] != true || res[0]["sandbox"] != "read-only" {
		t.Errorf("thread/resume = %v", res)
	}
	if len(sentMessages(t, sent, "thread/start")) != 0 {
		t.Error("thread/start sent on resume")
	}
}

func TestCodexUnknownThreadIsLost(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	spec := codexSpec(t)
	spec.ResumeID = "missing"
	_, err := (&Codex{Binary: bin}).Open(context.Background(), spec)
	if !errors.Is(err, ErrSessionLost) {
		t.Fatalf("err = %v, want ErrSessionLost", err)
	}
}

func TestCodexStreaming(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	res, evs, err := codexAsk(t, sess, "[stream]")
	if err != nil || res.IsError {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	if res.Text != "Hello\n\nWorld" {
		t.Errorf("text = %q", res.Text)
	}
	var text strings.Builder
	notices := 0
	for _, ev := range evs {
		switch ev.Kind {
		case TextDelta:
			text.WriteString(ev.Text)
		case Notice:
			notices++
		}
	}
	if text.String() != res.Text {
		t.Errorf("deltas = %q, result = %q", text.String(), res.Text)
	}
	if notices != 1 {
		t.Errorf("notices = %d, want 1 (retry)", notices)
	}
	turns := sentMessages(t, sent, "turn/start")
	if len(turns) != 1 || turns[0]["threadId"] != "thr-new" {
		t.Fatalf("turn/start = %v", turns)
	}
	in := turns[0]["input"].([]any)[0].(map[string]any)
	if in["type"] != "text" || in["text"] != "[stream]" {
		t.Errorf("input = %v", in)
	}
	// A second turn works on the same process.
	if res, _, err := codexAsk(t, sess, "again"); err != nil || res.Text != "echo: again" {
		t.Errorf("second Ask = %+v, %v", res, err)
	}
}

func TestCodexCommandApproval(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(map[bool]string{true: "allow", false: "deny"}[allow], func(t *testing.T) {
			bin, _ := fakeCodexEnv(t)
			a := &approver{allow: allow}
			spec := codexSpec(t)
			spec.Approve = a.approve
			sess := openCodex(t, &Codex{Binary: bin}, spec)

			res, evs, err := codexAsk(t, sess, "[approve]")
			if err != nil {
				t.Fatal(err)
			}
			want := map[bool]string{true: "decision: accept", false: "decision: decline"}[allow]
			if res.Text != want {
				t.Errorf("text = %q, want %q", res.Text, want)
			}
			if calls := a.got(); len(calls) != 1 || calls[0].tool != "Bash" || calls[0].input["command"] != "go test ./..." || calls[0].input["cwd"] != spec.Cwd {
				t.Fatalf("approvals = %+v", calls)
			}
			var start, end *Event
			for i := range evs {
				switch evs[i].Kind {
				case ToolStart:
					start = &evs[i]
				case ToolEnd:
					end = &evs[i]
				}
			}
			if start == nil || start.ToolName != "Bash" || start.Summary != "go test ./..." || end == nil || end.ToolID != start.ToolID || end.Failed == allow {
				t.Errorf("tool events = %+v / %+v", start, end)
			}

			// A command in another folder is checked as `cd <folder> && …`.
			_, _, err = codexAsk(t, sess, "[approve:"+spec.Worktree+"]")
			if err != nil {
				t.Fatal(err)
			}
			if got := a.got()[1].input["command"]; got != "cd "+spec.Worktree+" && go test ./..." {
				t.Errorf("command = %q", got)
			}
		})
	}
}

// Codex may report folders with symlinks resolved (on macOS, /var is
// /private/var); LGTMe's policy must still see them as its own folders.
func TestCodexSymlinkedFolders(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	real := t.TempDir()
	for _, d := range []string{"home", "wt"} {
		if err := os.Mkdir(filepath.Join(real, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	a := &approver{allow: true}
	spec := codexSpec(t)
	spec.Cwd, spec.Worktree, spec.Approve = filepath.Join(link, "home"), filepath.Join(link, "wt"), a.approve
	sess := openCodex(t, &Codex{Binary: bin}, spec)

	for _, prompt := range []string{"[approve:" + filepath.Join(real, "home") + "]", "[approve:" + filepath.Join(real, "wt") + "]", "[edit:" + filepath.Join(real, "wt", "new", "f.go") + "]"} {
		if _, _, err := codexAsk(t, sess, prompt); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"go test ./...", "cd " + spec.Worktree + " && go test ./...", filepath.Join(spec.Worktree, "new", "f.go")}
	for i, c := range a.got() {
		got, _ := c.input["command"].(string)
		if c.tool == "Edit" {
			got, _ = c.input["file_path"].(string)
		}
		if got != want[i] {
			t.Errorf("approval %d = %q, want %q", i, got, want[i])
		}
		if cwd, ok := c.input["cwd"].(string); ok && cwd != spec.Cwd && cwd != spec.Worktree {
			t.Errorf("approval %d cwd = %q, want LGTMe's spelling (%s or %s)", i, cwd, spec.Cwd, spec.Worktree)
		}
	}
}

func TestCodexNoApproverDeclines(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	res, _, err := codexAsk(t, sess, "[approve]")
	if err != nil || res.Text != "decision: decline" {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
}

func TestCodexNetworkFileAndPermissionApprovals(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	a := &approver{allow: true}
	spec := codexSpec(t)
	spec.Approve = a.approve
	sess := openCodex(t, &Codex{Binary: bin}, spec)

	if res, _, err := codexAsk(t, sess, "[network]"); err != nil || res.Text != "decision: accept" {
		t.Fatalf("network: %+v, %v", res, err)
	}
	if c := a.got()[0]; c.tool != "WebFetch" || c.input["url"] != "https://example.com" {
		t.Errorf("network approval = %+v", c)
	}

	file := filepath.Join(spec.Worktree, "a.go")
	res, evs, err := codexAsk(t, sess, "[edit:"+file+"]")
	if err != nil || res.Text != "decision: accept" {
		t.Fatalf("edit: %+v, %v", res, err)
	}
	if c := a.got()[1]; c.tool != "Edit" || c.input["file_path"] != file || !strings.Contains(c.input["new_string"].(string), "+b") {
		t.Errorf("edit approval = %+v", c)
	}
	if evs[0].Kind != ToolStart || evs[0].ToolName != "Edit" || evs[0].Summary != file {
		t.Errorf("edit events = %+v", evs)
	}

	// Permissions: only what LGTMe allows is granted.
	a.mu.Lock()
	a.calls = nil
	a.mu.Unlock()
	sess.(*codexSession).approve = func(ctx context.Context, tool string, input map[string]any) (bool, string) {
		a.approve(ctx, tool, input)
		return tool == "Read", ""
	}
	res, _, err = codexAsk(t, sess, "[permissions:"+spec.Worktree+"]")
	if err != nil {
		t.Fatal(err)
	}
	var granted struct {
		Permissions map[string]any `json:"permissions"`
		Scope       string         `json:"scope"`
	}
	if err := json.Unmarshal([]byte(res.Text), &granted); err != nil {
		t.Fatalf("reply %q: %v", res.Text, err)
	}
	if _, ok := granted.Permissions["network"]; ok || granted.Scope != "turn" {
		t.Errorf("granted = %s", res.Text)
	}
	fsys, _ := granted.Permissions["fileSystem"].(map[string]any)
	if r, _ := fsys["read"].([]any); len(r) != 1 || r[0] != spec.Worktree || fsys["write"] != nil {
		t.Errorf("granted fileSystem = %v", fsys)
	}
	tools := []string{}
	for _, c := range a.got() {
		tools = append(tools, c.tool)
	}
	if strings.Join(tools, ",") != "WebFetch,Read,Write" {
		t.Errorf("asked about %v", tools)
	}
}

func TestCodexMCPToolItems(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	res, evs, err := codexAsk(t, sess, "[mcp]")
	if err != nil || res.IsError {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	var got []string
	for _, ev := range evs {
		switch ev.Kind {
		case ToolStart:
			got = append(got, "start "+ev.ToolID+" "+ev.ToolName+" "+ev.Summary)
		case ToolEnd:
			got = append(got, "end "+ev.ToolID+" "+map[bool]string{true: "failed", false: "ok"}[ev.Failed])
		}
	}
	want := []string{
		"start t1 mcp__lgtme__propose_comment Proposed a comment on a.go:3",
		"end t1 ok",
		"start t2 mcp__lgtme__pr_file PR file b.go",
		"end t2 failed",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCodexInterrupt(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := sess.Ask(ctx, "[hang]", func(ev Event) {
		if ev.Kind == TextDelta {
			cancel()
		}
	})
	if err != nil || res.ErrorKind != "cancelled" || res.Text != "thinking" {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	if got := sentMessages(t, sent, "turn/interrupt"); len(got) != 1 || got[0]["turnId"] == "" || got[0]["threadId"] != "thr-new" {
		t.Errorf("turn/interrupt = %v", got)
	}
	// The session is still usable.
	if res, _, err := codexAsk(t, sess, "after"); err != nil || res.Text != "echo: after" {
		t.Errorf("next Ask = %+v, %v", res, err)
	}
}

func TestCodexIgnoredInterruptKills(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	sess.(*codexSession).grace = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, err := sess.Ask(ctx, "[stuck]", func(ev Event) {
		if ev.Kind == TextDelta {
			cancel()
		}
	})
	if !errors.Is(err, ErrSessionDead) || res.ErrorKind != "session_dead" {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
}

func TestCodexCrashIsSessionDead(t *testing.T) {
	bin, _ := fakeCodexEnv(t)
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	res, _, err := codexAsk(t, sess, "[crash]")
	if !errors.Is(err, ErrSessionDead) || res.ErrorKind != "session_dead" || res.Text != "partial" {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error lacks stderr: %v", err)
	}
	if _, _, err := codexAsk(t, sess, "again"); !errors.Is(err, ErrSessionDead) {
		t.Errorf("Ask after crash = %v", err)
	}
}

func TestCodexNotLoggedIn(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	t.Setenv("FAKE_CODEX_LOGGED_OUT", "1")
	sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
	res, _, err := codexAsk(t, sess, "hello")
	if err != nil || !res.IsError || res.ErrorKind != "auth" || !strings.Contains(res.Error, "codex login") {
		t.Fatalf("Ask = %+v, %v", res, err)
	}
	if len(sentMessages(t, sent, "turn/start")) != 0 {
		t.Error("a turn was started without a login")
	}
	// The next question restarts Codex so it reads the new login.
	if _, _, err := codexAsk(t, sess, "hello"); !errors.Is(err, ErrSessionDead) {
		t.Errorf("second Ask = %v, want ErrSessionDead", err)
	}
}

func TestCodexTurnFailures(t *testing.T) {
	for prompt, kind := range map[string]string{"unauthorized": "auth", "limit": "rate_limit"} {
		t.Run(prompt, func(t *testing.T) {
			bin, _ := fakeCodexEnv(t)
			sess := openCodex(t, &Codex{Binary: bin}, codexSpec(t))
			res, _, err := codexAsk(t, sess, "["+prompt+"]")
			if err != nil || !res.IsError || res.ErrorKind != kind {
				t.Fatalf("Ask = %+v, %v", res, err)
			}
			if kind == "auth" && !strings.Contains(res.Error, "codex login") {
				t.Errorf("error = %q", res.Error)
			}
		})
	}
}

func TestCodexRespectsUserMode(t *testing.T) {
	cases := []struct {
		approval, sandbox string
		alwaysAsk         bool
		wantMode          string
		wantApproval      any
		wantSandbox       any
	}{
		{"", "", false, "default", "untrusted", "read-only"},
		{"on-request", "workspace-write", false, "default", "untrusted", "read-only"},
		{"never", "", false, "dontAsk", "never", nil},
		{"never", "read-only", false, "dontAsk", "never", "read-only"},
		{"on-request", "danger-full-access", false, "bypassPermissions", "on-request", "danger-full-access"},
		{"never", "danger-full-access", true, "default", "untrusted", "read-only"},
	}
	for _, c := range cases {
		t.Run(c.approval+"/"+c.sandbox, func(t *testing.T) {
			bin, sent := fakeCodexEnv(t)
			t.Setenv("FAKE_CODEX_APPROVAL", c.approval)
			t.Setenv("FAKE_CODEX_SANDBOX", c.sandbox)
			sess := openCodex(t, &Codex{Binary: bin, AlwaysAsk: c.alwaysAsk}, codexSpec(t))
			if m := sess.(ModeReporter).PermissionMode(); m != c.wantMode {
				t.Errorf("mode = %q, want %q", m, c.wantMode)
			}
			p := sentMessages(t, sent, "thread/start")[0]
			if p["approvalPolicy"] != c.wantApproval || p["sandbox"] != c.wantSandbox {
				t.Errorf("thread/start approval %v sandbox %v, want %v %v", p["approvalPolicy"], p["sandbox"], c.wantApproval, c.wantSandbox)
			}
		})
	}
}

// Before 0.149.0, Codex ran its own "known safe" commands (cat, rg, git
// show…) without asking even under "untrusted", and the read-only sandbox
// lets them read any file: LGTMe refuses those versions when it relies on
// Codex asking.
func TestCodexMinimumVersion(t *testing.T) {
	cases := []struct {
		userAgent, approval string
		alwaysAsk, ok       bool
	}{
		{"lgtme/0.172.0 (Linux 6.1; x86_64) xterm", "", false, true},
		{"lgtme/0.149.0 (Linux)", "", false, true},
		{"lgtme/1.0.0", "", false, true},
		{"lgtme/0.148.2 (Linux 6.1; x86_64)", "", false, false},
		{"codex_cli_rs/0.140.0 (Mac OS 15; arm64) (lgtme; dev)", "on-request", false, false},
		{"lgtme/0.148.0", "never", true, false},
		// The user's Codex never asks anyway: LGTMe adds nothing.
		{"lgtme/0.148.0", "never", false, true},
		// Unreadable: let through (and logged).
		{"something else", "", false, true},
	}
	for _, c := range cases {
		t.Run(c.userAgent+"/"+c.approval, func(t *testing.T) {
			bin, _ := fakeCodexEnv(t)
			t.Setenv("FAKE_CODEX_USER_AGENT", c.userAgent)
			t.Setenv("FAKE_CODEX_APPROVAL", c.approval)
			sess, err := (&Codex{Binary: bin, AlwaysAsk: c.alwaysAsk}).Open(context.Background(), codexSpec(t))
			if err == nil {
				_ = sess.Close()
			}
			if c.ok && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !c.ok && (err == nil || !strings.Contains(err.Error(), "update Codex to "+codexMinVersion)) {
				t.Fatalf("err = %v, want a request to update Codex", err)
			}
		})
	}
}

func TestCodexNotFound(t *testing.T) {
	_, err := (&Codex{Binary: filepath.Join(t.TempDir(), "codex")}).Open(context.Background(), codexSpec(t))
	if !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestShellScript(t *testing.T) {
	for in, want := range map[string]string{
		"/bin/bash -lc 'git show HEAD'":            "git show HEAD",
		`bash -c "ls -la"`:                         "ls -la",
		`/bin/zsh -lc 'echo '"'"'hi'"'"''`:         "echo 'hi'",
		"git status":                               "git status",
		"bash -lc 'a' extra":                       "bash -lc 'a' extra",
		"bash -lc $(evil)":                         "bash -lc $(evil)",
		"python -c 'print(1)'":                     "python -c 'print(1)'",
		"FOO=1 bash -lc 'x'":                       "FOO=1 bash -lc 'x'",
		"bash -lc 'x' > /tmp/out":                  "bash -lc 'x' > /tmp/out",
		"/usr/bin/bash -lc 'cd /wt && git log -1'": "cd /wt && git log -1",
	} {
		if got := shellScript(in); got != want {
			t.Errorf("shellScript(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassifyCodex(t *testing.T) {
	for in, want := range map[string]string{
		`"unauthorized"`: "auth",
		`{"httpConnectionFailed":{"httpStatusCode":401}}`:          "auth",
		`{"responseStreamDisconnected":{"httpStatusCode":429}}`:    "rate_limit",
		`"usageLimitExceeded"`:                                     "rate_limit",
		`"serverOverloaded"`:                                       "overloaded",
		`{"responseTooManyFailedAttempts":{"httpStatusCode":503}}`: "overloaded",
		`"contextWindowExceeded"`:                                  "other",
		`"modelNotFound"`:                                          "model",
		`null`:                                                     "other",
		`{"httpConnectionFailed":{"httpStatusCode":null}}`:         "other",
	} {
		if got := classifyCodex(json.RawMessage(in)); got != want {
			t.Errorf("classifyCodex(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestCodexEnv(t *testing.T) {
	env := strings.Join(agentEnv([]string{
		"PATH=/bin", "GH_TOKEN=x", "LGTME_PORT=1", "SSH_AUTH_SOCK=/s", "STRIPE_SECRET=s",
		"OPENAI_API_KEY=k", "CODEX_HOME=/c", "AZURE_OPENAI_API_KEY=a", "AWS_SECRET_ACCESS_KEY=p",
	}, codexEnvKeep), " ")
	for _, want := range []string{"PATH=/bin", "OPENAI_API_KEY=k", "CODEX_HOME=/c", "AZURE_OPENAI_API_KEY=a", "AWS_SECRET_ACCESS_KEY=p"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s: %s", want, env)
		}
	}
	for _, bad := range []string{"GH_TOKEN", "LGTME_PORT", "SSH_AUTH_SOCK", "STRIPE_SECRET"} {
		if strings.Contains(env, bad+"=") {
			t.Errorf("env keeps %s: %s", bad, env)
		}
	}
}

// Codex lists its models (model/list, every page) and switches on the next
// turn/start, in the same thread; the model sticks for later turns.
func TestCodexModels(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	spec := codexSpec(t)
	spec.Model = ""
	c := &Codex{Binary: bin}
	sess := openCodex(t, c, spec)
	m := sess.(ModelLister).Models()
	if len(m.Available) != 3 || m.Available[1] != (Model{ID: "gpt-mini", Name: "GPT Mini", Description: "Fast"}) ||
		m.Default != "gpt-default" || m.Current != "gpt-default" || m.Switch != SwitchLive || !m.Custom {
		t.Fatalf("models = %+v", m)
	}
	if res, _, err := codexAsk(t, sess, "first question"); err != nil || res.Model != "gpt-default" {
		t.Fatalf("first = %+v, %v", res, err)
	}
	if err := sess.(ModelSetter).SetModel(context.Background(), "gpt-mini"); err != nil {
		t.Fatal(err)
	}
	if res, _, err := codexAsk(t, sess, "[model]"); err != nil || res.Text != "model: gpt-mini" || res.Model != "gpt-mini" {
		t.Fatalf("after switch = %+v, %v", res, err)
	}
	if res, _, _ := codexAsk(t, sess, "[recall]"); !strings.Contains(res.Text, "first question") || res.Model != "gpt-mini" {
		t.Fatalf("thread lost: %+v", res)
	}
	turns := sentMessages(t, sent, "turn/start")
	if len(turns) != 3 || turns[0]["model"] != nil || turns[1]["model"] != "gpt-mini" || turns[2]["model"] != nil {
		t.Fatalf("turn/start models = %v, %v, %v", turns[0]["model"], turns[1]["model"], turns[2]["model"])
	}
	for _, tr := range turns {
		if tr["threadId"] != "thr-new" {
			t.Fatalf("a switch changed the thread: %v", tr["threadId"])
		}
	}
	if n := len(sentMessages(t, sent, "initialize")); n != 1 {
		t.Fatalf("Codex restarted for a switch (%d starts)", n)
	}
	// "" is Codex's default.
	if err := sess.(ModelSetter).SetModel(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if res, _, _ := codexAsk(t, sess, "[model]"); res.Text != "model: gpt-default" {
		t.Fatalf("back to default = %+v", res)
	}
	// An unknown model fails the turn as a model error; the session stays.
	if err := sess.(ModelSetter).SetModel(context.Background(), "bogus-1"); err != nil {
		t.Fatal(err)
	}
	if res, _, err := codexAsk(t, sess, "hello"); err != nil || res.ErrorKind != "model" || !strings.Contains(res.Error, "does not exist") {
		t.Fatalf("unknown model = %+v, %v", res, err)
	}
	if cur := sess.(ModelLister).Models().Current; cur != "gpt-default" {
		t.Fatalf("current after a refused model = %q", cur)
	}
	// Codex may reroute a turn to another model.
	if err := sess.(ModelSetter).SetModel(context.Background(), "gpt-big"); err != nil {
		t.Fatal(err)
	}
	if res, _, _ := codexAsk(t, sess, "[reroute]"); res.Model != "gpt-safe" {
		t.Fatalf("rerouted = %+v", res)
	}
	sess.Close()

	// A resumed thread reports the model it was left on.
	spec.ResumeID = "thr-new"
	sess = openCodex(t, c, spec)
	if cur := sess.(ModelLister).Models().Current; cur != "gpt-safe" {
		t.Fatalf("resumed on %q", cur)
	}
}
