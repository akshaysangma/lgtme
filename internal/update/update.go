package update

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/buildinfo"
)

const (
	defaultBaseURL = "https://api.github.com"

	maxListBytes      = 8 << 20
	maxChecksumsBytes = 64 << 10
	maxSigBytes       = 4 << 10
	maxArchiveBytes   = 256 << 20
	maxBinaryBytes    = 256 << 20

	smokeTimeout = 10 * time.Second
)

// Channel selects which releases are eligible.
type Channel string

const (
	// Stable is published, non-prerelease releases only.
	Stable Channel = "stable"
	// RC is every published release, stable included; the newest wins.
	RC Channel = "rc"
)

// ParseChannel validates a --channel value.
func ParseChannel(s string) (Channel, error) {
	switch Channel(s) {
	case Stable, RC:
		return Channel(s), nil
	}
	return "", fmt.Errorf("unknown channel %q (want stable or rc)", s)
}

// DefaultChannel is rc for release-candidate builds, otherwise stable.
func DefaultChannel(current string) Channel {
	if strings.Contains(current, "-rc") {
		return RC
	}
	return Stable
}

// Release is the subset of the GitHub release object we use.
type Release struct {
	TagName    string  `json:"tag_name"`
	Name       string  `json:"name"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	HTMLURL    string  `json:"html_url"`
	Body       string  `json:"body"`
	Assets     []Asset `json:"assets"`

	Version Version `json:"-"`
}

// YankedMarker in a release body marks the release as yanked: the updater
// never offers it. scripts/yank.sh and scripts/unyank.sh add and remove it.
const YankedMarker = "<!-- lgtme:yanked -->"

// Yanked reports whether the release has been withdrawn.
func (r *Release) Yanked() bool { return strings.Contains(r.Body, YankedMarker) }

// Asset is a release asset. URL is the API URL, which serves the bytes when
// requested with Accept: application/octet-stream (works for private repos).
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

// Updater finds and installs releases. Zero-value fields get defaults.
type Updater struct {
	Owner, Repo string
	Token       string
	BaseURL     string
	HTTP        *http.Client
	PublicKey   ed25519.PublicKey
	Current     string
	GOOS        string
	GOARCH      string
	ExePath     string
}

func (u *Updater) baseURL() string {
	if u.BaseURL != "" {
		return strings.TrimRight(u.BaseURL, "/")
	}
	return defaultBaseURL
}

func (u *Updater) client() *http.Client {
	if u.HTTP != nil {
		return u.HTTP
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func (u *Updater) goos() string {
	if u.GOOS != "" {
		return u.GOOS
	}
	return runtime.GOOS
}

func (u *Updater) goarch() string {
	if u.GOARCH != "" {
		return u.GOARCH
	}
	return runtime.GOARCH
}

type httpError struct {
	URL    string
	Status int
	Body   string
}

func (e *httpError) Error() string {
	return fmt.Sprintf("GET %s: %d %s: %s", e.URL, e.Status, http.StatusText(e.Status), e.Body)
}

func (u *Updater) get(ctx context.Context, url, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", buildinfo.AppName+"/"+u.Current)
	if u.Token != "" {
		// net/http drops this header when redirected to another host (the
		// asset CDN), which is what the signed CDN URLs require.
		req.Header.Set("Authorization", "Bearer "+u.Token)
	}
	resp, err := u.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, &httpError{URL: url, Status: resp.StatusCode, Body: strings.TrimSpace(string(msg))}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: response larger than %d bytes", url, limit)
	}
	return data, nil
}

// Latest returns the newest release on the channel. Drafts, yanked releases
// and tags that aren't vX.Y.Z[-rc.N] are ignored.
func (u *Updater) Latest(ctx context.Context, channel Channel) (*Release, error) {
	if _, err := ParseChannel(string(channel)); err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=50", u.baseURL(), u.Owner, u.Repo)
	data, err := u.get(ctx, url, "application/vnd.github+json", maxListBytes)
	if err != nil {
		var he *httpError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			if u.Token == "" {
				return nil, fmt.Errorf("listing releases: %s/%s not found (if it is private, run `gh auth login` or set GH_TOKEN)", u.Owner, u.Repo)
			}
			return nil, fmt.Errorf("listing releases: %s/%s not found or not visible to your GitHub token", u.Owner, u.Repo)
		}
		return nil, fmt.Errorf("listing releases: %w", err)
	}
	var all []Release
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("listing releases: %w", err)
	}
	var best *Release
	for i := range all {
		r := &all[i]
		if r.Draft || r.Yanked() {
			continue
		}
		v, err := ParseVersion(r.TagName)
		if err != nil {
			continue
		}
		if channel == Stable && (r.Prerelease || v.IsRC()) {
			continue
		}
		r.Version = v
		if best == nil || v.Compare(best.Version) > 0 {
			best = r
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no %s releases found for %s/%s", channel, u.Owner, u.Repo)
	}
	return best, nil
}

// Check returns the latest release on the channel and whether it is newer than
// Current. A Current that isn't a release version (e.g. "dev") is treated as
// older than any release.
func (u *Updater) Check(ctx context.Context, channel Channel) (*Release, bool, error) {
	rel, err := u.Latest(ctx, channel)
	if err != nil {
		return nil, false, err
	}
	cur, err := ParseVersion(u.Current)
	if err != nil {
		return rel, true, nil
	}
	return rel, rel.Version.Compare(cur) > 0, nil
}

// ArchiveName is the release asset holding the binary for a platform.
func ArchiveName(tag, goos, goarch string) string {
	return fmt.Sprintf("%s_%s_%s_%s.tar.gz", buildinfo.AppName, strings.TrimPrefix(tag, "v"), goos, goarch)
}

func findAsset(rel *Release, name string) (*Asset, error) {
	for i := range rel.Assets {
		if rel.Assets[i].Name == name {
			return &rel.Assets[i], nil
		}
	}
	return nil, fmt.Errorf("release %s has no asset %s", rel.TagName, name)
}

func (u *Updater) download(ctx context.Context, a *Asset, limit int64) ([]byte, error) {
	if a.Size > limit {
		return nil, fmt.Errorf("asset %s is %d bytes, over the %d byte limit", a.Name, a.Size, limit)
	}
	data, err := u.get(ctx, a.URL, "application/octet-stream", limit)
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", a.Name, err)
	}
	return data, nil
}

// ResolveExe returns the real path of the binary to replace and checks that it
// can be replaced in place.
func ResolveExe(exePath string) (string, error) {
	if exePath == "" {
		p, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("locating the running executable: %w", err)
		}
		exePath = p
	}
	resolved, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", exePath, err)
	}
	if resolved, err = filepath.Abs(resolved); err != nil {
		return "", err
	}
	if strings.Contains(filepath.ToSlash(resolved), "/Cellar/") {
		return "", fmt.Errorf("%s is managed by Homebrew; run: brew upgrade %s", resolved, buildinfo.AppName)
	}
	return resolved, nil
}

// Apply downloads rel for this platform, verifies it and atomically replaces
// the executable, keeping the previous one as <exe>.old. On any error the
// existing executable is left untouched.
func (u *Updater) Apply(ctx context.Context, rel *Release) error {
	if len(u.PublicKey) != ed25519.PublicKeySize {
		return ErrNoReleaseKey
	}
	if rel == nil {
		return errors.New("no release to apply")
	}
	exe, err := ResolveExe(u.ExePath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)

	archiveName := ArchiveName(rel.TagName, u.goos(), u.goarch())
	archiveAsset, err := findAsset(rel, archiveName)
	if err != nil {
		return fmt.Errorf("no build for %s/%s: %w", u.goos(), u.goarch(), err)
	}
	sumsAsset, err := findAsset(rel, "checksums.txt")
	if err != nil {
		return err
	}
	sigAsset, err := findAsset(rel, "checksums.txt.sig")
	if err != nil {
		return err
	}

	sums, err := u.download(ctx, sumsAsset, maxChecksumsBytes)
	if err != nil {
		return err
	}
	sig, err := u.download(ctx, sigAsset, maxSigBytes)
	if err != nil {
		return err
	}
	if err := verifySignature(u.PublicKey, sums, sig); err != nil {
		return err
	}
	want, err := checksumFor(sums, archiveName)
	if err != nil {
		return err
	}

	archive, err := u.download(ctx, archiveAsset, maxArchiveBytes)
	if err != nil {
		return err
	}
	got := sha256.Sum256(archive)
	if hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("checksum mismatch for %s: refusing to install", archiveName)
	}
	bin, err := extractBinary(archive, buildinfo.AppName)
	if err != nil {
		return fmt.Errorf("%s: %w", archiveName, err)
	}

	tmp, err := os.CreateTemp(dir, "."+buildinfo.AppName+"-update-*")
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("cannot write to %s (permission denied); reinstall %s somewhere you can write to, or re-run with permissions for that directory", dir, buildinfo.AppName)
		}
		return fmt.Errorf("creating temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", tmpPath, err)
	}
	// Match the binary being replaced (typically 0755), keeping it
	// runnable by its owner.
	exeInfo, err := os.Stat(exe)
	if err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, exeInfo.Mode().Perm()|0o700); err != nil {
		return err
	}
	if err := smokeTest(ctx, tmpPath, rel.TagName); err != nil {
		return err
	}

	old := exe + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", old, err)
	}
	if err := linkOrCopy(exe, old); err != nil {
		return fmt.Errorf("keeping the current binary as %s: %w", old, err)
	}
	if err := os.Rename(tmpPath, exe); err != nil {
		return fmt.Errorf("replacing %s: %w", exe, err)
	}
	committed = true
	return nil
}

func verifySignature(pub ed25519.PublicKey, data, sigFile []byte) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigFile)))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("checksums.txt.sig is malformed: refusing to install")
	}
	if !ed25519.Verify(pub, data, sig) {
		return errors.New("checksums.txt signature does not verify with this build's release key: refusing to install")
	}
	return nil
}

func checksumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			h := strings.ToLower(fields[0])
			if len(h) != sha256.Size*2 {
				return "", fmt.Errorf("checksums.txt: malformed sha256 for %s", name)
			}
			if _, err := hex.DecodeString(h); err != nil {
				return "", fmt.Errorf("checksums.txt: malformed sha256 for %s", name)
			}
			return h, nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

// extractBinary returns the contents of the regular file `name` at the root of
// a tar.gz. Any entry with an absolute or escaping path fails the archive.
func extractBinary(archive []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("not a gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading archive: %w", err)
		}
		p := strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
		if p == "" {
			p = "."
		}
		if !fs.ValidPath(p) || strings.Contains(h.Name, `\`) {
			return nil, fmt.Errorf("archive entry %q has an unsafe path", h.Name)
		}
		if path.Clean(h.Name) != name {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("archive entry %q is not a regular file", h.Name)
		}
		if h.Size > maxBinaryBytes {
			return nil, fmt.Errorf("archive entry %q is too large", h.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		if int64(len(data)) > maxBinaryBytes {
			return nil, fmt.Errorf("archive entry %q is too large", h.Name)
		}
		return data, nil
	}
	return nil, fmt.Errorf("archive has no %s binary", name)
}

func smokeTest(ctx context.Context, bin, wantVersion string) error {
	ctx, cancel := context.WithTimeout(ctx, smokeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("new binary failed its smoke test (`%s version`): %w: %s", buildinfo.AppName, err, strings.TrimSpace(string(out)))
	}
	for _, f := range strings.Fields(string(out)) {
		if f == wantVersion {
			return nil
		}
	}
	return fmt.Errorf("new binary reports %q, expected version %s: refusing to install", strings.TrimSpace(string(out)), wantVersion)
}

// linkOrCopy makes dst a copy of src, hard-linking when possible so the
// original stays in place until the atomic rename. Both must be in the same
// directory; file access is confined to it with os.Root.
func linkOrCopy(src, dst string) error {
	dir := filepath.Dir(src)
	if filepath.Dir(dst) != dir {
		return fmt.Errorf("internal error: %s and %s are in different directories", src, dst)
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	in, err := root.Open(filepath.Base(src))
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := root.OpenFile(filepath.Base(dst), os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = root.Remove(filepath.Base(dst))
		return err
	}
	return out.Close()
}

// Rollback swaps <exe>.old back into place; the replaced binary becomes the
// new <exe>.old, so running Rollback twice restores the update.
func Rollback(exePath string) error {
	exe, err := ResolveExe(exePath)
	if err != nil {
		return err
	}
	old := exe + ".old"
	if _, err := os.Stat(old); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("nothing to roll back to: %s does not exist", old)
		}
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(exe), "."+buildinfo.AppName+"-rollback-*")
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("cannot write to %s (permission denied)", filepath.Dir(exe))
		}
		return err
	}
	stash := f.Name()
	f.Close()
	os.Remove(stash)
	if err := linkOrCopy(exe, stash); err != nil {
		return fmt.Errorf("saving the current binary: %w", err)
	}
	if err := os.Rename(old, exe); err != nil {
		os.Remove(stash)
		return fmt.Errorf("restoring %s: %w", old, err)
	}
	if err := os.Rename(stash, old); err != nil {
		os.Remove(stash)
		return fmt.Errorf("restored %s, but could not keep the replaced binary: %w", exe, err)
	}
	return nil
}
