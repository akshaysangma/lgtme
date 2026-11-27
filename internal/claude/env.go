package claude

import (
	"regexp"
	"strings"

	"github.com/akshaysangma/lgtme/internal/gitenv"
)

// strippedEnv lists variables agent processes must not inherit. Agents run PR
// code when a test run is approved, so GitHub credentials stay with lgtme.
var strippedEnv = map[string]bool{
	"GH_TOKEN":                true,
	"GITHUB_TOKEN":            true,
	"GH_ENTERPRISE_TOKEN":     true,
	"GITHUB_ENTERPRISE_TOKEN": true,
	"SSH_AUTH_SOCK":           true,
	// Would make Claude Code load CLAUDE.md from attached PR folders.
	"CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD": true,
}

// secretName matches variable names that look like credentials.
var secretName = regexp.MustCompile(`(?i)(token|secret|password|passwd|api_?key|credential|auth)`)

// AgentEnv returns env without credentials and lgtme's own variables, plus
// git hardening (see gitenv.Hardening). Claude Code's own variables are kept,
// and cloud credentials only when Claude Code is set up to use that cloud.
func AgentEnv(env []string) []string {
	bedrock, vertex := false, false
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		switch name {
		case "CLAUDE_CODE_USE_BEDROCK":
			bedrock = enabled(val)
		case "CLAUDE_CODE_USE_VERTEX":
			vertex = enabled(val)
		}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if keepEnv(name, bedrock, vertex) {
			out = append(out, kv)
		}
	}
	return gitenv.With(out, gitenv.Hardening...)
}

func keepEnv(name string, bedrock, vertex bool) bool {
	up := strings.ToUpper(name)
	switch {
	case strippedEnv[name], strings.HasPrefix(name, "LGTME_"):
		return false
	case strings.HasPrefix(up, "ANTHROPIC_"), strings.HasPrefix(up, "CLAUDE_"):
		return true
	case strings.HasPrefix(up, "AWS_"):
		return bedrock
	case strings.HasPrefix(up, "GOOGLE_"), strings.HasPrefix(up, "CLOUDSDK_"):
		return vertex
	}
	return !secretName.MatchString(name)
}

func enabled(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}
