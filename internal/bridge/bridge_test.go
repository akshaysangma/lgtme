package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeHandler struct {
	gotSession string
	gotPropose ProposeArgs
	approveErr error
}

func (f *fakeHandler) Approve(ctx context.Context, s string, a ApproveArgs) (string, error) {
	f.gotSession = s
	if f.approveErr != nil {
		return "", f.approveErr
	}
	return `{"behavior":"allow","updatedInput":{}}`, nil
}

func (f *fakeHandler) Propose(ctx context.Context, s string, a ProposeArgs) (string, error) {
	f.gotSession, f.gotPropose = s, a
	if a.EndLine == 999 {
		return "", errors.New("line 999 is not in the PR's diff")
	}
	return "Recorded as proposal P-1.", nil
}

func (f *fakeHandler) PRDiff(ctx context.Context, s string, a PRDiffArgs) (string, error) {
	return "diff of " + a.Path, nil
}

func (f *fakeHandler) PRFile(ctx context.Context, s string, a PRFileArgs) (string, error) {
	return "file " + a.Path, nil
}

func setup(t *testing.T, h Handler, clientToken string) *mcp.ClientSession {
	t.Helper()
	// Unix socket paths must be short, so avoid t.TempDir's long names.
	dir, err := os.MkdirTemp("", "lgb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, sock, "secret", h)
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", fi, err)
	}
	st, ct := mcp.NewInMemoryTransports()
	go newMCPServer(newClient(sock, clientToken, "o/r/1")).Run(ctx, st)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestRoundTrip(t *testing.T) {
	h := &fakeHandler{}
	cs := setup(t, h, "secret")

	text, isErr := call(t, cs, "propose_comment", map[string]any{"path": "a.go", "side": "RIGHT", "start_line": 3, "end_line": 4, "quoted_line": "x", "severity": "minor", "body": "b", "evidence": "e"})
	if isErr || !strings.Contains(text, "P-1") || h.gotSession != "o/r/1" || h.gotPropose.EndLine != 4 {
		t.Fatalf("propose: %q err=%v session=%q args=%+v", text, isErr, h.gotSession, h.gotPropose)
	}
	text, isErr = call(t, cs, "propose_comment", map[string]any{"path": "a.go", "side": "RIGHT", "start_line": 999, "end_line": 999, "quoted_line": "x", "severity": "minor", "body": "b", "evidence": "e"})
	if !isErr || !strings.Contains(text, "not in the PR's diff") {
		t.Fatalf("invalid anchor should come back as a tool error: %q %v", text, isErr)
	}
	if text, _ := call(t, cs, "pr_diff", map[string]any{"path": "a.go"}); text != "diff of a.go" {
		t.Fatalf("pr_diff = %q", text)
	}
	if text, _ := call(t, cs, "approve", map[string]any{"tool_name": "Bash", "input": map[string]any{"command": "ls"}}); !strings.Contains(text, `"allow"`) {
		t.Fatalf("approve = %q", text)
	}
}

func TestApproveFailsClosed(t *testing.T) {
	h := &fakeHandler{approveErr: errors.New("boom")}
	cs := setup(t, h, "secret")
	text, _ := call(t, cs, "approve", map[string]any{"tool_name": "Bash", "input": map[string]any{"command": "rm -rf /"}})
	var v map[string]any
	if err := json.Unmarshal([]byte(text), &v); err != nil || v["behavior"] != "deny" {
		t.Fatalf("approve on error = %q, want deny", text)
	}
}

func TestWrongTokenIsRejected(t *testing.T) {
	h := &fakeHandler{}
	cs := setup(t, h, "wrong")
	text, isErr := call(t, cs, "pr_file", map[string]any{"path": "a.go"})
	if !isErr || !strings.Contains(text, "rejected") || h.gotSession != "" {
		t.Fatalf("wrong token: %q %v", text, isErr)
	}
	// Approve must still fail closed with a wrong token.
	text, _ = call(t, cs, "approve", map[string]any{"tool_name": "Bash", "input": map[string]any{}})
	if !strings.Contains(text, `"deny"`) {
		t.Fatalf("approve with wrong token = %q", text)
	}
}
