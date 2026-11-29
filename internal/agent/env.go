package agent

import (
	"regexp"
	"strings"

	"github.com/akshaysangma/lgtme/internal/gitenv"
)

// droppedEnv lists variables no agent process inherits: agents run PR code
// when a test run is approved, so GitHub credentials stay with LGTMe.
var droppedEnv = map[string]bool{
	"GH_TOKEN":                true,
	"GITHUB_TOKEN":            true,
	"GH_ENTERPRISE_TOKEN":     true,
	"GITHUB_ENTERPRISE_TOKEN": true,
	"SSH_AUTH_SOCK":           true,
}

var secretName = regexp.MustCompile(`(?i)(token|secret|password|passwd|api_?key|credential|auth)`)

// agentEnv returns env for an agent process: without GitHub credentials,
// LGTMe's own variables or anything that looks like a secret, except
// variables starting with one of keep (the agent's own configuration and
// model-provider credentials), plus git hardening (gitenv.Hardening).
func agentEnv(env []string, keep []string, drop ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if keepVar(name, keep, drop) {
			out = append(out, kv)
		}
	}
	return gitenv.With(out, gitenv.Hardening...)
}

func keepVar(name string, keep, drop []string) bool {
	if droppedEnv[name] || strings.HasPrefix(name, "LGTME_") {
		return false
	}
	for _, d := range drop {
		if name == d {
			return false
		}
	}
	up := strings.ToUpper(name)
	for _, p := range keep {
		if strings.HasPrefix(up, p) {
			return true
		}
	}
	return !secretName.MatchString(name)
}
