package app

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

// Permission is a tool call waiting for (or decided by) the user.
type Permission struct {
	ID        string `json:"id"`
	ThreadID  int64  `json:"threadId"`
	MessageID int64  `json:"messageId"`
	Tool      string `json:"tool"`
	Summary   string `json:"summary"`
	Detail    string `json:"detail,omitempty"` // what is being approved; long content shortened (callDetail)
	State     string `json:"state"`            // pending | allowed | denied | cancelled

	prKey  string
	answer chan bool
}

const (
	permissionTimeout = 15 * time.Minute
	maxPermHistory    = 50
)

func (p *Permission) pending() bool {
	return p.State == "pending"
}

// approve asks the user whether the agent working on a PR may run a tool
// call its CLI asks about, through a pending Permission shown in the UI.
// tool and input use Claude Code's names and shapes. message explains a
// denial to the agent. Every agent harness uses it: Claude Code through the
// bridge's approve tool, the others through Spec.Approve.
func (a *App) approve(ctx context.Context, prKey, tool string, input map[string]any) (allow bool, message string) {
	ps, wt, home, err := a.workspaceFor(prKey)
	if err != nil {
		return false, err.Error()
	}
	summary, detail := describeCall(tool, input, wt, home)
	a.log.Info("approve: asking the user", "pr", ps.key, "tool", tool, "summary", summary)

	ps.mu.Lock()
	var threadID, msgID int64
	if ps.current != nil {
		threadID, msgID = ps.current.threadID, ps.current.msg.ID
	}
	ps.mu.Unlock()
	a.permMu.Lock()
	a.permN++
	p := &Permission{ID: "perm-" + strconv.FormatInt(a.permN, 10), ThreadID: threadID, MessageID: msgID, Tool: friendlyTool(tool),
		Summary: summary, Detail: detail, State: "pending", prKey: ps.key, answer: make(chan bool, 1)}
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
// "allow" (once) or "deny".
func (a *App) AnswerPermission(id, decision string) (*Permission, error) {
	a.permMu.Lock()
	defer a.permMu.Unlock()
	p, ok := a.perms[id]
	if !ok {
		return nil, errf(http.StatusNotFound, "not_found", "That request was already answered or has expired")
	}
	allow := decision == "allow"
	select {
	case p.answer <- allow:
	default:
	}
	// Report the decision now; the event follows when the agent is told.
	snap := *p
	if snap.State == "pending" {
		snap.State = map[bool]string{true: "allowed", false: "denied"}[allow]
	}
	return &snap, nil
}
