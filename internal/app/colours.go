package app

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"unicode/utf8"

	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/highlight"
)

// Highlight holds the code colours of one file's diff lines: runs by line
// number on the old side (removed lines) and the new side (added and context
// lines). Skip says why nothing is coloured, when nothing is.
type Highlight struct {
	Old  map[int]highlight.Runs `json:"old,omitempty"`
	New  map[int]highlight.Runs `json:"new,omitempty"`
	Skip string                 `json:"skip,omitempty"`
}

// maxHighlights bounds the cache of coloured files (keyed by commits and path).
const maxHighlights = 512

// Highlight colours a file of the PR's diff: the whole file at the merge base
// and at the head is tokenized (so comments and strings that span lines come
// out right), and the diff's lines are kept. Results are cached by commit and
// path. The checkout must be ready at the PR's current head.
func (a *App) Highlight(ctx context.Context, ref github.PRRef, p string) (*Highlight, error) {
	p, err := cleanPath(p)
	if err != nil {
		return nil, err
	}
	ps, err := a.byKey(ref.Key())
	if err != nil {
		return nil, errf(http.StatusConflict, "not_loaded", "Open the PR first")
	}
	ps.mu.Lock()
	var f *diff.File
	for i := range ps.files {
		if ps.files[i].Path == filepath.ToSlash(p) {
			f = &ps.files[i]
			break
		}
	}
	co, head := ps.checkout, ps.meta.HeadSHA
	ready := ps.wsState == "ready" && co != nil && co.HeadSHA == head
	ps.mu.Unlock()
	if f == nil {
		return nil, errf(http.StatusNotFound, "not_found", "%s isn't in the PR's diff", p)
	}
	if !ready {
		return nil, errf(http.StatusServiceUnavailable, "preparing", "The PR checkout isn't ready yet")
	}
	key := co.MergeBase + "\x00" + head + "\x00" + f.Path
	a.hlMu.Lock()
	h, ok := a.hl[key]
	a.hlMu.Unlock()
	if ok {
		return h, nil
	}

	h = &Highlight{}
	if s := highlight.SkipPath(f.Path); s != "" || f.Binary || f.TooLarge {
		h.Skip = s
	} else {
		var oldWant, newWant []int
		for _, hk := range f.Hunks {
			for _, l := range hk.Lines {
				if l.Kind == diff.Del {
					oldWant = append(oldWant, l.Old)
				} else {
					newWant = append(newWant, l.New)
				}
			}
		}
		oldPath := f.Path
		if f.PrevPath != "" {
			oldPath = f.PrevPath
		}
		var skipOld, skipNew string
		if h.Old, skipOld, err = a.colourSide(ctx, co.Dir, co.MergeBase, oldPath, oldWant); err != nil {
			return nil, err
		}
		if h.New, skipNew, err = a.colourSide(ctx, co.Dir, head, f.Path, newWant); err != nil {
			return nil, err
		}
		if len(h.Old) == 0 && len(h.New) == 0 {
			h.Skip = skipNew
			if h.Skip == "" {
				h.Skip = skipOld
			}
		}
	}
	a.hlMu.Lock()
	if a.hl == nil || len(a.hl) >= maxHighlights {
		a.hl = map[string]*Highlight{} // rarely full; starting over is simpler than tracking age
	}
	a.hl[key] = h
	a.hlMu.Unlock()
	return h, nil
}

// colourSide colours path at rev, keeping the wanted lines. A file that is
// missing, too large or not text stays plain.
func (a *App) colourSide(ctx context.Context, dir, rev, p string, want []int) (map[int]highlight.Runs, string, error) {
	if len(want) == 0 {
		return nil, "", nil
	}
	b, err := gitShow(ctx, dir, rev, p, maxDocBytes)
	var e *Error
	if errors.As(err, &e) {
		return nil, e.Code, nil // not_found, too_large
	}
	if err != nil {
		return nil, "", err
	}
	if !utf8.Valid(b) {
		return nil, "binary", nil
	}
	lines, skip := highlight.File(p, string(b), want)
	return lines, skip, nil
}
