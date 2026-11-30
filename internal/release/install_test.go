package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/akshaysangma/lgtme/internal/update"
)

// Tests for scripts/install.sh. Each test runs the real script against a fake
// GitHub API and asset host (httptest), with a fake release signed by a
// throwaway ed25519 key that reaches the script through
// LGTME_INSTALL_TEST_PUBKEY.

const (
	installRepo = "akshaysangma/lgtme"
	fakeToken   = "ghp_installTestToken0123456789abcdef"
	yankMarker  = "<!-- lgtme:yanked -->"
	// A release body with JSON-hostile content, so the script's JSON parsing
	// is exercised on more than the happy path.
	trickyBody = "## Changelog\n- feat: thing (\"quoted\") {x} [y], back\\slash\n\"tag_name\": \"v9.9.9\", \"draft\": true\n\ttab <b>&</b>"
)

type tarEntry struct {
	name     string
	body     string
	mode     int64
	typeflag byte
	linkname string
}

type fakeRelease struct {
	tag        string
	prerelease bool
	draft      bool
	body       string
	names      []string
	assets     map[string][]byte
}

// fakeLgtme is the tiny `lgtme` packed into fake releases.
func fakeLgtme(tag, goos, goarch string) string {
	return fmt.Sprintf("#!/bin/sh\necho \"lgtme %s (abc1234, 2026-11-27T00:00:00Z) %s/%s\"\n", tag, goos, goarch)
}

func defaultEntries(tag, goos, goarch string) []tarEntry {
	return []tarEntry{
		{name: "README.md", body: "# LGTMe\n", mode: 0o644},
		{name: "lgtme", body: fakeLgtme(tag, goos, goarch), mode: 0o755},
		{name: "LICENSE", body: "Apache-2.0\n", mode: 0o644},
	}
}

func makeTarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: e.typeflag, Linkname: e.linkname}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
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

var platforms = [][2]string{{"darwin", "amd64"}, {"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}}

// newRelease builds a release like GoReleaser's: one archive per platform,
// checksums.txt and checksums.txt.sig signed with key. entries, if not nil,
// replaces the archive contents.
func newRelease(t *testing.T, key ed25519.PrivateKey, tag string, entries func(goos, goarch string) []tarEntry) *fakeRelease {
	t.Helper()
	if entries == nil {
		entries = func(goos, goarch string) []tarEntry { return defaultEntries(tag, goos, goarch) }
	}
	r := &fakeRelease{tag: tag, prerelease: strings.Contains(tag, "-rc"), body: trickyBody, assets: map[string][]byte{}}
	var sums strings.Builder
	for _, p := range platforms {
		name := fmt.Sprintf("lgtme_%s_%s_%s.tar.gz", strings.TrimPrefix(tag, "v"), p[0], p[1])
		data := makeTarGz(t, entries(p[0], p[1]))
		sum := sha256.Sum256(data)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), name)
		r.add(name, data)
	}
	r.add("checksums.txt", []byte(sums.String()))
	r.add("checksums.txt.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(sums.String())))+"\n"))
	return r
}

func (r *fakeRelease) add(name string, data []byte) {
	if _, ok := r.assets[name]; !ok {
		r.names = append(r.names, name)
	}
	r.assets[name] = data
}

func (r *fakeRelease) archive(goos, goarch string) string {
	return fmt.Sprintf("lgtme_%s_%s_%s.tar.gz", strings.TrimPrefix(r.tag, "v"), goos, goarch)
}

type fakeRequest struct {
	server, path, auth, accept string
}

// fakeGitHub serves the GitHub API (api) and the asset host (cdn). Release
// assets requested through the API with Accept: application/octet-stream
// redirect to the CDN, like GitHub's pre-signed asset URLs.
type fakeGitHub struct {
	t          *testing.T
	api, cdn   *httptest.Server
	key        ed25519.PrivateKey
	pub        string
	private    bool // anonymous API and download requests get 404
	escapeHTML bool // encode < > & as \u003c etc. (GitHub doesn't)
	indent     bool // pretty-print JSON (GitHub doesn't)

	mu       sync.Mutex
	releases []*fakeRelease // newest first
	requests []fakeRequest
}

// newFakeGitHub starts the fake servers. Options run before they start, and
// releases are only shared with the servers once complete (see release), so
// handlers never race with a test's setup.
func newFakeGitHub(t *testing.T, opts ...func(*fakeGitHub)) *fakeGitHub {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeGitHub{t: t, key: key, pub: base64.StdEncoding.EncodeToString(pub)}
	for _, o := range opts {
		o(f)
	}
	f.api = httptest.NewServer(http.HandlerFunc(f.serveAPI))
	f.cdn = httptest.NewServer(http.HandlerFunc(f.serveCDN))
	t.Cleanup(f.api.Close)
	t.Cleanup(f.cdn.Close)
	return f
}

func private(f *fakeGitHub) { f.private = true }

// release adds a release, newer than the ones already added, after applying
// edits to it.
func (f *fakeGitHub) release(tag string, edits ...func(*fakeRelease)) {
	r := newRelease(f.t, f.key, tag, nil)
	for _, e := range edits {
		e(r)
	}
	f.addRelease(r)
}

func (f *fakeGitHub) addRelease(r *fakeRelease) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append([]*fakeRelease{r}, f.releases...)
}

func (f *fakeGitHub) record(server string, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, fakeRequest{server: server, path: r.URL.RequestURI(), auth: r.Header.Get("Authorization"), accept: r.Header.Get("Accept")})
}

func (f *fakeGitHub) requestLog() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.requests...)
}

func (f *fakeGitHub) find(tag string) *fakeRelease {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.releases {
		if r.tag == tag {
			return r
		}
	}
	return nil
}

func (f *fakeGitHub) assetID(r *fakeRelease, name string) string {
	return r.tag + "--" + name
}

func (f *fakeGitHub) releaseObject(r *fakeRelease) map[string]any {
	user := map[string]any{"login": "github-actions[bot]", "id": 41898282, "type": "Bot", "url": f.api.URL + "/users/github-actions%5Bbot%5D", "site_admin": false}
	assets := []map[string]any{}
	for i, n := range r.names {
		assets = append(assets, map[string]any{
			"url":                  f.api.URL + "/repos/" + installRepo + "/releases/assets/" + f.assetID(r, n),
			"id":                   1000 + i,
			"name":                 n,
			"label":                "",
			"uploader":             user,
			"content_type":         "application/octet-stream",
			"state":                "uploaded",
			"size":                 len(r.assets[n]),
			"download_count":       0,
			"browser_download_url": "https://github.com/" + installRepo + "/releases/download/" + r.tag + "/" + n,
		})
	}
	return map[string]any{
		"url":        f.api.URL + "/repos/" + installRepo + "/releases/1",
		"html_url":   "https://github.com/" + installRepo + "/releases/tag/" + r.tag,
		"id":         1,
		"author":     user,
		"tag_name":   r.tag,
		"name":       r.tag,
		"draft":      r.draft,
		"prerelease": r.prerelease,
		"body":       r.body,
		"assets":     assets,
		"reactions":  map[string]any{"+1": 0, "url": "x"},
		"mentions":   []any{},
	}
}

func (f *fakeGitHub) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(f.escapeHTML)
	if f.indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		f.t.Error(err)
	}
}

func notFound(w http.ResponseWriter) {
	http.Error(w, `{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"404"}`, http.StatusNotFound)
}

func (f *fakeGitHub) serveAPI(w http.ResponseWriter, r *http.Request) {
	f.record("api", r)
	auth := r.Header.Get("Authorization")
	if auth != "" && auth != "Bearer "+fakeToken {
		http.Error(w, `{"message":"Bad credentials","status":"401"}`, http.StatusUnauthorized)
		return
	}
	if f.private && auth == "" {
		notFound(w)
		return
	}
	prefix := "/repos/" + installRepo
	if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		notFound(w)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, prefix)
	f.mu.Lock()
	releases := append([]*fakeRelease(nil), f.releases...)
	f.mu.Unlock()
	switch {
	case p == "":
		f.writeJSON(w, map[string]any{"full_name": installRepo, "private": f.private})
	case p == "/releases":
		if got := r.URL.Query().Get("per_page"); got != "20" {
			f.t.Errorf("releases listed with per_page=%q, want 20", got)
		}
		list := []map[string]any{}
		for _, rel := range releases {
			list = append(list, f.releaseObject(rel))
		}
		f.writeJSON(w, list)
	case p == "/releases/latest":
		for _, rel := range releases {
			if !rel.draft && !rel.prerelease {
				f.writeJSON(w, f.releaseObject(rel))
				return
			}
		}
		notFound(w)
	case strings.HasPrefix(p, "/releases/tags/"):
		if rel := f.find(strings.TrimPrefix(p, "/releases/tags/")); rel != nil {
			f.writeJSON(w, f.releaseObject(rel))
			return
		}
		notFound(w)
	case strings.HasPrefix(p, "/releases/assets/"):
		id := strings.TrimPrefix(p, "/releases/assets/")
		for _, rel := range releases {
			for _, n := range rel.names {
				if f.assetID(rel, n) != id {
					continue
				}
				if r.Header.Get("Accept") != "application/octet-stream" {
					f.writeJSON(w, map[string]any{"name": n, "url": "metadata, not the asset"})
					return
				}
				http.Redirect(w, r, f.cdn.URL+"/cdn/"+rel.tag+"/"+n+"?X-Amz-Signature=fake", http.StatusFound)
				return
			}
		}
		notFound(w)
	default:
		notFound(w)
	}
}

func (f *fakeGitHub) serveCDN(w http.ResponseWriter, r *http.Request) {
	f.record("cdn", r)
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 3 {
		notFound(w)
		return
	}
	rel := f.find(parts[1])
	if rel == nil {
		notFound(w)
		return
	}
	data, ok := rel.assets[parts[2]]
	if !ok {
		notFound(w)
		return
	}
	switch parts[0] {
	case "cdn":
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	case "download": // the public browser_download_url
		if f.private {
			notFound(w)
			return
		}
		http.Redirect(w, r, f.cdn.URL+"/cdn/"+rel.tag+"/"+parts[2]+"?X-Amz-Signature=fake", http.StatusFound)
	default:
		notFound(w)
	}
}

// ---------------------------------------------------------------- running

type installOpts struct {
	shell   string   // default "sh"
	args    []string // script arguments
	token   string   // GH_TOKEN
	ghToken string   // a fake `gh` on PATH prints this for `gh auth token`
	hide    []string // tools hidden from PATH
	jq      bool     // put jq (or gojq as jq) on PATH; otherwise jq is hidden
	uname   [2]string
	pubkey  *string // LGTME_INSTALL_TEST_PUBKEY; default the fake release key
	env     []string
	// pathPrefix goes at the front of PATH.
	pathPrefix string
}

type installResult struct {
	out  string
	err  error
	home string
	tmp  string
	bin  string // the default install dir, $HOME/.local/bin
}

var (
	toolPaths   sync.Map // hidden-tools key -> directory
	toolPathDir string
	toolPathMu  sync.Mutex
)

// TestMain removes the shared tool directories built by toolPath.
func TestMain(m *testing.M) {
	code := m.Run()
	if toolPathDir != "" {
		_ = os.RemoveAll(toolPathDir)
	}
	os.Exit(code)
}

// toolPath returns a directory of symlinks to everything on PATH except the
// hidden tools. gh, jq and lgtme are always hidden, so a developer's real
// login, jq or lgtme never leak into a test. Directories are built once per
// set of hidden tools: listing PATH can be slow (e.g. Windows dirs on WSL).
func toolPath(t *testing.T, hide ...string) string {
	t.Helper()
	hidden := append([]string{"gh", "jq", "gojq", "lgtme"}, hide...)
	sort.Strings(hidden)
	key := strings.Join(hidden, ",")
	if dir, ok := toolPaths.Load(key); ok {
		return dir.(string)
	}
	toolPathMu.Lock()
	defer toolPathMu.Unlock()
	if dir, ok := toolPaths.Load(key); ok {
		return dir.(string)
	}
	if toolPathDir == "" {
		d, err := os.MkdirTemp("", "lgtme-install-test-path-")
		if err != nil {
			t.Fatal(err)
		}
		toolPathDir = d
	}
	dir, err := os.MkdirTemp(toolPathDir, "path-")
	if err != nil {
		t.Fatal(err)
	}
	skip := map[string]bool{}
	for _, h := range hidden {
		skip[h] = true
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(d) {
			continue
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if skip[name] || e.IsDir() {
				continue
			}
			dst := filepath.Join(dir, name)
			if _, err := os.Lstat(dst); err == nil {
				continue
			}
			if err := os.Symlink(filepath.Join(d, name), dst); err != nil {
				t.Fatal(err)
			}
		}
	}
	toolPaths.Store(key, dir)
	return dir
}

func writeExe(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func jqBinary() string {
	for _, name := range []string{"jq", "gojq"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if p := filepath.Join(home, "go", "bin", "gojq"); isExecutable(p) {
			return p
		}
	}
	return ""
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

func (f *fakeGitHub) install(t *testing.T, o installOpts) installResult {
	t.Helper()
	shell := o.shell
	if shell == "" {
		shell = "sh"
	}
	shellPath, err := exec.LookPath(shell)
	if err != nil {
		t.Skipf("%s not installed", shell)
	}
	home, tmp, shim := t.TempDir(), t.TempDir(), t.TempDir()

	uname := o.uname
	if uname == [2]string{} {
		uname = [2]string{"Linux", "x86_64"}
	}
	writeExe(t, filepath.Join(shim, "uname"), fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\n-m) echo %q ;;\n*) echo %q ;;\nesac\n", uname[1], uname[0]))
	if o.ghToken != "" {
		writeExe(t, filepath.Join(shim, "gh"), fmt.Sprintf("#!/bin/sh\nif [ \"$1 $2\" = \"auth token\" ]; then echo %q; exit 0; fi\nexit 1\n", o.ghToken))
	}
	if o.jq {
		jq := jqBinary()
		if jq == "" {
			t.Skip("neither jq nor gojq is installed")
		}
		if err := os.Symlink(jq, filepath.Join(shim, "jq")); err != nil {
			t.Fatal(err)
		}
	}

	pub := f.pub
	if o.pubkey != nil {
		pub = *o.pubkey
	}
	path := shim + string(os.PathListSeparator) + toolPath(t, o.hide...)
	if o.pathPrefix != "" {
		path = o.pathPrefix + string(os.PathListSeparator) + path
	}
	env := []string{
		"PATH=" + path,
		"HOME=" + home,
		"TMPDIR=" + tmp,
		"LANG=C",
		"NO_COLOR=1",
		"LGTME_INSTALL_API=" + f.api.URL,
		"LGTME_INSTALL_DOWNLOAD_BASE=" + f.cdn.URL + "/download",
	}
	if pub != "" {
		env = append(env, "LGTME_INSTALL_TEST_PUBKEY="+pub)
	}
	if o.token != "" {
		env = append(env, "GH_TOKEN="+o.token)
	}
	env = append(env, o.env...)

	cmd := exec.Command(shellPath, append([]string{repoFile(t, "scripts/install.sh")}, o.args...)...)
	cmd.Env = env
	cmd.Dir = home
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.CombinedOutput()
	res := installResult{out: string(out), err: err, home: home, tmp: tmp, bin: filepath.Join(home, ".local", "bin")}

	// Whatever happened, the work directory is gone and no token was printed.
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Errorf("temporary files left in TMPDIR: %v", left)
	}
	for _, tok := range []string{fakeToken, o.token, o.ghToken} {
		if tok != "" && strings.Contains(res.out, tok) {
			t.Errorf("the output contains the token %q:\n%s", tok, res.out)
		}
	}
	return res
}

func (r installResult) ok(t *testing.T) installResult {
	t.Helper()
	if r.err != nil {
		t.Fatalf("install failed: %v\n%s", r.err, r.out)
	}
	return r
}

func (r installResult) fails(t *testing.T, want ...string) installResult {
	t.Helper()
	if r.err == nil {
		t.Fatalf("install succeeded, want failure:\n%s", r.out)
	}
	var ee *exec.ExitError
	if !errors.As(r.err, &ee) {
		t.Fatalf("install did not run: %v", r.err)
	}
	for _, w := range want {
		if !strings.Contains(r.out, w) {
			t.Errorf("output lacks %q:\n%s", w, r.out)
		}
	}
	return r
}

// runs checks that dir/lgtme exists, is 0755 and reports tag.
func (r installResult) runs(t *testing.T, dir, tag string) {
	t.Helper()
	bin := filepath.Join(dir, "lgtme")
	fi, err := os.Stat(bin)
	if err != nil {
		t.Fatalf("lgtme not installed: %v\n%s", err, r.out)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("mode %v, want 0755", fi.Mode().Perm())
	}
	out, err := exec.Command(bin, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("installed lgtme doesn't run: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), " "+tag+" ") {
		t.Errorf("installed lgtme reports %q, want %s", out, tag)
	}
	if !strings.Contains(r.out, "lgtme "+tag+" (") {
		t.Errorf("installer output doesn't show the installed version %s:\n%s", tag, r.out)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "lgtme" {
			t.Errorf("unexpected file %s left in the install dir", e.Name())
		}
	}
}

func notInstalled(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("install dir should be untouched, has %v", names)
	}
}

// opensslEd25519 reports whether the openssl on PATH can verify ed25519
// signatures the way the script does.
func opensslEd25519(t *testing.T) bool {
	t.Helper()
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		return false
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pem := "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA" + base64.StdEncoding.EncodeToString(pub) + "\n-----END PUBLIC KEY-----\n"
	files := map[string][]byte{"k.pem": []byte(pem), "m": []byte("r"), "s": ed25519.Sign(key, []byte("r"))}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(openssl, "pkeyutl", "-verify", "-pubin", "-inkey", "k.pem", "-rawin", "-in", "m", "-sigfile", "s")
	cmd.Dir = dir
	return cmd.Run() == nil
}

func checkSignatureMessage(t *testing.T, out string) {
	t.Helper()
	if opensslEd25519(t) {
		if !strings.Contains(out, "Signature verified (ed25519") {
			t.Errorf("openssl supports ed25519 but the signature wasn't verified:\n%s", out)
		}
	} else if !strings.Contains(out, "signature of checksums.txt was NOT verified") {
		t.Errorf("no warning that the signature wasn't verified:\n%s", out)
	}
}

func parsers() []struct {
	name string
	jq   bool
} {
	return []struct {
		name string
		jq   bool
	}{{"awk", false}, {"jq", true}}
}

// ---------------------------------------------------------------- tests

func TestInstallStable(t *testing.T) {
	t.Parallel()
	for _, p := range parsers() {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.release("v0.1.0")
			f.release("v0.2.0")
			f.release("v0.3.0-rc.1")
			r := f.install(t, installOpts{token: fakeToken, jq: p.jq}).ok(t)
			r.runs(t, r.bin, "v0.2.0")
			checkSignatureMessage(t, r.out)
			for _, w := range []string{"Checksum verified (SHA-256)", "v0.2.0 (stable channel)", "auth      GH_TOKEN", "lgtme update", "LGTME_INSTALL_TEST_PUBKEY is set"} {
				if !strings.Contains(r.out, w) {
					t.Errorf("output lacks %q:\n%s", w, r.out)
				}
			}
			// Not on PATH: hints for each shell.
			for _, w := range []string{`export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc`, "~/.bashrc", "fish_add_path ~/.local/bin"} {
				if !strings.Contains(r.out, w) {
					t.Errorf("PATH hint lacks %q:\n%s", w, r.out)
				}
			}
		})
	}
}

// The script runs the same in every POSIX shell we can find.
func TestInstallShells(t *testing.T) {
	t.Parallel()
	for _, shell := range []string{"sh", "dash", "bash", "ksh", "mksh", "posh"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.release("v0.2.0")
			r := f.install(t, installOpts{shell: shell, token: fakeToken}).ok(t)
			r.runs(t, r.bin, "v0.2.0")
		})
	}
}

func TestInstallRCSkipsYankedAndDrafts(t *testing.T) {
	t.Parallel()
	for _, p := range parsers() {
		for _, style := range []string{"github", "escaped-indented"} {
			t.Run(p.name+"/"+style, func(t *testing.T) {
				t.Parallel()
				f := newFakeGitHub(t, func(f *fakeGitHub) {
					f.escapeHTML = style != "github"
					f.indent = style != "github"
				})
				f.release("v0.1.0")
				f.release("v0.2.0-rc.1")
				f.release("v0.2.0-rc.2", func(r *fakeRelease) { r.body = "**⚠ Yanked:** broken\n" + yankMarker + "\n" + trickyBody })
				f.release("v0.2.0-rc.3", func(r *fakeRelease) { r.draft = true })
				r := f.install(t, installOpts{token: fakeToken, jq: p.jq, args: []string{"--channel", "rc"}}).ok(t)
				r.runs(t, r.bin, "v0.2.0-rc.1")
				if !strings.Contains(r.out, "v0.2.0-rc.1 (rc channel)") {
					t.Errorf("output:\n%s", r.out)
				}
			})
		}
	}
}

// rc picks the newest release of either kind, stable included.
func TestInstallRCPicksNewerStable(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0-rc.1")
	f.release("v0.2.0")
	r := f.install(t, installOpts{token: fakeToken, env: []string{"LGTME_INSTALL_CHANNEL=rc"}}).ok(t)
	r.runs(t, r.bin, "v0.2.0")
}

func TestInstallStableSkipsYankedLatest(t *testing.T) {
	t.Parallel()
	for _, p := range parsers() {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.release("v0.1.0")
			f.release("v0.2.0-rc.1")
			f.release("v0.2.0", func(r *fakeRelease) { r.body = yankMarker + "\nbroken" })
			r := f.install(t, installOpts{token: fakeToken, jq: p.jq}).ok(t)
			r.runs(t, r.bin, "v0.1.0")
		})
	}
}

func TestInstallVersion(t *testing.T) {
	t.Parallel()
	for _, p := range parsers() {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.release("v0.1.0")
			f.release("v0.2.0-rc.1")
			f.release("v0.2.0")
			r := f.install(t, installOpts{token: fakeToken, jq: p.jq, args: []string{"--version", "v0.2.0-rc.1"}}).ok(t)
			r.runs(t, r.bin, "v0.2.0-rc.1")
			if !strings.Contains(r.out, "v0.2.0-rc.1 (requested)") {
				t.Errorf("output:\n%s", r.out)
			}
			// Without the v, as --version=..., replacing the existing binary.
			r2 := f.install(t, installOpts{token: fakeToken, jq: p.jq, args: []string{"--version=0.1.0", "--dir", r.bin}}).ok(t)
			r2.runs(t, r.bin, "v0.1.0")
			if !strings.Contains(r2.out, "(replaced v0.2.0-rc.1)") {
				t.Errorf("output doesn't mention the replaced version:\n%s", r2.out)
			}
		})
	}
}

func TestInstallVersionErrors(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.1.0")
	r := f.install(t, installOpts{token: fakeToken, args: []string{"--version", "v9.9.9"}})
	r.fails(t, "release v9.9.9 wasn't found")
	notInstalled(t, r.bin)

	r = f.install(t, installOpts{token: fakeToken, args: []string{"--version", "latest"}})
	r.fails(t, "isn't a release version")

	r = f.install(t, installOpts{token: fakeToken, args: []string{"--channel", "beta"}})
	r.fails(t, "unknown channel 'beta'")

	r = f.install(t, installOpts{token: fakeToken, args: []string{"--frobnicate"}})
	r.fails(t, "unknown option: --frobnicate", "Usage:")

	r = f.install(t, installOpts{token: fakeToken, args: []string{"--dir"}})
	r.fails(t, "--dir needs a value")
}

func TestInstallNoStableRelease(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.1.0-rc.1")
	f.install(t, installOpts{token: fakeToken}).fails(t, "no stable release yet", "--channel rc")
}

func TestInstallChecksumMismatch(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	name := "lgtme_0.2.0_linux_amd64.tar.gz"
	f.release("v0.2.0", func(r *fakeRelease) {
		tampered := append([]byte(nil), r.assets[name]...)
		tampered[len(tampered)/2] ^= 0xff
		r.assets[name] = tampered
	})

	r := f.install(t, installOpts{token: fakeToken}).fails(t, "checksum mismatch for "+name, "Nothing was installed")
	notInstalled(t, r.bin)

	// An existing binary is left alone.
	dir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := fakeLgtme("v0.1.0", "linux", "amd64")
	writeExe(t, filepath.Join(dir, "lgtme"), old)
	f.install(t, installOpts{token: fakeToken, args: []string{"--dir", dir}}).fails(t, "checksum mismatch")
	if b, _ := os.ReadFile(filepath.Join(dir, "lgtme")); string(b) != old {
		t.Errorf("existing lgtme was changed to %q", b)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("install dir has %d entries, want just lgtme", len(entries))
	}
}

func TestInstallChecksumMissing(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	name := "lgtme_0.2.0_linux_amd64.tar.gz"
	// Re-sign a checksums.txt that lacks the linux/amd64 archive.
	f.release("v0.2.0", func(r *fakeRelease) {
		var kept []string
		for _, l := range strings.Split(strings.TrimSpace(string(r.assets["checksums.txt"])), "\n") {
			if !strings.HasSuffix(l, name) {
				kept = append(kept, l)
			}
		}
		sums := strings.Join(kept, "\n") + "\n"
		r.assets["checksums.txt"] = []byte(sums)
		r.assets["checksums.txt.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(f.key, []byte(sums))) + "\n")
	})
	r := f.install(t, installOpts{token: fakeToken}).fails(t, "checksums.txt has no entry for "+name)
	notInstalled(t, r.bin)
}

func TestInstallBadSignature(t *testing.T) {
	t.Parallel()
	if !opensslEd25519(t) {
		t.Skip("openssl here can't verify ed25519 signatures; the script only warns (see TestInstallWithoutSignatureSupport)")
	}
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(r *fakeRelease){
		"wrong key": func(r *fakeRelease) {
			r.assets["checksums.txt.sig"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(other, r.assets["checksums.txt"])) + "\n")
		},
		"checksums edited": func(r *fakeRelease) {
			r.assets["checksums.txt"] = append(r.assets["checksums.txt"], []byte("0000000000000000000000000000000000000000000000000000000000000000  extra\n")...)
		},
		"malformed": func(r *fakeRelease) { r.assets["checksums.txt.sig"] = []byte("not a signature\n") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.release("v0.2.0", mutate)
			r := f.install(t, installOpts{token: fakeToken}).fails(t, "signature of checksums.txt does NOT verify", "Nothing was installed")
			notInstalled(t, r.bin)
		})
	}

	// The real release key (no test override) rejects a release signed with
	// any other key.
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	empty := ""
	r := f.install(t, installOpts{token: fakeToken, pubkey: &empty}).fails(t, "does NOT verify")
	if strings.Contains(r.out, "LGTME_INSTALL_TEST_PUBKEY") {
		t.Errorf("warned about the test key without it being set:\n%s", r.out)
	}
}

func TestInstallWithoutSignatureSupport(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	r := f.install(t, installOpts{token: fakeToken, hide: []string{"openssl"}}).ok(t)
	r.runs(t, r.bin, "v0.2.0")
	if !strings.Contains(r.out, "openssl isn't installed, so the ed25519 signature of checksums.txt was NOT verified; only the SHA-256 checksum was") {
		t.Errorf("no warning:\n%s", r.out)
	}
}

func TestInstallUnsupportedPlatform(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	for _, c := range []struct {
		uname [2]string
		want  string
	}{
		{[2]string{"Linux", "riscv64"}, "unsupported architecture 'riscv64': lgtme is built for amd64 (x86_64) and arm64 (aarch64) only"},
		{[2]string{"Linux", "i686"}, "unsupported architecture 'i686'"},
		{[2]string{"FreeBSD", "amd64"}, "unsupported operating system 'FreeBSD'"},
		{[2]string{"MINGW64_NT-10.0", "x86_64"}, "Windows isn't supported yet"},
	} {
		r := f.install(t, installOpts{token: fakeToken, uname: c.uname}).fails(t, c.want)
		notInstalled(t, r.bin)
	}
	for _, req := range f.requestLog() {
		t.Errorf("unsupported platforms shouldn't reach the network, got %s %s", req.server, req.path)
	}
}

func TestInstallPlatformMapping(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	for _, c := range []struct {
		uname [2]string
		want  string
	}{
		{[2]string{"Linux", "aarch64"}, "linux/arm64"},
		{[2]string{"Linux", "amd64"}, "linux/amd64"},
		{[2]string{"Darwin", "arm64"}, "darwin/arm64"},
		{[2]string{"Darwin", "x86_64"}, "darwin/amd64"},
	} {
		r := f.install(t, installOpts{token: fakeToken, uname: c.uname}).ok(t)
		r.runs(t, r.bin, "v0.2.0")
		if !strings.Contains(r.out, "platform  "+c.want) {
			t.Errorf("%v: output:\n%s", c.uname, r.out)
		}
		b, _ := os.ReadFile(filepath.Join(r.bin, "lgtme"))
		if !strings.Contains(string(b), c.want) {
			t.Errorf("%v: installed the wrong build: %s", c.uname, b)
		}
	}
}

func TestInstallMissingPlatformBuild(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0", func(r *fakeRelease) {
		name := r.archive("linux", "arm64")
		delete(r.assets, name)
		for i, n := range r.names {
			if n == name {
				r.names = append(r.names[:i], r.names[i+1:]...)
				break
			}
		}
	})
	f.install(t, installOpts{token: fakeToken, uname: [2]string{"Linux", "aarch64"}}).fails(t, "release v0.2.0 has no build for linux/arm64")
}

func TestInstallCreatesDir(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	base := t.TempDir()
	dir := filepath.Join(base, "a", "b c", "bin")
	r := f.install(t, installOpts{token: fakeToken, args: []string{"--dir", dir}}).ok(t)
	r.runs(t, dir, "v0.2.0")
	if !strings.Contains(r.out, "Created "+dir) {
		t.Errorf("output doesn't say the dir was created:\n%s", r.out)
	}

	// LGTME_INSTALL_DIR, and a literal ~ from --dir=~/...
	dir2 := filepath.Join(base, "env-bin")
	r = f.install(t, installOpts{token: fakeToken, env: []string{"LGTME_INSTALL_DIR=" + dir2}}).ok(t)
	r.runs(t, dir2, "v0.2.0")
	r = f.install(t, installOpts{token: fakeToken, args: []string{"--dir=~/tools/bin"}}).ok(t)
	r.runs(t, filepath.Join(r.home, "tools", "bin"), "v0.2.0")
}

func TestInstallOnPathNoHint(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	dir := t.TempDir()
	r := f.install(t, installOpts{token: fakeToken, args: []string{"--dir", dir}, pathPrefix: dir}).ok(t)
	r.runs(t, dir, "v0.2.0")
	if strings.Contains(r.out, "not on your PATH") {
		t.Errorf("PATH hint for a dir that is on PATH:\n%s", r.out)
	}
	if strings.Contains(r.out, "comes first on your PATH") {
		t.Errorf("shadowing warning without another lgtme:\n%s", r.out)
	}

	// Another lgtme earlier on PATH gets a warning.
	other := t.TempDir()
	writeExe(t, filepath.Join(other, "lgtme"), fakeLgtme("v0.0.1", "linux", "amd64"))
	r = f.install(t, installOpts{token: fakeToken, args: []string{"--dir", dir}, pathPrefix: other + string(os.PathListSeparator) + dir}).ok(t)
	if !strings.Contains(r.out, "another lgtme at "+filepath.Join(other, "lgtme")+" comes first on your PATH") {
		t.Errorf("no shadowing warning:\n%s", r.out)
	}
}

func TestInstallRejectsBadArchives(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		entries func(tag, goos, goarch string) []tarEntry
		want    string
	}{
		"symlink": {func(tag, goos, goarch string) []tarEntry {
			return []tarEntry{{name: "lgtme", typeflag: tar.TypeSymlink, linkname: "/bin/sh"}}
		}, "lgtme isn't a regular file"},
		"directory": {func(tag, goos, goarch string) []tarEntry {
			return []tarEntry{{name: "lgtme/", typeflag: tar.TypeDir, mode: 0o755}, {name: "lgtme/x", body: "x", mode: 0o644}}
		}, "has no lgtme binary"},
		"no binary": {func(tag, goos, goarch string) []tarEntry {
			return []tarEntry{{name: "README.md", body: "x", mode: 0o644}}
		}, "has no lgtme binary"},
		"unsafe path": {func(tag, goos, goarch string) []tarEntry {
			return append(defaultEntries(tag, goos, goarch), tarEntry{name: "../evil", body: "x", mode: 0o644})
		}, "contains unsafe paths"},
		"wrong version": {func(tag, goos, goarch string) []tarEntry {
			return []tarEntry{{name: "lgtme", body: fakeLgtme("v6.6.6", goos, goarch), mode: 0o755}}
		}, "expected v0.2.0; refusing to install it"},
		"doesn't run": {func(tag, goos, goarch string) []tarEntry {
			return []tarEntry{{name: "lgtme", body: "#!/bin/sh\necho boom >&2\nexit 3\n", mode: 0o755}}
		}, "doesn't run on this machine: boom"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.addRelease(newRelease(t, f.key, "v0.2.0", func(goos, goarch string) []tarEntry { return c.entries("v0.2.0", goos, goarch) }))
			r := f.install(t, installOpts{token: fakeToken}).fails(t, c.want)
			notInstalled(t, r.bin)
		})
	}
}

func TestInstallAuth(t *testing.T) {
	t.Parallel()

	assetPath := "/repos/" + installRepo + "/releases/assets/"
	// Authenticated: API asset URLs with Accept: application/octet-stream;
	// the token never goes to the CDN.
	checkAuthed := func(t *testing.T, f *fakeGitHub) {
		t.Helper()
		var assetHits int
		for _, req := range f.requestLog() {
			switch req.server {
			case "api":
				if req.auth != "Bearer "+fakeToken {
					t.Errorf("API request %s without the token", req.path)
				}
				if strings.HasPrefix(req.path, assetPath) {
					assetHits++
					if req.accept != "application/octet-stream" {
						t.Errorf("asset %s requested with Accept %q", req.path, req.accept)
					}
				}
			case "cdn":
				if req.auth != "" {
					t.Errorf("token sent to the asset host: %s", req.path)
				}
				if strings.HasPrefix(req.path, "/download/") {
					t.Errorf("authenticated install used the public download URL %s", req.path)
				}
			}
		}
		if assetHits != 3 {
			t.Errorf("%d downloads through the API asset URL, want 3 (archive, checksums, signature)", assetHits)
		}
	}

	t.Run("GH_TOKEN", func(t *testing.T) {
		t.Parallel()
		f := newFakeGitHub(t, private)
		f.release("v0.2.0")
		r := f.install(t, installOpts{token: fakeToken, ghToken: "gho_shouldNotBeUsed"}).ok(t)
		r.runs(t, r.bin, "v0.2.0")
		checkAuthed(t, f)
	})

	t.Run("GITHUB_TOKEN", func(t *testing.T) {
		t.Parallel()
		f := newFakeGitHub(t, private)
		f.release("v0.2.0")
		r := f.install(t, installOpts{env: []string{"GITHUB_TOKEN=" + fakeToken}}).ok(t)
		r.runs(t, r.bin, "v0.2.0")
		if !strings.Contains(r.out, "auth      GITHUB_TOKEN") {
			t.Errorf("output:\n%s", r.out)
		}
		checkAuthed(t, f)
	})

	t.Run("gh auth token", func(t *testing.T) {
		t.Parallel()
		f := newFakeGitHub(t, private)
		f.release("v0.2.0")
		r := f.install(t, installOpts{ghToken: fakeToken}).ok(t)
		r.runs(t, r.bin, "v0.2.0")
		if !strings.Contains(r.out, "auth      gh auth token") {
			t.Errorf("output:\n%s", r.out)
		}
		checkAuthed(t, f)
	})

	t.Run("anonymous public", func(t *testing.T) {
		t.Parallel()
		f := newFakeGitHub(t)
		f.release("v0.2.0")
		r := f.install(t, installOpts{}).ok(t)
		r.runs(t, r.bin, "v0.2.0")
		if !strings.Contains(r.out, "auth      none (anonymous)") {
			t.Errorf("output:\n%s", r.out)
		}
		var downloads int
		for _, req := range f.requestLog() {
			if req.auth != "" {
				t.Errorf("anonymous install sent Authorization to %s %s", req.server, req.path)
			}
			if strings.HasPrefix(req.path, assetPath) {
				t.Errorf("anonymous install used the API asset URL %s", req.path)
			}
			if req.server == "cdn" && strings.HasPrefix(req.path, "/download/v0.2.0/") {
				downloads++
			}
		}
		if downloads != 3 {
			t.Errorf("%d public downloads, want 3", downloads)
		}
	})

	t.Run("anonymous, repo not visible", func(t *testing.T) {
		t.Parallel()
		f := newFakeGitHub(t, private)
		f.release("v0.2.0")
		for _, args := range [][]string{nil, {"--channel", "rc"}, {"--version", "v0.2.0"}} {
			r := f.install(t, installOpts{args: args}).fails(t, "wasn't found on GitHub. Check LGTME_REPO", "gh auth login")
			notInstalled(t, r.bin)
		}
	})

	t.Run("bad token", func(t *testing.T) {
		t.Parallel()
		f := newFakeGitHub(t, private)
		f.release("v0.2.0")
		f.install(t, installOpts{token: "ghp_wrong"}).fails(t, "GitHub rejected the token from GH_TOKEN (HTTP 401)")
	})
}

func TestInstallWget(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("wget", "--version").Output()
	if err != nil || !strings.Contains(string(out), "GNU Wget") {
		t.Skip("GNU wget not installed")
	}
	for _, priv := range []bool{true, false} {
		t.Run("private="+strconv.FormatBool(priv), func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t, func(f *fakeGitHub) { f.private = priv })
			f.release("v0.2.0")
			o := installOpts{hide: []string{"curl"}}
			if priv {
				o.token = fakeToken
			}
			r := f.install(t, o).ok(t)
			r.runs(t, r.bin, "v0.2.0")
			for _, req := range f.requestLog() {
				if req.server == "cdn" && req.auth != "" {
					t.Errorf("wget sent the token to the asset host: %s", req.path)
				}
			}
		})
	}
}

func TestInstallNoDownloader(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.install(t, installOpts{hide: []string{"curl", "wget"}}).fails(t, "curl (or GNU wget) is required")
}

func TestInstallHelp(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	for _, arg := range []string{"--help", "-h"} {
		r := f.install(t, installOpts{args: []string{arg}}).ok(t)
		for _, w := range []string{"--channel stable|rc", "--version vX.Y.Z", "--dir PATH", "--yes", "LGTME_INSTALL_DIR"} {
			if !strings.Contains(r.out, w) {
				t.Errorf("%s lacks %q:\n%s", arg, w, r.out)
			}
		}
	}
	if reqs := f.requestLog(); len(reqs) > 0 {
		t.Errorf("--help made requests: %v", reqs)
	}
	// --yes is accepted.
	f.release("v0.2.0")
	r := f.install(t, installOpts{token: fakeToken, args: []string{"-y"}}).ok(t)
	r.runs(t, r.bin, "v0.2.0")
}

// ---------------------------------------------------------------- static

func scriptVar(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(repoFile(t, "scripts/install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^` + name + `="([^"]*)"$`).FindSubmatch(b)
	if m == nil {
		t.Fatalf("scripts/install.sh has no %s=\"...\" line", name)
	}
	return string(m[1])
}

// The installer's embedded key must be the one lgtme update uses.
func TestInstallScriptPublicKey(t *testing.T) {
	key, err := update.ReleasePublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := scriptVar(t, "LGTME_PUBKEY"), base64.StdEncoding.EncodeToString(key); got != want {
		t.Errorf("scripts/install.sh LGTME_PUBKEY = %s, internal/update/pubkey.go = %s", got, want)
	}
}

// The openssl capability probe must be a valid signature, or the script would
// treat every openssl as unable to verify ed25519.
func TestInstallScriptProbeVector(t *testing.T) {
	pub, err := base64.StdEncoding.DecodeString(scriptVar(t, "ED25519_PROBE_PUBKEY"))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		t.Fatalf("probe key: %v (%d bytes)", err, len(pub))
	}
	sig, err := base64.StdEncoding.DecodeString(scriptVar(t, "ED25519_PROBE_SIG"))
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(pub, []byte("r"), sig) {
		t.Error("ED25519_PROBE_SIG doesn't verify")
	}
	der, _ := hex.DecodeString("302a300506032b6570032100")
	if got, want := scriptVar(t, "ED25519_SPKI_PREFIX"), base64.StdEncoding.EncodeToString(der); got != want {
		t.Errorf("ED25519_SPKI_PREFIX = %s, want %s", got, want)
	}
}

func TestInstallScriptLint(t *testing.T) {
	script := repoFile(t, "scripts/install.sh")
	ran := []string{}
	for _, shell := range []string{"sh", "bash", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		if out, err := exec.Command(shell, "-n", script).CombinedOutput(); err != nil {
			t.Errorf("%s -n: %v\n%s", shell, err, out)
		}
		ran = append(ran, shell+" -n")
	}
	if _, err := exec.LookPath("shellcheck"); err == nil {
		if out, err := exec.Command("shellcheck", "--shell=sh", "--severity=style", script).CombinedOutput(); err != nil {
			t.Errorf("shellcheck: %v\n%s", err, out)
		}
		ran = append(ran, "shellcheck")
	} else {
		t.Log("shellcheck not installed; skipped")
	}
	sort.Strings(ran)
	t.Logf("ran: %s", strings.Join(ran, ", "))

	// main is called on the last line, so a truncated download runs nothing.
	b, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if last := lines[len(lines)-1]; last != `main "$@"` {
		t.Errorf("last line is %q, want main \"$@\"", last)
	}
}

// --agent and --mode (or their variables) are saved through the installed
// lgtme; without them and without a terminal nothing is asked or saved.
func TestInstallAgentChoice(t *testing.T) {
	t.Parallel()
	recorder := func(goos, goarch string) []tarEntry {
		body := "#!/bin/sh\nif [ \"$1\" = agent ]; then echo \"$*\" >> \"$HOME/agent-args\"; echo saved; exit 0; fi\n" +
			fmt.Sprintf("echo \"lgtme v0.2.0 (abc1234, 2026-11-27T00:00:00Z) %s/%s\"\n", goos, goarch)
		return []tarEntry{{name: "lgtme", body: body, mode: 0o755}}
	}
	for name, c := range map[string]struct {
		opts installOpts
		want string
	}{
		"flags":       {installOpts{args: []string{"--agent", "claude", "--mode", "auto"}}, "agent claude --mode auto\n"},
		"variables":   {installOpts{env: []string{"LGTME_INSTALL_AGENT=codex", "LGTME_INSTALL_MODE=settings"}}, "agent codex --mode settings\n"},
		"agent only":  {installOpts{args: []string{"--agent=claude"}}, "agent claude\n"},
		"no terminal": {installOpts{}, ""},
		"yes":         {installOpts{args: []string{"--yes"}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.addRelease(newRelease(t, f.key, "v0.2.0", recorder))
			c.opts.token = fakeToken
			r := f.install(t, c.opts).ok(t)
			got, _ := os.ReadFile(filepath.Join(r.home, "agent-args")) // #nosec G304 -- test temp file
			if string(got) != c.want {
				t.Errorf("lgtme agent calls %q, want %q\n%s", got, c.want, r.out)
			}
			if c.want != "" && !strings.Contains(r.out, "agent     saved") {
				t.Errorf("output lacks the saved choice:\n%s", r.out)
			}
			if strings.Contains(r.out, "Which agent") {
				t.Errorf("asked without a terminal:\n%s", r.out)
			}
		})
	}
	f := newFakeGitHub(t)
	f.release("v0.2.0")
	f.install(t, installOpts{token: fakeToken, args: []string{"--mode", "auto"}}).fails(t, "--mode needs --agent")
}
