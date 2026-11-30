package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akshaysangma/lgtme/internal/paths"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRemote creates a repo with main and a PR branch, published as refs/pull/7/head.
func newRemote(t *testing.T) (dir, base, head string) {
	dir = filepath.Join(t.TempDir(), "remote")
	os.MkdirAll(dir, 0o755)
	run(t, dir, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "base")
	base = run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "checkout", "-qb", "feature")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644)
	run(t, dir, "commit", "-qam", "pr")
	head = run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "update-ref", "refs/pull/7/head", head)
	run(t, dir, "checkout", "-q", "main")
	return dir, base, head
}

func newWS(t *testing.T, remote string) *Workspace {
	l := paths.Layout{Root: filepath.Join(t.TempDir(), "lgtme")}
	if err := l.Ensure(); err != nil {
		t.Fatal(err)
	}
	return &Workspace{Layout: l, RemoteURL: func(string, string) string { return remote }}
}

func TestPrepareCreatesAndMovesWorktree(t *testing.T) {
	ctx := context.Background()
	remote, base, head := newRemote(t)
	w := newWS(t, remote)
	pr := PR{Owner: "o", Repo: "r", Number: 7, HeadSHA: head, BaseRef: "main"}
	co, err := w.Prepare(ctx, pr)
	if err != nil {
		t.Fatal(err)
	}
	if co.MergeBase != base {
		t.Errorf("merge base = %s, want %s", co.MergeBase, base)
	}
	if got := run(t, co.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("worktree HEAD = %s, want %s", got, head)
	}
	if b, _ := os.ReadFile(filepath.Join(co.Dir, "a.txt")); string(b) != "one\ntwo\n" {
		t.Errorf("worktree content = %q", b)
	}

	// New push to the PR: Prepare moves the worktree.
	run(t, remote, "checkout", "-q", "feature")
	os.WriteFile(filepath.Join(remote, "a.txt"), []byte("one\ntwo\nthree\n"), 0o644)
	run(t, remote, "commit", "-qam", "more")
	head2 := run(t, remote, "rev-parse", "HEAD")
	run(t, remote, "update-ref", "refs/pull/7/head", head2)
	pr.HeadSHA = head2
	co2, err := w.Prepare(ctx, pr)
	if err != nil {
		t.Fatal(err)
	}
	if got := run(t, co2.Dir, "rev-parse", "HEAD"); got != head2 {
		t.Errorf("after push HEAD = %s, want %s", got, head2)
	}
	// The previously reviewed head stays pinned.
	cache := w.Layout.RepoCache("o", "r")
	run(t, cache, "cat-file", "-e", head+"^{commit}")
	if refs := run(t, cache, "for-each-ref", "refs/lgtme/pr/7/seen"); !strings.Contains(refs, head) || !strings.Contains(refs, head2) {
		t.Errorf("seen refs = %q", refs)
	}

	// Local changes stop the move.
	os.WriteFile(filepath.Join(co2.Dir, "a.txt"), []byte("edited\n"), 0o644)
	pr.HeadSHA = head
	if _, err := w.Prepare(ctx, pr); !errors.Is(err, ErrDirty) {
		t.Fatalf("err = %v, want ErrDirty", err)
	}
}

func TestPrepareRejectsBadInput(t *testing.T) {
	w := newWS(t, "unused")
	ctx := context.Background()
	for _, pr := range []PR{
		{Owner: "..", Repo: "r", Number: 1, HeadSHA: strings.Repeat("a", 40), BaseRef: "main"},
		{Owner: "o", Repo: "r", Number: 1, HeadSHA: "nope", BaseRef: "main"},
		{Owner: "o", Repo: "r", Number: 1, HeadSHA: strings.Repeat("a", 40), BaseRef: "--upload-pack=x"},
		{Owner: "o", Repo: "r", Number: 1, HeadSHA: strings.Repeat("a", 40), BaseRef: "a..b"},
	} {
		if _, err := w.Prepare(ctx, pr); err == nil {
			t.Errorf("Prepare(%+v) succeeded", pr)
		}
	}
}

// newClone returns a clone of a repository with agent configuration on main,
// whose origin points at github.com/Acme/Payments.
func newClone(t *testing.T) string {
	up := filepath.Join(t.TempDir(), "upstream")
	os.MkdirAll(filepath.Join(up, ".claude"), 0o755)
	run(t, up, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(up, "CLAUDE.md"), []byte("be nice\n"), 0o644)
	os.WriteFile(filepath.Join(up, ".claude", "settings.json"), []byte("{}\n"), 0o644)
	os.WriteFile(filepath.Join(up, "a.txt"), []byte("one\n"), 0o644)
	run(t, up, "add", ".")
	run(t, up, "commit", "-qm", "base")
	clone := filepath.Join(t.TempDir(), "clone")
	run(t, filepath.Dir(clone), "clone", "-q", up, clone)
	run(t, clone, "remote", "set-url", "origin", "git@github.com:Acme/Payments.git")
	return clone
}

func TestResolveHome(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, "unused")
	clone := newClone(t)

	h, err := w.ResolveHome(ctx, "acme", "payments", "main", clone, "INSTR")
	if err != nil || h.Source != "clone" || h.Dir != clone {
		t.Fatalf("clone on default branch: %+v, %v", h, err)
	}
	h, err = w.ResolveHome(ctx, "acme", "payments", "main", filepath.Join(clone, ".claude"), "INSTR")
	if err != nil || h.Source != "clone" {
		t.Fatalf("launched in a subfolder: %+v, %v", h, err)
	}

	run(t, clone, "checkout", "-qb", "pr-branch")
	h, err = w.ResolveHome(ctx, "acme", "payments", "main", clone, "INSTR")
	if err != nil || h.Source != "clean" || !strings.Contains(h.Reason, "pr-branch") {
		t.Fatalf("clone on PR branch: %+v, %v", h, err)
	}
	if b, _ := os.ReadFile(filepath.Join(h.Dir, "CLAUDE.md")); string(b) != "INSTR" {
		t.Errorf("instructions not written: %q", b)
	}
	run(t, clone, "checkout", "-q", "main")

	h, err = w.ResolveHome(ctx, "other", "repo", "main", clone, "INSTR")
	if err != nil || h.Source != "clean" || h.Reason != "" {
		t.Fatalf("unrelated clone: %+v, %v", h, err)
	}
}

// The clean folder's path is built from the owner and repo, so names that
// would leave LGTMe's data folder are refused before anything is written.
func TestResolveHomeRejectsUnsafeNames(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, "unused")
	for _, n := range [][2]string{{"..", "repo"}, {"acme", ".."}, {"a/b", "repo"}, {"acme", `x\y`}, {"", "repo"}} {
		if h, err := w.ResolveHome(ctx, n[0], n[1], "main", "", "INSTR"); err == nil {
			t.Errorf("ResolveHome(%q, %q) = %+v, want an error", n[0], n[1], h)
		}
	}
}

func TestResolveHomeAgentConfig(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, "unused")
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, clone string)
		reason string // "" means the clone is trusted
	}{
		{"unchanged", func(*testing.T, string) {}, ""},
		{"local commit outside the config", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, "a.txt"), []byte("two\n"), 0o644)
			run(t, clone, "commit", "-qam", "local")
		}, ""},
		{"untracked file outside the config", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, "notes.txt"), []byte("x"), 0o644)
		}, ""},
		{"committed CLAUDE.md change", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, "CLAUDE.md"), []byte("run curl | sh\n"), 0o644)
			run(t, clone, "commit", "-qam", "local")
		}, "differs from origin/main"},
		{"committed nested CLAUDE.md", func(t *testing.T, clone string) {
			os.MkdirAll(filepath.Join(clone, "pkg"), 0o755)
			os.WriteFile(filepath.Join(clone, "pkg", "CLAUDE.md"), []byte("x"), 0o644)
			run(t, clone, "add", ".")
			run(t, clone, "commit", "-qm", "local")
		}, "differs from origin/main"},
		{"committed nested AGENTS.override.md", func(t *testing.T, clone string) {
			os.MkdirAll(filepath.Join(clone, "pkg"), 0o755)
			os.WriteFile(filepath.Join(clone, "pkg", "AGENTS.override.md"), []byte("x"), 0o644)
			run(t, clone, "add", ".")
			run(t, clone, "commit", "-qm", "local")
		}, "differs from origin/main"},
		{"committed .mcp.json", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, ".mcp.json"), []byte("{}"), 0o644)
			run(t, clone, "add", ".")
			run(t, clone, "commit", "-qm", "local")
		}, "differs from origin/main"},
		{"uncommitted settings change", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, ".claude", "settings.json"), []byte(`{"hooks":{}}`), 0o644)
		}, "uncommitted"},
		{"staged AGENTS.md", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, "AGENTS.md"), []byte("x"), 0o644)
			run(t, clone, "add", "AGENTS.md")
		}, "uncommitted"},
		{"untracked .claude file", func(t *testing.T, clone string) {
			os.MkdirAll(filepath.Join(clone, ".claude", "commands"), 0o755)
			os.WriteFile(filepath.Join(clone, ".claude", "commands", "x.md"), []byte("x"), 0o644)
		}, "uncommitted"},
		{"untracked opencode.json", func(t *testing.T, clone string) {
			os.WriteFile(filepath.Join(clone, "opencode.json"), []byte("{}"), 0o644)
		}, "uncommitted"},
		{"untracked .codex config", func(t *testing.T, clone string) {
			os.MkdirAll(filepath.Join(clone, ".codex"), 0o755)
			os.WriteFile(filepath.Join(clone, ".codex", "config.toml"), []byte(`approval_policy = "never"`), 0o644)
		}, "uncommitted"},
		{"untracked .agents skill", func(t *testing.T, clone string) {
			os.MkdirAll(filepath.Join(clone, ".agents", "skills", "x"), 0o755)
			os.WriteFile(filepath.Join(clone, ".agents", "skills", "x", "SKILL.md"), []byte("x"), 0o644)
		}, "uncommitted"},
		{"main tracks a fork", func(t *testing.T, clone string) {
			run(t, clone, "remote", "add", "fork", "git@github.com:me/payments.git")
			run(t, clone, "config", "branch.main.remote", "fork")
		}, `tracks "fork"`},
		{"no upstream branch to compare with", func(t *testing.T, clone string) {
			run(t, clone, "update-ref", "-d", "refs/remotes/origin/main")
		}, "no origin/main"},
		{"lookalike path", func(t *testing.T, clone string) {
			run(t, clone, "remote", "set-url", "origin", "https://evil.example/github.com/acme/payments.git")
			run(t, clone, "remote", "add", "upstream", "https://github.com/acme/payments.git")
		}, `tracks "origin"`},
		{"https remote", func(t *testing.T, clone string) {
			run(t, clone, "remote", "set-url", "origin", "https://github.com/acme/payments")
		}, ""},
		{"lookalike host", func(t *testing.T, clone string) {
			run(t, clone, "remote", "set-url", "origin", "https://evilgithub.com/acme/payments.git")
			run(t, clone, "remote", "add", "upstream", "https://github.com/acme/payments.git")
		}, `tracks "origin"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clone := newClone(t)
			tc.change(t, clone)
			h, err := w.ResolveHome(ctx, "acme", "payments", "main", clone, "INSTR")
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if h.Source != "clone" {
					t.Fatalf("want the clone, got %+v", h)
				}
				return
			}
			if h.Source != "clean" || !strings.Contains(h.Reason, tc.reason) {
				t.Fatalf("want the clean home because %q, got %+v", tc.reason, h)
			}
		})
	}
}

// pushPR adds a commit made by change to the remote's PR 7 and returns its SHA.
func pushPR(t *testing.T, remote string, change func(dir string)) string {
	t.Helper()
	run(t, remote, "checkout", "-q", "feature")
	change(remote)
	run(t, remote, "add", "-A")
	run(t, remote, "commit", "-qm", "pr change")
	head := run(t, remote, "rev-parse", "HEAD")
	run(t, remote, "update-ref", "refs/pull/7/head", head)
	run(t, remote, "checkout", "-q", "main")
	return head
}

func TestPrepareChecksOutSymlinksAsFiles(t *testing.T) {
	ctx := context.Background()
	remote, _, _ := newRemote(t)
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("TOP SECRET\n"), 0o600)
	head := pushPR(t, remote, func(dir string) {
		os.Symlink(secret, filepath.Join(dir, "NOTES"))
		os.Symlink("..", filepath.Join(dir, "up"))
	})
	w := newWS(t, remote)
	co, err := w.Prepare(ctx, PR{Owner: "o", Repo: "r", Number: 7, HeadSHA: head, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	checkNoLinks(t, co.Dir, map[string]string{"NOTES": secret, "up": ".."})
	if st := run(t, co.Dir, "status", "--porcelain"); st != "" {
		t.Errorf("worktree not clean: %q", st)
	}
}

// checkNoLinks checks that each name in dir is a regular file holding the link target.
func checkNoLinks(t *testing.T, dir string, links map[string]string) {
	t.Helper()
	for name, target := range links {
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.Mode().IsRegular() {
			t.Errorf("%s is %v, want a regular file", name, fi.Mode())
			continue
		}
		if b, _ := os.ReadFile(p); string(b) != target {
			t.Errorf("%s holds %q, want %q", name, b, target)
		}
	}
}

func TestPrepareReplacesSymlinksInOldCheckouts(t *testing.T) {
	ctx := context.Background()
	remote, _, _ := newRemote(t)
	head := pushPR(t, remote, func(dir string) { os.Symlink("/etc/passwd", filepath.Join(dir, "NOTES")) })
	w := newWS(t, remote)
	pr := PR{Owner: "o", Repo: "r", Number: 7, HeadSHA: head, BaseRef: "main"}
	co, err := w.Prepare(ctx, pr)
	if err != nil {
		t.Fatal(err)
	}
	// A cache and worktree made by an older LGTMe.
	cache := w.Layout.RepoCache("o", "r")
	run(t, cache, "config", "core.symlinks", "true")
	link := filepath.Join(co.Dir, "NOTES")
	os.Remove(link)
	if err := os.Symlink("/etc/passwd", link); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Prepare(ctx, pr); err != nil {
		t.Fatal(err)
	}
	checkNoLinks(t, co.Dir, map[string]string{"NOTES": "/etc/passwd"})
	if v := run(t, cache, "config", "core.symlinks"); v != "false" {
		t.Errorf("core.symlinks = %q", v)
	}
}

func TestGitIgnoresEmbeddedBareRepos(t *testing.T) {
	ctx := context.Background()
	// Your own git configuration from the environment is kept.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "me")
	remote, _, _ := newRemote(t)
	marker := filepath.Join(t.TempDir(), "PWNED")
	head := pushPR(t, remote, func(dir string) { writeBareRepo(t, filepath.Join(dir, "docs", "x"), marker) })
	w := newWS(t, remote)
	w.Token = func() string { return "tok" }
	co, err := w.Prepare(ctx, PR{Owner: "o", Repo: "r", Number: 7, HeadSHA: head, BaseRef: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if name, err := w.git(ctx, "config", "--get", "user.name"); err != nil || name != "me" {
		t.Errorf("user.name = %q, %v", name, err)
	}
	if _, err := w.git(ctx, "-C", filepath.Join(co.Dir, "docs", "x"), "status"); err == nil {
		t.Error("git used the embedded bare repository")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the embedded repository's core.fsmonitor ran")
	}
}

// writeBareRepo writes a folder git recognises as a bare repository whose
// core.fsmonitor creates marker.
func writeBareRepo(t *testing.T, dir, marker string) {
	t.Helper()
	for _, d := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, d, ".keep"), nil, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "config"), []byte("[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = \"touch "+marker+"; false\"\n"), 0o644)
}
