package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/gitenv"
	"github.com/akshaysangma/lgtme/internal/policy"
	"github.com/akshaysangma/lgtme/internal/store"
)

// Permission is a tool call waiting for (or decided by) the user.
type Permission struct {
	ID        string `json:"id"`
	ThreadID  int64  `json:"threadId"`
	MessageID int64  `json:"messageId"`
	Tool      string `json:"tool"`
	Summary   string `json:"summary"`
	Detail    string `json:"detail,omitempty"`   // everything being approved, untruncated
	RunsCode  bool   `json:"runsCode,omitempty"` // runs code from the PR (tests, builds)
	Reason    string `json:"reason"`
	State     string `json:"state"` // pending | allowed | denied | cancelled
	// CanRemember: the card may offer "Allow for this PR".
	CanRemember bool `json:"canRemember"`
	Remembered  bool `json:"remembered,omitempty"` // allowed for the whole PR

	prKey  string
	action string // rememberKey of the call
	answer chan bool
}

// rememberKey identifies "the same action" for "Allow for this PR": the exact
// command for Bash, the URL for WebFetch, otherwise the tool's input. The
// agent's free-text description is ignored. File writes are never remembered.
func rememberKey(tool string, input map[string]any) (string, bool) {
	switch tool {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return "", false
	case "Bash":
		cmd, _ := input["command"].(string)
		return "Bash\x00" + cmd, cmd != ""
	case "WebFetch":
		u, _ := input["url"].(string)
		return "WebFetch\x00" + u, u != ""
	}
	in := make(map[string]any, len(input))
	for k, v := range input {
		if k != "description" {
			in[k] = v
		}
	}
	b, err := json.Marshal(in) // map keys are sorted
	return tool + "\x00" + string(b), err == nil
}

const (
	permissionTimeout = 15 * time.Minute
	maxPermHistory    = 50
)

func (p *Permission) pending() bool {
	return p.State == "pending"
}

// Bridge returns the handler for the agent's MCP bridge calls.
func (a *App) Bridge() bridge.Handler { return bridgeHandler{a} }

type bridgeHandler struct{ a *App }

// workspaceFor returns the PR's checkout and agent folder; bridge calls only
// happen during turns, after the workspace is ready.
func (a *App) workspaceFor(session string) (*prState, string, string, error) {
	ps, err := a.byKey(session)
	if err != nil {
		return nil, "", "", err
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.checkout == nil || ps.home == nil {
		return nil, "", "", errors.New("the PR checkout isn't ready yet")
	}
	return ps, ps.checkout.Dir, ps.home.Dir, nil
}

func decision(allow bool, input map[string]any, message string) string {
	var b []byte
	if allow {
		if input == nil {
			input = map[string]any{}
		}
		b, _ = json.Marshal(map[string]any{"behavior": "allow", "updatedInput": input})
	} else {
		b, _ = json.Marshal(map[string]any{"behavior": "deny", "message": message})
	}
	return string(b)
}

func (h bridgeHandler) Approve(ctx context.Context, session string, args bridge.ApproveArgs) (string, error) {
	a := h.a
	ps, wt, home, err := a.workspaceFor(session)
	if err != nil {
		return decision(false, nil, err.Error()), nil
	}
	v := policy.Evaluate(policy.Request{Tool: args.ToolName, Input: args.Input, Worktree: wt, Home: home})
	a.log.Info("approve", "pr", ps.key, "tool", args.ToolName, "decision", v.Decision, "summary", v.Summary)
	switch v.Decision {
	case policy.Allow:
		return decision(true, args.Input, ""), nil
	case policy.Deny:
		return decision(false, nil, "Not allowed: "+v.Reason), nil
	}
	action, canRemember := rememberKey(args.ToolName, args.Input)
	if canRemember {
		if ok, err := a.cfg.Store.ActionAllowed(ctx, ps.key, action); err == nil && ok {
			a.log.Info("approve: allowed for this PR earlier", "pr", ps.key, "tool", args.ToolName)
			return decision(true, args.Input, ""), nil
		}
	}

	ps.mu.Lock()
	var threadID, msgID int64
	if ps.current != nil {
		threadID, msgID = ps.current.threadID, ps.current.msg.ID
	}
	ps.mu.Unlock()
	a.permMu.Lock()
	a.permN++
	p := &Permission{ID: "perm-" + strconv.FormatInt(a.permN, 10), ThreadID: threadID, MessageID: msgID, Tool: friendlyTool(args.ToolName),
		Summary: v.Summary, Detail: v.Detail, RunsCode: v.RunsCode, Reason: v.Reason, State: "pending", CanRemember: canRemember,
		prKey: ps.key, action: action, answer: make(chan bool, 1)}
	a.perms[p.ID] = p
	snap := *p
	// Permission.State is guarded by permMu, so prune under it too (ps.mu
	// inside permMu; nothing takes them the other way round).
	ps.mu.Lock()
	kept := ps.permList[:0]
	for i, q := range ps.permList {
		if q.pending() || len(ps.permList)-i <= maxPermHistory {
			kept = append(kept, q)
		}
	}
	ps.permList = append(kept, p)
	ps.mu.Unlock()
	a.permMu.Unlock()
	ps.hub.publish("permission.upserted", snap)

	allow, cancelled := false, false
	msg := "The user denied this."
	select {
	case allow = <-p.answer:
	case <-ctx.Done():
		msg = "The request was cancelled."
		cancelled = true
	case <-a.ctx.Done():
		msg = "LGTMe is shutting down."
	case <-time.After(permissionTimeout):
		msg = "No answer from the user within 15 minutes."
	}
	a.permMu.Lock()
	delete(a.perms, p.ID)
	switch {
	case allow:
		p.State = "allowed"
	case cancelled:
		p.State = "cancelled" // e.g. the user pressed Stop; they didn't deny it
	default:
		p.State = "denied"
	}
	snap = *p
	a.permMu.Unlock()
	ps.hub.publish("permission.upserted", snap)
	return decision(allow, args.Input, msg), nil
}

// AnswerPermission records the user's decision on a pending permission:
// "allow" (once), "always" (allow, and the same action for the rest of the
// PR) or "deny".
func (a *App) AnswerPermission(ctx context.Context, id, decision string) (*Permission, error) {
	a.permMu.Lock()
	p, ok := a.perms[id]
	var prKey, action string
	if ok {
		prKey, action = p.prKey, p.action
		if decision == "always" && !p.CanRemember {
			a.permMu.Unlock()
			return nil, errf(http.StatusBadRequest, "decision", "This action can't be allowed for the whole PR")
		}
	}
	a.permMu.Unlock()
	if !ok {
		return nil, errf(http.StatusNotFound, "not_found", "That request was already answered or has expired")
	}
	if decision == "always" {
		if err := a.cfg.Store.AllowAction(ctx, prKey, action); err != nil {
			return nil, err
		}
	}
	allow := decision != "deny"
	a.permMu.Lock()
	defer a.permMu.Unlock()
	select {
	case p.answer <- allow:
	default:
	}
	// Report the decision now; the event follows when the agent is told.
	snap := *p
	if snap.State == "pending" {
		snap.State = map[bool]string{true: "allowed", false: "denied"}[allow]
	}
	snap.Remembered = decision == "always"
	if decision == "always" {
		p.Remembered = true
	}
	return &snap, nil
}

var severities = map[string]bool{"blocker": true, "major": true, "minor": true, "nit": true}

func (h bridgeHandler) Propose(ctx context.Context, session string, args bridge.ProposeArgs) (string, error) {
	a := h.a
	ps, err := a.byKey(session)
	if err != nil {
		return "", err
	}
	sev := strings.ToLower(strings.TrimSpace(args.Severity))
	if !severities[sev] {
		return "", fmt.Errorf("severity must be one of blocker, major, minor, nit (got %q)", args.Severity)
	}
	body := strings.TrimSpace(args.Body)
	if body == "" || len(body) > 20000 {
		return "", errors.New("body must be non-empty and under 20,000 characters")
	}
	side := diff.Side(strings.ToUpper(strings.TrimSpace(args.Side)))
	an := diff.Anchor{Path: strings.TrimPrefix(args.Path, "./"), Side: side, Line: args.EndLine}
	if args.StartLine != 0 && args.StartLine != args.EndLine {
		an.StartSide, an.StartLine = side, args.StartLine
	}
	ps.mu.Lock()
	files, head := ps.files, ""
	if ps.meta != nil {
		head = ps.meta.HeadSHA
	}
	var threadID int64
	var msgID *int64
	if ps.current != nil {
		threadID = ps.current.threadID
		id := ps.current.msg.ID
		msgID = &id
	}
	ps.mu.Unlock()
	if err := diff.Validate(files, an, args.QuotedLine); err != nil {
		var ae *diff.AnchorError
		if errors.As(err, &ae) && ae.Suggest != nil {
			return "", fmt.Errorf("couldn't anchor the comment: %s. Did you mean %s side %s line %d? Call the tool again with the corrected anchor", ae.Reason, ae.Suggest.Path, ae.Suggest.Side, ae.Suggest.Line)
		}
		return "", fmt.Errorf("couldn't anchor the comment: %v. Anchor it to lines that appear in the PR's diff (see pr_diff)", err)
	}
	if threadID == 0 {
		t, err := a.cfg.Store.CreateThread(ctx, ps.key, "pr", nil)
		if err != nil {
			return "", err
		}
		threadID = t.ID
		ps.hub.publish("thread.upserted", t)
	}
	sa := toStoreAnchor(an)
	existing, err := a.cfg.Store.Proposals(ctx, ps.key)
	if err != nil {
		return "", err
	}
	for _, p := range existing {
		if p.Anchor == sa && p.Body == body && p.State != "dismissed" {
			return fmt.Sprintf("Already proposed as P-%d; not added again.", p.ID), nil
		}
	}
	p, err := a.cfg.Store.AddProposal(ctx, store.Proposal{ThreadID: threadID, PRKey: ps.key, Anchor: sa, Severity: sev, Body: body,
		Evidence: strings.TrimSpace(args.Evidence), QuotedLine: args.QuotedLine, CommitSHA: head, MessageID: msgID})
	if err != nil {
		return "", err
	}
	ps.hub.publish("proposal.upserted", p)
	return fmt.Sprintf("Recorded as proposal P-%d on %s line %d. The user will review it; don't repeat it or say it was posted.", p.ID, an.Path, an.Line), nil
}

const maxToolOutput = 256 << 10

func (h bridgeHandler) PRDiff(ctx context.Context, session string, args bridge.PRDiffArgs) (string, error) {
	ps, wt, _, err := h.a.workspaceFor(session)
	if err != nil {
		return "", err
	}
	ps.mu.Lock()
	mb := ps.checkout.MergeBase
	ps.mu.Unlock()
	gitArgs := []string{"-C", wt, "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv", mb, "HEAD"}
	if args.Path != "" {
		p := filepath.Clean(args.Path)
		if !filepath.IsLocal(p) {
			return "", errors.New("path must be relative to the repository root")
		}
		gitArgs = append(gitArgs, "--", p)
	}
	cmd := exec.CommandContext(ctx, "git", gitArgs...) // #nosec G204 -- fixed binary; path validated as local
	cmd.Env = gitenv.With(os.Environ(), gitenv.Hardening...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("git diff failed: %v", err)
	}
	// Read at most one byte past the limit, then stop git: a huge diff is
	// never held in memory.
	out, rerr := io.ReadAll(io.LimitReader(stdout, maxToolOutput+1))
	truncated := len(out) > maxToolOutput
	if truncated {
		_ = cmd.Process.Kill()
	}
	werr := cmd.Wait()
	if rerr != nil || werr != nil && !truncated {
		return "", fmt.Errorf("git diff failed: %v", errors.Join(rerr, werr))
	}
	if truncated {
		return string(out[:maxToolOutput]) + "\n[diff truncated; ask for a single file with path]", nil
	}
	if len(out) == 0 {
		return "No changes.", nil
	}
	return string(out), nil
}

func (h bridgeHandler) PRFile(ctx context.Context, session string, args bridge.PRFileArgs) (string, error) {
	_, wt, _, err := h.a.workspaceFor(session)
	if err != nil {
		return "", err
	}
	p := filepath.Clean(args.Path)
	if !filepath.IsLocal(p) {
		return "", errors.New("path must be relative to the repository root")
	}
	// os.Root confines access to the worktree, including through symlinks.
	root, err := os.OpenRoot(wt)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(p)
	if err != nil {
		return "", fmt.Errorf("can't open %s in the PR: %v", p, err)
	}
	defer f.Close()
	var b strings.Builder
	sc := bufio.NewScanner(io.LimitReader(f, 4<<20))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		if args.StartLine > 0 && n < args.StartLine {
			continue
		}
		if args.EndLine > 0 && n > args.EndLine {
			break
		}
		fmt.Fprintf(&b, "%6d  %s\n", n, sc.Text())
		if b.Len() > maxToolOutput {
			b.WriteString("[file truncated; ask for a line range]\n")
			break
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("can't read %s: %v", p, err)
	}
	if b.Len() == 0 {
		return "(no lines in that range)", nil
	}
	return b.String(), nil
}
