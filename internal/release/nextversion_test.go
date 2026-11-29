package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func scriptPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	p := filepath.Join(filepath.Dir(file), "..", "..", "scripts", "next-version.sh")
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	return p
}

type repo struct {
	t   *testing.T
	dir string
	env []string
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	for _, bin := range []string{"git", "bash"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not installed", bin)
		}
	}
	dir := t.TempDir()
	home := t.TempDir()
	r := &repo{t: t, dir: dir, env: append(os.Environ(),
		"HOME="+home,
		"XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, "gitconfig"),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)}
	r.git("init", "-q")
	return r
}

func (r *repo) run(name string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) git(args ...string) string { return r.run("git", args...) }

func (r *repo) commit(msg string) {
	r.git("commit", "-q", "--allow-empty", "--no-gpg-sign", "-m", msg)
}

func (r *repo) tag(name string) { r.git("tag", name) }

func (r *repo) next(mode string) string { return r.run("bash", scriptPath(r.t), mode) }

func TestNextVersion(t *testing.T) {
	cases := []struct {
		name    string
		tags    []string // tagged on an initial commit, in order
		commits []string
		mode    string
		want    string
	}{
		{"no tags chore", nil, []string{"chore: init"}, "stable", "v0.0.1"},
		{"no tags feat", nil, []string{"chore: init", "feat: first feature"}, "stable", "v0.1.0"},
		{"no tags breaking", nil, []string{"feat!: big"}, "stable", "v0.1.0"},
		{"fix after v0.1.0", []string{"v0.1.0"}, []string{"fix: a bug"}, "stable", "v0.1.1"},
		{"feat after v0.1.0", []string{"v0.1.0"}, []string{"fix: a bug", "feat(ui): thing"}, "stable", "v0.2.0"},
		{"breaking while 0.x", []string{"v0.1.0"}, []string{"feat!: breaking"}, "stable", "v0.2.0"},
		{"breaking footer while 0.x", []string{"v0.1.0"}, []string{"fix: x\n\nBREAKING CHANGE: gone"}, "stable", "v0.2.0"},
		{"breaking after v1.2.3", []string{"v1.2.3"}, []string{"feat!: breaking"}, "stable", "v2.0.0"},
		{"scoped breaking after v1.2.3", []string{"v1.2.3"}, []string{"refactor(api)!: rename"}, "stable", "v2.0.0"},
		{"breaking footer after v1.2.3", []string{"v1.2.3"}, []string{"chore: x\n\nbody\n\nBREAKING CHANGE: gone"}, "stable", "v2.0.0"},
		{"non-feat type is patch", []string{"v1.2.3"}, []string{"docs: readme", "feature: not conventional"}, "stable", "v1.2.4"},
		{"highest stable tag wins", []string{"v0.10.0", "v0.9.0"}, []string{"fix: x"}, "stable", "v0.10.1"},
		{"rc first", []string{"v0.1.0"}, []string{"feat: x"}, "rc", "v0.2.0-rc.1"},
		{"rc tags ignored for base", []string{"v0.1.0", "v0.2.0-rc.1", "v0.2.0-rc.2"}, []string{"fix: x"}, "stable", "v0.1.1"},
		{"rc after rc.1", []string{"v0.1.0", "v0.2.0-rc.1"}, []string{"feat: x"}, "rc", "v0.2.0-rc.2"},
		{"rc numeric order", []string{"v0.1.0", "v0.2.0-rc.9", "v0.2.0-rc.10"}, []string{"feat: x"}, "rc", "v0.2.0-rc.11"},
		{"rc other version ignored", []string{"v0.1.0", "v0.1.1-rc.3"}, []string{"feat: x"}, "rc", "v0.2.0-rc.1"},
		{"rc only tags", []string{"v0.0.1-rc.1"}, []string{"chore: x"}, "rc", "v0.0.1-rc.2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo(t)
			if len(tc.tags) > 0 {
				r.commit("chore: base")
				for _, tg := range tc.tags {
					r.tag(tg)
				}
			}
			for _, c := range tc.commits {
				r.commit(c)
			}
			if got := r.next(tc.mode); got != tc.want {
				t.Errorf("next-version.sh %s = %s, want %s", tc.mode, got, tc.want)
			}
		})
	}
}

func TestNextVersionRCSequence(t *testing.T) {
	r := newRepo(t)
	r.commit("feat: first")
	if got := r.next("stable"); got != "v0.1.0" {
		t.Fatalf("stable = %s", got)
	}
	r.tag("v0.1.0")
	r.commit("feat: second")
	if got := r.next("rc"); got != "v0.2.0-rc.1" {
		t.Fatalf("rc = %s, want v0.2.0-rc.1", got)
	}
	r.tag("v0.2.0-rc.1")
	r.commit("fix: follow-up")
	if got := r.next("rc"); got != "v0.2.0-rc.2" {
		t.Fatalf("rc = %s, want v0.2.0-rc.2", got)
	}
	r.tag("v0.2.0-rc.2")
	if got := r.next("stable"); got != "v0.2.0" {
		t.Fatalf("stable = %s, want v0.2.0", got)
	}
}

func TestNextVersionDefaultsToStableAndRejectsBadMode(t *testing.T) {
	r := newRepo(t)
	r.commit("feat: x")
	if got := r.run("bash", scriptPath(t)); got != "v0.1.0" {
		t.Fatalf("default mode = %s", got)
	}
	cmd := exec.Command("bash", scriptPath(t), "beta")
	cmd.Dir = r.dir
	cmd.Env = r.env
	if err := cmd.Run(); err == nil {
		t.Fatal("bad mode accepted")
	}
}
