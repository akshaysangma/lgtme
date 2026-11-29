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
	// sessionMode, if set, is the session mode (OpenCode: the agent) the
	// session must run in, chosen through the "mode" config option: the
	// permission rules LGTMe relies on are only guaranteed for it.
	sessionMode string
	// cancelGrace is how long a cancelled turn may take to end before the
	// process is killed.
	cancelGrace time.Duration
	// modelFlag: args already carry spec.Model (Gemini CLI's --model), so the
	// model isn't set over ACP when the session opens, and a session that
	// can't switch live is restarted with the new flag instead.
	modelFlag bool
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
	var info acp.SessionInfo
	s.canResume = init.Supports("resume") || init.AgentCapabilities.LoadSession
	if s.spec.ResumeID == "" {
		info, err = s.c.NewSession(sctx, p)
		if err != nil {
			return s.openErr("session/new", err)
		}
		s.id = info.SessionID
	} else {
		p.SessionID = s.spec.ResumeID
		switch {
		case init.Supports("resume"):
			info, err = s.c.ResumeSession(sctx, p, false)
		case init.AgentCapabilities.LoadSession:
			// session/load replays the history first; nobody is subscribed
			// yet, so the replay is dropped.
			info, err = s.c.ResumeSession(sctx, p, true)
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
	if err := s.ensureMode(sctx, info.ConfigOptions); err != nil {
		return err
	}
	if m, ok := info.Model(); ok {
		s.models, s.haveModels = m, true
		// A new session starts on the agent's own default, unless a --model
		// flag chose another.
		if s.spec.ResumeID == "" && (s.spec.Model == "" || !s.cfg.modelFlag) {
			s.defaultModel = m.Current
		}
	}
	if s.spec.Model != "" && !s.cfg.modelFlag && (!s.haveModels || s.models.Current != s.spec.Model) {
		if err := s.setModel(sctx, s.spec.Model); err != nil {
			return s.modelErr(s.spec.Model, err)
		}
	}
	return nil
}

// ensureMode makes the session run in cfg.sessionMode. A new session
// should already (OpenCode's default_agent); a resumed one keeps the mode it
// was created with, so it's switched. If the agent reports no mode option,
// there's nothing to check.
func (s *acpSession) ensureMode(ctx context.Context, opts []acp.ConfigOption) error {
	want := s.cfg.sessionMode
	if want == "" {
		return nil
	}
	o, ok := modeOption(opts)
	if !ok {
		s.log.Warn("the agent reports no session mode; can't check it runs LGTMe's", "want", want)
		return nil
	}
	if o.Current() == want {
		return nil
	}
	s.log.Info("switching the session to LGTMe's mode", "session", s.id, "from", o.Current(), "to", want)
	got, err := s.c.SetConfigOption(ctx, s.id, o.ID, want)
	if err != nil {
		return fmt.Errorf("%s couldn't switch to LGTMe's %q agent, whose permission rules make it ask before acting: %w", s.cfg.name, want, err)
	}
	if o, ok := modeOption(got); ok && o.Current() != want {
		return fmt.Errorf("%s runs the %q agent instead of LGTMe's %q, whose permission rules make it ask before acting", s.cfg.name, o.Current(), want)
	}
	return nil
}

// modeOption finds the session mode selector: a select option with
// category "mode", else one with id "mode".
func modeOption(opts []acp.ConfigOption) (acp.ConfigOption, bool) {
	pick := -1
	for i, o := range opts {
		if o.Type != "select" {
			continue
		}
		if o.Category == "mode" {
			return o, true
		}
		if o.ID == "mode" && pick < 0 {
			pick = i
		}
	}
	if pick < 0 {
		return acp.ConfigOption{}, false
	}
	return opts[pick], true
}

// errNoLiveSwitch: the agent has no way to change a running session's model.
var errNoLiveSwitch = errors.New("the agent can't change the model of a running session")

func methodNotFound(err error) bool {
	var re *acp.RPCError
	return errors.As(err, &re) && re.Code == acp.CodeMethodNotFound
}

// setModel switches the session's model over ACP: session/set_config_option
// when the agent reports a model config option (or nothing), else the
// unstable session/set_model.
func (s *acpSession) setModel(ctx context.Context, model string) error {
	s.mu.Lock()
	ms, have := s.models, s.haveModels
	s.mu.Unlock()
	if !have || ms.ConfigID != "" {
		id := ms.ConfigID
		if id == "" {
			id = "model"
		}
		opts, err := s.c.SetConfigOption(ctx, s.id, id, model)
		if err == nil {
			s.mu.Lock()
			if m, ok := acp.ModelOption(opts); ok {
				s.models, s.haveModels = m, true
			} else {
				s.models.Current = model
			}
			s.mu.Unlock()
			return nil
		}
		if !methodNotFound(err) {
			return err
		}
	}
	err := s.c.SetModel(ctx, s.id, model)
	if methodNotFound(err) {
		s.mu.Lock()
		s.noLive = true
		s.mu.Unlock()
		return errNoLiveSwitch
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.models.Current = model
	s.mu.Unlock()
	return nil
}

// SetModel switches the model for the next questions. "" is the agent's own
// default, when the agent reported it; otherwise (and when the agent can't
// switch a running session but takes --model) the session must be reopened.
func (s *acpSession) SetModel(ctx context.Context, model string) error {
	if !s.turnMu.TryLock() {
		return ErrBusy
	}
	defer s.turnMu.Unlock()
	s.mu.Lock()
	if model == "" {
		model = s.defaultModel
	}
	s.mu.Unlock()
	if model == "" {
		return ErrModelRestart
	}
	ctx, cancel := context.WithTimeout(ctx, acpInitTimeout)
	defer cancel()
	err := s.setModel(ctx, model)
	if errors.Is(err, errNoLiveSwitch) && s.cfg.modelFlag {
		return ErrModelRestart
	}
	if err != nil {
		return s.modelErr(model, err)
	}
	return nil
}

// modelErr explains a failed switch. Refusals become *ModelError; a dead
// process or a timeout stays what it is.
func (s *acpSession) modelErr(model string, err error) error {
	var re *acp.RPCError
	switch {
	case errors.Is(err, errNoLiveSwitch):
		return &ModelError{Model: model, Msg: s.cfg.name + " can't change models from LGTMe"}
	case errors.As(err, &re):
		return &ModelError{Model: model, Msg: fmt.Sprintf("%s refused the model %q: %s", s.cfg.name, model, re.Message)}
	case errors.Is(err, acp.ErrExited):
		return fmt.Errorf("%w: %w", ErrSessionDead, err)
	}
	return fmt.Errorf("%s couldn't switch to the model %q: %w", s.cfg.name, model, err)
}

// Models reports the models the agent listed for this session.
func (s *acpSession) Models() Models {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Models{Current: s.models.Current, Default: s.defaultModel}
	for _, o := range s.models.Available {
		out.Available = append(out.Available, Model{ID: o.Value, Name: o.Name, Description: o.Description})
	}
	switch {
	case s.haveModels && !s.noLive:
		out.Switch = SwitchLive
	case s.cfg.modelFlag && s.canResume:
		out.Switch = SwitchResume
	case s.cfg.modelFlag:
		out.Switch = SwitchNew
	case s.noLive:
		out.Switch = SwitchNone
	}
	// A select config option takes only its listed values; the unstable
	// models object (Gemini CLI) takes any name the agent knows.
	out.Custom = out.Switch != SwitchNone && (!s.haveModels || s.models.ConfigID == "")
	return out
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
	canResume    bool   // the agent can resume or load sessions

	mu        sync.Mutex
	turnCtx   context.Context // the running turn's context, for permission prompts
	denied    bool            // a permission was refused during this turn
	cost      float64         // the session's total cost so far, as last reported
	costKnown bool            // cost is a valid baseline (false for a resumed session until reported)

	models       acp.ModelState // as the agent last reported them
	haveModels   bool
	defaultModel string // the agent's own default ("" unknown)
	noLive       bool   // the agent has no session/set_config_option or session/set_model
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
	tool, input := policyCall(req.ToolCall, s.spec.Cwd)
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
		case "config_option_update":
			if m, ok := acp.ModelOption(u.ConfigOptions); ok {
				s.mu.Lock()
				s.models, s.haveModels = m, true
				s.mu.Unlock()
			}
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
		name, sum := displayCall(*c, s.spec.Cwd)
		on(Event{Kind: ToolStart, ToolID: c.ID, ToolName: name, Summary: sum})
	}
	if finished && !t.ended {
		t.ended = true
		on(Event{Kind: ToolEnd, ToolID: c.ID, Failed: c.Status == "failed"})
	}
}

func (s *acpSession) result(ctx context.Context, pr acp.PromptResult, err error, text string, cost float64, denied bool, on func(Event)) (Result, error) {
	s.mu.Lock()
	out := Result{Text: text, CostUSD: cost, Model: s.models.Current}
	s.mu.Unlock()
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
