package app

import (
	"context"
	"net/http"

	"github.com/akshaysangma/lgtme/internal/github"
)

// ContinueInTerminal is called when the user copies the command that
// continues the PR's conversation in a terminal (AgentInfo.ResumeCommand).
// It stops the agent process if it's idle, so the next question asked in
// LGTMe resumes what the agent saved, turns taken in the terminal included,
// instead of carrying on from the process's older copy of the conversation.
func (a *App) ContinueInTerminal(ctx context.Context, ref github.PRRef) (AgentInfo, error) {
	ps, err := a.loaded(ctx, ref, "")
	if err != nil {
		return AgentInfo{}, err
	}
	ps.sessMu.Lock()
	ps.mu.Lock()
	if ps.current != nil || len(ps.queued)+ps.reserved > 0 {
		ps.mu.Unlock()
		ps.sessMu.Unlock()
		return AgentInfo{}, errf(http.StatusConflict, "busy", "Wait for the answer to finish, then copy the command again.")
	}
	sess := ps.sess
	ps.sess = nil
	ps.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
		// Before unlocking, as work() does: a question opening a session
		// right after must not have its "starting" overwritten.
		a.setAgentState(ps, "idle", "")
	}
	ps.sessMu.Unlock()
	return a.agentInfo(ps), nil
}
