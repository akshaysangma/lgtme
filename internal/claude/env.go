package claude

import "strings"

// strippedEnv lists variables agent processes must not inherit. Agents run PR
// code when a test run is approved, so GitHub credentials stay with lgtme.
var strippedEnv = map[string]bool{
	"GH_TOKEN":                true,
	"GITHUB_TOKEN":            true,
	"GH_ENTERPRISE_TOKEN":     true,
	"GITHUB_ENTERPRISE_TOKEN": true,
	// Would make Claude Code load CLAUDE.md from attached PR folders.
	"CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD": true,
}

// AgentEnv returns env without GitHub credentials and lgtme's own variables.
func AgentEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strippedEnv[name] || strings.HasPrefix(name, "LGTME_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
