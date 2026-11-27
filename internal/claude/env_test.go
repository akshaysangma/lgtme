package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var gitHardening = []string{"GIT_CONFIG_KEY_0=safe.bareRepository", "GIT_CONFIG_VALUE_0=explicit", "GIT_CONFIG_COUNT=1"}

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
	want := append([]string{"PATH=/usr/bin", "HOME=/home/me", "ANTHROPIC_API_KEY=keep-for-api-key-users"}, gitHardening...)
	if !slices.Equal(got, want) {
		t.Fatalf("AgentEnv = %v, want %v", got, want)
	}
}

func TestAgentEnvStripsCredentials(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"NPM_TOKEN=x",
		"HOMEBREW_GITHUB_API_TOKEN=x",
		"GITLAB_TOKEN=x",
		"SSH_AUTH_SOCK=/tmp/agent.sock",
		"OPENAI_API_KEY=x",
		"OPENAI_APIKEY=x",
		"DB_PASSWORD=x",
		"MYSQL_PASSWD=x",
		"CLIENT_SECRET=x",
		"GOOGLE_APPLICATION_CREDENTIALS=/k.json",
		"BASIC_AUTH=x",
		"npm_config__auth=x",
		"AWS_ACCESS_KEY_ID=x",
		"AWS_SECRET_ACCESS_KEY=x",
		"AWS_PROFILE=x",
		"GOOGLE_CLOUD_PROJECT=x",
		"CLOUDSDK_CONFIG=x",
		"CLAUDE_CODE_OAUTH_TOKEN=keep",
		"ANTHROPIC_AUTH_TOKEN=keep",
		"EDITOR=vi",
	}
	got := AgentEnv(in)
	want := append([]string{"PATH=/usr/bin", "CLAUDE_CODE_OAUTH_TOKEN=keep", "ANTHROPIC_AUTH_TOKEN=keep", "EDITOR=vi"}, gitHardening...)
	if !slices.Equal(got, want) {
		t.Fatalf("AgentEnv = %v, want %v", got, want)
	}
}

func TestAgentEnvCloudProviders(t *testing.T) {
	aws := []string{"AWS_ACCESS_KEY_ID=x", "AWS_SECRET_ACCESS_KEY=x", "AWS_BEARER_TOKEN_BEDROCK=x", "AWS_REGION=us-east-1"}
	gcp := []string{"GOOGLE_APPLICATION_CREDENTIALS=/k.json", "CLOUDSDK_CORE_PROJECT=p"}
	base := slices.Concat(aws, gcp, []string{"NPM_TOKEN=x"})
	has := func(env []string, kvs []string) bool {
		for _, kv := range kvs {
			if !slices.Contains(env, kv) {
				return false
			}
		}
		return true
	}
	for name, tc := range map[string]struct {
		flag     string
		aws, gcp bool
	}{
		"none":         {"", false, false},
		"bedrock":      {"CLAUDE_CODE_USE_BEDROCK=1", true, false},
		"vertex":       {"CLAUDE_CODE_USE_VERTEX=true", false, true},
		"bedrock off":  {"CLAUDE_CODE_USE_BEDROCK=0", false, false},
		"vertex empty": {"CLAUDE_CODE_USE_VERTEX=", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := AgentEnv(append(slices.Clone(base), tc.flag))
			if has(got, aws) != tc.aws {
				t.Errorf("AWS variables kept: %v, want %v (%v)", !tc.aws, tc.aws, got)
			}
			if has(got, gcp) != tc.gcp {
				t.Errorf("Google variables kept: %v, want %v (%v)", !tc.gcp, tc.gcp, got)
			}
			for _, kv := range got {
				if strings.HasPrefix(kv, "NPM_TOKEN") {
					t.Errorf("NPM_TOKEN kept")
				}
			}
		})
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
