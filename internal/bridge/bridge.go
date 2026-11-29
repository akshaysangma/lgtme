// Package bridge connects agents to LGTMe. The agent starts `lgtme
// mcp-bridge` as a stdio MCP server; each tool call is forwarded over a
// private unix socket to the running `lgtme serve`, which validates
// findings and talks to the user.
package bridge

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const tokenHeader = "X-LGTMe-Bridge-Token" // #nosec G101 -- a header name, not a credential

// ApproveArgs is what Claude Code sends to the permission prompt tool.
type ApproveArgs struct {
	ToolName  string         `json:"tool_name" jsonschema:"the tool the agent wants to use"`
	Input     map[string]any `json:"input" jsonschema:"the tool's input"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
}

// ProposeArgs is a review comment proposed by the agent.
type ProposeArgs struct {
	Path       string `json:"path" jsonschema:"file path in the PR, relative to the repository root"`
	Side       string `json:"side" jsonschema:"RIGHT for new or unchanged lines (new line numbers), LEFT for removed lines (old line numbers)"`
	StartLine  int    `json:"start_line" jsonschema:"first line of the range (same as end_line for one line)"`
	EndLine    int    `json:"end_line" jsonschema:"last line of the range; the comment is anchored here"`
	QuotedLine string `json:"quoted_line" jsonschema:"exact text of end_line, used to check the anchor; if end_line is a few lines off, the comment is placed on the nearby line with this text"`
	Severity   string `json:"severity" jsonschema:"blocker, major, minor or nit"`
	Body       string `json:"body" jsonschema:"the review comment in Markdown, written to the PR author"`
	Evidence   string `json:"evidence" jsonschema:"the code, test output or reasoning that shows the problem"`
	Suggestion string `json:"suggestion,omitempty" jsonschema:"optional: the exact code that replaces lines start_line to end_line (side RIGHT), with their indentation and without a code fence. Only when you are sure of the exact replacement and it is small; the author can apply it on GitHub in one click"`
	SideRemark bool   `json:"side_remark,omitempty" jsonschema:"true when the issue isn't part of what the user asked about: something you noticed on the way"`
}

type PRDiffArgs struct {
	Path string `json:"path,omitempty" jsonschema:"optional file path to limit the diff to"`
}

type PRFileArgs struct {
	Path      string `json:"path" jsonschema:"file path relative to the repository root"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"optional first line (1-based)"`
	EndLine   int    `json:"end_line,omitempty" jsonschema:"optional last line"`
}

// DesignKinds and DesignChanges are the values report_design accepts for an
// item's kind and change (enums in the tool's schema).
var (
	DesignKinds   = []string{"type", "function", "interface", "flow", "config", "other"}
	DesignChanges = []string{"added", "changed", "removed"}
)

// DesignItem is one declaration in a PR's design overview.
type DesignItem struct {
	Kind      string `json:"kind" jsonschema:"what it is"`
	Name      string `json:"name" jsonschema:"the identifier as written in the code, e.g. RetryingClient or (*RetryingClient).Do; the line must contain it"`
	Change    string `json:"change" jsonschema:"what the PR does to it"`
	Path      string `json:"path" jsonschema:"file path in the PR, relative to the repository root"`
	Line      int    `json:"line" jsonschema:"line of the declaration: the new line number (side RIGHT), or the old line number with side LEFT for removed code"`
	Side      string `json:"side,omitempty" jsonschema:"RIGHT for new or unchanged lines, LEFT for removed lines; default RIGHT, or LEFT when change is removed"`
	Signature string `json:"signature,omitempty" jsonschema:"optional: the declaration on one line, e.g. a function signature or a struct's fields"`
	Note      string `json:"note,omitempty" jsonschema:"one or two sentences: what it is for and, if changed, what changed"`
}

// DesignStep is one step of the call flow a PR touches.
type DesignStep struct {
	Label string `json:"label" jsonschema:"what happens at this step, e.g. sync's main builds a RetryingClient"`
	Path  string `json:"path,omitempty" jsonschema:"optional file path where it happens, relative to the repository root"`
	Line  int    `json:"line,omitempty" jsonschema:"optional line number where it happens"`
	Side  string `json:"side,omitempty" jsonschema:"RIGHT (default) for new or unchanged lines, LEFT for removed lines"`
}

// DesignArgs is the agent's design overview of the PR.
type DesignArgs struct {
	Summary  string       `json:"summary" jsonschema:"two to four sentences on the shape of the change: what it adds or alters and how the parts fit together"`
	Items    []DesignItem `json:"items" jsonschema:"the new, changed and removed types, interfaces, functions, config and other notable declarations"`
	Flow     []DesignStep `json:"flow,omitempty" jsonschema:"optional: the call flow the change touches, in order"`
	Concerns []string     `json:"concerns,omitempty" jsonschema:"optional: design-level observations (coupling, logic in the wrong layer, needless abstraction), phrased neutrally, each citing path:line"`
}

// Handler is implemented by lgtme serve. Every method returns the text shown
// to the agent; errors are reported to the agent as tool errors.
type Handler interface {
	Approve(ctx context.Context, session string, a ApproveArgs) (string, error)
	Propose(ctx context.Context, session string, a ProposeArgs) (string, error)
	PRDiff(ctx context.Context, session string, a PRDiffArgs) (string, error)
	PRFile(ctx context.Context, session string, a PRFileArgs) (string, error)
	ReportDesign(ctx context.Context, session string, a DesignArgs) (string, error)
}

type request struct {
	Session string          `json:"session"`
	Args    json.RawMessage `json:"args"`
}

type response struct {
	Text  string `json:"text"`
	Error string `json:"error,omitempty"`
}

// Serve listens on a unix socket (mode 0600) and dispatches bridge calls.
func Serve(ctx context.Context, socketPath, token string, h Handler) error {
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		ln.Close()
		return err
	}
	mux := http.NewServeMux()
	route := func(name string, call func(ctx context.Context, session string, raw json.RawMessage) (string, error)) {
		mux.HandleFunc("POST /bridge/"+name, func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(token)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			var req request
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			text, err := call(r.Context(), req.Session, req.Args)
			resp := response{Text: text}
			if err != nil {
				resp.Error = err.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		})
	}
	route("approve", decode(h.Approve))
	route("propose_comment", decode(h.Propose))
	route("pr_diff", decode(h.PRDiff))
	route("pr_file", decode(h.PRFile))
	route("report_design", decode(h.ReportDesign))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func decode[T any](f func(context.Context, string, T) (string, error)) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, session string, raw json.RawMessage) (string, error) {
		var a T
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		return f(ctx, session, a)
	}
}

// ---- MCP side (runs inside the agent's process tree)

type client struct {
	http    *http.Client
	token   string
	session string
}

func (c *client) call(ctx context.Context, name string, args any) (string, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(request{Session: c.session, Args: raw})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://lgtme/bridge/"+name, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set(tokenHeader, c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("LGTMe isn't reachable (is `lgtme serve` running?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("LGTMe rejected the call: %s", resp.Status)
	}
	var out response
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.Error != "" {
		return "", errors.New(out.Error)
	}
	return out.Text, nil
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func errResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

// designSchema is report_design's input schema: the one inferred from
// DesignArgs, with kind and change restricted to their values.
func designSchema() *jsonschema.Schema {
	sch, err := jsonschema.For[DesignArgs](nil)
	if err != nil {
		panic(err) // a static type: fails in every test run, never in use
	}
	item := sch.Properties["items"].Items
	for name, values := range map[string][]string{"kind": DesignKinds, "change": DesignChanges} {
		for _, v := range values {
			item.Properties[name].Enum = append(item.Properties[name].Enum, v)
		}
	}
	return sch
}

// RunMCP serves the LGTMe tools over stdio until the agent closes the stream.
// approve adds the approve tool, Claude Code's --permission-prompt-tool;
// other agents would offer it to their model as an ordinary tool.
func RunMCP(ctx context.Context, socketPath, tokenFile, session string, approve bool) error {
	tok, err := os.ReadFile(tokenFile) // #nosec G304 -- path passed by LGTMe in the agent's MCP config
	if err != nil {
		return fmt.Errorf("read bridge token: %w", err)
	}
	return newMCPServer(newClient(socketPath, strings.TrimSpace(string(tok)), session), approve).Run(ctx, &mcp.StdioTransport{})
}

func newClient(socketPath, token, session string) *client {
	return &client{
		token:   token,
		session: session,
		http: &http.Client{
			// Approvals wait for the user, so allow long calls.
			Timeout: 30 * time.Minute,
			Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socketPath)
			}},
		},
	}
}

func newMCPServer(c *client, approve bool) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "lgtme", Version: "1"}, nil)
	if approve {
		mcp.AddTool(s, &mcp.Tool{Name: "approve", Description: "Asks the user to allow a tool call. Not for direct use."},
			func(ctx context.Context, _ *mcp.CallToolRequest, a ApproveArgs) (*mcp.CallToolResult, any, error) {
				text, err := c.call(ctx, "approve", a)
				if err != nil {
					// Fail closed: deny when the user can't be asked.
					b, _ := json.Marshal(map[string]any{"behavior": "deny", "message": "LGTMe couldn't ask the user: " + err.Error()})
					return textResult(string(b)), nil, nil
				}
				return textResult(text), nil, nil
			})
	}
	mcp.AddTool(s, &mcp.Tool{Name: "propose_comment", Description: "Propose a review comment on the PR under review. " +
		"Use only for issues worth raising with the author (correctness, security, data, clear simplifications), not style nits unless asked. " +
		"The user decides whether to post it. Anchor it to lines in the PR's diff; quoted_line must be the exact text of end_line. " +
		"Add suggestion only when you are confident of the exact replacement code for the anchored lines and it is small (a few lines); otherwise describe the fix in body. " +
		"For an issue you noticed that isn't part of the user's question, propose it with side_remark set to true rather than only mentioning it in your answer. " +
		"Propose every verified issue you mention instead of asking whether to; the user dismisses what they don't want."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a ProposeArgs) (*mcp.CallToolResult, any, error) {
			text, err := c.call(ctx, "propose_comment", a)
			if err != nil {
				return errResult(err), nil, nil
			}
			return textResult(text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "pr_diff", Description: "Show the PR's changes (merge base to head), optionally for one file. Read-only."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a PRDiffArgs) (*mcp.CallToolResult, any, error) {
			text, err := c.call(ctx, "pr_diff", a)
			if err != nil {
				return errResult(err), nil, nil
			}
			return textResult(text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "pr_file", Description: "Read a file as it is in the PR's head commit, with line numbers. Read-only."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a PRFileArgs) (*mcp.CallToolResult, any, error) {
			text, err := c.call(ctx, "pr_file", a)
			if err != nil {
				return errResult(err), nil, nil
			}
			return textResult(text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "report_design", InputSchema: designSchema(), Description: "Report the design of the PR under review, so the user sees its shape before reading the lines: " +
		"a short summary, the new, changed and removed types, interfaces and function signatures (each anchored to its declaration in the PR's diff), " +
		"the call flow the change touches, and any design-level concerns. Read the code first; be factual. Call it once per request; a new call replaces the earlier overview."},
		func(ctx context.Context, _ *mcp.CallToolRequest, a DesignArgs) (*mcp.CallToolResult, any, error) {
			text, err := c.call(ctx, "report_design", a)
			if err != nil {
				return errResult(err), nil, nil
			}
			return textResult(text), nil, nil
		})
	return s
}
