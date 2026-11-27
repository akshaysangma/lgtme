package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// repoFile returns the path of a file relative to the repository root.
func repoFile(t *testing.T, rel string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	p := filepath.Join(filepath.Dir(file), "..", "..", filepath.FromSlash(rel))
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	return p
}

// runErr runs a command in the repo and returns its output and error.
func (r *repo) runErr(name string, args ...string) (string, error) {
	r.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestChangelog(t *testing.T) {
	r := newRepo(t)
	r.commit("feat: old feature")
	r.tag("v0.1.0")
	r.commit("fix: old fix") // released in an rc only: still listed
	r.tag("v0.1.1-rc.1")
	r.commit("feat(ui): new screen")
	r.commit("docs: readme")
	r.commit("fix!: drop the legacy flag")
	r.commit("chore: tidy\n\nBREAKING CHANGE: config moved")
	r.commit("release: v0.1.1") // merge-commit title of a release PR: left out
	r.git("checkout", "-q", "-b", "side")
	r.commit("test: side branch")
	r.git("checkout", "-q", "-")
	r.git("merge", "-q", "--no-ff", "--no-gpg-sign", "-m", "Merge branch 'side'", "side")

	sha := func(subject string) string {
		return r.git("log", "--format=%h", "--fixed-strings", "--grep", subject, "-n", "1")
	}
	want := strings.Join([]string{
		"### Features",
		"",
		"- feat(ui): new screen (" + sha("feat(ui): new screen") + ")",
		"",
		"### Fixes",
		"",
		"- fix: old fix (" + sha("fix: old fix") + ")",
		"- fix!: drop the legacy flag (" + sha("fix!: drop") + ") **(breaking)**",
		"",
		"### Other",
		"",
		"- docs: readme (" + sha("docs: readme") + ")",
		"- chore: tidy (" + sha("chore: tidy") + ") **(breaking)**",
		"- test: side branch (" + sha("test: side branch") + ")",
	}, "\n")
	if got := r.run("bash", repoFile(t, "scripts/changelog.sh")); got != want {
		t.Errorf("changelog:\n%s\n\nwant:\n%s", got, want)
	}
}

func TestChangelogEmptyAndNoTags(t *testing.T) {
	r := newRepo(t)
	r.commit("chore: init")
	if got := r.run("bash", repoFile(t, "scripts/changelog.sh")); !strings.Contains(got, "- chore: init (") {
		t.Errorf("no tags: %q", got)
	}
	r.tag("v0.0.1")
	if got := r.run("bash", repoFile(t, "scripts/changelog.sh")); got != "_No changes since v0.0.1._" {
		t.Errorf("no changes: %q", got)
	}
}

func TestCommitMsgHook(t *testing.T) {
	hook := repoFile(t, "scripts/hooks/commit-msg")
	r := newRepo(t)
	good := []string{
		"feat: add yanking",
		"fix(update): verify the signature first",
		"refactor(api/v2)!: rename the endpoint",
		"chore(deps): bump the go-minor-patch group with 2 updates",
		"ci(release.yml): pin syft",
		"# Please enter the commit message\n\nfeat: after comments and blanks\n\nbody",
		"Merge branch 'develop' into main",
		"Revert \"feat: add yanking\"",
		"fixup! feat: add yanking",
		"squash! fix: x",
		"amend! fix: x",
	}
	bad := []string{
		"",
		"# only a comment",
		"add yanking",
		"feat:missing space",
		"feat: ",
		"feature: not a type",
		"Feat: capitalised type",
		"feat(UI): uppercase scope",
		"feat(): empty scope",
		"release: v0.2.0",
		"wip",
	}
	check := func(msg string, wantOK bool) {
		f := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
		if err := os.WriteFile(f, []byte(msg+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := r.runErr("bash", hook, f)
		if (err == nil) != wantOK {
			t.Errorf("commit-msg %q: err=%v, want ok=%v\n%s", msg, err, wantOK, out)
		}
	}
	for _, m := range good {
		check(m, true)
	}
	for _, m := range bad {
		check(m, false)
	}
}

func TestPreCommitHookGofmt(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt not on PATH")
	}
	hook := repoFile(t, "scripts/hooks/pre-commit")
	r := newRepo(t)
	// Keep the test hermetic: no gitleaks from the developer's PATH.
	r.env = append(r.env, "PATH="+filepath.Dir(mustLookPath(t, "git"))+string(os.PathListSeparator)+filepath.Dir(mustLookPath(t, "gofmt"))+string(os.PathListSeparator)+"/usr/bin:/bin")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("ok.go", "package x\n\nfunc F() {}\n")
	r.git("add", "ok.go")
	if out, err := r.runErr("bash", hook); err != nil {
		t.Fatalf("formatted file rejected: %v\n%s", err, out)
	}

	// The staged content counts, not the working tree.
	write("bad.go", "package x\nfunc  G( ) {}\n")
	r.git("add", "bad.go")
	write("bad.go", "package x\n\nfunc G() {}\n")
	out, err := r.runErr("bash", hook)
	if err == nil || !strings.Contains(out, "bad.go") {
		t.Fatalf("unformatted staged file accepted: %v\n%s", err, out)
	}
	r.git("add", "bad.go")
	if out, err := r.runErr("bash", hook); err != nil {
		t.Fatalf("fixed file rejected: %v\n%s", err, out)
	}

	write("broken.go", "package x\nfunc {\n")
	r.git("add", "broken.go")
	if out, err := r.runErr("bash", hook); err == nil {
		t.Fatalf("syntax error accepted:\n%s", out)
	}
}

func mustLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not installed", name)
	}
	return p
}

// fakeGH puts a `gh` on PATH that stores one release body in a file.
func fakeGH(t *testing.T, r *repo, body string) (bodyFile string) {
	t.Helper()
	bin := t.TempDir()
	bodyFile = filepath.Join(t.TempDir(), "body")
	if err := os.WriteFile(bodyFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gh := `#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
"release view") cat "$FAKE_GH_BODY"; echo ;;
"release edit")
	while [ $# -gt 0 ]; do
		if [ "$1" = --notes-file ]; then cp "$2" "$FAKE_GH_BODY"; exit 0; fi
		shift
	done
	exit 1 ;;
*) echo "fake gh: unexpected $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o755); err != nil {
		t.Fatal(err)
	}
	r.env = append(r.env, "FAKE_GH_BODY="+bodyFile, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bodyFile
}

func TestYankUnyank(t *testing.T) {
	const marker = "<!-- lgtme:yanked -->"
	yank, unyank := repoFile(t, "scripts/yank.sh"), repoFile(t, "scripts/unyank.sh")
	for name, original := range map[string]string{
		"changelog": "## Changelog\n### Fixes\n* abc123 fix: x\n",
		"empty":     "",
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			bodyFile := fakeGH(t, r, original)
			read := func() string {
				b, err := os.ReadFile(bodyFile)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}

			r.run("bash", yank, "v0.2.0", "corrupts the cache\non upgrade")
			got := read()
			wantPrefix := "**⚠ Yanked:** corrupts the cache on upgrade\n" + marker + "\n"
			if !strings.HasPrefix(got, wantPrefix) || !strings.Contains(got, strings.TrimSpace(original)) {
				t.Fatalf("yanked body:\n%s", got)
			}

			// Yanking twice changes nothing.
			if out := r.run("bash", yank, "v0.2.0", "again"); !strings.Contains(out, "already yanked") {
				t.Errorf("second yank: %s", out)
			}
			if read() != got {
				t.Errorf("second yank changed the body:\n%s", read())
			}

			r.run("bash", unyank, "v0.2.0")
			if got := read(); strings.TrimSpace(got) != strings.TrimSpace(original) {
				t.Errorf("unyanked body = %q, want %q", got, original)
			}
			if out := r.run("bash", unyank, "v0.2.0"); !strings.Contains(out, "not yanked") {
				t.Errorf("second unyank: %s", out)
			}
		})
	}

	r := newRepo(t)
	if out, err := r.runErr("bash", yank, "v0.2.0"); err == nil {
		t.Errorf("yank without a reason succeeded:\n%s", out)
	}
	if out, err := r.runErr("bash", unyank); err == nil {
		t.Errorf("unyank without a tag succeeded:\n%s", out)
	}
}
