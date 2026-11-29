package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/policy"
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
	// Unseen: LGTMe can't see what the call will do (the agent sent no
	// input); it can only be allowed once.
	Unseen bool `json:"unseen,omitempty"`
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
		cmd = strings.TrimSpace(cmd)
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

// approve decides whether the agent working on a PR may run a tool call:
// LGTMe's policy first (read-only inspection is allowed, writes outside the
// PR's folders are denied), then actions the user allowed for the whole PR,
// then the user, through a pending Permission shown in the UI. tool and input
// use the policy's vocabulary (Claude Code's tool names and input shapes).
// message explains a denial to the agent. Every agent harness uses it: Claude
// Code through the bridge's approve tool, ACP agents through Spec.Approve.
func (a *App) approve(ctx context.Context, prKey, tool string, input map[string]any) (allow bool, message string) {
	ps, wt, home, err := a.workspaceFor(prKey)
	if err != nil {
		return false, err.Error()
	}
	v := policy.Evaluate(policy.Request{Tool: tool, Input: input, Worktree: wt, Home: home})
	a.log.Info("approve", "pr", ps.key, "tool", tool, "decision", v.Decision, "summary", v.Summary)
	switch v.Decision {
	case policy.Allow:
		return true, ""
	case policy.Deny:
		return false, "Not allowed: " + v.Reason
	}
	action, canRemember := rememberKey(tool, input)
	// Without the input, "the same action" would be any call to the tool.
	canRemember = canRemember && !v.Unseen
	if canRemember {
		if ok, err := a.cfg.Store.ActionAllowed(ctx, ps.key, action); err == nil && ok {
			a.permMu.Lock()
			a.allowed[ps.key+"\x00"+action] = true
			a.permMu.Unlock()
		}
	}

	ps.mu.Lock()
	var threadID, msgID int64
	if ps.current != nil {
		threadID, msgID = ps.current.threadID, ps.current.msg.ID
	}
	ps.mu.Unlock()
	a.permMu.Lock()
	// Checked under permMu: an "Allow for this PR" answered meanwhile either
	// shows here or finds this request pending and answers it.
	if canRemember && a.allowed[ps.key+"\x00"+action] {
		a.permMu.Unlock()
		a.log.Info("approve: allowed for this PR earlier", "pr", ps.key, "tool", tool)
		return true, ""
	}
	a.permN++
	p := &Permission{ID: "perm-" + strconv.FormatInt(a.permN, 10), ThreadID: threadID, MessageID: msgID, Tool: friendlyTool(tool),
		Summary: v.Summary, Detail: v.Detail, RunsCode: v.RunsCode, Reason: v.Reason, State: "pending", Unseen: v.Unseen, CanRemember: canRemember,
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

	cancelled := false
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
	if allow {
		msg = ""
	}
	return allow, msg
}

// AnswerPermission records the user's decision on a pending permission:
// "allow" (once), "always" (allow, and the same action for the rest of the
// PR) or "deny". "always" also answers the PR's other pending requests for
// the same action (the agent may ask for it again before this answer), and
// the agent is told before the rule is saved, so a slow write can't hold up
// the answer.
func (a *App) AnswerPermission(ctx context.Context, id, decision string) (*Permission, error) {
	a.permMu.Lock()
	p, ok := a.perms[id]
	if !ok {
		a.permMu.Unlock()
		return nil, errf(http.StatusNotFound, "not_found", "That request was already answered or has expired")
	}
	if decision == "always" && !p.CanRemember {
		a.permMu.Unlock()
		return nil, errf(http.StatusBadRequest, "decision", "This action can't be allowed for the whole PR")
	}
	allow := decision != "deny"
	targets := []*Permission{p}
	if decision == "always" {
		a.allowed[p.prKey+"\x00"+p.action] = true
		for _, q := range a.perms {
			if q != p && q.CanRemember && q.prKey == p.prKey && q.action == p.action {
				targets = append(targets, q)
			}
		}
	}
	for _, q := range targets {
		if decision == "always" {
			q.Remembered = true
		}
		select {
		case q.answer <- allow:
		default:
		}
	}
	// Report the decision now; the event follows when the agent is told.
	snap := *p
	if snap.State == "pending" {
		snap.State = map[bool]string{true: "allowed", false: "denied"}[allow]
	}
	prKey, action := p.prKey, p.action
	a.permMu.Unlock()
	if decision == "always" {
		if err := a.cfg.Store.AllowAction(context.WithoutCancel(ctx), prKey, action); err != nil {
			a.log.Warn("save allowed action", "pr", prKey, "err", err)
		}
	}
	return &snap, nil
}
