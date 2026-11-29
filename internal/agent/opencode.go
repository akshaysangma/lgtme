package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
)

// OpenCode drives OpenCode (https://opencode.ai) through `opencode acp`.
//
// Isolation and permissions:
//   - The agent's working folder is spec.Cwd; the PR worktree is attached
//     with ACP's additionalDirectories, which grants file access only (OpenCode
//     loads config, commands and skills from the working folder, not from
//     additional directories).
//   - OpenCode's default policy allows everything, so LGTMe injects rules with
//     OPENCODE_CONFIG_CONTENT (opencodeRules), which OpenCode applies after the
//     global and project config files: everything asks except reads inside
//     the working folder and the worktree and LGTMe's own tools. An agent's
//     own rules (agent.<name>.permission) come after those, so the session
//     runs LGTMe's own agent, "lgtme" (opencodeAgent), which has none: your
//     rules for build or your default agent don't loosen LGTMe's. Each request
//     (shell, edits, web access, other MCP servers' tools, sub-agents,
//     skills…) then goes through LGTMe's policy (spec.Approve), which allows
//     read-only inspection silently and asks the user for the rest.
//   - Code Mode is turned off so every tool call (LGTMe's own included) is a
//     separate, visible and individually checked call.
type OpenCode struct {
	Binary string // default "opencode" on PATH, then ~/.opencode/bin/opencode
	Log    *slog.Logger
}

func (o *OpenCode) Name() string { return "OpenCode" }
func (o *OpenCode) ID() string   { return "opencode" }

// opencodeRules are LGTMe's permission rules, in OpenCode's V2 format. The
// last matching rule wins. Everything asks (and so reaches LGTMe's policy)
// unless allowed here: reads, globs and greps (paths outside the working
// folder and the worktree still ask, through external_directory), harmless
// internal tools (question, todowrite) and LGTMe's three tools, by exact
// name. Skills, sub-agents and everything else ask.
var opencodeRules = []map[string]string{
	{"action": "*", "resource": "*", "effect": "ask"},
	{"action": "read", "resource": "*", "effect": "allow"},
	{"action": "glob", "resource": "*", "effect": "allow"},
	{"action": "grep", "resource": "*", "effect": "allow"},
	{"action": "external_directory", "resource": "*", "effect": "ask"},
	// LGTMe offers no forms, so OpenCode cancels questions itself; asking
	// first would only add a meaningless prompt.
	{"action": "question", "resource": "*", "effect": "allow"},
	// The agent's own to-do list: touches no files or processes.
	{"action": "todowrite", "resource": "*", "effect": "allow"},
	{"action": "execute", "resource": "*", "effect": "deny"},
	{"action": "lgtme_propose_comment", "resource": "*", "effect": "allow"},
	{"action": "lgtme_pr_diff", "resource": "*", "effect": "allow"},
	{"action": "lgtme_pr_file", "resource": "*", "effect": "allow"},
	// Only Claude Code uses the bridge's approve tool.
	{"action": "lgtme_approve", "resource": "*", "effect": "deny"},
}

// opencodeAgent is the agent LGTMe's sessions run: a primary agent with no
// rules of its own, so the global rules (LGTMe's last) decide. Agent rules
// override global ones, so the user's rules for build (or another agent)
// would otherwise allow what LGTMe's ask about.
const opencodeAgent = "lgtme"

// opencodeConfig returns OPENCODE_CONFIG_CONTENT: the user's own inline
// config, if any, with LGTMe's rules appended and LGTMe's agent as the
// default.
func opencodeConfig(user string) string {
	cfg := map[string]any{}
	if user != "" && json.Unmarshal([]byte(user), &cfg) != nil {
		cfg = map[string]any{}
	}
	var rules []any
	if r, ok := cfg["permissions"].([]any); ok {
		rules = r
	}
	for _, r := range opencodeRules {
		rules = append(rules, r)
	}
	cfg["permissions"] = rules
	agents, _ := cfg["agent"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
	}
	agents[opencodeAgent] = map[string]any{"mode": "primary", "description": "Helps you review a pull request in LGTMe; asks before acting"}
	cfg["agent"] = agents
	cfg["default_agent"] = opencodeAgent
	b, _ := json.Marshal(cfg)
	return string(b)
}

// Model-provider variables OpenCode may need, besides its own.
var opencodeEnvKeep = []string{"OPENCODE_", "ANTHROPIC_", "OPENAI_", "OPENROUTER_", "GEMINI_", "GOOGLE_", "VERTEX", "AWS_", "AZURE_",
	"GROQ_", "MISTRAL_", "DEEPSEEK_", "XAI_", "TOGETHER_", "FIREWORKS_", "CEREBRAS_", "HF_", "HUGGINGFACE_", "OLLAMA_", "CLOUDFLARE_"}

func (o *OpenCode) binary() string {
	if o.Binary != "" {
		return o.Binary
	}
	if _, err := exec.LookPath("opencode"); err == nil {
		return "opencode"
	}
	// The official installer's default location, often not on PATH.
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".opencode", "bin", "opencode")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "opencode"
}

// BinaryPath returns the path LGTMe would run.
func (o *OpenCode) BinaryPath() string { return o.binary() }

func (o *OpenCode) Open(ctx context.Context, spec Spec) (Session, error) {
	env := agentEnv(os.Environ(), opencodeEnvKeep, "OPENCODE_CONFIG_CONTENT")
	env = append(env, "OPENCODE_CONFIG_CONTENT="+opencodeConfig(os.Getenv("OPENCODE_CONFIG_CONTENT")))
	return openACP(ctx, acpAgent{
		name:       o.Name(),
		binary:     o.binary(),
		args:       []string{"acp"},
		env:        env,
		log:        o.Log,
		toolPrefix: "lgtme_",
		// LGTMe's rules ask for every action, so its policy decides.
		mode:        "default",
		sessionMode: opencodeAgent,
	}, spec)
}
