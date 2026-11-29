package claude

import (
	"strings"

	"github.com/akshaysangma/lgtme/internal/gitenv"
)

// AgentEnv returns env for an agent process: the user's whole environment,
// as in a terminal, without LGTMe's own variables and
// CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD (which would make Claude Code
// load CLAUDE.md from the attached PR folder), plus git hardening (see
// gitenv.Hardening).
func AgentEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name != "CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD" && !strings.HasPrefix(name, "LGTME_") {
			out = append(out, kv)
		}
	}
	return gitenv.With(out, gitenv.Hardening...)
}
