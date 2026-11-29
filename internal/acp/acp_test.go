package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/acp/acptest"
)

func TestMain(m *testing.M) {
	if acptest.Run() {
		return
	}
	os.Exit(m.Run())
}

func start(t *testing.T, perm func(PermissionRequest) PermissionOutcome) *Client {
	t.Helper()
	c, err := Start(Options{Binary: os.Args[0], Dir: t.TempDir(), StopGrace: time.Second,
		Env: append(os.Environ(), "FAKE_ACP_AGENT=1", "FAKE_ACP_STATE="+t.TempDir()), Permission: perm})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	ctx := context.Background()
	init, err := c.Initialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !init.Supports("resume") || !init.AgentCapabilities.LoadSession || init.Supports("fork") {
		t.Fatalf("capabilities = %+v", init.AgentCapabilities)
	}
	return c
}

func newSession(t *testing.T, c *Client) (string, *[]Update, *sync.Mutex) {
	t.Helper()
	si, err := c.NewSession(context.Background(), SessionParams{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	id := si.SessionID
	var mu sync.Mutex
	var got []Update
	c.Subscribe(id, func(u Update) {
		mu.Lock()
		got = append(got, u)
		mu.Unlock()
	})
	return id, &got, &mu
}

func TestPromptStreamsUpdates(t *testing.T) {
	c := start(t, nil)
	id, got, mu := newSession(t, c)
	r, err := c.Prompt(context.Background(), id, []ContentBlock{{Type: "text", Text: "[tool]"}})
	if err != nil || r.StopReason != "end_turn" {
		t.Fatalf("prompt = %+v, %v", r, err)
	}
	mu.Lock()
	defer mu.Unlock()
	var text strings.Builder
	var tools []string
	var cost float64
	for _, u := range *got {
		text.WriteString(u.Text)
		if u.ToolCall != nil {
			tools = append(tools, u.Kind+":"+u.ToolCall.ID+":"+u.ToolCall.Status)
		}
		if u.Cost != nil {
			cost = *u.Cost
		}
	}
	if text.String() != "Looking. Done." || cost != 0.01 {
		t.Fatalf("text %q cost %v", text.String(), cost)
	}
	if want := "tool_call:call_1:pending tool_call:ses_child:call_9:in_progress tool_call_update:call_1:in_progress tool_call_update:call_1:completed"; !strings.HasPrefix(strings.Join(tools, " "), want) {
		t.Fatalf("tools = %v", tools)
	}
}

func TestPermissionRequestWithIDZero(t *testing.T) {
	var req PermissionRequest
	c := start(t, func(r PermissionRequest) PermissionOutcome {
		req = r
		id, _ := r.Option("allow_once")
		return Selected(id)
	})
	id, got, mu := newSession(t, c)
	if _, err := c.Prompt(context.Background(), id, []ContentBlock{{Type: "text", Text: "[perm:go test ./...]"}}); err != nil {
		t.Fatal(err)
	}
	if req.ToolCall.Name != "shell" || req.ToolCall.RawInput["command"] != "go test ./..." {
		t.Fatalf("request = %+v", req)
	}
	mu.Lock()
	defer mu.Unlock()
	if last := (*got)[len(*got)-2]; last.Text != "ALLOWED" {
		t.Fatalf("updates = %+v", *got)
	}
}

func TestCancel(t *testing.T) {
	c := start(t, nil)
	id, _, _ := newSession(t, c)
	go func() {
		time.Sleep(100 * time.Millisecond)
		c.Cancel(id)
	}()
	r, err := c.Prompt(context.Background(), id, []ContentBlock{{Type: "text", Text: "[slow]"}})
	if err != nil || r.StopReason != "cancelled" {
		t.Fatalf("prompt = %+v, %v", r, err)
	}
}

func TestErrors(t *testing.T) {
	c := start(t, nil)
	_, err := c.ResumeSession(context.Background(), SessionParams{SessionID: "nope", Cwd: t.TempDir()}, false)
	var re *RPCError
	if !errors.As(err, &re) || re.Code != CodeInvalidParams {
		t.Fatalf("resume unknown: %v", err)
	}
	id, _, _ := newSession(t, c)
	if _, err := c.Prompt(context.Background(), id, []ContentBlock{{Type: "text", Text: "[authfail]"}}); !errors.As(err, &re) || re.Code != CodeAuthRequired {
		t.Fatalf("auth: %v", err)
	}
	if _, err := c.Prompt(context.Background(), id, []ContentBlock{{Type: "text", Text: "[crash]"}}); !errors.Is(err, ErrExited) {
		t.Fatalf("crash: %v", err)
	}
	if _, err := c.Prompt(context.Background(), id, []ContentBlock{{Type: "text", Text: "hi"}}); !errors.Is(err, ErrExited) {
		t.Fatalf("after crash: %v", err)
	}
	if _, err := Start(Options{Binary: "/nonexistent/agent"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing binary: %v", err)
	}
}

func TestCloseStopsAHungAgent(t *testing.T) {
	c := start(t, nil)
	id, _, _ := newSession(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Prompt(ctx, id, []ContentBlock{{Type: "text", Text: "[hang]"}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("prompt: %v", err)
	}
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close didn't return")
	}
}

func TestModelState(t *testing.T) {
	// OpenCode's shape: a "model" select option among others.
	var si SessionInfo
	if err := json.Unmarshal([]byte(`{"sessionId":"s","configOptions":[
		{"id":"mode","name":"Mode","category":"mode","type":"select","currentValue":"build","options":[{"value":"build","name":"Build"}]},
		{"id":"model","name":"Model","category":"model","type":"select","currentValue":"a/x","options":[
			{"group":"a","name":"Provider A","options":[{"value":"a/x","name":"X"},{"value":"a/y","name":"Y","description":"fast"}]},
			{"group":"b","name":"Provider B","options":[{"value":"b/z","name":"Z"}]}]}]}`), &si); err != nil {
		t.Fatal(err)
	}
	m, ok := si.Model()
	if !ok || m.ConfigID != "model" || m.Current != "a/x" || len(m.Available) != 3 || m.Available[1] != (SelectOption{Value: "a/y", Name: "Y", Description: "fast"}) {
		t.Fatalf("config options: %+v, %v", m, ok)
	}
	// Gemini CLI's shape: the unstable models object.
	si = SessionInfo{}
	if err := json.Unmarshal([]byte(`{"models":{"currentModelId":"auto","availableModels":[{"modelId":"auto","name":"Auto"},{"modelId":"pro","name":"Pro"}]}}`), &si); err != nil {
		t.Fatal(err)
	}
	if m, ok := si.Model(); !ok || m.ConfigID != "" || m.Current != "auto" || len(m.Available) != 2 || m.Available[1].Value != "pro" {
		t.Fatalf("models object: %+v, %v", m, ok)
	}
	if _, ok := (SessionInfo{}).Model(); ok {
		t.Fatal("no models reported, but Model says ok")
	}
	// The agent changed the model itself.
	u, err := parseUpdate("s", json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[{"id":"m","name":"M","category":"model","type":"select","currentValue":"b/z","options":[{"value":"b/z","name":"Z"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := ModelOption(u.ConfigOptions); !ok || m.ConfigID != "m" || m.Current != "b/z" {
		t.Fatalf("config_option_update: %+v, %v", m, ok)
	}
}
