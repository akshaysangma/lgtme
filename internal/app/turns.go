package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/prompt"
	"github.com/akshaysangma/lgtme/internal/store"
)

const (
	maxQuestion = 8000
	maxQueued   = 256 // questions waiting per PR
	idleTimeout = 15 * time.Minute
)

type job struct {
	threadID int64
	fresh    bool   // answered in a separate, one-question session (store.Thread.Fresh)
	prompt   string // message sent to the agent
	msg      *store.Message
	text     strings.Builder // streamed answer; msg.Text mirrors it
	cancel   context.CancelFunc
	stopped  bool
}

func checkQuestion(q string) (string, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return "", errf(http.StatusBadRequest, "empty", "Type a question first")
	}
	if utf8.RuneCountInString(q) > maxQuestion {
		return "", errf(http.StatusBadRequest, "too_long", "Questions are limited to %d characters", maxQuestion)
	}
	return q, nil
}

// CreateThread starts a thread on an anchor (nil = the whole PR) and asks its first question.
// seenHead is the head the user is looking at ("" to skip the check).
func (a *App) CreateThread(ctx context.Context, ref github.PRRef, anchor *store.Anchor, question, seenHead string) (*store.Thread, error) {
	return a.createThread(ctx, ref, anchor, question, seenHead, false)
}

// AskFresh asks a question in a new, separate agent session that doesn't see
// the PR's conversation, for a second opinion. The answer goes in a new
// thread marked fresh; the PR's own session is left as it is.
func (a *App) AskFresh(ctx context.Context, ref github.PRRef, anchor *store.Anchor, question, seenHead string) (*store.Thread, error) {
	return a.createThread(ctx, ref, anchor, question, seenHead, true)
}

func (a *App) createThread(ctx context.Context, ref github.PRRef, anchor *store.Anchor, question, seenHead string, fresh bool) (*store.Thread, error) {
	question, err := checkQuestion(question)
	if err != nil {
		return nil, err
	}
	ps, err := a.loaded(ctx, ref, seenHead)
	if err != nil {
		return nil, err
	}
	kind := "pr"
	if anchor != nil {
		kind = "lines"
		ps.mu.Lock()
		files := ps.files
		ps.mu.Unlock()
		if err := diff.Validate(files, toDiffAnchor(*anchor), ""); err != nil {
			return nil, errf(http.StatusBadRequest, "bad_anchor", "That selection isn't in the PR's diff: %v", err)
		}
	}
	create := a.cfg.Store.CreateThread
	if fresh {
		create = a.cfg.Store.CreateFreshThread
	}
	t, err := create(ctx, ps.key, kind, anchor)
	if err != nil {
		return nil, err
	}
	ps.hub.publish("thread.upserted", t)
	if _, err := a.ask(ctx, ps, t, question); err != nil {
		return nil, err
	}
	return a.cfg.Store.Thread(ctx, t.ID)
}

// Ask queues a follow-up question in an existing thread.
func (a *App) Ask(ctx context.Context, threadID int64, question string) (*store.Message, error) {
	ps, t, err := a.prForThread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if t.Fresh {
		return nil, errf(http.StatusBadRequest, "fresh", "A fresh-context thread takes one question. Ask AI on these lines to follow up in the PR's session")
	}
	return a.ask(ctx, ps, t, question)
}

func (a *App) ask(ctx context.Context, ps *prState, t *store.Thread, question string) (*store.Message, error) {
	return a.askWith(ctx, ps, t, question, "")
}

// askWith queues a question. agentPrompt, if set, is what the agent is sent
// instead of the question built from the thread (question is still what the
// thread shows).
func (a *App) askWith(ctx context.Context, ps *prState, t *store.Thread, question, agentPrompt string) (*store.Message, error) {
	question, err := checkQuestion(question)
	if err != nil {
		return nil, err
	}
	// Reserve a queue slot before storing anything, so a full queue leaves no orphans.
	ps.mu.Lock()
	if len(ps.queued)+ps.reserved >= maxQueued {
		ps.mu.Unlock()
		return nil, errf(http.StatusTooManyRequests, "queue_full", "Too many questions are waiting; wait for the agent to catch up")
	}
	ps.reserved++
	ps.mu.Unlock()
	release := func() {
		ps.mu.Lock()
		ps.reserved--
		ps.mu.Unlock()
	}
	um, err := a.cfg.Store.AddMessage(ctx, store.Message{ThreadID: t.ID, Role: "user", Text: question, Status: "done"})
	if err != nil {
		release()
		return nil, err
	}
	ps.hub.publish("message.upserted", snapshot(um))
	am, err := a.cfg.Store.AddMessage(ctx, store.Message{ThreadID: t.ID, Role: "agent", Status: "queued"})
	if err != nil {
		release()
		return nil, err
	}
	ps.hub.publish("message.upserted", snapshot(am))

	p := a.questionPrompt(ps, t, question)
	if len(t.Messages) > 0 {
		// The agent has seen this thread's selection already.
		p = prompt.FollowUp(threadLabel(t), question)
	}
	if agentPrompt != "" {
		p = agentPrompt
	}
	j := &job{threadID: t.ID, fresh: t.Fresh, prompt: p, msg: am}
	ps.mu.Lock()
	ps.reserved--
	if ps.jobs == nil {
		ps.jobs = make(chan *job, maxQueued)
	}
	ps.jobs <- j // can't block: the reservation guarantees room
	ps.queued = append(ps.queued, j)
	if !ps.worker {
		ps.worker = true
		a.wg.Add(1)
		go a.work(ps)
	}
	ps.mu.Unlock()
	return um, nil
}

// questionPrompt includes the selected code so the agent sees exactly what the user sees.
func (a *App) questionPrompt(ps *prState, t *store.Thread, question string) string {
	if t.Anchor == nil {
		return prompt.Question(nil, question)
	}
	if t.Anchor.FileLevel {
		return "Question about the file " + t.Anchor.Path + ":\n" + question
	}
	ps.mu.Lock()
	files := ps.files
	ps.mu.Unlock()
	an := *t.Anchor
	startSide, start := an.StartSide, an.StartLine
	if start == 0 {
		startSide, start = an.Side, an.Line
	}
	at := func(l diff.Line, side string, n int) bool {
		if side == string(diff.Left) {
			return l.Kind != diff.Add && l.Old == n
		}
		return l.Kind != diff.Del && l.New == n
	}
	sel := &prompt.Selection{Path: an.Path, Side: an.Side, StartLine: start, EndLine: an.Line}
	for _, f := range files {
		if f.Path != an.Path {
			continue
		}
		for _, h := range f.Hunks {
			in := false
			for _, l := range h.Lines {
				if !in && at(l, startSide, start) {
					in = true
				}
				if !in {
					continue
				}
				num := l.New
				if l.Kind == diff.Del {
					num = l.Old
				}
				sel.Lines = append(sel.Lines, prompt.Line{Number: num, Kind: string(l.Kind), Text: l.Text})
				if at(l, an.Side, an.Line) {
					break
				}
			}
			if in {
				break
			}
		}
	}
	return prompt.Question(sel, question)
}

// threadLabel names a thread's anchor for the agent, e.g. "a.go lines 3-5".
func threadLabel(t *store.Thread) string {
	switch {
	case t.Anchor == nil:
		return "the whole PR"
	case t.Anchor.FileLevel:
		return "the file " + t.Anchor.Path
	case t.Anchor.StartLine != 0 && t.Anchor.StartLine != t.Anchor.Line:
		return fmt.Sprintf("%s lines %d-%d", t.Anchor.Path, t.Anchor.StartLine, t.Anchor.Line)
	}
	return fmt.Sprintf("%s line %d", t.Anchor.Path, t.Anchor.Line)
}

// work runs a PR's queued questions one at a time.
func (a *App) work(ps *prState) {
	defer a.wg.Done()
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	for {
		var j *job
		select {
		case j = <-ps.jobs:
		case <-a.ctx.Done():
			return
		case <-idle.C:
			// Idle: stop the agent process; it resumes on the next question.
			// sessMu is taken first, so a new worker can't open (resume) the
			// same session until this one has fully exited.
			ps.sessMu.Lock()
			ps.mu.Lock()
			if len(ps.queued)+ps.reserved > 0 {
				ps.mu.Unlock()
				ps.sessMu.Unlock()
				idle.Reset(idleTimeout)
				continue
			}
			ps.worker = false
			sess := ps.sess
			ps.sess = nil
			ps.mu.Unlock()
			if sess != nil {
				_ = sess.Close()
				a.setAgentState(ps, "idle", "")
			}
			ps.sessMu.Unlock()
			return
		}
		ps.mu.Lock()
		if len(ps.queued) > 0 {
			ps.queued = ps.queued[1:]
		}
		stopped := j.stopped
		if !stopped {
			ps.current = j // visible to Stop from here on
		}
		ps.mu.Unlock()
		if !stopped {
			a.run(ps, j)
		}
		idle.Reset(idleTimeout)
	}
}

// segmentBreak is what goes between an answer's text so far (prev) and the
// first text the agent writes after a tool call (next), so the two are
// separate paragraphs: newlines up to a blank line, counting those already
// at the end of prev and the start of next (some harnesses add their own).
func segmentBreak(prev, next string) string {
	if prev == "" {
		return ""
	}
	have := len(prev) - len(strings.TrimRight(prev, "\n")) + len(next) - len(strings.TrimLeft(next, "\n"))
	return strings.Repeat("\n", max(0, 2-have))
}

// snapshot copies a message for publishing: the turn keeps mutating the
// original while subscribers encode what they received.
func snapshot(m *store.Message) store.Message {
	c := *m
	c.Tools = append([]store.Tool(nil), m.Tools...)
	return c
}

// change updates the message being answered and publishes it. Changes go
// through the hub so View can snapshot the message consistently with seq.
func (ps *prState) change(m *store.Message, f func()) store.Message {
	var c store.Message
	ps.hub.update(func() (string, any) {
		f()
		c = snapshot(m)
		return "message.upserted", c
	})
	return c
}

// finish ends an answer. res, when set, supplies the cost and the final text
// (used only if nothing streamed). The final state is saved before it's
// published, so a View taken in between never shows an older state for good.
func (a *App) finish(ps *prState, m *store.Message, status, errText string, res *agent.Result) {
	c := snapshot(m)
	c.Status, c.Error = status, errText
	if res != nil {
		c.CostUSD, c.Model = res.CostUSD, res.Model
		if strings.TrimSpace(c.Text) == "" && status == "done" {
			c.Text = res.Text
		}
	}
	for i := range c.Tools {
		if c.Tools[i].Status == "running" {
			c.Tools[i].Status = "error"
		}
	}
	if err := a.cfg.Store.UpdateMessage(context.Background(), c); err != nil {
		a.log.Warn("save message", "err", err)
	}
	ps.change(m, func() { *m = c })
}

func (a *App) run(ps *prState, j *job) {
	m := j.msg
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	ps.mu.Lock()
	j.cancel = cancel
	ps.current = j
	ready := ps.wsReady
	stopped := j.stopped // Stop ran before the cancel func existed
	ps.mu.Unlock()
	defer func() {
		ps.mu.Lock()
		ps.current = nil
		ps.mu.Unlock()
	}()

	if stopped {
		a.finish(ps, m, "stopped", "Stopped", nil)
		return
	}
	ps.change(m, func() { m.Status = "streaming" })

	select {
	case <-ready:
	case <-ctx.Done():
		a.finish(ps, m, "stopped", "Stopped", nil)
		return
	}
	ws := ps.workspaceInfo()
	if ws.State != "ready" {
		a.finish(ps, m, "error", "LGTMe couldn't prepare the PR checkout: "+ws.Message, nil)
		return
	}

	answer := a.sessionTurn
	if j.fresh {
		answer = a.freshTurn
	}
	res, h, err := answer(ctx, ps, j, m)
	var modelErr *agent.ModelError
	errors.As(err, &modelErr)
	switch {
	case modelErr != nil:
		a.setModelErr(ps, modelErr.Msg)
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "error", friendlyAgentError(h.Name(), "model", modelErr.Msg), nil)
	case err != nil && ctx.Err() == nil:
		kind := "other"
		if errors.Is(err, agent.ErrAgentNotFound) {
			kind = "not_found"
		}
		a.setAgentState(ps, "error", err.Error())
		a.finish(ps, m, "error", friendlyAgentError(h.Name(), kind, err.Error()), nil)
	case res.ErrorKind == "cancelled" || ctx.Err() != nil:
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "stopped", "Stopped", &res)
	case res.IsError:
		if res.ErrorKind == "model" {
			a.setModelErr(ps, res.Error)
		}
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "error", friendlyAgentError(h.Name(), res.ErrorKind, res.Error), &res)
	default:
		a.setModelErr(ps, "")
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "done", "", &res)
	}
}

// sessionTurn answers a job in the PR's session, replacing or resuming the
// session once if it was lost or its process died. A process that died after
// text or a tool streamed ends the answer instead: a retry would ask again,
// repeating the answer and its tool calls.
func (a *App) sessionTurn(ctx context.Context, ps *prState, j *job, m *store.Message) (agent.Result, agent.Harness, error) {
	text, tools := m.Text, len(m.Tools)
	untouched := func() bool { return m.Text == text && len(m.Tools) == tools }
	res, h, err := a.turn(ctx, ps, j, m)
	if errors.Is(err, agent.ErrSessionLost) {
		// The agent no longer has the session: start a new one and retry once.
		ps.closeSession()
		a.forgetSession(ps, h)
		res, h, err = a.turn(ctx, ps, j, m)
	}
	if errors.Is(err, agent.ErrSessionDead) && ctx.Err() == nil && untouched() {
		// The process died (not because the user stopped it): reopen it,
		// resuming the conversation, and retry once.
		a.log.Warn("agent process died; resuming", "pr", ps.key, "err", err)
		ps.closeSession()
		res, h, err = a.turn(ctx, ps, j, m)
	}
	var modelErr *agent.ModelError
	if err != nil && !errors.As(err, &modelErr) {
		// Whatever failed, don't reuse this process: the next question opens
		// (and resumes) a fresh one. A refused model leaves it usable.
		ps.closeSession()
	}
	return res, h, err
}

// freshTurn answers a job in a new session that hasn't seen the PR's
// conversation: the same agent, model, folders, instructions and approvals as
// the PR's session, opened for this one question and closed after it. It is
// never stored or resumed, and the PR's own session is left as it is. Fresh
// jobs run in the PR's queue like any other, so a finding or permission
// request from it lands in its thread.
func (a *App) freshTurn(ctx context.Context, ps *prState, j *job, m *store.Message) (agent.Result, agent.Harness, error) {
	h := a.useHarness()
	if err := a.ensurePRModel(ctx, ps); err != nil {
		return agent.Result{}, h, err
	}
	want := a.wantedModel(ps)
	ps.mu.Lock()
	home, co, meta, files := ps.home, ps.checkout, ps.meta, ps.files
	ps.mu.Unlock()
	a.setAgentState(ps, "starting", "")
	sess, err := h.Open(ctx, a.sessionSpec(ps, home.Dir, co.Dir, want, "", a.modeChoice(h)))
	if err != nil {
		return agent.Result{}, h, err
	}
	defer func() {
		if err := sess.Close(); err != nil {
			a.log.Warn("close fresh session", "pr", ps.key, "err", err)
		}
	}()
	a.setAgentState(ps, "busy", "")
	p := prContext(meta, co.MergeBase, files, "").Message() + "\n\n" + j.prompt
	res, err := sess.Ask(ctx, p, a.streamer(ps, j, m))
	a.noteMode(h, sess)
	if res.Model == "" {
		res.Model = want
	}
	return res, h, err
}

// turn makes sure a session exists, adds PR context when needed, and asks.
func (a *App) turn(ctx context.Context, ps *prState, j *job, m *store.Message) (agent.Result, agent.Harness, error) {
	sess, h, contextMsg, toldHead, err := a.session(ctx, ps)
	if err != nil {
		return agent.Result{}, h, err
	}
	a.setAgentState(ps, "busy", "")
	p := j.prompt
	if contextMsg != "" {
		p = contextMsg + "\n\n" + p
	}
	res, err := sess.Ask(ctx, p, a.streamer(ps, j, m))
	a.noteMode(h, sess)
	if res.Model == "" {
		// The agent didn't say: record the model LGTMe asked for.
		ps.mu.Lock()
		res.Model = ps.sessModel
		ps.mu.Unlock()
	}
	a.noteModels(h, sess)
	if err == nil && !res.IsError && toldHead != "" {
		// Record the head the agent was told about, not the current one: if the
		// head moved during the turn, the next question announces it.
		ps.mu.Lock()
		ps.sessHead = toldHead
		home := ps.home
		ps.mu.Unlock()
		_ = a.cfg.Store.PutAgentSession(context.Background(), store.AgentSession{PRKey: ps.key, Harness: h.ID(), SessionID: sess.ID(), Cwd: home.Dir, HeadSHA: toldHead})
	}
	return res, h, err
}

// streamer applies a turn's events to the message being answered.
func (a *App) streamer(ps *prState, j *job, m *store.Message) func(agent.Event) {
	lastSave := time.Now()
	afterTool := false // a tool ran since the last text
	j.text.Reset()
	j.text.WriteString(m.Text)
	return func(ev agent.Event) {
		switch ev.Kind {
		case agent.TextDelta:
			ps.hub.update(func() (string, any) {
				if afterTool {
					// Text before and after a tool call are separate paragraphs.
					ev.Text = segmentBreak(j.text.String(), ev.Text) + ev.Text
					afterTool = false
				}
				j.text.WriteString(ev.Text)
				m.Text = j.text.String()
				return "message.delta", map[string]any{"messageId": m.ID, "text": ev.Text}
			})
			// This goroutine is the only writer, so reading m here is safe.
			if time.Since(lastSave) > 2*time.Second {
				lastSave = time.Now()
				_ = a.cfg.Store.UpdateMessage(context.Background(), snapshot(m))
			}
		case agent.ToolStart:
			afterTool = true
			c := ps.change(m, func() {
				m.Tools = append(m.Tools, store.Tool{ID: ev.ToolID, Name: friendlyTool(ev.ToolName), Summary: ev.Summary, Status: "running"})
			})
			_ = a.cfg.Store.UpdateMessage(context.Background(), c)
		case agent.ToolEnd:
			c := ps.change(m, func() {
				for i := range m.Tools {
					if m.Tools[i].ID == ev.ToolID {
						m.Tools[i].Status = "done"
						if ev.Failed {
							m.Tools[i].Status = "error"
						}
					}
				}
			})
			_ = a.cfg.Store.UpdateMessage(context.Background(), c)
		case agent.Notice:
			a.log.Info("agent notice", "pr", ps.key, "text", ev.Text)
		}
	}
}

// session returns the PR's live agent session (opening or resuming it), the
// PR-context message to prepend if the agent hasn't seen the current head, and
// the head that message describes ("" when no context is sent), and the agent
// it is a session of.
func (a *App) session(ctx context.Context, ps *prState) (agent.Session, agent.Harness, string, string, error) {
	ps.sessMu.Lock()
	defer ps.sessMu.Unlock()
	h := a.useHarness()
	if err := a.ensurePRModel(ctx, ps); err != nil {
		return nil, h, "", "", err
	}
	want := a.wantedModel(ps)
	mode := a.modeChoice(h)
	agentKey := h.ID() + "\x00" + mode
	ps.mu.Lock()
	sess, home, co, meta, files, sessHead, sessModel, sessAgent := ps.sess, ps.home, ps.checkout, ps.meta, ps.files, ps.sessHead, ps.sessModel, ps.sessAgent
	ps.mu.Unlock()

	if sess != nil && sessAgent != agentKey {
		// Another agent or permission mode was chosen: reopen, resuming that
		// agent's conversation for the PR if it has one.
		a.log.Info("reopening the agent session for another agent or mode", "pr", ps.key, "agent", h.ID(), "mode", mode)
		ps.mu.Lock()
		ps.sess = nil
		ps.mu.Unlock()
		_ = sess.Close()
		sess = nil
	}
	if sess != nil && sessModel != want {
		// The model changed since the session opened: switch the running
		// session, or reopen it (resuming the conversation) with the new one.
		err := agent.ErrModelRestart
		if ms, ok := sess.(agent.ModelSetter); ok {
			err = ms.SetModel(ctx, want)
		}
		switch {
		case err == nil:
			a.log.Info("agent model switched", "pr", ps.key, "model", want)
			ps.mu.Lock()
			ps.sessModel, ps.modelErr = want, ""
			ps.mu.Unlock()
			a.noteModels(h, sess)
		case errors.Is(err, agent.ErrModelRestart):
			a.log.Info("reopening the agent session for another model", "pr", ps.key, "model", want)
			ps.mu.Lock()
			ps.sess = nil
			ps.mu.Unlock()
			_ = sess.Close()
			sess = nil
		default:
			return nil, h, "", "", err
		}
	}
	if sess == nil {
		a.setAgentState(ps, "starting", "")
		stored, err := a.cfg.Store.AgentSession(ctx, ps.key, h.ID())
		resumeID := ""
		sessHead = ""
		if err == nil && stored.Cwd == home.Dir && stored.SessionID != "" {
			resumeID, sessHead = stored.SessionID, stored.HeadSHA
		}
		sess, err = h.Open(ctx, a.sessionSpec(ps, home.Dir, co.Dir, want, resumeID, mode))
		var me *agent.ModelError
		if errors.As(err, &me) {
			return nil, h, "", "", err
		}
		if err != nil {
			a.setAgentState(ps, "error", err.Error())
			return nil, h, "", "", err
		}
		// Save the id now, so the conversation survives a stop or restart
		// before the first answer completes.
		_ = a.cfg.Store.PutAgentSession(context.Background(), store.AgentSession{PRKey: ps.key, Harness: h.ID(), SessionID: sess.ID(), Cwd: home.Dir, HeadSHA: sessHead})
		ps.mu.Lock()
		ps.sess, ps.sessHead, ps.sessModel, ps.sessAgent = sess, sessHead, want, agentKey
		ps.lastSess, ps.lastLoaded = &store.AgentSession{PRKey: ps.key, Harness: h.ID(), SessionID: sess.ID(), Cwd: home.Dir}, true
		ps.mu.Unlock()
		a.noteModels(h, sess)
		a.noteMode(h, sess)
	}
	if sessHead == meta.HeadSHA {
		return sess, h, "", "", nil
	}
	return sess, h, prContext(meta, co.MergeBase, files, sessHead).Message(), meta.HeadSHA, nil
}

// sessionSpec describes a PR's agent session: the agent's folder, the PR
// worktree, LGTMe's instructions, bridge and approvals.
func (a *App) sessionSpec(ps *prState, home, worktree, model, resumeID, mode string) agent.Spec {
	return agent.Spec{
		Key:            ps.key,
		ResumeID:       resumeID,
		Cwd:            home,
		Worktree:       worktree,
		Instructions:   prompt.Instructions(ps.ref.Owner, ps.ref.Repo, ps.ref.Number, worktree),
		Model:          model,
		PermissionMode: mode,
		Bridge:         a.cfg.BridgeCommand(ps.key),
		Approve: func(ctx context.Context, tool string, input map[string]any) (bool, string) {
			return a.approve(ctx, ps.key, tool, input)
		},
	}
}

// prContext is the PR-context message for a session that hasn't seen the
// head (previousHead: the head it was told about before, if any).
func prContext(meta *github.PR, mergeBase string, files []diff.File, previousHead string) prompt.PRContext {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Path
	}
	return prompt.PRContext{
		Title: meta.Title, Body: meta.Body, Author: meta.Author, BaseRef: meta.BaseRef, HeadRef: meta.HeadRef,
		HeadSHA: meta.HeadSHA, MergeBase: mergeBase, Files: names, PreviousHead: previousHead,
	}
}

func (a *App) forgetSession(ps *prState, h agent.Harness) {
	ps.mu.Lock()
	ps.sessHead = ""
	ps.lastSess, ps.lastLoaded = nil, true
	ps.mu.Unlock()
	_ = a.cfg.Store.DeleteAgentSession(context.Background(), ps.key, h.ID())
}

// Stop interrupts a thread's running question and drops its queued ones.
func (a *App) Stop(ctx context.Context, threadID int64) error {
	ps, _, err := a.prForThread(ctx, threadID)
	if err != nil {
		return err
	}
	ps.mu.Lock()
	var dropped []*job
	for _, j := range ps.queued {
		if j.threadID == threadID && !j.stopped {
			j.stopped = true
			dropped = append(dropped, j)
		}
	}
	var cancel context.CancelFunc
	if cur := ps.current; cur != nil && cur.threadID == threadID {
		cur.stopped = true
		cancel = cur.cancel
	}
	ps.mu.Unlock()
	for _, j := range dropped {
		a.finish(ps, j.msg, "stopped", "Stopped", nil)
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

func friendlyTool(name string) string {
	switch {
	case strings.HasPrefix(name, "mcp__lgtme__"):
		return strings.TrimPrefix(name, "mcp__lgtme__")
	case strings.HasPrefix(name, "mcp__"):
		return strings.TrimPrefix(name, "mcp__")
	}
	return name
}

func friendlyAgentError(agentName, kind, detail string) string {
	switch kind {
	case "auth":
		login := map[string]string{"Claude Code": "claude auth login", "OpenCode": "opencode auth login", "Codex": "codex login"}[agentName]
		if login == "" {
			return agentName + " isn't logged in. Run its login command in a terminal, then ask again."
		}
		return agentName + " isn't logged in. Run `" + login + "` in a terminal, then ask again."
	case "rate_limit":
		return agentName + " hit a usage or rate limit. Your drafts are safe; try again later. Details: " + detail
	case "overloaded":
		return agentName + "'s model service is overloaded right now. Try again in a moment."
	case "model":
		return agentName + " couldn't use that model. Pick another one in the model menu at the top, then ask again. Details: " + detail
	}
	if kind == "not_found" || strings.Contains(detail, "executable file not found") {
		return agentName + " isn't installed or isn't on PATH."
	}
	return agentName + " failed: " + detail
}
