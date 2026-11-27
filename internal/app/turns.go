package app

import (
	"context"
	"errors"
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

const maxQuestion = 8000

type job struct {
	threadID int64
	question string // user's text
	prompt   string // message sent to the agent
	msg      *store.Message
	cancel   context.CancelFunc
	stopped  bool
}

// CreateThread starts a thread on an anchor (nil = the whole PR) and asks its first question.
func (a *App) CreateThread(ctx context.Context, ref github.PRRef, anchor *store.Anchor, question string) (*store.Thread, error) {
	ps, err := a.load(ctx, ref, false)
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
	t, err := a.cfg.Store.CreateThread(ctx, ps.key, kind, anchor)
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
	return a.ask(ctx, ps, t, question)
}

func (a *App) ask(ctx context.Context, ps *prState, t *store.Thread, question string) (*store.Message, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return nil, errf(http.StatusBadRequest, "empty", "Type a question first")
	}
	if utf8.RuneCountInString(question) > maxQuestion {
		return nil, errf(http.StatusBadRequest, "too_long", "Questions are limited to %d characters", maxQuestion)
	}
	um, err := a.cfg.Store.AddMessage(ctx, store.Message{ThreadID: t.ID, Role: "user", Text: question, Status: "done"})
	if err != nil {
		return nil, err
	}
	ps.hub.publish("message.upserted", snapshot(um))
	am, err := a.cfg.Store.AddMessage(ctx, store.Message{ThreadID: t.ID, Role: "agent", Status: "queued"})
	if err != nil {
		return nil, err
	}
	ps.hub.publish("message.upserted", snapshot(am))

	j := &job{threadID: t.ID, question: question, prompt: a.questionPrompt(ps, t, question), msg: am}
	ps.mu.Lock()
	if ps.jobs == nil {
		ps.jobs = make(chan *job, 256)
	}
	select {
	case ps.jobs <- j:
	default:
		ps.mu.Unlock()
		return nil, errf(http.StatusTooManyRequests, "queue_full", "Too many questions are waiting; wait for the agent to catch up")
	}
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
	if t.Anchor == nil || t.Anchor.FileLevel {
		if t.Anchor != nil {
			return "Question about the file " + t.Anchor.Path + ":\n" + question
		}
		return prompt.Question(nil, question)
	}
	ps.mu.Lock()
	files := ps.files
	ps.mu.Unlock()
	an := *t.Anchor
	start := an.StartLine
	if start == 0 {
		start = an.Line
	}
	sel := &prompt.Selection{Path: an.Path, Side: an.Side, StartLine: start, EndLine: an.Line}
	for _, f := range files {
		if f.Path != an.Path {
			continue
		}
		for _, h := range f.Hunks {
			in := false
			for _, l := range h.Lines {
				num := l.New
				if an.Side == string(diff.Side("LEFT")) {
					num = l.Old
				}
				if l.Kind == "del" && an.Side == "RIGHT" || l.Kind == "add" && an.Side == "LEFT" {
					if in {
						sel.Lines = append(sel.Lines, prompt.Line{Kind: string(l.Kind), Text: l.Text})
					}
					continue
				}
				if num == start {
					in = true
				}
				if in {
					sel.Lines = append(sel.Lines, prompt.Line{Number: num, Kind: string(l.Kind), Text: l.Text})
				}
				if num == an.Line {
					in = false
				}
			}
		}
	}
	return prompt.Question(sel, question)
}

// work runs a PR's queued questions one at a time.
func (a *App) work(ps *prState) {
	defer a.wg.Done()
	idle := time.NewTimer(15 * time.Minute)
	defer idle.Stop()
	for {
		var j *job
		select {
		case j = <-ps.jobs:
		case <-a.ctx.Done():
			return
		case <-idle.C:
			// Idle: stop the agent process; it resumes on the next question.
			// Retiring and taking the session happen under one lock, so a
			// question arriving now starts a new worker with a new session.
			ps.mu.Lock()
			if len(ps.queued) > 0 {
				ps.mu.Unlock()
				idle.Reset(15 * time.Minute)
				continue
			}
			ps.worker = false
			sess := ps.sess
			ps.sess = nil
			ps.mu.Unlock()
			if sess != nil {
				_ = sess.Close()
			}
			a.setAgentState(ps, "idle", "")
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
		idle.Reset(15 * time.Minute)
	}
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
// (used only if nothing streamed).
func (a *App) finish(ps *prState, m *store.Message, status, errText string, res *agent.Result) {
	c := ps.change(m, func() {
		m.Status, m.Error = status, errText
		if res != nil {
			m.CostUSD = res.CostUSD
			if strings.TrimSpace(m.Text) == "" && status == "done" {
				m.Text = res.Text
			}
		}
		for i := range m.Tools {
			if m.Tools[i].Status == "running" {
				m.Tools[i].Status = "error"
			}
		}
	})
	if err := a.cfg.Store.UpdateMessage(context.Background(), c); err != nil {
		a.log.Warn("save message", "err", err)
	}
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

	res, err := a.turn(ctx, ps, j, m)
	if errors.Is(err, agent.ErrSessionLost) {
		// The agent no longer has the session: start a new one and retry once.
		ps.closeSession()
		a.forgetSession(ps)
		res, err = a.turn(ctx, ps, j, m)
	}
	switch {
	case err != nil && ctx.Err() == nil:
		a.setAgentState(ps, "error", err.Error())
		a.finish(ps, m, "error", friendlyAgentError(a.cfg.Harness.Name(), "other", err.Error()), nil)
	case res.ErrorKind == "cancelled" || ctx.Err() != nil:
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "stopped", "Stopped", &res)
	case res.IsError:
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "error", friendlyAgentError(a.cfg.Harness.Name(), res.ErrorKind, res.Error), &res)
	default:
		a.setAgentState(ps, "idle", "")
		a.finish(ps, m, "done", "", &res)
	}
}

// turn makes sure a session exists, adds PR context when needed, and asks.
func (a *App) turn(ctx context.Context, ps *prState, j *job, m *store.Message) (agent.Result, error) {
	sess, contextMsg, err := a.session(ctx, ps)
	if err != nil {
		return agent.Result{}, err
	}
	a.setAgentState(ps, "busy", "")
	p := j.prompt
	if contextMsg != "" {
		p = contextMsg + "\n\n" + p
	}
	lastSave := time.Now()
	res, err := sess.Ask(ctx, p, func(ev agent.Event) {
		switch ev.Kind {
		case agent.TextDelta:
			ps.hub.update(func() (string, any) {
				m.Text += ev.Text
				return "message.delta", map[string]any{"messageId": m.ID, "text": ev.Text}
			})
			// This goroutine is the only writer, so reading m here is safe.
			if time.Since(lastSave) > 2*time.Second {
				lastSave = time.Now()
				_ = a.cfg.Store.UpdateMessage(context.Background(), snapshot(m))
			}
		case agent.ToolStart:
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
	})
	if err == nil && !res.IsError {
		ps.mu.Lock()
		head := ps.meta.HeadSHA
		ps.sessHead = head
		home := ps.home
		ps.mu.Unlock()
		_ = a.cfg.Store.PutAgentSession(context.Background(), store.AgentSession{PRKey: ps.key, Harness: a.cfg.Harness.ID(), SessionID: sess.ID(), Cwd: home.Dir, HeadSHA: head})
	}
	return res, err
}

// session returns the PR's live agent session (opening or resuming it) and
// the PR-context message to prepend, if the agent hasn't seen the current head.
func (a *App) session(ctx context.Context, ps *prState) (agent.Session, string, error) {
	ps.mu.Lock()
	sess, home, co, meta, files, sessHead := ps.sess, ps.home, ps.checkout, ps.meta, ps.files, ps.sessHead
	ps.mu.Unlock()

	if sess == nil {
		a.setAgentState(ps, "starting", "")
		stored, err := a.cfg.Store.AgentSession(ctx, ps.key, a.cfg.Harness.ID())
		resumeID := ""
		sessHead = ""
		if err == nil && stored.Cwd == home.Dir {
			resumeID, sessHead = stored.SessionID, stored.HeadSHA
		}
		sess, err = a.cfg.Harness.Open(ctx, agent.Spec{
			Key:          ps.key,
			ResumeID:     resumeID,
			Cwd:          home.Dir,
			Worktree:     co.Dir,
			Instructions: prompt.Instructions(ps.ref.Owner, ps.ref.Repo, ps.ref.Number, co.Dir),
			Model:        a.cfg.Model,
			Bridge:       a.cfg.BridgeCommand(ps.key),
		})
		if err != nil {
			a.setAgentState(ps, "error", err.Error())
			return nil, "", err
		}
		ps.mu.Lock()
		ps.sess, ps.sessHead = sess, sessHead
		ps.mu.Unlock()
	}
	if sessHead == meta.HeadSHA {
		return sess, "", nil
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Path
	}
	return sess, prompt.PRContext{
		Title: meta.Title, Body: meta.Body, Author: meta.Author, BaseRef: meta.BaseRef, HeadRef: meta.HeadRef,
		HeadSHA: meta.HeadSHA, MergeBase: co.MergeBase, Files: names, PreviousHead: sessHead,
	}.Message(), nil
}

func (a *App) forgetSession(ps *prState) {
	ps.mu.Lock()
	ps.sessHead = ""
	home := ps.home
	ps.mu.Unlock()
	// Store an empty session so the next open starts fresh.
	_ = a.cfg.Store.PutAgentSession(context.Background(), store.AgentSession{PRKey: ps.key, Harness: a.cfg.Harness.ID(), SessionID: "", Cwd: home.Dir + "\x00lost"})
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
		return agentName + " isn't logged in. Run its login command in a terminal (for Claude Code: claude auth login), then ask again."
	case "rate_limit":
		return agentName + " hit a usage or rate limit. Your drafts are safe; try again later. Details: " + detail
	case "overloaded":
		return agentName + "'s model service is overloaded right now. Try again in a moment."
	}
	if strings.Contains(detail, "executable file not found") {
		return agentName + " isn't installed or isn't on PATH."
	}
	return agentName + " failed: " + detail
}
