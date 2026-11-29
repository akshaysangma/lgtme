package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/akshaysangma/lgtme/internal/acp"
)

// acpAgent is what differs between agents LGTMe drives over ACP.
type acpAgent struct {
	name   string // display name, for errors
	binary string
	args   []string
	env    []string
	log    *slog.Logger
	// toolPrefix is how the agent names LGTMe's MCP tools to the model
	// (OpenCode: "lgtme_pr_diff"); the instructions are written with
	// Claude Code's names (mcp__lgtme__pr_diff).
	toolPrefix  string
	renameTools bool // rename even when toolPrefix is ""
	// mode is the permission mode reported to the UI ("default" asks).
	mode string
	// cancelGrace is how long a cancelled turn may take to end before the
	// process is killed.
	cancelGrace time.Duration
}

const (
	acpInitTimeout    = time.Minute
	acpSessionTimeout = 2 * time.Minute // session/new starts MCP servers
	acpCancelGrace    = 5 * time.Second
)

// openACP starts the agent, opens (or resumes) a session with LGTMe's MCP
// bridge, and returns it.
func openACP(ctx context.Context, cfg acpAgent, spec Spec) (Session, error) {
	if len(spec.Bridge) == 0 {
		return nil, errors.New("no MCP bridge command")
	}
	if cfg.cancelGrace == 0 {
		cfg.cancelGrace = acpCancelGrace
	}
	log := cfg.log
	if log == nil {
		log = slog.Default()
	}
	s := &acpSession{cfg: cfg, spec: spec, log: log, costKnown: spec.ResumeID == ""}
	s.closeCtx, s.closeCancel = context.WithCancel(context.Background())
	c, err := acp.Start(acp.Options{
		Binary: cfg.binary, Args: cfg.args, Dir: spec.Cwd, Env: cfg.env, Logger: log,
		Permission: s.permission,
	})
	if errors.Is(err, acp.ErrNotFound) {
		s.closeCancel()
		return nil, fmt.Errorf("%w: %w", ErrAgentNotFound, err)
	}
	if err != nil {
		s.closeCancel()
		return nil, err
	}
	s.c = c
	if err := s.open(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.instructions = spec.Instructions
	if cfg.toolPrefix != "" || cfg.renameTools {
		s.instructions = strings.ReplaceAll(s.instructions, "mcp__lgtme__", cfg.toolPrefix)
	}
	return s, nil
}

func (s *acpSession) open(ctx context.Context) error {
	ictx, cancel := context.WithTimeout(ctx, acpInitTimeout)
	defer cancel()
	init, err := s.c.Initialize(ictx)
	if err != nil {
		return s.openErr("initialize", err)
	}
	p := acp.SessionParams{
		Cwd:        s.spec.Cwd,
		MCPServers: []acp.MCPServer{{Name: "lgtme", Command: s.spec.Bridge[0], Args: s.spec.Bridge[1:], Env: []acp.EnvVar{}}},
	}
	if init.Supports("additionalDirectories") && s.spec.Worktree != "" {
		// Sent in full on every new, resumed or loaded session: each
		// request replaces the session's list.
		p.AdditionalDirectories = []string{s.spec.Worktree}
	}
	sctx, cancel2 := context.WithTimeout(ctx, acpSessionTimeout)
	defer cancel2()
	if s.spec.ResumeID == "" {
		s.id, err = s.c.NewSession(sctx, p)
		if err != nil {
			return s.openErr("session/new", err)
		}
	} else {
		p.SessionID = s.spec.ResumeID
		switch {
		case init.Supports("resume"):
			err = s.c.ResumeSession(sctx, p, false)
		case init.AgentCapabilities.LoadSession:
			// session/load replays the history first; nobody is subscribed
			// yet, so the replay is dropped.
			err = s.c.ResumeSession(sctx, p, true)
		default:
			return ErrSessionLost
		}
		var re *acp.RPCError
		if errors.As(err, &re) && re.Code == acp.CodeInvalidParams {
			// Unknown session, or one that belongs to another folder.
			s.log.Info("agent can't resume the session; starting a new one", "session", p.SessionID, "err", err)
			return ErrSessionLost
		}
		if err != nil {
			return s.openErr("resume", err)
		}
		s.id = s.spec.ResumeID
	}
	if s.spec.Model != "" {
		err := s.c.Call(sctx, "session/set_config_option", map[string]any{"sessionId": s.id, "configId": "model", "value": s.spec.Model}, nil)
		var re *acp.RPCError
		if errors.As(err, &re) && re.Code == acp.CodeMethodNotFound {
			err = s.c.Call(sctx, "session/set_model", map[string]any{"sessionId": s.id, "modelId": s.spec.Model}, nil)
		}
		if err != nil {
			return fmt.Errorf("%s couldn't switch to model %q: %w", s.cfg.name, s.spec.Model, err)
		}
	}
	return nil
}

func (s *acpSession) openErr(step string, err error) error {
	var re *acp.RPCError
	switch {
	case errors.As(err, &re) && re.Code == acp.CodeAuthRequired:
		return fmt.Errorf("%s isn't logged in (%s): %w", s.cfg.name, step, err)
	case errors.Is(err, acp.ErrExited):
		return fmt.Errorf("%w: %w", ErrSessionDead, err)
	}
	return fmt.Errorf("%s %s: %w", s.cfg.name, step, err)
}

type acpSession struct {
	cfg  acpAgent
	spec Spec
	log  *slog.Logger
	c    *acp.Client
	id   string

	closeCtx    context.Context // ends when the session is closed
	closeCancel context.CancelFunc

	turnMu       sync.Mutex
	instructions string // sent with the first question, then cleared

	mu        sync.Mutex
	turnCtx   context.Context // the running turn's context, for permission prompts
	denied    bool            // a permission was refused during this turn
	cost      float64         // the session's total cost so far, as last reported
	costKnown bool            // cost is a valid baseline (false for a resumed session until reported)
}

func (s *acpSession) ID() string { return s.id }

// PermissionMode is the permission mode the session runs in.
func (s *acpSession) PermissionMode() string { return s.cfg.mode }

func (s *acpSession) Close() error {
	s.closeCancel()
	if s.c == nil {
		return nil
	}
	return s.c.Close()
}

// permission answers session/request_permission through LGTMe's approval
// (policy, then the user). LGTMe never picks "always": the agent would save
// the rule in the user's project; "Allow for this PR" is LGTMe's own.
func (s *acpSession) permission(req acp.PermissionRequest) acp.PermissionOutcome {
	s.mu.Lock()
	ctx := s.turnCtx
	s.mu.Unlock()
	if ctx == nil {
		ctx = s.closeCtx // e.g. a sub-agent still working after the turn ended
	}
	tool, input := policyCall(req.ToolCall, s.spec.Cwd, s.spec.Worktree)
	allow, msg := false, "LGTMe can't ask for approval in this session."
	if s.spec.Approve != nil {
		allow, msg = s.spec.Approve(ctx, tool, input)
	}
	s.log.Info("agent permission", "session", s.id, "tool", tool, "allow", allow, "message", msg)
	if allow {
		if id, ok := req.Option("allow_once"); ok {
			return acp.Selected(id)
		}
		return acp.Cancelled
	}
	if ctx.Err() != nil {
		return acp.Cancelled
	}
	s.mu.Lock()
	s.denied = true
	s.mu.Unlock()
	if id, ok := req.Option("reject_once"); ok {
		return acp.Selected(id)
	}
	return acp.Cancelled
}

// queue hands updates from the reader goroutine to the turn without ever
// blocking the reader.
type queue struct {
	mu     sync.Mutex
	items  []acp.Update
	notify chan struct{}
}

func (q *queue) push(u acp.Update) {
	q.mu.Lock()
	q.items = append(q.items, u)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *queue) take() []acp.Update {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.items
	q.items = nil
	return items
}

type toolState struct {
	call           acp.ToolCall
	started, ended bool
}

func (s *acpSession) Ask(ctx context.Context, prompt string, on func(Event)) (Result, error) {
	if !s.turnMu.TryLock() {
		return Result{}, ErrBusy
	}
	defer s.turnMu.Unlock()
	if on == nil {
		on = func(Event) {}
	}
	if err := s.c.Err(); err != nil {
		return Result{IsError: true, ErrorKind: "session_dead", Error: err.Error()}, fmt.Errorf("%w: %w", ErrSessionDead, err)
	}
	var blocks []acp.ContentBlock
	if s.instructions != "" {
		// ACP has no standard system prompt: the instructions go with the
		// first question of each process, as context for the model only.
		blocks = append(blocks, acp.ContentBlock{Type: "text", Text: s.instructions, Annotations: &acp.Annotations{Audience: []string{"assistant"}}})
	}
	blocks = append(blocks, acp.ContentBlock{Type: "text", Text: prompt})

	tctx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()
	s.mu.Lock()
	s.turnCtx, s.denied = tctx, false
	baseCost, baseKnown := s.cost, s.costKnown
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turnCtx = nil
		s.mu.Unlock()
	}()

	q := &queue{notify: make(chan struct{}, 1)}
	unsub := s.c.Subscribe(s.id, q.push)
	defer unsub()

	type promptRes struct {
		r   acp.PromptResult
		err error
	}
	resCh := make(chan promptRes, 1)
	go func() {
		r, err := s.c.Prompt(s.closeCtx, s.id, blocks)
		resCh <- promptRes{r, err}
	}()

	var text strings.Builder
	tools := map[string]*toolState{}
	toolSince := false // a tool ran since the last text: start a new paragraph
	handle := func(u acp.Update) {
		if _, child := u.Meta["opencode/child-session"]; child {
			return // sub-agent internals stay hidden, as with Claude Code
		}
		switch u.Kind {
		case "agent_message_chunk":
			if u.Text != "" {
				d := u.Text
				if toolSince && text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
					d = "\n\n" + d
				}
				toolSince = false
				text.WriteString(d)
				on(Event{Kind: TextDelta, Text: d})
			}
		case "tool_call", "tool_call_update":
			s.toolEvent(tools, *u.ToolCall, on)
			toolSince = true
		case "usage_update":
			if u.Cost != nil {
				s.mu.Lock()
				s.cost, s.costKnown = *u.Cost, true
				s.mu.Unlock()
			}
		case "session_info_update":
			if r, ok := u.Meta["opencode/retry"]; ok && string(r) != "null" {
				var retry struct {
					Attempt int `json:"attempt"`
				}
				_ = json.Unmarshal(r, &retry)
				on(Event{Kind: Notice, Text: fmt.Sprintf("The model API is busy; retrying (attempt %d)…", retry.Attempt)})
			}
		}
	}
	done := tctx.Done()
	var deadline <-chan time.Time
	for {
		select {
		case <-q.notify:
			for _, u := range q.take() {
				handle(u)
			}
		case <-done:
			s.log.Info("cancelling turn", "session", s.id)
			_ = s.c.Cancel(s.id)
			done = nil
			deadline = time.After(s.cfg.cancelGrace)
		case <-deadline:
			s.c.Kill()
			err := fmt.Errorf("%w: %s did not stop within %s of a cancel and was killed", ErrSessionDead, s.cfg.name, s.cfg.cancelGrace)
			return Result{Text: text.String(), IsError: true, ErrorKind: "session_dead", Error: err.Error()}, err
		case pr := <-resCh:
			// Updates sent before the response are already queued.
			for _, u := range q.take() {
				handle(u)
			}
			s.mu.Lock()
			cost := 0.0
			if baseKnown && s.costKnown {
				cost = s.cost - baseCost
			}
			denied := s.denied
			s.mu.Unlock()
			s.instructions = ""
			return s.result(ctx, pr.r, pr.err, text.String(), cost, denied, on)
		}
	}
}

func (s *acpSession) toolEvent(tools map[string]*toolState, u acp.ToolCall, on func(Event)) {
	t := tools[u.ID]
	if t == nil {
		t = &toolState{}
		tools[u.ID] = t
	}
	c := &t.call
	c.ID = u.ID
	for dst, src := range map[*string]string{&c.Name: u.Name, &c.Title: u.Title, &c.Kind: u.Kind, &c.Status: u.Status} {
		if src != "" {
			*dst = src
		}
	}
	if len(u.RawInput) > 0 {
		c.RawInput = u.RawInput
	}
	if len(u.Locations) > 0 {
		c.Locations = u.Locations
	}
	finished := c.Status == "completed" || c.Status == "failed"
	// Agents fill in the input as the call starts (OpenCode's pending call
	// carries only its working folder), so wait for that.
	if !t.started && (finished || c.Status == "in_progress") {
		t.started = true
		name, sum := displayCall(*c, s.spec.Cwd, s.spec.Worktree)
		on(Event{Kind: ToolStart, ToolID: c.ID, ToolName: name, Summary: sum})
	}
	if finished && !t.ended {
		t.ended = true
		on(Event{Kind: ToolEnd, ToolID: c.ID, Failed: c.Status == "failed"})
	}
}

func (s *acpSession) result(ctx context.Context, pr acp.PromptResult, err error, text string, cost float64, denied bool, on func(Event)) (Result, error) {
	out := Result{Text: text, CostUSD: cost}
	var re *acp.RPCError
	switch {
	case err == nil:
	case errors.Is(err, acp.ErrExited), errors.Is(err, context.Canceled) && s.closeCtx.Err() != nil:
		out.IsError, out.ErrorKind, out.Error = true, "session_dead", err.Error()
		return out, fmt.Errorf("%w: %w", ErrSessionDead, err)
	case errors.As(err, &re):
		if re.Code == acp.CodeInvalidParams && strings.Contains(strings.ToLower(re.Message), "session not found") {
			return Result{IsError: true, ErrorKind: "session_lost"}, ErrSessionLost
		}
		out.IsError, out.ErrorKind, out.Error = true, classifyRPC(re), re.Message
		return out, nil
	default:
		out.IsError, out.ErrorKind, out.Error = true, "other", err.Error()
		return out, err
	}
	switch pr.StopReason {
	case "end_turn", "":
	case "cancelled":
		switch {
		case ctx.Err() != nil:
			out.IsError, out.ErrorKind, out.Error = true, "cancelled", "Stopped"
		case denied:
			// OpenCode ends the turn when a permission is refused.
			note := "_(Stopped because an action was denied. Ask again to continue.)_"
			if strings.TrimSpace(text) != "" {
				note = "\n\n" + note
			}
			on(Event{Kind: TextDelta, Text: note})
			out.Text += note
		default:
			out.IsError, out.ErrorKind, out.Error = true, "other", s.cfg.name+" stopped the answer"
		}
	case "max_tokens":
		out.IsError, out.ErrorKind, out.Error = true, "other", "the answer hit the model's output limit"
	case "max_turn_requests":
		out.IsError, out.ErrorKind, out.Error = true, "other", "the answer hit the agent's limit on steps per question"
	case "refusal":
		out.IsError, out.ErrorKind, out.Error = true, "other", "the model refused to answer"
	}
	return out, nil
}

// classifyRPC maps a failed prompt to Result.ErrorKind. OpenCode puts the
// provider's errorName and HTTP status in the error's data.
func classifyRPC(re *acp.RPCError) string {
	if re.Code == acp.CodeAuthRequired {
		return "auth"
	}
	var d struct {
		ErrorName string `json:"errorName"`
		Status    int    `json:"status"`
	}
	_ = json.Unmarshal(re.Data, &d)
	name := strings.ToLower(d.ErrorName + " " + re.Message)
	switch {
	case d.Status == 401 || d.Status == 403 || strings.Contains(name, "auth"):
		return "auth"
	case d.Status == 429 || strings.Contains(name, "rate") && strings.Contains(name, "limit"), strings.Contains(name, "quota"):
		return "rate_limit"
	case d.Status == 503 || d.Status == 529 || strings.Contains(name, "overload"):
		return "overloaded"
	}
	return "other"
}
