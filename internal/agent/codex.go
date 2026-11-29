package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"github.com/akshaysangma/lgtme/internal/buildinfo"
	"github.com/akshaysangma/lgtme/internal/codexapp"
)

// Codex drives the OpenAI Codex CLI through `codex app-server`, its native
// JSON-RPC protocol (https://github.com/openai/codex/tree/main/codex-rs/app-server).
type Codex struct {
	Binary string // default "codex"
	Log    *slog.Logger
	// AlwaysAsk makes LGTMe ask before actions even if the user's Codex is
	// set to a mode that doesn't (LGTME_ALWAYS_ASK=1).
	AlwaysAsk bool
}

// Codex's own variables and the model-provider credentials it may use.
var codexEnvKeep = []string{"CODEX_", "OPENAI_", "AZURE_OPENAI_", "AWS_"}

func (c *Codex) Name() string { return "Codex" }
func (c *Codex) ID() string   { return "codex" }

// codexLoginHint is the error shown when Codex has no login.
const codexLoginHint = "Codex isn't logged in. Run `codex login` in a terminal, then ask again."

const (
	// codexStartTimeout bounds the handshake and thread start (which waits for
	// MCP servers to start).
	codexStartTimeout = 2 * time.Minute
	// codexInterruptGrace is how long a turn waits for Codex to end it after
	// turn/interrupt before the process is killed.
	codexInterruptGrace = 5 * time.Second
)

// codexArgs are the app-server arguments: LGTMe's MCP bridge as the server
// "lgtme", whose tools run without asking. The bridge's `approve` tool
// is Claude Code's permission hook and isn't exposed to Codex.
func codexArgs(spec Spec) []string {
	args := []string{"app-server"}
	if len(spec.Bridge) == 0 {
		return args
	}
	return append(args,
		"-c", "mcp_servers.lgtme.command="+tomlString(spec.Bridge[0]),
		"-c", "mcp_servers.lgtme.args="+tomlStrings(spec.Bridge[1:]),
		"-c", "mcp_servers.lgtme.enabled_tools="+tomlStrings([]string{"propose_comment", "pr_diff", "pr_file", "report_design"}),
		"-c", `mcp_servers.lgtme.default_tools_approval_mode="approve"`,
	)
}

// tomlString quotes s as a TOML basic string (JSON's escapes are a subset).
func tomlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func tomlStrings(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = tomlString(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func (c *Codex) Open(ctx context.Context, spec Spec) (Session, error) {
	log := c.Log
	if log == nil {
		log = slog.Default()
	}
	s := &codexSession{
		log:       log.With("agent", "codex"),
		cwd:       spec.Cwd,
		roots:     codexRoots(spec.Cwd, spec.Worktree),
		approve:   spec.Approve,
		files:     map[string][]codexChange{},
		approvals: map[string]context.CancelFunc{},
		grace:     codexInterruptGrace,
	}
	conn, err := codexapp.Start(codexapp.Options{
		Binary:  c.Binary,
		Args:    codexArgs(spec),
		Dir:     spec.Cwd,
		Env:     agentEnv(os.Environ(), codexEnvKeep),
		Handler: s.handle,
		Observe: s.observe,
		Logger:  s.log,
	})
	if errors.Is(err, codexapp.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", ErrAgentNotFound, err)
	}
	if err != nil {
		return nil, err
	}
	s.conn = conn
	sctx, cancel := context.WithTimeout(ctx, codexStartTimeout)
	defer cancel()
	if err := s.start(sctx, spec, c.AlwaysAsk); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

type codexSession struct {
	conn    *codexapp.Conn
	log     *slog.Logger
	cwd     string
	roots   []codexRoot // the agent folder and the worktree, for mapping Codex's paths
	approve func(ctx context.Context, tool string, input map[string]any) (bool, string)
	grace   time.Duration

	threadID string
	mode     string

	turnMu   sync.Mutex
	loggedIn bool // guarded by turnMu after start
	// stale means the process must be replaced before the next question
	// (Codex reads its login at startup); guarded by turnMu.
	stale bool

	mu        sync.Mutex
	model     string                        // the thread's model, as Codex last reported it
	want      string                        // the model to send with the next turn/start ("" = keep)
	models    []Model                       // from model/list
	defModel  string                        // model/list's default
	turnCtx   context.Context               // running turn, for approvals; nil between turns
	files     map[string][]codexChange      // proposed file changes by item id
	approvals map[string]context.CancelFunc // pending approvals by request id
}

func (s *codexSession) ID() string             { return s.threadID }
func (s *codexSession) PermissionMode() string { return s.mode }
func (s *codexSession) Close() error           { return s.conn.Close() }

// codexMode is the user's own approval and sandbox setting for the folder.
type codexMode struct {
	approval    string          // "" if unset or not a plain string (granular)
	approvalRaw json.RawMessage // as configured, for passing back
	sandbox     string
}

type codexModeConfig struct {
	ApprovalPolicy json.RawMessage `json:"approval_policy"`
	SandboxMode    string          `json:"sandbox_mode"`
}

func (m *codexMode) apply(c codexModeConfig) {
	if len(c.ApprovalPolicy) > 0 && string(c.ApprovalPolicy) != "null" {
		m.approvalRaw = c.ApprovalPolicy
		m.approval = ""
		_ = json.Unmarshal(c.ApprovalPolicy, &m.approval)
	}
	if c.SandboxMode != "" {
		m.sandbox = c.SandboxMode
	}
}

// userMode reads the user's effective Codex settings as seen from the
// working folder (config.toml in CODEX_HOME, the active profile, and trusted
// project layers), the way Codex itself resolves them.
func (s *codexSession) userMode(ctx context.Context) codexMode {
	var resp struct {
		Config struct {
			codexModeConfig
			Profile  string                     `json:"profile"`
			Profiles map[string]codexModeConfig `json:"profiles"`
		} `json:"config"`
	}
	var m codexMode
	if err := s.conn.Call(ctx, "config/read", map[string]any{"cwd": s.cwd}, &resp); err != nil {
		s.log.Warn("couldn't read the Codex configuration; LGTMe will ask before actions", "err", err)
		return m
	}
	m.apply(resp.Config.codexModeConfig)
	if p, ok := resp.Config.Profiles[resp.Config.Profile]; ok && resp.Config.Profile != "" {
		m.apply(p)
	}
	return m
}

// checkLogin reports whether Codex has credentials (or needs none). If it
// can't tell, it says yes and lets the turn report the problem.
func (s *codexSession) checkLogin(ctx context.Context) bool {
	var resp struct {
		Account            json.RawMessage `json:"account"`
		RequiresOpenaiAuth bool            `json:"requiresOpenaiAuth"`
	}
	if err := s.conn.Call(ctx, "account/read", map[string]any{"refreshToken": false}, &resp); err != nil {
		s.log.Warn("couldn't read the Codex account", "err", err)
		return true
	}
	return !resp.RequiresOpenaiAuth || len(resp.Account) > 0 && string(resp.Account) != "null"
}

func (s *codexSession) start(ctx context.Context, spec Spec, alwaysAsk bool) error {
	client := map[string]any{"name": "lgtme", "title": "LGTMe", "version": buildinfo.Version}
	var init struct {
		UserAgent string `json:"userAgent"`
	}
	if err := s.conn.Call(ctx, "initialize", map[string]any{"clientInfo": client}, &init); err != nil {
		return s.startErr("initialize", err)
	}
	if err := s.conn.Notify("initialized", nil); err != nil {
		return s.startErr("initialized", err)
	}
	user := s.userMode(ctx)
	s.loggedIn = s.checkLogin(ctx)

	// The user's own mode applies: if their Codex never asks or runs with
	// full access, LGTMe doesn't add prompts. Otherwise (or with AlwaysAsk)
	// pin "untrusted" (every command asks, so it goes to LGTMe's policy,
	// then the user, unless one of the user's own Codex rules allows it) and
	// a read-only sandbox, which can read the PR worktree but write nothing.
	respect := !alwaysAsk && (user.approval == "never" || user.sandbox == "danger-full-access")
	if !respect {
		if err := checkCodexVersion(init.UserAgent); err != nil {
			return err
		}
		if _, ok := codexVersion(init.UserAgent); !ok {
			s.log.Warn("couldn't tell the Codex version; older versions than "+codexMinVersion+" run some commands without asking", "userAgent", init.UserAgent)
		}
	}
	params := map[string]any{"cwd": spec.Cwd}
	if respect {
		if user.approvalRaw != nil {
			params["approvalPolicy"] = user.approvalRaw
		}
		if user.sandbox != "" {
			params["sandbox"] = user.sandbox
		}
	} else {
		params["approvalPolicy"] = "untrusted"
		params["sandbox"] = "read-only"
	}
	if spec.Instructions != "" {
		params["developerInstructions"] = spec.Instructions
	}
	if spec.Model != "" {
		params["model"] = spec.Model
	}
	method := "thread/start"
	if spec.ResumeID != "" {
		method = "thread/resume"
		params["threadId"] = spec.ResumeID
		params["excludeTurns"] = true
	}
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		ApprovalPolicy     json.RawMessage       `json:"approvalPolicy"`
		Sandbox            struct{ Type string } `json:"sandbox"`
		InstructionSources []string              `json:"instructionSources"`
		Model              string                `json:"model"`
	}
	if err := s.conn.Call(ctx, method, params, &resp); err != nil {
		var rerr *codexapp.RPCError
		if spec.ResumeID != "" && errors.As(err, &rerr) && (rerr.Code == codexapp.CodeInvalidRequest || rerr.Code == codexapp.CodeInvalidParams) {
			// e.g. "no rollout found for thread id …", or a thread saved
			// with another model provider.
			s.log.Info("codex can't resume the thread", "thread", spec.ResumeID, "err", rerr)
			return fmt.Errorf("%w: %s", ErrSessionLost, rerr.Message)
		}
		return s.startErr(method, err)
	}
	if resp.Thread.ID == "" {
		return fmt.Errorf("codex %s returned no thread id", method)
	}
	s.threadID = resp.Thread.ID
	s.model = resp.Model
	s.listModels(ctx)
	s.mode = "default"
	if respect {
		var approval string
		_ = json.Unmarshal(resp.ApprovalPolicy, &approval)
		switch {
		case resp.Sandbox.Type == "dangerFullAccess":
			s.mode = "bypassPermissions"
		case approval == "never":
			s.mode = "dontAsk"
		}
	}
	s.log.Info("codex thread ready", "thread", s.threadID, "resumed", spec.ResumeID != "", "model", s.model,
		"mode", s.mode, "approval", string(resp.ApprovalPolicy), "sandbox", resp.Sandbox.Type,
		"instructions", resp.InstructionSources, "loggedIn", s.loggedIn)
	return nil
}

// codexMinVersion is the oldest Codex LGTMe asks before actions with.
// Before 0.149.0, the "untrusted" approval policy ran Codex's own list of
// "known safe" commands (cat, ls, rg, git show…) without asking, and the
// read-only sandbox lets them read any file on disk (~/.ssh, ~/.config/gh…).
// Since then, every command asks unless the user's own rules allow it.
const codexMinVersion = "0.149.0"

var codexVersionRE = regexp.MustCompile(`^[^/\s]+/(\d+)\.(\d+)\.(\d+)`)

// codexVersion reads the version from initialize's userAgent
// ("<originator>/<version> (<os>…) …").
func codexVersion(userAgent string) ([3]int, bool) {
	m := codexVersionRE.FindStringSubmatch(userAgent)
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

// checkCodexVersion refuses a Codex older than codexMinVersion (one whose
// version can't be read is let through).
func checkCodexVersion(userAgent string) error {
	v, ok := codexVersion(userAgent)
	if !ok {
		return nil
	}
	minV, _ := codexVersion("codex/" + codexMinVersion)
	for i := range v {
		if v[i] != minV[i] {
			if v[i] < minV[i] {
				return fmt.Errorf("this Codex CLI (%d.%d.%d) runs some commands without asking, and they can read any file on disk; "+
					"update Codex to %s or later to review with it", v[0], v[1], v[2], codexMinVersion)
			}
			return nil
		}
	}
	return nil
}

// listModels reads Codex's model picker list (model/list, every page). A
// failure leaves the list empty: any name can still be typed.
func (s *codexSession) listModels(ctx context.Context) {
	var models []Model
	def, cursor := "", ""
	for page := 0; page < 10; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var resp struct {
			Data []struct {
				ID          string `json:"id"`
				Model       string `json:"model"`
				DisplayName string `json:"displayName"`
				Description string `json:"description"`
				Hidden      bool   `json:"hidden"`
				IsDefault   bool   `json:"isDefault"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := s.conn.Call(ctx, "model/list", params, &resp); err != nil {
			s.log.Info("couldn't list Codex's models; names can still be typed", "err", err)
			return
		}
		for _, m := range resp.Data {
			id := m.Model
			if id == "" {
				id = m.ID
			}
			if m.Hidden || id == "" {
				continue
			}
			models = append(models, Model{ID: id, Name: m.DisplayName, Description: m.Description})
			if m.IsDefault {
				def = id
			}
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = *resp.NextCursor
	}
	s.mu.Lock()
	s.models, s.defModel = models, def
	s.mu.Unlock()
}

// Models lists Codex's models. A switch is live: turn/start takes the model
// for that turn and the ones after it, in the same thread.
func (s *codexSession) Models() Models {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Models{Available: s.models, Current: s.model, Default: s.defModel, Custom: true, Switch: SwitchLive}
}

// SetModel makes the next turn (and the ones after it) use model. "" is
// Codex's default from model/list; if that isn't known, the thread must be
// reopened without a model.
func (s *codexSession) SetModel(_ context.Context, model string) error {
	if !s.turnMu.TryLock() {
		return ErrBusy
	}
	defer s.turnMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if model == "" {
		model = s.defModel
	}
	if model == "" {
		return ErrModelRestart
	}
	s.want = model
	if model == s.model {
		s.want = ""
	}
	return nil
}

func (s *codexSession) startErr(step string, err error) error {
	if errors.Is(err, codexapp.ErrClosed) && strings.Contains(s.conn.Stderr(), "unrecognized subcommand") {
		return fmt.Errorf("this Codex CLI has no `codex app-server`; update Codex: %w", err)
	}
	return fmt.Errorf("codex %s: %w", step, err)
}

func (s *codexSession) Ask(ctx context.Context, prompt string, on func(Event)) (Result, error) {
	if !s.turnMu.TryLock() {
		return Result{}, ErrBusy
	}
	defer s.turnMu.Unlock()
	if err := s.conn.Err(); err != nil {
		return deadResult("", err)
	}
	if s.stale {
		return deadResult("", errors.New("restarting Codex so it picks up your login"))
	}
	if !s.loggedIn {
		if s.loggedIn = s.checkLogin(ctx); !s.loggedIn {
			s.stale = true
			return Result{IsError: true, ErrorKind: "auth", Error: codexLoginHint}, nil
		}
	}
	s.drain()

	turnCtx, endTurn := context.WithCancel(context.Background())
	s.mu.Lock()
	s.turnCtx = turnCtx
	s.mu.Unlock()
	defer func() {
		endTurn()
		s.mu.Lock()
		s.turnCtx = nil
		clear(s.files)
		s.mu.Unlock()
	}()

	// Not cancelled with ctx: once sent, the turn may have started, and it
	// must be interrupted (below) rather than abandoned.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	var start struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	input := []map[string]any{{"type": "text", "text": prompt}}
	params := map[string]any{"threadId": s.threadID, "input": input}
	s.mu.Lock()
	want := s.want
	s.mu.Unlock()
	if want != "" {
		// Kept by Codex for later turns too.
		params["model"] = want
	}
	if err := s.conn.Call(sctx, "turn/start", params, &start); err != nil {
		if e := s.conn.Err(); e != nil {
			return deadResult("", e)
		}
		var rerr *codexapp.RPCError
		if want != "" && errors.As(err, &rerr) && (rerr.Code == codexapp.CodeInvalidRequest || rerr.Code == codexapp.CodeInvalidParams) {
			return Result{IsError: true, ErrorKind: "model", Error: rerr.Message}, nil
		}
		return Result{IsError: true, ErrorKind: "other", Error: err.Error()}, fmt.Errorf("codex turn/start: %w", err)
	}
	t := &codexTurn{s: s, id: start.Turn.ID, on: on, streamed: map[string]bool{}, tools: map[string]bool{}}
	res, err := t.run(ctx)
	s.mu.Lock()
	if want != "" && s.want == want && err == nil && res.ErrorKind != "model" {
		s.model, s.want = want, ""
	}
	res.Model = s.model
	if t.rerouted != "" {
		// Codex answered this turn with another model.
		res.Model = t.rerouted
	}
	s.mu.Unlock()
	return res, err
}

// deadResult reports that the process is gone; reopening resumes the thread.
func deadResult(text string, err error) (Result, error) {
	return Result{Text: text, IsError: true, ErrorKind: "session_dead", Error: err.Error()}, fmt.Errorf("%w: %w", ErrSessionDead, err)
}

// drain discards notifications that arrived between turns.
func (s *codexSession) drain() {
	for {
		n, ok := s.conn.Pop()
		if !ok {
			return
		}
		s.log.Debug("discarding codex notification between turns", "method", n.Method)
	}
}

// codexTurn follows one turn's notifications.
type codexTurn struct {
	s        *codexSession
	id       string
	on       func(Event)
	text     strings.Builder
	lastItem string          // agent message item the text came from last
	streamed map[string]bool // agent message items that sent deltas
	tools    map[string]bool // tool items announced with ToolStart
	rerouted string          // the model Codex rerouted this turn to (model/rerouted)
}

func (t *codexTurn) run(ctx context.Context) (Result, error) {
	s := t.s
	done := ctx.Done()
	var deadline <-chan time.Time
	for {
		for {
			n, ok := s.conn.Pop()
			if !ok {
				break
			}
			if res, fin := t.note(n); fin {
				return res, nil
			}
		}
		select {
		case <-s.conn.Ready():
		case <-s.conn.Done():
			if n, ok := s.conn.Pop(); ok {
				// Read what the process wrote before it exited.
				if res, fin := t.note(n); fin {
					return res, nil
				}
				continue
			}
			return deadResult(t.text.String(), s.conn.Err())
		case <-done:
			s.log.Info("interrupting codex turn", "turn", t.id, "reason", ctx.Err())
			done = nil
			deadline = time.After(s.grace)
			go func() {
				// ctx is already cancelled; the interrupt must still be sent.
				ictx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.grace)
				defer cancel()
				if err := s.conn.Call(ictx, "turn/interrupt", map[string]any{"threadId": s.threadID, "turnId": t.id}, nil); err != nil {
					s.log.Warn("codex turn/interrupt failed", "err", err)
				}
			}()
		case <-deadline:
			err := fmt.Errorf("%w: codex did not stop within %s of an interrupt and was killed", codexapp.ErrClosed, s.grace)
			s.conn.Kill(err)
			return deadResult(t.text.String(), err)
		}
	}
}

type codexTurnError struct {
	Message           string          `json:"message"`
	CodexErrorInfo    json.RawMessage `json:"codexErrorInfo"`
	AdditionalDetails string          `json:"additionalDetails"`
}

type codexChange struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
	Kind struct {
		Type     string `json:"type"`
		MovePath string `json:"move_path"`
	} `json:"kind"`
}

type codexItem struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Text      string          `json:"text"`
	Command   string          `json:"command"`
	Status    string          `json:"status"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Error     json.RawMessage `json:"error"`
	Changes   []codexChange   `json:"changes"`
	Query     string          `json:"query"`
}

// note handles one notification; fin reports that the turn ended.
func (t *codexTurn) note(n codexapp.Notification) (res Result, fin bool) {
	var p struct {
		ThreadID  string          `json:"threadId"`
		TurnID    string          `json:"turnId"`
		ItemID    string          `json:"itemId"`
		Delta     string          `json:"delta"`
		Item      codexItem       `json:"item"`
		Error     json.RawMessage `json:"error"` // shape depends on the method
		WillRetry bool            `json:"willRetry"`
		Turn      struct {
			ID     string          `json:"id"`
			Status string          `json:"status"`
			Error  *codexTurnError `json:"error"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(n.Params, &p); err != nil {
		t.s.log.Warn("unparseable codex notification", "method", n.Method, "err", err)
		return Result{}, false
	}
	// Sub-agent threads and other turns stay hidden.
	if p.ThreadID != t.s.threadID || p.TurnID != "" && p.TurnID != t.id {
		return Result{}, false
	}
	switch n.Method {
	case "item/agentMessage/delta":
		t.streamed[p.ItemID] = true
		t.addText(p.ItemID, p.Delta)
	case "item/started":
		t.toolStart(p.Item)
	case "item/completed":
		if p.Item.Type == "agentMessage" && !t.streamed[p.Item.ID] {
			t.addText(p.Item.ID, p.Item.Text)
		}
		t.toolEnd(p.Item)
	case "error":
		var e codexTurnError
		if p.WillRetry && json.Unmarshal(p.Error, &e) == nil {
			t.on(Event{Kind: Notice, Text: "The model API had a problem; retrying (" + e.Message + ")…"})
		}
	case "model/rerouted":
		var r struct {
			ToModel string `json:"toModel"`
		}
		if json.Unmarshal(n.Params, &r) == nil && r.ToModel != "" {
			t.rerouted = r.ToModel
			t.on(Event{Kind: Notice, Text: "Codex answered with " + r.ToModel + " instead"})
		}
	case "turn/completed":
		if p.Turn.ID != t.id {
			return Result{}, false
		}
		return t.finish(p.Turn.Status, p.Turn.Error), true
	}
	return Result{}, false
}

func (t *codexTurn) addText(item, d string) {
	if d == "" {
		return
	}
	if item != t.lastItem {
		// Separate agent messages (Codex writes one between tool calls).
		if cur := t.text.String(); cur != "" && !strings.HasSuffix(cur, "\n\n") {
			sep := "\n\n"
			if strings.HasSuffix(cur, "\n") {
				sep = "\n"
			}
			t.text.WriteString(sep)
			t.on(Event{Kind: TextDelta, Text: sep})
		}
		t.lastItem = item
	}
	t.text.WriteString(d)
	t.on(Event{Kind: TextDelta, Text: d})
}

func (t *codexTurn) toolStart(it codexItem) {
	var name, summary string
	switch it.Type {
	case "commandExecution":
		name = "Bash"
		in, _ := json.Marshal(map[string]string{"command": shellScript(it.Command)})
		summary = ToolSummary(name, in)
	case "mcpToolCall":
		name = "mcp__" + it.Server + "__" + it.Tool
		summary = ToolSummary(name, it.Arguments)
	case "fileChange":
		name = "Edit"
		paths := make([]string, len(it.Changes))
		for i, c := range it.Changes {
			paths[i] = c.Path
		}
		summary = strings.Join(paths, ", ")
	case "webSearch":
		name = "WebSearch"
		in, _ := json.Marshal(map[string]string{"query": it.Query})
		summary = ToolSummary(name, in)
	default:
		return
	}
	t.tools[it.ID] = true
	t.on(Event{Kind: ToolStart, ToolID: it.ID, ToolName: name, Summary: summary})
}

func (t *codexTurn) toolEnd(it codexItem) {
	if !t.tools[it.ID] {
		return
	}
	delete(t.tools, it.ID)
	failed := it.Status == "failed" || it.Status == "declined" || len(it.Error) > 0 && string(it.Error) != "null"
	t.on(Event{Kind: ToolEnd, ToolID: it.ID, Failed: failed})
}

func (t *codexTurn) finish(status string, terr *codexTurnError) Result {
	out := Result{Text: t.text.String()}
	switch status {
	case "completed":
		return out
	case "interrupted":
		out.IsError, out.ErrorKind, out.Error = true, "cancelled", "Stopped"
		return out
	}
	out.IsError, out.ErrorKind = true, "other"
	if terr != nil {
		out.Error = terr.Message
		if terr.AdditionalDetails != "" {
			out.Error += ": " + terr.AdditionalDetails
		}
		out.ErrorKind = classifyCodex(terr.CodexErrorInfo)
	}
	if out.Error == "" {
		out.Error = "the turn ended with status " + status
	}
	if out.ErrorKind == "auth" {
		out.Error = codexLoginHint + " (" + out.Error + ")"
		// Codex reads its login at startup: start a new process next time.
		t.s.stale = true
	}
	return out
}

// classifyCodex maps a turn error's codexErrorInfo to a Result.ErrorKind.
func classifyCodex(info json.RawMessage) string {
	var name string
	if json.Unmarshal(info, &name) == nil {
		switch name {
		case "unauthorized":
			return "auth"
		case "usageLimitExceeded", "rateLimitExceeded", "sessionBudgetExceeded",
			"apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded":
			return "rate_limit"
		case "serverOverloaded", "internalServerError":
			return "overloaded"
		case "modelNotFound":
			return "model"
		}
		return "other"
	}
	// {"httpConnectionFailed": {"httpStatusCode": 401}} and similar.
	var obj map[string]struct {
		HTTPStatusCode *int `json:"httpStatusCode"`
	}
	if json.Unmarshal(info, &obj) == nil {
		for _, v := range obj {
			switch code := v.HTTPStatusCode; {
			case code == nil:
			case *code == 401:
				return "auth"
			case *code == 429:
				return "rate_limit"
			case *code >= 500:
				return "overloaded"
			}
		}
	}
	return "other"
}

// observe runs on the reader goroutine for every notification (see
// codexapp.Options.Observe), before approval requests that refer to it.
func (s *codexSession) observe(n codexapp.Notification) {
	switch n.Method {
	case "item/started", "item/completed":
		var p struct {
			Item codexItem `json:"item"`
		}
		if json.Unmarshal(n.Params, &p) != nil || p.Item.Type != "fileChange" {
			return
		}
		s.mu.Lock()
		if n.Method == "item/started" {
			s.files[p.Item.ID] = p.Item.Changes
		} else {
			delete(s.files, p.Item.ID)
		}
		s.mu.Unlock()
	case "mcpServer/startupStatus/updated":
		var p struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(n.Params, &p) == nil && p.Status == "failed" {
			s.log.Warn("codex couldn't start an MCP server", "server", p.Name, "err", p.Error)
		}
	case "serverRequest/resolved":
		// Codex no longer needs the answer (e.g. the turn was interrupted).
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(n.Params, &p) != nil {
			return
		}
		s.mu.Lock()
		cancel := s.approvals[string(p.RequestID)]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

var (
	codexAccept  = map[string]any{"decision": "accept"}
	codexDecline = map[string]any{"decision": "decline"}
)

// handle answers Codex's requests: approvals go to LGTMe (Spec.Approve);
// anything else is declined.
func (s *codexSession) handle(ctx context.Context, req codexapp.Request) (any, *codexapp.RPCError) {
	switch req.Method {
	case "item/commandExecution/requestApproval":
		return s.approveCommand(ctx, req)
	case "item/fileChange/requestApproval":
		return s.approveFileChange(ctx, req)
	case "item/permissions/requestApproval":
		return s.approvePermissions(ctx, req)
	case "mcpServer/elicitation/request":
		return map[string]any{"action": "decline", "content": nil}, nil
	case "execCommandApproval", "applyPatchApproval": // v1 API, not used by v2 threads
		return map[string]any{"decision": "denied"}, nil
	}
	s.log.Warn("unsupported codex request", "method", req.Method)
	return nil, &codexapp.RPCError{Code: codexapp.CodeMethodNotFound, Message: "LGTMe doesn't support " + req.Method}
}

// approvalContext is cancelled when the turn ends, the connection closes or
// Codex withdraws the request.
func (s *codexSession) approvalContext(ctx context.Context, id json.RawMessage) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	key := string(id)
	s.mu.Lock()
	turn := s.turnCtx
	s.approvals[key] = cancel
	s.mu.Unlock()
	stop := func() bool { return false }
	if turn != nil {
		stop = context.AfterFunc(turn, cancel)
	}
	return ctx, func() {
		stop()
		cancel()
		s.mu.Lock()
		delete(s.approvals, key)
		s.mu.Unlock()
	}
}

// ask runs one action past LGTMe. Without an approval handler, everything
// that needs approval is declined.
func (s *codexSession) ask(ctx context.Context, tool string, input map[string]any) bool {
	if s.approve == nil {
		s.log.Warn("no approval handler; declining", "tool", tool)
		return false
	}
	ok, msg := s.approve(ctx, tool, input)
	if !ok {
		// Codex's approval answers carry no message, so the agent only
		// learns that the action was declined.
		s.log.Info("codex action declined", "tool", tool, "message", msg)
	}
	return ok
}

func invalidParams(err error) *codexapp.RPCError {
	return &codexapp.RPCError{Code: codexapp.CodeInvalidParams, Message: err.Error()}
}

func (s *codexSession) approveCommand(ctx context.Context, req codexapp.Request) (any, *codexapp.RPCError) {
	var p struct {
		Command *string `json:"command"`
		Cwd     string  `json:"cwd"`
		Reason  string  `json:"reason"`
		Network *struct {
			Host     string `json:"host"`
			Protocol string `json:"protocol"`
		} `json:"networkApprovalContext"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, invalidParams(err)
	}
	actx, done := s.approvalContext(ctx, req.ID)
	defer done()
	var tool string
	var input map[string]any
	switch {
	case p.Network != nil:
		url := p.Network.Host
		if p.Network.Protocol == "http" || p.Network.Protocol == "https" {
			url = p.Network.Protocol + "://" + url
		}
		tool, input = "WebFetch", map[string]any{"url": url}
	case p.Command != nil && strings.TrimSpace(*p.Command) != "":
		tool, input = "Bash", map[string]any{"command": s.policyCommand(*p.Command, p.Cwd)}
		if p.Cwd != "" {
			input["cwd"] = s.local(p.Cwd)
		}
		if p.Reason != "" {
			input["description"] = p.Reason
		}
	default:
		return codexDecline, nil
	}
	if s.ask(actx, tool, input) {
		return codexAccept, nil
	}
	return codexDecline, nil
}

// policyCommand turns a command as Codex runs it (`bash -lc '<script>'` in
// some folder) into the script LGTMe's policy checks, which assumes it starts
// in the agent's folder.
func (s *codexSession) policyCommand(cmd, cwd string) string {
	script := shellScript(cmd)
	if cwd == "" || filepath.Clean(cwd) == filepath.Clean(s.cwd) {
		return script
	}
	cwd = s.local(cwd)
	if cwd == filepath.Clean(s.cwd) {
		return script
	}
	q, err := syntax.Quote(cwd, syntax.LangBash)
	if err != nil {
		return cmd // unquotable folder: the policy asks about the raw command
	}
	return "cd " + q + " && " + script
}

// shellScript returns the script of `bash -lc '<script>'` (or sh/zsh, -c),
// the way Codex runs commands, or cmd unchanged if it isn't one.
func shellScript(cmd string) string {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
	if err != nil || len(f.Stmts) != 1 {
		return cmd
	}
	st := f.Stmts[0]
	call, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || st.Negated || st.Background || st.Coprocess || len(st.Redirs) > 0 || len(call.Assigns) > 0 || len(call.Args) != 3 {
		return cmd
	}
	words := make([]string, 3)
	for i, w := range call.Args {
		if words[i], ok = plainWord(w); !ok {
			return cmd
		}
	}
	switch filepath.Base(words[0]) {
	case "bash", "sh", "zsh":
	default:
		return cmd
	}
	if words[1] != "-c" && words[1] != "-lc" {
		return cmd
	}
	return words[2]
}

// plainWord returns a word's value if it involves only quoting, no expansion.
func plainWord(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "\\$*?[]{}~`") {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok || strings.ContainsAny(l.Value, "\\$`") {
					return "", false
				}
				b.WriteString(l.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

func (s *codexSession) abs(base, p string) string {
	if !filepath.IsAbs(p) {
		if base == "" {
			base = s.cwd
		}
		p = filepath.Join(base, p)
	}
	return s.local(p)
}

// codexRoot is a folder as LGTMe names it and with symlinks resolved.
type codexRoot struct{ given, real string }

func codexRoots(dirs ...string) []codexRoot {
	var roots []codexRoot
	for _, d := range dirs {
		if d != "" && filepath.IsAbs(d) {
			roots = append(roots, codexRoot{filepath.Clean(d), resolvePath(filepath.Clean(d))})
		}
	}
	return roots
}

// local returns the absolute path p in LGTMe's spelling: Codex may report
// paths with symlinks resolved (macOS's /var is /private/var), which LGTMe's
// policy would otherwise see as outside the agent folder and the worktree.
func (s *codexSession) local(p string) string {
	p = filepath.Clean(p)
	for _, r := range s.roots {
		if within(r.given, p) {
			return p
		}
	}
	real := resolvePath(p)
	for _, r := range s.roots {
		if within(r.real, real) {
			rel, _ := filepath.Rel(r.real, real)
			return filepath.Join(r.given, rel)
		}
	}
	return p
}

// within reports whether p is root or below it (whole path segments).
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolvePath resolves symlinks in the longest existing prefix of the
// absolute path p (the rest may not exist yet, e.g. a file to create).
func resolvePath(p string) string {
	rest := ""
	for q := p; ; q = filepath.Dir(q) {
		if r, err := filepath.EvalSymlinks(q); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(q) == q {
			return p
		}
		rest = filepath.Join(filepath.Base(q), rest)
	}
}

type codexCheck struct {
	tool  string
	input map[string]any
}

func (s *codexSession) approveFileChange(ctx context.Context, req codexapp.Request) (any, *codexapp.RPCError) {
	var p struct {
		ItemID    string `json:"itemId"`
		GrantRoot string `json:"grantRoot"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, invalidParams(err)
	}
	s.mu.Lock()
	changes, known := s.files[p.ItemID]
	s.mu.Unlock()
	if !known && p.GrantRoot == "" {
		s.log.Warn("codex asked to change files LGTMe hasn't seen; declining", "item", p.ItemID)
		return codexDecline, nil
	}
	var checks []codexCheck
	for _, c := range changes {
		path := s.abs("", c.Path)
		switch c.Kind.Type {
		case "add":
			checks = append(checks, codexCheck{"Write", map[string]any{"file_path": path, "content": c.Diff}})
		case "delete":
			checks = append(checks, codexCheck{"Edit", map[string]any{"file_path": path, "old_string": c.Diff, "new_string": ""}})
		default:
			checks = append(checks, codexCheck{"Edit", map[string]any{"file_path": path, "old_string": "", "new_string": c.Diff}})
			if c.Kind.MovePath != "" {
				checks = append(checks, codexCheck{"Write", map[string]any{"file_path": s.abs("", c.Kind.MovePath), "content": c.Diff}})
			}
		}
	}
	if p.GrantRoot != "" {
		checks = append(checks, codexCheck{"Write", map[string]any{"file_path": s.abs("", p.GrantRoot), "content": ""}})
	}
	if len(checks) == 0 {
		return codexDecline, nil
	}
	actx, done := s.approvalContext(ctx, req.ID)
	defer done()
	for _, c := range checks {
		if !s.ask(actx, c.tool, c.input) {
			return codexDecline, nil
		}
	}
	return codexAccept, nil
}

// approvePermissions grants the subset of extra sandbox permissions LGTMe
// (then the user) allows: reads as Read, writes as Write, network as WebFetch.
func (s *codexSession) approvePermissions(ctx context.Context, req codexapp.Request) (any, *codexapp.RPCError) {
	type entry struct {
		Access string `json:"access"`
		Path   struct {
			Type string `json:"type"`
			Path string `json:"path"`
		} `json:"path"`
	}
	var p struct {
		Cwd         string `json:"cwd"`
		Permissions struct {
			Network *struct {
				Enabled *bool `json:"enabled"`
			} `json:"network"`
			FileSystem *struct {
				Read    []string          `json:"read"`
				Write   []string          `json:"write"`
				Entries []json.RawMessage `json:"entries"`
			} `json:"fileSystem"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, invalidParams(err)
	}
	actx, done := s.approvalContext(ctx, req.ID)
	defer done()
	allowPath := func(access, path string) bool {
		path = s.abs(p.Cwd, path)
		if access == "write" {
			return s.ask(actx, "Write", map[string]any{"file_path": path, "content": ""})
		}
		return s.ask(actx, "Read", map[string]any{"file_path": path})
	}
	granted := map[string]any{}
	if n := p.Permissions.Network; n != nil && n.Enabled != nil && *n.Enabled {
		if s.ask(actx, "WebFetch", map[string]any{"url": "any website (network access for commands)"}) {
			granted["network"] = map[string]any{"enabled": true}
		}
	}
	if fsys := p.Permissions.FileSystem; fsys != nil {
		out := map[string]any{}
		var read, write []string
		for _, r := range fsys.Read {
			if allowPath("read", r) {
				read = append(read, r)
			}
		}
		for _, w := range fsys.Write {
			if allowPath("write", w) {
				write = append(write, w)
			}
		}
		var entries []json.RawMessage
		for _, raw := range fsys.Entries {
			var e entry
			if json.Unmarshal(raw, &e) != nil {
				continue
			}
			switch {
			case e.Access == "deny":
				entries = append(entries, raw) // only restricts
			case e.Path.Type == "path" && (e.Access == "read" || e.Access == "write") && allowPath(e.Access, e.Path.Path):
				entries = append(entries, raw)
			default:
				s.log.Info("not granting a codex permission LGTMe can't check", "entry", string(raw))
			}
		}
		if len(read) > 0 {
			out["read"] = read
		}
		if len(write) > 0 {
			out["write"] = write
		}
		if len(entries) > 0 {
			out["entries"] = entries
		}
		if len(out) > 0 {
			granted["fileSystem"] = out
		}
	}
	return map[string]any{"permissions": granted, "scope": "turn"}, nil
}
