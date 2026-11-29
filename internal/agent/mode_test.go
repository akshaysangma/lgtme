package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A permission mode chosen in LGTMe reaches the CLI; none is passed otherwise
// (TestOpenArgs).
func TestClaudeChosenMode(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	bin := fakeClaude(t, `for a in "$@"; do echo "$a"; done > `+argsFile+`
read line
echo '{"type":"result","subtype":"success","result":"ok","num_turns":1}'
cat >/dev/null
`)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	spec := testSpec(t)
	spec.PermissionMode = "auto"
	sess, err := (&Claude{Binary: bin}).Open(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Ask(context.Background(), "hi", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(argsFile) // #nosec G304 -- test temp file
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(string(b), "\n")
	if i := slices.Index(args, "--permission-mode"); i < 0 || i+1 >= len(args) || args[i+1] != "auto" {
		t.Errorf("args lack --permission-mode auto:\n%s", b)
	}
}

func TestClaudePermissionModes(t *testing.T) {
	bin := fakeClaude(t, `cat <<'EOF'
Options:
  --model <model>                       Model for the current session
  --permission-mode <mode>              Permission mode to use for the session
                                        (choices: "acceptEdits", "auto",
                                        "bypassPermissions", "manual",
                                        "dontAsk", "plan")
  --settings <file-or-json>             Path to a settings JSON file (choices: "x")
EOF
`)
	got := (&Claude{Binary: bin}).PermissionModes(context.Background())
	if want := []string{"acceptEdits", "auto", "bypassPermissions", "manual", "dontAsk", "plan"}; !slices.Equal(got, want) {
		t.Errorf("modes = %q, want %q", got, want)
	}
	if got := (&Claude{Binary: fakeClaude(t, "echo 'Options:\n  --model <model>'\n")}).PermissionModes(context.Background()); got != nil {
		t.Errorf("a CLI without --permission-mode gave %q", got)
	}
	if got := (&Claude{Binary: filepath.Join(t.TempDir(), "missing")}).PermissionModes(context.Background()); got != nil {
		t.Errorf("a missing CLI gave %q", got)
	}
}

func TestCodexChosenApprovalPolicy(t *testing.T) {
	bin, sent := fakeCodexEnv(t)
	spec := codexSpec(t)
	spec.PermissionMode = "untrusted"
	sess := openCodex(t, &Codex{Binary: bin}, spec)
	starts := sentMessages(t, sent, "thread/start")
	if len(starts) != 1 || starts[0]["approvalPolicy"] != "untrusted" {
		t.Fatalf("thread/start = %v", starts)
	}
	if _, ok := starts[0]["sandbox"]; ok {
		t.Errorf("thread/start sets a sandbox: %v", starts[0]["sandbox"])
	}
	if m := sess.(ModeReporter).PermissionMode(); m != "approval untrusted, sandbox read-only" {
		t.Errorf("mode = %q", m)
	}
}
