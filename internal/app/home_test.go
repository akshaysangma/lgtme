package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/store"
)

// homeGitHub answers the viewer query and the home searches; fail makes the
// searches fail with that HTTP status.
func homeGitHub(t *testing.T, searches *atomic.Int32, fail *atomic.Int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		switch {
		case strings.Contains(q, "requested: search"):
			searches.Add(1)
			if st := fail.Load(); st != 0 {
				w.WriteHeader(int(st))
				fmt.Fprint(w, `{"message":"API rate limit exceeded for user ID 1."}`)
				return
			}
			n := searches.Load()
			fmt.Fprintf(w, `{"data":{"viewer":{"login":"me"},
				"requested":{"nodes":[{"number":%d,"title":"Review me","url":"u","updatedAt":"2026-11-28T10:00:00Z","author":{"login":"x"},"repository":{"name":"r","owner":{"login":"o"}}}]},
				"direct":{"nodes":[]},"mine":{"nodes":[]}}}`, n)
		case strings.Contains(q, "viewer { login }"):
			fmt.Fprint(w, `{"data":{"viewer":{"login":"me"}}}`)
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newHomeApp(t *testing.T, gh *httptest.Server) *App {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "lgtme.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := New(context.Background(), Config{Store: st, GitHub: github.NewWithBaseURL("tok", gh.URL), Harness: &fakeHarness{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func TestHomeCachesAndFallsBack(t *testing.T) {
	var searches, fail atomic.Int32
	a := newHomeApp(t, homeGitHub(t, &searches, &fail))
	ctx := context.Background()

	// No earlier results and GitHub refuses: a clear error, not an empty page.
	fail.Store(http.StatusForbidden)
	_, err := a.Home(ctx, false)
	var ae *Error
	if !errors.As(err, &ae) || ae.Code != github.ProblemRateLimit || ae.Status != http.StatusTooManyRequests || !strings.Contains(ae.Msg, "rate limit") {
		t.Fatalf("first fetch failing: %v", err)
	}

	fail.Store(0)
	h, err := a.Home(ctx, false)
	if err != nil || h.Viewer != "me" || len(h.Requested) != 1 || h.Stale || h.Error != nil {
		t.Fatalf("home = %+v, %v", h, err)
	}
	n := searches.Load()
	// Within a minute the same results come back without asking GitHub,
	// and a forced refresh right after one reuses it too.
	if _, err := a.Home(ctx, false); err != nil || searches.Load() != n {
		t.Fatalf("not cached: %d searches", searches.Load())
	}
	if _, err := a.Home(ctx, true); err != nil || searches.Load() != n {
		t.Fatalf("refresh within %v asked GitHub again", homeMinGap)
	}

	// After a minute they're returned at once, marked stale; refresh asks GitHub.
	a.homeMu.Lock()
	a.home.FetchedAt = time.Now().Add(-2 * homeFresh)
	a.homeMu.Unlock()
	h, _ = a.Home(ctx, false)
	if !h.Stale || searches.Load() != n {
		t.Fatalf("old results: stale=%v, searches %d", h.Stale, searches.Load())
	}
	h, _ = a.Home(ctx, true)
	if h.Stale || searches.Load() != n+1 || h.Requested[0].Number != int(n+1) {
		t.Fatalf("refreshed = %+v (searches %d)", h, searches.Load())
	}

	// A failed refresh keeps the earlier results and says why.
	a.homeMu.Lock()
	a.home.FetchedAt = time.Now().Add(-2 * homeFresh)
	a.homeMu.Unlock()
	fail.Store(http.StatusUnauthorized)
	h, err = a.Home(ctx, true)
	if err != nil || h.Error == nil || h.Error.Code != github.ProblemAuth || len(h.Requested) != 1 || !strings.Contains(h.Error.Message, "gh auth login") {
		t.Fatalf("failed refresh = %+v, %v", h, err)
	}
}

func TestOpenAndRecent(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	if rs, err := e.app.Recent(ctx); err != nil || len(rs) != 0 {
		t.Fatalf("recent before = %+v, %v", rs, err)
	}
	// Open loads the PR (as the review page would) but isn't a visit yet.
	o, err := e.app.Open(ctx, e.ref)
	if err != nil || o.Title != "Change A" || o.Number != 1 {
		t.Fatalf("open = %+v, %v", o, err)
	}
	e.view(t)
	if _, err := e.app.CreateDraft(ctx, e.ref, store.Anchor{Path: "a.go", Side: "RIGHT", Line: 3}, "Why 2?", "nit", ""); err != nil {
		t.Fatal(err)
	}
	rs, err := e.app.Recent(ctx)
	if err != nil || len(rs) != 1 {
		t.Fatalf("recent = %+v, %v", rs, err)
	}
	r := rs[0]
	if r.Owner != "o" || r.Repo != "r" || r.Number != 1 || r.Title != "Change A" || r.State != "OPEN" || r.Drafts != 1 || r.URL == "" {
		t.Fatalf("recent = %+v", r)
	}
}

func TestDefaultLaunchDir(t *testing.T) {
	a := &App{cfg: Config{LaunchDir: "/serve"}, launchDirs: map[string]string{}}
	ps := &prState{key: "o/r/1"}
	if d := a.launchDirFor(ps); d != "/serve" {
		t.Fatalf("got %q", d)
	}
	a.SetDefaultLaunchDir("/home-open")
	if d := a.launchDirFor(ps); d != "/home-open" {
		t.Fatalf("got %q", d)
	}
	a.SetLaunchDir("o/r/1", "/pr-open")
	if d := a.launchDirFor(ps); d != "/pr-open" {
		t.Fatalf("got %q", d)
	}
}
