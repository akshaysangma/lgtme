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
	gotDesign  DesignArgs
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

func (f *fakeHandler) ReportDesign(ctx context.Context, s string, a DesignArgs) (string, error) {
	f.gotSession, f.gotDesign = s, a
	if len(a.Items) == 0 {
		return "", errors.New("add at least one item")
	}
	return "Recorded the design overview.", nil
}

func setup(t *testing.T, h Handler, clientToken string) *mcp.ClientSession {
	t.Helper()
	return setupWith(t, h, clientToken, true)
}

func setupWith(t *testing.T, h Handler, clientToken string, approve bool) *mcp.ClientSession {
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
	go newMCPServer(newClient(sock, clientToken, "o/r/1"), approve).Run(ctx, st)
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

// Only Claude Code's bridge has the approve tool; other agents would list it
// to their model.
func TestApproveToolOnlyWhenAsked(t *testing.T) {
	for _, approve := range []bool{true, false} {
		tools, err := setupWith(t, &fakeHandler{}, "secret", approve).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		listed := false
		for _, tool := range tools.Tools {
			listed = listed || tool.Name == "approve"
		}
		if listed != approve {
			t.Errorf("approve=%v: approve listed = %v", approve, listed)
		}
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

func TestReportDesign(t *testing.T) {
	h := &fakeHandler{}
	cs := setup(t, h, "secret")

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	for _, tool := range tools.Tools {
		if tool.Name == "report_design" {
			b, _ := json.Marshal(tool.InputSchema)
			json.Unmarshal(b, &schema)
		}
	}
	if schema == nil {
		t.Fatal("report_design isn't listed")
	}
	req := map[string]bool{}
	for _, r := range schema["required"].([]any) {
		req[r.(string)] = true
	}
	if !req["summary"] || !req["items"] || req["flow"] || req["concerns"] {
		t.Fatalf("required = %v", schema["required"])
	}
	items := schema["properties"].(map[string]any)["items"].(map[string]any)["items"].(map[string]any)
	ireq := map[string]bool{}
	for _, r := range items["required"].([]any) {
		ireq[r.(string)] = true
	}
	for _, f := range []string{"kind", "name", "change", "path", "line"} {
		if !ireq[f] {
			t.Errorf("item field %s should be required (%v)", f, items["required"])
		}
	}
	if ireq["side"] || ireq["note"] || ireq["signature"] {
		t.Errorf("optional item fields are required: %v", items["required"])
	}
	props := items["properties"].(map[string]any)
	for field, want := range map[string]string{"kind": "type function interface flow config other", "change": "added changed removed"} {
		var got []string
		for _, v := range props[field].(map[string]any)["enum"].([]any) {
			got = append(got, v.(string))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s enum = %v, want %s", field, got, want)
		}
	}
	// Values outside the enums never reach LGTMe. Each case is invalid in one
	// field only: the schema validator reports fields in no fixed order.
	h.gotSession = ""
	bad := map[string]any{"summary": "x", "items": []any{map[string]any{"kind": "method", "name": "F", "change": "added", "path": "a.go", "line": 1}}}
	if text, isErr := call(t, cs, "report_design", bad); !isErr || h.gotSession != "" || !strings.Contains(text, "[type function interface flow config other]") {
		t.Fatalf("invalid kind: %q err=%v reached=%v", text, isErr, h.gotSession != "")
	}
	badChange := map[string]any{"summary": "x", "items": []any{map[string]any{"kind": "type", "name": "F", "change": "new", "path": "a.go", "line": 1}}}
	if text, isErr := call(t, cs, "report_design", badChange); !isErr || h.gotSession != "" || !strings.Contains(text, "[added changed removed]") {
		t.Fatalf("invalid change: %q err=%v reached=%v", text, isErr, h.gotSession != "")
	}

	args := map[string]any{
		"summary":  "Adds a retrying client.",
		"items":    []any{map[string]any{"kind": "type", "name": "RetryingClient", "change": "added", "path": "retry.go", "line": 34, "note": "wraps http.Client"}},
		"flow":     []any{map[string]any{"label": "main builds it", "path": "main.go", "line": 21}},
		"concerns": []any{"The factory has one implementation."},
	}
	text, isErr := call(t, cs, "report_design", args)
	if isErr || !strings.Contains(text, "Recorded") || h.gotSession != "o/r/1" {
		t.Fatalf("report_design: %q err=%v session=%q", text, isErr, h.gotSession)
	}
	d := h.gotDesign
	if d.Summary != "Adds a retrying client." || len(d.Items) != 1 || d.Items[0].Line != 34 || d.Items[0].Name != "RetryingClient" ||
		len(d.Flow) != 1 || d.Flow[0].Line != 21 || len(d.Concerns) != 1 {
		t.Fatalf("args = %+v", d)
	}
	text, isErr = call(t, cs, "report_design", map[string]any{"summary": "x", "items": []any{}})
	if !isErr || !strings.Contains(text, "at least one item") {
		t.Fatalf("handler errors should come back as tool errors: %q %v", text, isErr)
	}
}
