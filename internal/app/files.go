package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/akshaysangma/lgtme/internal/gitenv"
	"github.com/akshaysangma/lgtme/internal/github"
)

// Limits for files the UI reads to render them (e.g. Markdown documents).
const (
	maxDocBytes   = 1 << 20
	maxImageBytes = 10 << 20
)

// checkoutFor returns a loaded PR's worktree and merge base, once prepared.
func (a *App) checkoutFor(ref github.PRRef) (dir, mergeBase string, err error) {
	ps, err := a.byKey(ref.Key())
	if err != nil {
		return "", "", errf(http.StatusConflict, "not_loaded", "Open the PR first")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.checkout == nil || ps.wsState != "ready" {
		return "", "", errf(http.StatusServiceUnavailable, "preparing", "The PR checkout isn't ready yet")
	}
	return ps.checkout.Dir, ps.checkout.MergeBase, nil
}

func cleanPath(p string) (string, error) {
	c := filepath.Clean(p)
	if p == "" || !filepath.IsLocal(c) {
		return "", errf(http.StatusBadRequest, "bad_path", "The path must be a file in the repository")
	}
	return c, nil
}

// FileText returns a PR file's text as it is in the PR ("new") or at the
// merge base ("old"), for rendering. Files over 1 MB are refused.
func (a *App) FileText(ctx context.Context, ref github.PRRef, p, side string) (string, error) {
	p, err := cleanPath(p)
	if err != nil {
		return "", err
	}
	dir, mb, err := a.checkoutFor(ref)
	if err != nil {
		return "", err
	}
	var b []byte
	switch side {
	case "", "new":
		b, err = readInRoot(dir, p, maxDocBytes)
	case "old":
		b, err = gitShow(ctx, dir, mb, p, maxDocBytes)
	default:
		return "", errf(http.StatusBadRequest, "bad_side", "side must be new or old")
	}
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", errf(http.StatusUnsupportedMediaType, "binary", "%s isn't a text file", p)
	}
	return string(b), nil
}

// Raster images only: an SVG can carry scripts, and this origin holds the
// session token.
var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

// FileImage returns an image from the PR checkout and its content type.
func (a *App) FileImage(ref github.PRRef, p string) ([]byte, string, error) {
	p, err := cleanPath(p)
	if err != nil {
		return nil, "", err
	}
	typ, ok := imageTypes[strings.ToLower(path.Ext(p))]
	if !ok {
		return nil, "", errf(http.StatusUnsupportedMediaType, "not_image", "Only PNG, JPEG, GIF and WebP images are shown")
	}
	dir, _, err := a.checkoutFor(ref)
	if err != nil {
		return nil, "", err
	}
	b, err := readInRoot(dir, p, maxImageBytes)
	return b, typ, err
}

// readInRoot reads a file inside dir; os.Root keeps it there, symlinks included.
func readInRoot(dir, p string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errf(http.StatusNotFound, "not_found", "%s isn't in the PR", p)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errf(http.StatusRequestEntityTooLarge, "too_large", "%s is too large to show here", p)
	}
	return b, nil
}

// gitShow reads path at rev from the worktree's repository.
func gitShow(ctx context.Context, dir, rev, p string, limit int64) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "show", "--no-textconv", rev+":"+filepath.ToSlash(p)) // #nosec G204 -- fixed binary; rev from LGTMe, path validated
	cmd.Env = gitenv.With(os.Environ(), gitenv.Hardening...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(io.LimitReader(out, limit+1))
	if int64(len(b)) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errf(http.StatusRequestEntityTooLarge, "too_large", "%s is too large to show here", p)
	}
	if werr := cmd.Wait(); werr != nil || rerr != nil {
		if strings.Contains(stderr.String(), "does not exist") || strings.Contains(stderr.String(), "exists on disk, but not in") {
			return nil, errf(http.StatusNotFound, "not_found", "%s didn't exist before this PR", p)
		}
		return nil, fmt.Errorf("git show: %v %s", errors.Join(werr, rerr), strings.TrimSpace(stderr.String()))
	}
	return b, nil
}
