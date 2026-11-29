package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	testOS   = "linux"
	testArch = "amd64"
	oldBody  = "#!/bin/sh\necho lgtme v0.1.0\n"
)

type tarEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
}

func makeTarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Mode: 0o755, Typeflag: tf, Linkname: e.linkname}
		if tf == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func script(version string) string {
	return fmt.Sprintf("#!/bin/sh\necho \"lgtme %s (abc123, 2026-01-01) linux/amd64\"\n", version)
}

// fixture is a fake GitHub API with one downloadable release.
type fixture struct {
	t        *testing.T
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
	releases []map[string]any
	assets   map[string][]byte
	srv      *httptest.Server
	exe      string
	token    string
	gotAuth  map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binaries need a POSIX shell")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pub: pub, priv: priv, assets: map[string][]byte{}, gotAuth: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	dir := t.TempDir()
	f.exe = filepath.Join(dir, "lgtme")
	if err := os.WriteFile(f.exe, []byte(oldBody), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/repos/o/r/releases":
		if r.URL.Query().Get("per_page") != "50" {
			http.Error(w, "per_page", http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(f.releases)
	case strings.HasPrefix(r.URL.Path, "/assets/"):
		name := strings.TrimPrefix(r.URL.Path, "/assets/")
		f.gotAuth[name] = r.Header.Get("Authorization")
		if r.Header.Get("Accept") != "application/octet-stream" {
			http.Error(w, "accept", http.StatusBadRequest)
			return
		}
		// Mimic GitHub: the API URL redirects to the CDN.
		http.Redirect(w, r, "/cdn/"+name, http.StatusFound)
	case strings.HasPrefix(r.URL.Path, "/cdn/"):
		data, ok := f.assets[strings.TrimPrefix(r.URL.Path, "/cdn/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	default:
		http.NotFound(w, r)
	}
}

func (f *fixture) addRelease(tag string, draft, prerelease bool, assetNames ...string) {
	var assets []map[string]any
	for _, n := range assetNames {
		assets = append(assets, map[string]any{
			"name": n,
			"url":  f.srv.URL + "/assets/" + n,
			"size": len(f.assets[n]),
		})
	}
	f.releases = append(f.releases, map[string]any{
		"tag_name":   tag,
		"draft":      draft,
		"prerelease": prerelease,
		"assets":     assets,
	})
}

// yank marks an existing release the way scripts/yank.sh does.
func (f *fixture) yank(tag string) {
	for _, r := range f.releases {
		if r["tag_name"] == tag {
			r["body"] = "**⚠ Yanked:** broken\n" + YankedMarker + "\n\n## Changelog\n"
			return
		}
	}
	f.t.Fatalf("no release %s to yank", tag)
}

// publish adds a fully signed release whose binary prints binVersion.
func (f *fixture) publish(tag, binVersion string) {
	archive := ArchiveName(tag, testOS, testArch)
	f.assets[archive] = makeTarGz(f.t, []tarEntry{
		{name: "README.md", body: "readme"},
		{name: "lgtme", body: script(binVersion)},
	})
	f.signAll(archive)
	f.addRelease(tag, false, strings.Contains(tag, "-rc"), archive, "checksums.txt", "checksums.txt.sig")
}

func (f *fixture) signAll(archives ...string) {
	var sums strings.Builder
	for _, a := range archives {
		h := sha256.Sum256(f.assets[a])
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), a)
	}
	f.assets["checksums.txt"] = []byte(sums.String())
	sig := ed25519.Sign(f.priv, f.assets["checksums.txt"])
	f.assets["checksums.txt.sig"] = []byte(base64.StdEncoding.EncodeToString(sig) + "\n")
}

func (f *fixture) updater() *Updater {
	return &Updater{
		Owner: "o", Repo: "r", Token: f.token, BaseURL: f.srv.URL,
		PublicKey: f.pub, Current: "v0.1.0", GOOS: testOS, GOARCH: testArch, ExePath: f.exe,
	}
}

func (f *fixture) latest(ch Channel) *Release {
	f.t.Helper()
	rel, err := f.updater().Latest(context.Background(), ch)
	if err != nil {
		f.t.Fatal(err)
	}
	return rel
}

func (f *fixture) assertUntouched() {
	f.t.Helper()
	got, err := os.ReadFile(f.exe)
	if err != nil {
		f.t.Fatal(err)
	}
	if string(got) != oldBody {
		f.t.Fatalf("exe was modified: %q", got)
	}
	if _, err := os.Stat(f.exe + ".old"); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("unexpected %s.old (err=%v)", f.exe, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(f.exe))
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		f.t.Fatalf("leftover files next to exe: %v", names)
	}
}

func runExe(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command(path, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("running %s: %v: %s", path, err, out)
	}
	return string(out)
}

func TestLatestPerChannel(t *testing.T) {
	f := newFixture(t)
	f.addRelease("v0.1.0", false, false)
	f.addRelease("v0.3.0", true, false) // draft: ignored everywhere
	f.addRelease("v0.2.0", false, false)
	f.addRelease("v0.2.1-rc.1", false, true)
	f.addRelease("v0.2.1-rc.10", false, true)
	f.addRelease("v0.2.1-rc.9", false, true)
	f.addRelease("nightly", false, true)
	f.addRelease("v9.9.9-beta", false, false)

	if got := f.latest(Stable).TagName; got != "v0.2.0" {
		t.Errorf("stable latest = %s, want v0.2.0", got)
	}
	if got := f.latest(RC).TagName; got != "v0.2.1-rc.10" {
		t.Errorf("rc latest = %s, want v0.2.1-rc.10", got)
	}

	// A stable release newer than every rc wins on the rc channel too.
	f.addRelease("v0.2.1", false, false)
	if got := f.latest(RC).TagName; got != "v0.2.1" {
		t.Errorf("rc latest = %s, want v0.2.1", got)
	}

	rel, newer, err := f.updater().Check(context.Background(), Stable)
	if err != nil || !newer || rel.TagName != "v0.2.1" {
		t.Errorf("Check = %v, %v, %v", rel, newer, err)
	}
	u := f.updater()
	u.Current = "v0.2.1"
	if _, newer, err := u.Check(context.Background(), RC); err != nil || newer {
		t.Errorf("Check at latest: newer=%v err=%v", newer, err)
	}
}

func TestLatestSkipsYanked(t *testing.T) {
	f := newFixture(t)
	f.addRelease("v0.1.0", false, false)
	f.addRelease("v0.2.0", false, false)
	f.addRelease("v0.2.1-rc.1", false, true)
	f.addRelease("v0.2.1-rc.2", false, true)
	f.yank("v0.2.0")
	f.yank("v0.2.1-rc.2")

	if got := f.latest(Stable).TagName; got != "v0.1.0" {
		t.Errorf("stable latest = %s, want v0.1.0", got)
	}
	if got := f.latest(RC).TagName; got != "v0.2.1-rc.1" {
		t.Errorf("rc latest = %s, want v0.2.1-rc.1", got)
	}

	// --check: a yanked release is never reported as an update.
	if rel, newer, err := f.updater().Check(context.Background(), Stable); err != nil || newer || rel.TagName != "v0.1.0" {
		t.Errorf("Check = %v, %v, %v; want v0.1.0, not newer", rel, newer, err)
	}

	// A body that only mentions the word "yanked" doesn't count.
	f.releases = nil
	f.addRelease("v0.3.0", false, false)
	f.releases[0]["body"] = "Fixes the bug that got v0.2.0 yanked."
	if got := f.latest(Stable).TagName; got != "v0.3.0" {
		t.Errorf("stable latest = %s, want v0.3.0", got)
	}

	f.yank("v0.3.0")
	if _, err := f.updater().Latest(context.Background(), Stable); err == nil {
		t.Error("want error when every release is yanked")
	}
}

func TestBackgroundCheckSkipsYanked(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	f.yank("v0.2.0")
	c := &backgroundCheck{
		current:    "v0.1.0",
		cachePath:  filepath.Join(t.TempDir(), "update-check.json"),
		now:        time.Now,
		newUpdater: func(context.Context) *Updater { return f.updater() },
	}
	if got := c.start(context.Background(), 3*time.Second)(); got != "" {
		t.Fatalf("notice for a yanked release: %q", got)
	}
}

func TestLatestNoReleases(t *testing.T) {
	f := newFixture(t)
	f.addRelease("v0.2.0-rc.1", false, true)
	if _, err := f.updater().Latest(context.Background(), Stable); err == nil {
		t.Fatal("want error with no stable releases")
	}
}

func TestApplySuccess(t *testing.T) {
	f := newFixture(t)
	f.token = "secret-token"
	f.publish("v0.2.0", "v0.2.0")
	rel := f.latest(Stable)

	// Run through a symlink to check it's resolved.
	link := filepath.Join(t.TempDir(), "lgtme-link")
	if err := os.Symlink(f.exe, link); err != nil {
		t.Fatal(err)
	}
	u := f.updater()
	u.ExePath = link
	if err := u.Apply(context.Background(), rel); err != nil {
		t.Fatal(err)
	}
	if out := runExe(t, f.exe); !strings.Contains(out, "v0.2.0") {
		t.Errorf("new exe output %q", out)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink was replaced: %v", err)
	}
	old, err := os.ReadFile(f.exe + ".old")
	if err != nil || string(old) != oldBody {
		t.Errorf(".old = %q, %v", old, err)
	}
	for _, n := range []string{"checksums.txt", "checksums.txt.sig", ArchiveName("v0.2.0", testOS, testArch)} {
		if f.gotAuth[n] != "Bearer secret-token" {
			t.Errorf("asset %s Authorization = %q", n, f.gotAuth[n])
		}
	}

	// A second update replaces the existing .old.
	f.releases = nil
	f.publish("v0.3.0", "v0.3.0")
	u.Current = "v0.2.0"
	if err := u.Apply(context.Background(), f.latest(Stable)); err != nil {
		t.Fatal(err)
	}
	if out := runExe(t, f.exe+".old"); !strings.Contains(out, "v0.2.0") {
		t.Errorf(".old output %q, want v0.2.0", out)
	}
	if out := runExe(t, f.exe); !strings.Contains(out, "v0.3.0") {
		t.Errorf("exe output %q, want v0.3.0", out)
	}
}

func TestApplyBadSignature(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	f.assets["checksums.txt.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(otherPriv, f.assets["checksums.txt"])) + "\n")

	err := f.updater().Apply(context.Background(), f.latest(Stable))
	if err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("err = %v, want signature error", err)
	}
	f.assertUntouched()

	f.assets["checksums.txt.sig"] = []byte("not base64!!\n")
	if err := f.updater().Apply(context.Background(), f.latest(Stable)); err == nil {
		t.Fatal("malformed signature accepted")
	}
	f.assertUntouched()
}

func TestApplyTamperedChecksumsFile(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	// Swap the archive and rewrite checksums.txt without re-signing.
	archive := ArchiveName("v0.2.0", testOS, testArch)
	f.assets[archive] = makeTarGz(t, []tarEntry{{name: "lgtme", body: script("v0.2.0") + "# evil\n"}})
	h := sha256.Sum256(f.assets[archive])
	f.assets["checksums.txt"] = []byte(hex.EncodeToString(h[:]) + "  " + archive + "\n")

	if err := f.updater().Apply(context.Background(), f.latest(Stable)); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("err = %v, want signature error", err)
	}
	f.assertUntouched()
}

func TestApplyBadChecksum(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	archive := ArchiveName("v0.2.0", testOS, testArch)
	f.assets[archive] = makeTarGz(t, []tarEntry{{name: "lgtme", body: script("v0.2.0") + "# tampered\n"}})

	err := f.updater().Apply(context.Background(), f.latest(Stable))
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
	f.assertUntouched()
}

func TestApplyMissingPlatformAsset(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	u := f.updater()
	u.GOARCH = "riscv64"
	err := u.Apply(context.Background(), f.latest(Stable))
	if err == nil || !strings.Contains(err.Error(), "linux/riscv64") {
		t.Fatalf("err = %v, want missing-platform error", err)
	}
	f.assertUntouched()
}

func TestApplySmokeTestFails(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.1.9")
	err := f.updater().Apply(context.Background(), f.latest(Stable))
	if err == nil || !strings.Contains(err.Error(), "expected version v0.2.0") {
		t.Fatalf("err = %v, want smoke-test error", err)
	}
	f.assertUntouched()

	// An rc binary must not pass for the final release either.
	f.releases = nil
	f.publish("v0.2.0", "v0.2.0-rc.1")
	if err := f.updater().Apply(context.Background(), f.latest(Stable)); err == nil {
		t.Fatal("rc binary accepted for v0.2.0")
	}
	f.assertUntouched()
}

func TestApplyUnsafeArchives(t *testing.T) {
	cases := map[string][]tarEntry{
		"traversal": {{name: "../lgtme", body: script("v0.2.0")}, {name: "lgtme", body: script("v0.2.0")}},
		"absolute":  {{name: "/etc/lgtme", body: "x"}, {name: "lgtme", body: script("v0.2.0")}},
		"symlink":   {{name: "lgtme", typeflag: tar.TypeSymlink, linkname: "/bin/sh"}},
		"missing":   {{name: "README.md", body: "x"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			archive := ArchiveName("v0.2.0", testOS, testArch)
			f.assets[archive] = makeTarGz(t, entries)
			f.signAll(archive)
			f.addRelease("v0.2.0", false, false, archive, "checksums.txt", "checksums.txt.sig")
			if err := f.updater().Apply(context.Background(), f.latest(Stable)); err == nil {
				t.Fatal("unsafe archive accepted")
			}
			f.assertUntouched()
		})
	}
}

func TestApplyHomebrew(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	cellar := filepath.Join(t.TempDir(), "Cellar", "lgtme", "0.1.0", "bin")
	if err := os.MkdirAll(cellar, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(cellar, "lgtme")
	os.WriteFile(exe, []byte(oldBody), 0o755)
	u := f.updater()
	u.ExePath = exe
	err := u.Apply(context.Background(), f.latest(Stable))
	if err == nil || !strings.Contains(err.Error(), "brew upgrade lgtme") {
		t.Fatalf("err = %v, want brew hint", err)
	}
}

func TestApplyUnwritableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	dir := filepath.Dir(f.exe)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	err := f.updater().Apply(context.Background(), f.latest(Stable))
	if err == nil || !strings.Contains(err.Error(), "cannot write") {
		t.Fatalf("err = %v, want permission error", err)
	}
}

func TestRollback(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	if err := Rollback(f.exe); err == nil {
		t.Fatal("rollback without .old succeeded")
	}
	if err := f.updater().Apply(context.Background(), f.latest(Stable)); err != nil {
		t.Fatal(err)
	}
	if err := Rollback(f.exe); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.exe); string(got) != oldBody {
		t.Fatalf("after rollback exe = %q", got)
	}
	if out := runExe(t, f.exe+".old"); !strings.Contains(out, "v0.2.0") {
		t.Fatalf("after rollback .old output %q", out)
	}
	// Rolling back again restores the update.
	if err := Rollback(f.exe); err != nil {
		t.Fatal(err)
	}
	if out := runExe(t, f.exe); !strings.Contains(out, "v0.2.0") {
		t.Fatalf("after second rollback exe output %q", out)
	}
}

func TestPlaceholderKey(t *testing.T) {
	if _, err := parsePublicKey(placeholderKey); !errors.Is(err, ErrNoReleaseKey) {
		t.Fatalf("placeholder: err = %v", err)
	}
	if publicKeyBase64 == placeholderKey {
		if _, err := ReleasePublicKey(); !errors.Is(err, ErrNoReleaseKey) {
			t.Fatalf("ReleasePublicKey: err = %v", err)
		}
	}
	if _, err := parsePublicKey("AAAA"); err == nil {
		t.Fatal("short key accepted")
	}

	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	u := f.updater()
	u.PublicKey = nil
	if err := u.Apply(context.Background(), f.latest(Stable)); !errors.Is(err, ErrNoReleaseKey) {
		t.Fatalf("Apply without key: err = %v", err)
	}
	f.assertUntouched()
}

func TestBackgroundCheck(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "v0.2.0")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	calls := 0
	c := &backgroundCheck{
		current:   "v0.1.0",
		cachePath: filepath.Join(t.TempDir(), "lgtme", "update-check.json"),
		now:       func() time.Time { return now },
		newUpdater: func(context.Context) *Updater {
			calls++
			return f.updater()
		},
	}
	want := "Update available: v0.2.0 (you have v0.1.0). Run: lgtme update"
	if got := c.start(context.Background(), 3*time.Second)(); got != want {
		t.Fatalf("notice = %q", got)
	}
	var cc checkCache
	data, err := os.ReadFile(c.cachePath)
	if err != nil || json.Unmarshal(data, &cc) != nil || cc.Latest != "v0.2.0" || cc.Channel != Stable {
		t.Fatalf("cache = %s, %v", data, err)
	}

	// Within 24h the cache answers without the network.
	now = now.Add(time.Hour)
	f.releases = nil
	f.publish("v0.3.0", "v0.3.0")
	if got := c.start(context.Background(), 3*time.Second)(); got != want || calls != 1 {
		t.Fatalf("cached notice = %q, calls = %d", got, calls)
	}

	// After 24h it checks again.
	now = now.Add(24 * time.Hour)
	if got := c.start(context.Background(), 3*time.Second)(); !strings.Contains(got, "v0.3.0") || calls != 2 {
		t.Fatalf("refreshed notice = %q, calls = %d", got, calls)
	}

	// Up to date: no notice.
	c.current = "v0.3.0"
	if got := c.start(context.Background(), 3*time.Second)(); got != "" {
		t.Fatalf("notice when current = %q", got)
	}
}

func TestBackgroundCheckDisabled(t *testing.T) {
	called := false
	nu := func(context.Context) *Updater { called = true; return nil }
	if got := StartBackgroundCheck(context.Background(), "dev", nu)(); got != "" || called {
		t.Fatalf("dev build: %q, called=%v", got, called)
	}
	t.Setenv("LGTME_NO_UPDATE_CHECK", "1")
	if got := StartBackgroundCheck(context.Background(), "v0.1.0", nu)(); got != "" || called {
		t.Fatalf("disabled: %q, called=%v", got, called)
	}
}

func TestBackgroundCheckBudget(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-block }))
	t.Cleanup(func() { close(block); srv.Close() })
	c := &backgroundCheck{
		current:   "v0.1.0",
		cachePath: filepath.Join(t.TempDir(), "update-check.json"),
		now:       time.Now,
		newUpdater: func(context.Context) *Updater {
			return &Updater{Owner: "o", Repo: "r", BaseURL: srv.URL}
		},
	}
	start := time.Now()
	if got := c.start(context.Background(), 200*time.Millisecond)(); got != "" {
		t.Fatalf("notice = %q", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("waited %v", d)
	}
}
