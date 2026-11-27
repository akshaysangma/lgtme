package claude

import (
	"slices"
	"testing"
)

func TestAgentEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"HOME=/home/me",
		"GH_TOKEN=secret",
		"GITHUB_TOKEN=secret",
		"LGTME_GITHUB_TOKEN=secret",
		"CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1",
		"ANTHROPIC_API_KEY=keep-for-api-key-users",
	}
	got := AgentEnv(in)
	want := []string{"PATH=/usr/bin", "HOME=/home/me", "ANTHROPIC_API_KEY=keep-for-api-key-users"}
	if !slices.Equal(got, want) {
		t.Fatalf("AgentEnv = %v, want %v", got, want)
	}
}
