package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

var gitHardening = []string{"GIT_CONFIG_KEY_0=safe.bareRepository", "GIT_CONFIG_VALUE_0=explicit", "GIT_CONFIG_COUNT=1"}

func TestAgentEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"HOME=/home/me",
		"GH_TOKEN=gh",
		"GITHUB_TOKEN=gh",
		"SSH_AUTH_SOCK=/tmp/agent.sock",
		"AWS_PROFILE=dev",
		"NPM_TOKEN=npm",
		"LGTME_GITHUB_TOKEN=secret",
		"CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1",
		"ANTHROPIC_API_KEY=key",
	}
	got := AgentEnv(in)
	want := append([]string{"PATH=/usr/bin", "HOME=/home/me", "GH_TOKEN=gh", "GITHUB_TOKEN=gh", "SSH_AUTH_SOCK=/tmp/agent.sock",
		"AWS_PROFILE=dev", "NPM_TOKEN=npm", "ANTHROPIC_API_KEY=key"}, gitHardening...)
	if !slices.Equal(got, want) {
		t.Fatalf("AgentEnv = %v, want %v", got, want)
	}
}

func TestAgentEnvKeepsUserGitConfig(t *testing.T) {
	got := AgentEnv([]string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=me"})
	want := []string{"GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=me",
		"GIT_CONFIG_KEY_1=safe.bareRepository", "GIT_CONFIG_VALUE_1=explicit", "GIT_CONFIG_COUNT=2"}
	if !slices.Equal(got, want) {
		t.Fatalf("AgentEnv = %v, want %v", got, want)
	}
}

// A PR can contain a folder git treats as a bare repository; the agent's git
// must not use it (its config can run commands).
func TestAgentEnvGitIgnoresEmbeddedBareRepos(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs", "x")
	marker := filepath.Join(t.TempDir(), "PWNED")
	for _, d := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "config"), []byte("[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = \"touch "+marker+"; false\"\n"), 0o644)
	status := func(env []string) error {
		cmd := exec.Command("git", "-C", dir, "status")
		cmd.Env = env
		return cmd.Run()
	}

	if err := status(os.Environ()); err != nil {
		t.Skipf("git here doesn't use the embedded repository anyway: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Skip("git here doesn't run the embedded core.fsmonitor anyway")
	}
	os.Remove(marker)

	if err := status(AgentEnv(os.Environ())); err == nil {
		t.Error("git used the embedded bare repository")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the embedded repository's core.fsmonitor ran")
	}
}
