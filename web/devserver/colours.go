//go:build devserver || e2e

package devserver

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/akshaysangma/lgtme/internal/highlight"
)

// Highlight is the code colours of one file's diff lines (internal/app.Highlight).
type Highlight struct {
	Old  map[int]highlight.Runs `json:"old,omitempty"`
	New  map[int]highlight.Runs `json:"new,omitempty"`
	Skip string                 `json:"skip,omitempty"`
}

// highlightFile colours a fixture file with the real highlighter. The fixtures
// have only the diff's lines, so each side is rebuilt from them (other lines
// blank), which is close enough for short hunks.
func (s *Server) highlightFile(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	if _, _, e := s.pr(r); e != nil {
		return nil, e
	}
	p := r.URL.Query().Get("path")
	s.mu.Lock()
	s.hlReqs = append(s.hlReqs, p)
	ready := s.workspace.State == "ready"
	fail := ready && s.hlFail > 0
	if fail {
		s.hlFail--
	}
	var f *File
	for i := range s.files {
		if s.files[i].Path == p {
			f = &s.files[i]
		}
	}
	s.mu.Unlock()
	if !ready {
		return nil, &apiErr{status: http.StatusServiceUnavailable, code: "preparing", msg: "The PR checkout isn't ready yet"}
	}
	if fail {
		return nil, &apiErr{status: http.StatusInternalServerError, code: "internal", msg: "git show failed"}
	}
	if f == nil {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "not in the PR's diff"}
	}
	var old, cur []string
	var oldWant, newWant []int
	put := func(lines *[]string, n int, t string) {
		for len(*lines) < n {
			*lines = append(*lines, "")
		}
		(*lines)[n-1] = t
	}
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			if l.K != "add" {
				put(&old, l.O, l.T)
			}
			if l.K != "del" {
				put(&cur, l.N, l.T)
			}
			if l.K == "del" {
				oldWant = append(oldWant, l.O)
			} else {
				newWant = append(newWant, l.N)
			}
		}
	}
	h := &Highlight{}
	h.Old, _ = highlight.File(p, strings.Join(old, "\n"), oldWant)
	h.New, h.Skip = highlight.File(p, strings.Join(cur, "\n"), newWant)
	if len(h.Old) > 0 || len(h.New) > 0 {
		h.Skip = ""
	}
	return h, nil
}

// FailHighlights makes the next n colour requests fail (once the checkout is ready).
func (s *Server) FailHighlights(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hlFail = n
}

// Highlights lists the paths whose colours the UI asked for, in order.
func (s *Server) Highlights() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hlReqs...)
}

// patched builds a modified file from a unified-diff hunk body (" ", "-" and
// "+" lines) starting at the given old and new line numbers.
func patched(path string, oldStart, newStart int, body string) File {
	h := Hunk{}
	o, n := oldStart, newStart
	var no, nn int
	for _, l := range strings.Split(strings.TrimPrefix(body, "\n"), "\n") {
		if l == "" {
			continue
		}
		t := l[1:]
		switch l[0] {
		case '-':
			h.Lines = append(h.Lines, Line{K: "del", O: o, T: t})
			o, no = o+1, no+1
		case '+':
			h.Lines = append(h.Lines, Line{K: "add", N: n, T: t})
			n, nn = n+1, nn+1
		default:
			h.Lines = append(h.Lines, Line{K: "ctx", O: o, N: n, T: t})
			o, n, no, nn = o+1, n+1, no+1, nn+1
		}
	}
	h.Header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, no, newStart, nn)
	a, d := count([]Hunk{h})
	return File{Path: path, Status: "modified", Additions: a, Deletions: d, Hunks: []Hunk{h}}
}

// ColourSamples is a Go and a TypeScript change with added and removed lines,
// for showing code colours. Lines start with " " (context), "-" or "+"; a lone
// "." stands for an empty context line.
func ColourSamples() []File {
	unblank := func(s string) string { return strings.ReplaceAll(s, "\n.\n", "\n \n") }
	return []File{
		patched("internal/fetch/retry.go", 12, 12, unblank(`
 // RetryConfig says how often and how long to retry.
 type RetryConfig struct {
-	MaxAttempts int
+	MaxAttempts int           // including the first try
+	BaseDelay   time.Duration // doubled after each attempt
 }
.
-func shouldRetry(resp *http.Response, err error) bool {
-	return err != nil || resp.StatusCode >= 500
+// shouldRetry reports whether a request is worth repeating.
+func shouldRetry(resp *http.Response, err error) bool {
+	if err != nil {
+		return !errors.Is(err, context.Canceled)
+	}
+	return resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
 }
.
-const maxBackoff = 30 * time.Second
+const maxBackoff = 2 * time.Minute
.
 func (c *RetryingClient) wait(attempt int) {
-	log.Printf("retry %d", attempt)
+	log.Printf("retry %d after %s", attempt, c.backoff.Next(attempt))
 	time.Sleep(c.backoff.Next(attempt))
 }`)),
		patched("web/src/drafts.ts", 1, 1, unblank(`
 import { api, ApiError } from "./api";
-import type { Draft } from "./types";
+import type { Draft, Severity } from "./types";
.
-const MAX_DRAFTS = 50;
+/** Drafts kept per PR; older ones are dropped. */
+const MAX_DRAFTS = 100;
.
-export async function saveDraft(body: string): Promise<Draft> {
-  return api.createDraft(body);
+export async function saveDraft(body: string, severity: Severity = "minor"): Promise<Draft | null> {
+  if (!body.trim()) return null;
+  const d = await api.createDraft(body, severity);
+  return { ...d, saved: true };
 }
.
 export class DraftQueue<T extends Draft> {
   private items: T[] = [];`)),
	}
}
