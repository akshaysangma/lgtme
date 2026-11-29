//go:build spike

// Command testbridge is a stand-in for LGTMe's MCP bridge used by the M1.5
// agent spikes. It serves approve (permission prompts), propose_comment
// (findings) and pr_diff (scoped PR reads), and logs every call as JSON lines.
//
// Environment: LGTME_SPIKE_LOG (log path), LGTME_SPIKE_DECISION (allow|deny),
// LGTME_SPIKE_WORKTREE (repo used by pr_diff).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var logMu sync.Mutex

func record(tool string, args any) {
	logMu.Lock()
	defer logMu.Unlock()
	f, err := os.OpenFile(os.Getenv("LGTME_SPIKE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(map[string]any{"tool": tool, "args": args})
	f.Write(append(b, '\n'))
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

type approveIn struct {
	ToolName  string         `json:"tool_name" jsonschema:"the tool Claude wants to use"`
	Input     map[string]any `json:"input" jsonschema:"the tool's input"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
}

type proposeIn struct {
	Path       string `json:"path" jsonschema:"file path relative to the PR worktree"`
	Side       string `json:"side" jsonschema:"RIGHT for new code, LEFT for removed code"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	QuotedLine string `json:"quoted_line" jsonschema:"exact text of end_line, used to validate the anchor"`
	Severity   string `json:"severity" jsonschema:"blocker, major, minor or nit"`
	Body       string `json:"body" jsonschema:"the review comment, written to the PR author"`
	Evidence   string `json:"evidence" jsonschema:"the code or tool output that shows the problem"`
}

type prDiffIn struct {
	Path string `json:"path,omitempty" jsonschema:"optional file path to limit the diff"`
}

func main() {
	s := mcp.NewServer(&mcp.Implementation{Name: "lgtme", Version: "spike"}, nil)

	mcp.AddTool(s, &mcp.Tool{Name: "approve", Description: "Decide whether a tool call may run."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in approveIn) (*mcp.CallToolResult, any, error) {
			record("approve", in)
			if os.Getenv("LGTME_SPIKE_DECISION") == "deny" {
				return text(`{"behavior":"deny","message":"Denied by the LGTMe spike."}`), nil, nil
			}
			b, _ := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": in.Input})
			return text(string(b)), nil, nil
		})

	var n int
	var nMu sync.Mutex
	mcp.AddTool(s, &mcp.Tool{Name: "propose_comment", Description: "Propose a review comment on the PR under review."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in proposeIn) (*mcp.CallToolResult, any, error) {
			record("propose_comment", in)
			nMu.Lock()
			n++
			id := n
			nMu.Unlock()
			return text(fmt.Sprintf("Accepted as proposal P-%d. The user will review it.", id)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "pr_diff", Description: "Show the diff of the PR under review."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in prDiffIn) (*mcp.CallToolResult, any, error) {
			record("pr_diff", in)
			args := []string{"-C", os.Getenv("LGTME_SPIKE_WORKTREE"), "diff", "HEAD~1", "HEAD"}
			if in.Path != "" {
				args = append(args, "--", in.Path)
			}
			out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
			if err != nil {
				return text("error: " + err.Error()), nil, nil
			}
			return text(string(out)), nil, nil
		})

	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
