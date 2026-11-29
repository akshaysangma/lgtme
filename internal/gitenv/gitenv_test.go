package gitenv

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestWith(t *testing.T) {
	for name, tc := range map[string]struct {
		in, want []string
	}{
		"empty": {
			in:   []string{"PATH=/bin"},
			want: []string{"PATH=/bin", "GIT_CONFIG_KEY_0=a.b", "GIT_CONFIG_VALUE_0=1", "GIT_CONFIG_COUNT=1"},
		},
		"appends to existing": {
			in: []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=me", "PATH=/bin"},
			want: []string{"GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=me", "PATH=/bin",
				"GIT_CONFIG_KEY_1=a.b", "GIT_CONFIG_VALUE_1=1", "GIT_CONFIG_COUNT=2"},
		},
		"replaces stale entries at the new index": {
			in:   []string{"GIT_CONFIG_COUNT=0", "GIT_CONFIG_KEY_0=core.pager", "GIT_CONFIG_VALUE_0=x"},
			want: []string{"GIT_CONFIG_KEY_0=a.b", "GIT_CONFIG_VALUE_0=1", "GIT_CONFIG_COUNT=1"},
		},
		"bogus count": {
			in:   []string{"GIT_CONFIG_COUNT=nope"},
			want: []string{"GIT_CONFIG_KEY_0=a.b", "GIT_CONFIG_VALUE_0=1", "GIT_CONFIG_COUNT=1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := With(tc.in, "a.b", "1"); !slices.Equal(got, tc.want) {
				t.Fatalf("With = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGitReadsIt(t *testing.T) {
	env := With([]string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=me"}, Hardening...)
	for key, want := range map[string]string{"user.name": "me", "safe.bareRepository": "explicit"} {
		cmd := exec.Command("git", "config", "--get", key)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("git config --get %s = %q, %v; want %q", key, out, err, want)
		}
	}
}
