package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/akshaysangma/lgtme/internal/claude"
)

// Claude drives Claude Code through `claude -p` stream-json.
type Claude struct {
	Binary string // default "claude"
	Log    *slog.Logger

	modesOnce sync.Once
	modes     []string
}

// PermissionModes reads the --permission-mode choices from `claude --help`.
func (c *Claude) PermissionModes(ctx context.Context) []string {
	c.modesOnce.Do(func() {
		bin := c.Binary
		if bin == "" {
			bin = "claude"
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, "--help").Output() // #nosec G204 -- the agent CLI found on PATH or named by the user, fixed argument
		if err != nil {
			return
		}
		c.modes = permissionModeChoices(string(out))
	})
	return c.modes
}

var (
	modeChoices = regexp.MustCompile(`(?s)--permission-mode\b.*?\(choices:([^)]*)\)`)
	quoted      = regexp.MustCompile(`"([^"]+)"`)
)

// permissionModeChoices finds the choices of --permission-mode in --help
// output, which may wrap over several lines.
func permissionModeChoices(help string) []string {
	m := modeChoices.FindStringSubmatch(help)
	if m == nil {
		return nil
	}
	var out []string
	for _, q := range quoted.FindAllStringSubmatch(m[1], -1) {
		out = append(out, q[1])
	}
	return out
}

// claudeSettings calls f with each of Claude Code's settings files that
// apply in dir, lowest precedence first: user settings, then (if dir isn't
// "") the project's and the local project's. Managed (enterprise) settings
// aren't read; Claude Code still enforces them.
func claudeSettings(dir string, f func([]byte)) {
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	if cfg == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfg = filepath.Join(home, ".claude")
		}
	}
	paths := []string{filepath.Join(cfg, "settings.json")}
	if dir != "" {
		paths = append(paths, filepath.Join(dir, ".claude", "settings.json"), filepath.Join(dir, ".claude", "settings.local.json"))
	}
	for _, p := range paths {
		b, err := os.ReadFile(p) // #nosec G304 G703 -- Claude Code's own settings files, fixed names
		if err == nil {
			f(b)
		}
	}
}

// UserModel is the model Claude Code picks when it isn't given --model, as
// far as LGTMe can tell: ANTHROPIC_MODEL, else the "model" setting as it
// applies in dir ("" for user settings only). "" if neither is set (Claude
// Code then uses its built-in default, which depends on the account).
func UserModel(dir string) string {
	if m := os.Getenv("ANTHROPIC_MODEL"); m != "" {
		return m
	}
	model := ""
	claudeSettings(dir, func(b []byte) {
		var s struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(b, &s) == nil && s.Model != "" {
			model = s.Model
		}
	})
	return model
}

func (c *Claude) Name() string { return "Claude Code" }
func (c *Claude) ID() string   { return "claude-code" }

// claudeModels are Claude Code's model aliases; any other name it accepts
// (a full model id, say) can be typed in. Claude Code takes the model when
// it starts, so a switch restarts it with --resume <session> --model <m>.
var claudeModels = []Model{
	{ID: "sonnet", Name: "Sonnet", Description: "The latest Sonnet"},
	{ID: "opus", Name: "Opus", Description: "The latest Opus: slower, for harder questions"},
	{ID: "haiku", Name: "Haiku", Description: "The latest Haiku: fastest"},
}

// Models lists Claude Code's model aliases. A resumed conversation keeps
// the model it last used unless --model is given, so the user's configured
// default (when known) is passed explicitly for "the agent's own default".
func (c *Claude) Models() Models {
	return Models{Available: claudeModels, Default: UserModel(""), Custom: true, Switch: SwitchResume, ResumeKeepsModel: true}
}

// The LGTMe MCP tools are pre-allowed. Whatever else Claude Code would ask
// about goes through the approve tool to the user.
var lgtmeTools = []string{"mcp__lgtme__propose_comment", "mcp__lgtme__pr_diff", "mcp__lgtme__pr_file", "mcp__lgtme__report_design"}

// worktreeSettings is the --settings JSON that attaches the PR worktree as a
// file-access permission, not --add-dir: --add-dir also loads the folder's
// skills, commands and agents (tested). The worktree's .mcp.json and
// .claude/ aren't loaded from there either.
func worktreeSettings(worktree string) (string, error) {
	b, err := json.Marshal(map[string]any{"permissions": map[string]any{"additionalDirectories": []string{worktree}}})
	return string(b), err
}

func (c *Claude) Open(ctx context.Context, spec Spec) (Session, error) {
	id := spec.ResumeID
	resume := id != ""
	if !resume {
		id = claude.NewSessionID()
	}
	if resume && spec.Model == "" {
		// Without --model a resumed session keeps the model it last used
		// (tested with Claude Code 2.1); "the agent's own default" means the
		// configured one, when there is one.
		spec.Model = UserModel(spec.Cwd)
	}
	settings, err := worktreeSettings(spec.Worktree)
	if err != nil {
		return nil, err
	}
	server := map[string]any{
		"command": spec.Bridge[0],
		"args":    append(spec.Bridge[1:len(spec.Bridge):len(spec.Bridge)], "--approve"),
		// Load LGTMe's tools upfront instead of deferring them behind
		// ToolSearch, which costs a round trip before each first use
		// (https://code.claude.com/docs/en/mcp#exempt-a-server-from-deferral).
		"alwaysLoad": true,
	}
	mcpCfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"lgtme": server}})
	if err != nil {
		return nil, err
	}
	args := []string{
		"--settings", settings,
		"--mcp-config", string(mcpCfg),
		"--permission-prompt-tool", "mcp__lgtme__approve",
	}
	if spec.PermissionMode != "" {
		args = append(args, "--permission-mode", spec.PermissionMode)
	}
	s, err := claude.Start(claude.Options{
		Binary:             c.Binary,
		Dir:                spec.Cwd,
		SessionID:          id,
		Resume:             resume,
		AppendSystemPrompt: spec.Instructions,
		PermissionPrompts:  "host",
		AllowedTools:       lgtmeTools,
		Model:              spec.Model,
		Logger:             c.Log,
		// Setting sources are left alone on purpose: like a local session, the
		// user's own MCP servers, claude.ai connectors, skills and sub-agents
		// load, and so do the working folder's (the user's clone on the
		// default branch, or LGTMe's clean folder), never the PR worktree's.
		// LGTMe's server is added alongside them by --mcp-config. Whatever
		// would ask goes to the prompt tool; in -p mode it'd be denied.
		ExtraArgs: args,
	})
	if errors.Is(err, claude.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", ErrAgentNotFound, err)
	}
	if err != nil {
		return nil, err
	}
	return &claudeSession{s: s, cwd: spec.Cwd}, nil
}

type claudeSession struct {
	s   *claude.Session
	cwd string

	mu    sync.Mutex
	model string // the model of the last turn, from its init event
	mode  string // the permission mode of the last turn, from its init event
}

// Models lists Claude Code's aliases and the model the last turn used.
func (cs *claudeSession) Models() Models {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return Models{Available: claudeModels, Current: cs.model, Default: UserModel(cs.cwd), Custom: true, Switch: SwitchResume, ResumeKeepsModel: true}
}

// PermissionMode is the permission mode Claude Code reported for the last
// turn ("" before the first).
func (cs *claudeSession) PermissionMode() string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.mode
}

func (cs *claudeSession) ID() string   { return cs.s.ID() }
func (cs *claudeSession) Close() error { return cs.s.Close() }

func (cs *claudeSession) Ask(ctx context.Context, prompt string, on func(Event)) (Result, error) {
	var text strings.Builder
	var lastErrKind, model string
	res, err := cs.s.Turn(ctx, prompt, func(ev claude.Event) {
		if !ev.IsTopLevel() {
			return // subagent internals stay hidden in the thin slice
		}
		if ev.Type == "system" && ev.Subtype == "init" {
			// Each turn starts with an init event naming the model and mode.
			cs.mu.Lock()
			if ev.Model != "" {
				model = ev.Model
				cs.model = model
			}
			cs.mode = ev.PermissionMode
			cs.mu.Unlock()
		}
		if d, ok := ev.TextDelta(); ok {
			text.WriteString(d)
			on(Event{Kind: TextDelta, Text: d})
			return
		}
		for _, tu := range ev.ToolUses() {
			on(Event{Kind: ToolStart, ToolID: tu.ID, ToolName: tu.Name, Summary: ToolSummary(tu.Name, tu.Input)})
		}
		for _, tr := range ev.ToolResults() {
			on(Event{Kind: ToolEnd, ToolID: tr.ToolUseID, Failed: tr.IsError})
		}
		if ev.Type == "assistant" {
			if k := ev.ErrorString(); k != "" {
				lastErrKind = k
			}
		}
		if ev.Type == "system" && ev.Subtype == "api_retry" {
			on(Event{Kind: Notice, Text: fmt.Sprintf("The model API is busy; retrying (attempt %d)…", ev.Attempt)})
		}
	})
	switch {
	case errors.Is(err, claude.ErrSessionNotFound):
		return Result{IsError: true, ErrorKind: "session_lost"}, ErrSessionLost
	case errors.Is(err, claude.ErrBusy):
		return Result{}, ErrBusy
	case errors.Is(err, claude.ErrClosed):
		return Result{Text: text.String(), IsError: true, ErrorKind: "session_dead", Error: err.Error()}, fmt.Errorf("%w: %w", ErrSessionDead, err)
	case errors.Is(err, context.Canceled):
		return Result{Text: text.String(), CostUSD: res.TotalCostUSD, Model: model, IsError: true, ErrorKind: "cancelled", Error: "Stopped"}, nil
	case err != nil:
		return Result{Text: text.String(), Model: model, IsError: true, ErrorKind: "other", Error: err.Error()}, err
	}
	out := Result{Text: text.String(), CostUSD: res.TotalCostUSD, Model: model}
	if out.Text == "" {
		out.Text = res.Result
	}
	if res.IsError {
		out.IsError = true
		out.Error = res.Result
		out.ErrorKind = classify(lastErrKind)
	}
	return out, nil
}

func classify(k string) string {
	switch k {
	case "authentication_failed", "oauth_org_not_allowed":
		return "auth"
	case "rate_limit", "billing_error":
		return "rate_limit"
	case "overloaded", "server_error":
		return "overloaded"
	case "model_not_found":
		// An unknown model name, or one the account can't use.
		return "model"
	}
	return "other"
}

// ToolSummary renders a tool call as one line for the UI.
func ToolSummary(name string, input json.RawMessage) string {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	short := func(s string, n int) string {
		s = strings.Join(strings.Fields(s), " ")
		if len(s) <= n {
			return s
		}
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n] + "…"
	}
	switch name {
	case "Bash":
		return short(str("command"), 160)
	case "Read":
		return str("file_path")
	case "Grep":
		return short(str("pattern"), 80) + " " + str("path")
	case "Glob":
		return str("pattern")
	case "WebFetch":
		return str("url")
	case "WebSearch":
		return short(str("query"), 80)
	case "mcp__lgtme__pr_diff":
		if p := str("path"); p != "" {
			return "PR diff of " + p
		}
		return "PR diff"
	case "mcp__lgtme__pr_file":
		return "PR file " + str("path")
	case "mcp__lgtme__propose_comment":
		return fmt.Sprintf("Proposed a comment on %s:%v", str("path"), in["end_line"])
	}
	return ""
}
