package codexapp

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
}

// secretName matches variable names that look like credentials.
var secretName = regexp.MustCompile(`(?i)(token|secret|password|passwd|api_?key|credential|auth)`)

// AgentEnv returns env without credentials and lgtme's own variables, plus
// git hardening (see gitenv.Hardening). Codex's own variables (CODEX_*), and
// OpenAI, Azure OpenAI and AWS (Bedrock) credentials, are kept.
func AgentEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if keepEnv(name) {
			out = append(out, kv)
		}
	}
	return gitenv.With(out, gitenv.Hardening...)
}

func keepEnv(name string) bool {
	up := strings.ToUpper(name)
	switch {
	case strippedEnv[name], strings.HasPrefix(name, "LGTME_"):
		return false
	case strings.HasPrefix(up, "CODEX_"), strings.HasPrefix(up, "OPENAI_"),
		strings.HasPrefix(up, "AZURE_OPENAI_"), strings.HasPrefix(up, "AWS_"):
		return true
	}
	return !secretName.MatchString(name)
}
