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

func TestResolveHome(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, "unused")
	clone := filepath.Join(t.TempDir(), "clone")
	os.MkdirAll(clone, 0o755)
	run(t, clone, "init", "-q", "-b", "main")
	run(t, clone, "remote", "add", "origin", "git@github.com:Acme/Payments.git")
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "x")

	h, err := w.ResolveHome(ctx, "acme", "payments", "main", filepath.Join(clone), "INSTR")
	if err != nil || h.Source != "clone" {
		t.Fatalf("clone on default branch: %+v, %v", h, err)
	}

	run(t, clone, "checkout", "-qb", "pr-branch")
	h, err = w.ResolveHome(ctx, "acme", "payments", "main", clone, "INSTR")
	if err != nil || h.Source != "clean" || !strings.Contains(h.Reason, "pr-branch") {
		t.Fatalf("clone on PR branch: %+v, %v", h, err)
	}
	if b, _ := os.ReadFile(filepath.Join(h.Dir, "CLAUDE.md")); string(b) != "INSTR" {
		t.Errorf("instructions not written: %q", b)
	}

	h, err = w.ResolveHome(ctx, "other", "repo", "main", clone, "INSTR")
	if err != nil || h.Source != "clean" || h.Reason != "" {
		t.Fatalf("unrelated clone: %+v, %v", h, err)
	}
}
