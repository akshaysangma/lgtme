package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Gemini drives Gemini CLI (https://github.com/google-gemini/gemini-cli)
// through ACP: `gemini --acp` (`--experimental-acp` before it was renamed).
//
// Gemini CLI's ACP server has no additionalDirectories, so the PR worktree
// is attached with --include-directories. Gemini loads GEMINI.md files from
// included directories only when context.loadMemoryFromIncludeDirectories
// is set; LGTMe refuses to start if it is, so the PR's own GEMINI.md is never
// loaded as instructions.
//
// Permissions: LGTMe passes --approval-mode default (every shell command,
// edit, web fetch and MCP call asks over ACP, and each request goes through
// LGTMe's policy) unless the user chose another default mode in their own
// ~/.gemini/settings.json (general.defaultApprovalMode: auto_edit or plan),
// mirroring how LGTMe respects Claude Code's default mode. A repository's
// .gemini/settings.json can't loosen it, and AlwaysAsk forces "default".
// Only LGTMe's MCP server is enabled (--allowed-mcp-server-names lgtme).
//
// Not yet verified against a real Gemini CLI (it isn't installed where this
// was built); see docs/design/thin-slice.md.
type Gemini struct {
	Binary    string // default "gemini"
	Log       *slog.Logger
	AlwaysAsk bool
	// SettingsDir is Gemini CLI's user folder (default ~/.gemini); for tests.
	SettingsDir string
}

func (g *Gemini) Name() string { return "Gemini CLI" }
func (g *Gemini) ID() string   { return "gemini" }

func (g *Gemini) binary() string {
	if g.Binary != "" {
		return g.Binary
	}
	return "gemini"
}

var geminiEnvKeep = []string{"GEMINI_", "GOOGLE_", "CLOUDSDK_", "VERTEX"}

// geminiSettings is what LGTMe reads from Gemini CLI's settings files.
type geminiSettings struct {
	General struct {
		DefaultApprovalMode string `json:"defaultApprovalMode"`
	} `json:"general"`
	Context struct {
		LoadMemoryFromIncludeDirectories bool `json:"loadMemoryFromIncludeDirectories"`
	} `json:"context"`
}

func readGeminiSettings(path string) (geminiSettings, bool) {
	var s geminiSettings
	b, err := os.ReadFile(path) // #nosec G304 -- Gemini CLI's own settings files, fixed names
	if err != nil {
		return s, false
	}
	return s, json.Unmarshal(stripJSONComments(b), &s) == nil
}

var jsonLineComment = regexp.MustCompile(`(?m)^\s*//.*$`)

// stripJSONComments drops whole-line // comments, which Gemini's settings
// files allow.
func stripJSONComments(b []byte) []byte { return jsonLineComment.ReplaceAll(b, nil) }

func (g *Gemini) settingsDir() string {
	if g.SettingsDir != "" {
		return g.SettingsDir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".gemini")
	}
	return ""
}

// UserApprovalMode is the default approval mode in the user's own Gemini CLI
// settings ("" if unset).
func (g *Gemini) UserApprovalMode() string {
	s, _ := readGeminiSettings(filepath.Join(g.settingsDir(), "settings.json"))
	return s.General.DefaultApprovalMode
}

var (
	geminiHelpMu sync.Mutex
	geminiHelp   = map[string]string{} // binary → its --help output
)

// help returns `gemini --help`, used to pick flags the installed version
// knows (unknown flags make it exit).
func (g *Gemini) help(ctx context.Context, env []string) string {
	bin := g.binary()
	geminiHelpMu.Lock()
	defer geminiHelpMu.Unlock()
	if h, ok := geminiHelp[bin]; ok {
		return h
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--help") // #nosec G204 -- the agent binary from LGTMe's config or PATH
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	geminiHelp[bin] = string(out)
	return string(out)
}

var (
	acpFlag      = regexp.MustCompile(`(^|\s)--acp\b`)
	skipTrust    = regexp.MustCompile(`--skip-trust\b`)
	allowedMCP   = regexp.MustCompile(`--allowed-mcp-server-names\b`)
	approvalFlag = regexp.MustCompile(`--approval-mode\b`)
)

// geminiArgs builds the command line from the installed version's --help.
func geminiArgs(help string, spec Spec, approvalMode string) []string {
	args := []string{"--experimental-acp"}
	if acpFlag.MatchString(help) {
		args[0] = "--acp"
	}
	if spec.Worktree != "" {
		args = append(args, "--include-directories", spec.Worktree)
	}
	if allowedMCP.MatchString(help) {
		args = append(args, "--allowed-mcp-server-names", "lgtme")
	}
	if approvalMode != "" && approvalFlag.MatchString(help) {
		args = append(args, "--approval-mode", approvalMode)
	}
	// LGTMe's folder (or your clone) is the workspace: without trust, Gemini
	// CLI won't connect MCP servers, so LGTMe's tools would be missing.
	if skipTrust.MatchString(help) {
		args = append(args, "--skip-trust")
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	return args
}

func (g *Gemini) Open(ctx context.Context, spec Spec) (Session, error) {
	bin := g.binary()
	if _, err := exec.LookPath(bin); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAgentNotFound, err)
	}
	for _, p := range []string{filepath.Join(g.settingsDir(), "settings.json"), filepath.Join(spec.Cwd, ".gemini", "settings.json")} {
		if s, ok := readGeminiSettings(p); ok && s.Context.LoadMemoryFromIncludeDirectories {
			return nil, fmt.Errorf("%[1]s is set to load GEMINI.md from included folders (context.loadMemoryFromIncludeDirectories in %[2]s), "+
				"which would load the PR's own instructions; turn it off to review with %[1]s", g.Name(), p)
		}
	}
	user := g.UserApprovalMode()
	mode, flag := user, ""
	if g.AlwaysAsk || user == "" || user == "default" || user == "yolo" {
		// yolo can't be set in settings (Gemini ignores it there), only by flag.
		mode, flag = "default", "default"
	}
	env := agentEnv(os.Environ(), geminiEnvKeep)
	args := geminiArgs(g.help(ctx, env), spec, flag)
	spec.Model = "" // passed as a flag
	return openACP(ctx, acpAgent{
		name:   g.Name(),
		binary: bin,
		args:   args,
		env:    env,
		log:    g.Log,
		mode:   mode,
		// Gemini CLI lists MCP tools under their own names.
		renameTools: true,
	}, spec)
}
