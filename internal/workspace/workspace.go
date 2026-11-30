// Package workspace prepares the git checkouts agents work with: a bare repo
// cache per repository, a fixed worktree per PR (attached to agent sessions,
// never their working folder) and the agent's working folder.
package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/akshaysangma/lgtme/internal/gitenv"
	"github.com/akshaysangma/lgtme/internal/paths"
)

// ErrDirty means the PR worktree has local changes, so LGTMe won't move it.
var ErrDirty = errors.New("the PR worktree has local changes; LGTMe won't move it to the new head")

type Workspace struct {
	Layout paths.Layout
	// Token returns a GitHub token for https fetches ("" falls back to the
	// user's own git credentials).
	Token func() string
	Log   *slog.Logger
	// RemoteURL overrides the clone URL (tests); default https://github.com/<o>/<r>.git.
	RemoteURL func(owner, repo string) string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// PR describes the checkout to prepare.
type PR struct {
	Owner, Repo string
	Number      int
	HeadSHA     string
	BaseRef     string
}

// Checkout is a prepared PR worktree.
type Checkout struct {
	Dir       string // the worktree, detached at HeadSHA
	HeadSHA   string
	MergeBase string
}

func (w *Workspace) repoLock(key string) *sync.Mutex {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.locks == nil {
		w.locks = map[string]*sync.Mutex{}
	}
	l, ok := w.locks[key]
	if !ok {
		l = &sync.Mutex{}
		w.locks[key] = l
	}
	return l
}

// gitEnv authenticates https://github.com/ via an extra header passed in the
// environment (not argv, so it doesn't show in ps), makes git
// non-interactive and adds gitenv.Hardening. The bare cache is therefore
// always named with --git-dir.
func (w *Workspace) gitEnv() []string {
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1", "GIT_ASKPASS=", "SSH_ASKPASS=")
	cfg := gitenv.Hardening
	if w.Token != nil {
		if tok := w.Token(); tok != "" {
			basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
			cfg = append(slices.Clone(cfg), "http.https://github.com/.extraheader", "AUTHORIZATION: basic "+basic)
		}
	}
	return gitenv.With(env, cfg...)
}

func (w *Workspace) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- fixed binary; args built by this package
	cmd.Env = w.gitEnv()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	err := cmd.Run()
	if w.Log != nil {
		w.Log.Debug("git", "args", redactArgs(args), "took", time.Since(start).Round(time.Millisecond), "err", err)
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(redactArgs(args), " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func redactArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.Contains(strings.ToLower(a), "authorization") {
			a = "[redacted]"
		}
		out[i] = a
	}
	return out
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
var refSafe = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// Prepare makes sure the PR's head is fetched and its worktree is checked out
// at that commit, and returns the merge base with the PR's base branch.
func (w *Workspace) Prepare(ctx context.Context, pr PR) (*Checkout, error) {
	if err := paths.SafeName(pr.Owner); err != nil {
		return nil, err
	}
	if err := paths.SafeName(pr.Repo); err != nil {
		return nil, err
	}
	if !shaRe.MatchString(pr.HeadSHA) {
		return nil, fmt.Errorf("invalid head SHA %q", pr.HeadSHA)
	}
	if !refSafe.MatchString(pr.BaseRef) || strings.HasPrefix(pr.BaseRef, "-") || strings.Contains(pr.BaseRef, "..") {
		return nil, fmt.Errorf("invalid base branch %q", pr.BaseRef)
	}
	lock := w.repoLock(pr.Owner + "/" + pr.Repo)
	lock.Lock()
	defer lock.Unlock()

	cache := w.Layout.RepoCache(pr.Owner, pr.Repo)
	if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
		return nil, err
	}
	unlock, err := flock(cache + ".lock")
	if err != nil {
		return nil, err
	}
	defer unlock()

	if _, err := os.Stat(filepath.Join(cache, "HEAD")); err != nil {
		url := "https://github.com/" + pr.Owner + "/" + pr.Repo + ".git"
		if w.RemoteURL != nil {
			url = w.RemoteURL(pr.Owner, pr.Repo)
		}
		if _, err := w.git(ctx, "clone", "--bare", "--quiet", url, cache); err != nil {
			return nil, err
		}
	}
	// Check out the PR's symlinks as small files holding the link target:
	// a link could point anywhere, and the policy checks paths lexically.
	if v, _ := w.git(ctx, "--git-dir="+cache, "config", "--get", "core.symlinks"); v != "false" {
		if _, err := w.git(ctx, "--git-dir="+cache, "config", "core.symlinks", "false"); err != nil {
			return nil, err
		}
	}
	n := strconv.Itoa(pr.Number)
	head := "refs/lgtme/pr/" + n + "/head"
	base := "refs/lgtme/pr/" + n + "/base"
	if _, err := w.git(ctx, "--git-dir="+cache, "fetch", "--quiet", "--force", "--no-tags", "origin",
		"+refs/pull/"+n+"/head:"+head, "+refs/heads/"+pr.BaseRef+":"+base); err != nil {
		return nil, err
	}
	if _, err := w.git(ctx, "--git-dir="+cache, "cat-file", "-e", pr.HeadSHA+"^{commit}"); err != nil {
		return nil, fmt.Errorf("the PR head %s isn't on GitHub's pull ref yet; try again in a moment", pr.HeadSHA[:7])
	}
	// Keep every head we've reviewed reachable, so "since your review" and
	// range-diff keep working after force-pushes.
	if _, err := w.git(ctx, "--git-dir="+cache, "update-ref", "refs/lgtme/pr/"+n+"/seen/"+pr.HeadSHA, pr.HeadSHA); err != nil {
		return nil, err
	}

	wt := w.Layout.Worktree(pr.Owner, pr.Repo, pr.Number)
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		if err := os.MkdirAll(filepath.Dir(wt), 0o700); err != nil {
			return nil, err
		}
		_, _ = w.git(ctx, "--git-dir="+cache, "worktree", "prune")
		if _, err := w.git(ctx, "--git-dir="+cache, "worktree", "add", "--detach", "--quiet", wt, pr.HeadSHA); err != nil {
			return nil, err
		}
	} else {
		cur, err := w.git(ctx, "-C", wt, "rev-parse", "HEAD")
		if err != nil {
			return nil, err
		}
		if cur != pr.HeadSHA {
			dirty, err := w.git(ctx, "-C", wt, "status", "--porcelain", "--untracked-files=no")
			if err != nil {
				return nil, err
			}
			if dirty != "" {
				return nil, ErrDirty
			}
			if _, err := w.git(ctx, "-C", wt, "checkout", "--quiet", "--detach", pr.HeadSHA); err != nil {
				return nil, err
			}
		}
	}
	if err := w.replaceSymlinks(ctx, wt); err != nil {
		return nil, err
	}
	mb, err := w.git(ctx, "-C", wt, "merge-base", "HEAD", base)
	if err != nil {
		return nil, err
	}
	return &Checkout{Dir: wt, HeadSHA: pr.HeadSHA, MergeBase: mb}, nil
}

// replaceSymlinks rewrites tracked symlinks left in wt by a checkout made
// before core.symlinks was turned off.
func (w *Workspace) replaceSymlinks(ctx context.Context, wt string) error {
	out, err := w.git(ctx, "-C", wt, "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	var links []string
	for _, rec := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		// git never lists a path outside the tree; checked anyway, since
		// the path below is removed.
		if !ok || !strings.HasPrefix(meta, "120000 ") || !filepath.IsLocal(filepath.FromSlash(name)) {
			continue
		}
		p := filepath.Join(wt, filepath.FromSlash(name))
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(p); err != nil {
				return err
			}
			links = append(links, name)
		}
	}
	if len(links) == 0 {
		return nil
	}
	_, err = w.git(ctx, append([]string{"--literal-pathspecs", "-C", wt, "checkout", "--"}, links...)...)
	return err
}

// Home is the agent's working folder for a PR.
type Home struct {
	Dir    string
	Source string // "clone" (your checkout) or "clean" (LGTMe's folder)
	Reason string // why the clean folder was used, for the UI
}

var remoteRe = regexp.MustCompile(`(?:^|\s|@|//)github\.com[:/]([^/\s]+)/([^/\s]+?)(?:\.git)?(?:\s|$)`)

// ResolveHome picks the agent working folder: the launch folder when it's a
// trusted clone of the PR's repository (see isTrustedClone), otherwise LGTMe's
// clean folder containing only LGTMe's instructions.
func (w *Workspace) ResolveHome(ctx context.Context, owner, repo, defaultBranch, launchDir, instructions string) (*Home, error) {
	// The clean folder's path is built from these, as in Prepare.
	if err := paths.SafeName(owner); err != nil {
		return nil, err
	}
	if err := paths.SafeName(repo); err != nil {
		return nil, err
	}
	reason := ""
	if launchDir != "" {
		ok, why := w.isTrustedClone(ctx, launchDir, owner, repo, defaultBranch)
		if ok {
			return &Home{Dir: launchDir, Source: "clone"}, nil
		}
		reason = why
	}
	dir := w.Layout.CleanHome(owner, repo)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		if err := writeIfChanged(filepath.Join(dir, name), instructions); err != nil {
			return nil, err
		}
	}
	return &Home{Dir: dir, Source: "clean", Reason: reason}, nil
}

// agentConfig are pathspecs for the files that configure agents (instructions,
// settings, hooks, MCP servers, skills).
var agentConfig = []string{
	":(glob)**/CLAUDE.md", ":(glob)**/AGENTS.md", ":(glob)**/AGENTS.override.md", ":(glob)**/GEMINI.md",
	":(glob)**/.claude/**", ".mcp.json", "opencode.json", "opencode.jsonc", ".opencode", ".gemini",
	".codex", ".agents",
}

// isTrustedClone reports whether dir is a clone of owner/repo whose agent
// configuration can be trusted: on the default branch, tracking the
// repository's remote, with agent configuration identical to that remote's
// default branch and no local changes to it. When dir is a clone of the
// repository but isn't trusted, the reason says why.
func (w *Workspace) isTrustedClone(ctx context.Context, dir, owner, repo, defaultBranch string) (bool, string) {
	top, err := w.git(ctx, "-C", dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false, ""
	}
	remotes, err := w.git(ctx, "-C", top, "remote", "-v")
	if err != nil || !matchesRepo(remotes, owner, repo) {
		return false, ""
	}
	untrusted := func(format string, a ...any) (bool, string) {
		return false, fmt.Sprintf("your clone at %s ", top) + fmt.Sprintf(format, a...) + ", so its agent configuration isn't trusted"
	}
	branch, _ := w.git(ctx, "-C", top, "symbolic-ref", "--quiet", "--short", "HEAD")
	if branch != defaultBranch {
		return untrusted("is on %q, not %q", branch, defaultBranch)
	}
	remote, _ := w.git(ctx, "-C", top, "config", "--get", "branch."+branch+".remote")
	if remote == "" {
		remote = "origin"
	}
	url := ""
	if refSafe.MatchString(remote) && !strings.HasPrefix(remote, "-") {
		url, _ = w.git(ctx, "-C", top, "config", "--get", "remote."+remote+".url")
	}
	if !matchesRepo(url, owner, repo) {
		return untrusted("tracks %q, which isn't github.com/%s/%s", remote, owner, repo)
	}
	upstream := "refs/remotes/" + remote + "/" + defaultBranch
	if _, err := w.git(ctx, "-C", top, "rev-parse", "--verify", "--quiet", upstream+"^{commit}"); err != nil {
		return untrusted("has no %s/%s to compare with", remote, defaultBranch)
	}
	if _, err := w.git(ctx, append([]string{"-C", top, "diff", "--quiet", "--no-ext-diff", "--no-textconv", upstream, "HEAD", "--"}, agentConfig...)...); err != nil {
		return untrusted("has agent configuration that differs from %s/%s", remote, defaultBranch)
	}
	changed, err := w.git(ctx, append([]string{"-C", top, "status", "--porcelain", "--untracked-files=all", "--"}, agentConfig...)...)
	if err != nil || changed != "" {
		return untrusted("has uncommitted changes to agent configuration")
	}
	return true, ""
}

// matchesRepo reports whether remotes (git remote -v output or a URL) names
// github.com/owner/repo.
func matchesRepo(remotes, owner, repo string) bool {
	for _, m := range remoteRe.FindAllStringSubmatch(remotes, -1) {
		if strings.EqualFold(m[1], owner) && strings.EqualFold(m[2], repo) {
			return true
		}
	}
	return false
}

func writeIfChanged(path, content string) error {
	if b, err := os.ReadFile(path); err == nil && string(b) == content { // #nosec G304 -- path under LGTMe's data folder
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func flock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- lock file under LGTMe's data folder
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
