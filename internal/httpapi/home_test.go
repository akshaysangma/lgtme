package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/app"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/store"
)

// The home lists come from the three GitHub searches, through the app's cache.
func TestHomeLists(t *testing.T) {
	var mu sync.Mutex
	var queries []map[string]any
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &req)
		if !strings.Contains(req.Query, "search(") {
			io.WriteString(w, `{"data":{"viewer":{"login":"me"}}}`)
			return
		}
		mu.Lock()
		queries = append(queries, req.Variables)
		mu.Unlock()
		io.WriteString(w, `{"data":{"viewer":{"login":"me"},
			"requested":{"nodes":[{"number":7,"title":"Team PR","url":"https://github.com/Acme/Web/pull/7","isDraft":true,"updatedAt":"2026-11-28T10:00:00Z","author":{"login":"ann"},"repository":{"name":"Web","owner":{"login":"Acme"}}}]},
			"direct":{"nodes":[]},
			"mine":{"nodes":[{"number":9,"title":"Mine","url":"u","updatedAt":"2026-11-27T10:00:00Z","author":{"login":"me"},"repository":{"name":"r","owner":{"login":"me"}}}]}}}`)
	}))
	defer gh.Close()
	st, err := store.Open(filepath.Join(t.TempDir(), "lgtme.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, err := app.New(context.Background(), app.Config{Store: st, GitHub: github.NewWithBaseURL("tok", gh.URL)})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s, h := newServer(t)
	s.App = a
	tok := session(t, s, h)

	w := do(h, s, http.MethodGet, "/api/home/prs", "", tok)
	var out struct {
		Viewer    string
		Requested []map[string]any
		Mine      []map[string]any
		FetchedAt string
	}
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("home: %d %v", w.Code, err)
	}
	if out.Viewer != "me" || len(out.Requested) != 1 || len(out.Mine) != 1 || out.FetchedAt == "" {
		t.Fatalf("home = %+v", out)
	}
	if p := out.Requested[0]; p["owner"] != "Acme" || p["number"] != float64(7) || p["isDraft"] != true || p["viaTeam"] != true || p["author"] != "ann" {
		t.Errorf("requested row %v", p)
	}
	mu.Lock()
	if len(queries) != 1 {
		t.Fatalf("%d searches, want 1", len(queries))
	}
	req, direct, mine := github.HomeQueries()
	if q := queries[0]; q["a"] != req || q["b"] != direct || q["c"] != mine {
		t.Errorf("search variables %v", q)
	}
	mu.Unlock()
	// Cached: no second search.
	do(h, s, http.MethodGet, "/api/home/prs", "", tok)
	mu.Lock()
	if len(queries) != 1 {
		t.Errorf("%d searches after a second load, want 1 (cached)", len(queries))
	}
	mu.Unlock()

	w = do(h, s, http.MethodGet, "/api/home/recent", "", tok)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("recent: %d %s", w.Code, w.Body)
	}
}

// The home page's Agent card reads the agent, saves its default model and
// permission mode, and refuses an unknown agent or mode;
// a permission answer is allow or deny, nothing else.
func TestAgentAndPermissionEndpoints(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "lgtme.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":{"viewer":{"login":"me"}}}`)
	}))
	defer gh.Close()
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\necho '--permission-mode <mode> (choices: \"auto\", \"manual\")'\n"), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), app.Config{Store: st, GitHub: github.NewWithBaseURL("tok", gh.URL), Harness: &agent.Claude{Binary: claude}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s, h := newServer(t)
	s.App = a
	tok := session(t, s, h)

	var out struct {
		Name  string
		Model struct{ Model, Source string }
	}
	w := do(h, s, http.MethodGet, "/api/agent", "", tok)
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != http.StatusOK || out.Name != "Claude Code" || out.Model.Source != "agent" {
		t.Fatalf("agent: %d %+v %v", w.Code, out, err)
	}
	w = do(h, s, http.MethodPut, "/api/agent/model", `{"model":"opus"}`, tok)
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != http.StatusOK || out.Model.Model != "opus" || out.Model.Source != "default" {
		t.Fatalf("set default: %d %+v %v", w.Code, out, err)
	}
	var choice struct {
		Modes      []string
		ModeChoice string
	}
	w = do(h, s, http.MethodPut, "/api/agent/mode", `{"mode":"auto"}`, tok)
	if err := json.NewDecoder(w.Body).Decode(&choice); err != nil || w.Code != http.StatusOK || choice.ModeChoice != "auto" || len(choice.Modes) != 2 {
		t.Fatalf("choose mode: %d %+v %v", w.Code, choice, err)
	}
	if w := do(h, s, http.MethodPut, "/api/agent/mode", `{"mode":"bogus"}`, tok); w.Code != http.StatusBadRequest {
		t.Fatalf("bogus mode: %d %s", w.Code, w.Body)
	}
	if w := do(h, s, http.MethodPut, "/api/agent/agent", `{"agent":"nope"}`, tok); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown agent: %d %s", w.Code, w.Body)
	}
	if w := do(h, s, http.MethodPost, "/api/permissions/perm-1", `{"decision":"always"}`, tok); w.Code != http.StatusBadRequest {
		t.Fatalf("always: %d %s", w.Code, w.Body)
	}
}
