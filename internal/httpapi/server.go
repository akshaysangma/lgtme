// Package httpapi serves LGTMe's local web UI and JSON API on 127.0.0.1.
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/akshaysangma/lgtme/internal/app"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/store"
)

const tokenHeader = "X-LGTMe-Token" // #nosec G101 -- a header name, not a credential

type Server struct {
	App    *app.App
	Static fs.FS // web/dist
	Log    *slog.Logger
	// CLIToken authenticates `lgtme open` (read from a 0600 file) when it asks
	// the running server for a browser key.
	CLIToken string

	port int

	mu     sync.Mutex
	keys   map[string]time.Time // one-time launch keys → expiry
	tokens map[string]bool      // session tokens
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// IssueKey returns a one-time key (valid 2 minutes) for opening the UI.
func (s *Server) IssueKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[string]time.Time{}
	}
	now := time.Now()
	for k, exp := range s.keys {
		if now.After(exp) {
			delete(s.keys, k)
		}
	}
	k := randHex(24)
	s.keys[k] = now.Add(2 * time.Minute)
	return k
}

func (s *Server) exchange(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.keys[key]
	if !ok || time.Now().After(exp) {
		return "", false
	}
	delete(s.keys, key)
	if s.tokens == nil {
		s.tokens = map[string]bool{}
	}
	t := randHex(32)
	s.tokens[t] = true
	return t, true
}

func (s *Server) validToken(t string) bool {
	if t == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok := range s.tokens {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(t)) == 1 {
			return true
		}
	}
	return false
}

// Listen binds 127.0.0.1:port (0 = any free port).
func (s *Server) Listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	return ln, nil
}

func (s *Server) Port() int { return s.port }

// Serve runs until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob: https://avatars.githubusercontent.com https://*.githubusercontent.com; " +
	"connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

// Handler is the full HTTP handler with security checks applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/session", s.handleSession)
	mux.HandleFunc("POST /api/cli/key", s.handleCLIKey)
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.requireToken(h)) }
	api("GET /api/prs/{owner}/{repo}/{number}", s.handleView)
	api("GET /api/prs/{owner}/{repo}/{number}/events", s.handleEvents)
	api("POST /api/prs/{owner}/{repo}/{number}/threads", s.handleCreateThread)
	api("POST /api/prs/{owner}/{repo}/{number}/design", s.handleDesign)
	api("PUT /api/prs/{owner}/{repo}/{number}/model", s.handleModel)
	api("POST /api/prs/{owner}/{repo}/{number}/terminal", s.handleTerminal)
	api("POST /api/prs/{owner}/{repo}/{number}/drafts", s.handleCreateDraft)
	api("POST /api/prs/{owner}/{repo}/{number}/submit", s.handleSubmit)
	api("GET /api/prs/{owner}/{repo}/{number}/file", s.handleFile)
	api("GET /api/prs/{owner}/{repo}/{number}/image", s.handleImage)
	api("GET /api/prs/{owner}/{repo}/{number}/highlight", s.handleHighlight)
	api("POST /api/threads/{id}/ask", s.handleAsk)
	api("POST /api/threads/{id}/stop", s.handleStop)
	api("POST /api/permissions/{id}", s.handlePermission)
	api("POST /api/proposals/{id}/{action}", s.handleProposal)
	api("PATCH /api/drafts/{id}", s.handleUpdateDraft)
	api("DELETE /api/drafts/{id}", s.handleDeleteDraft)
	api("GET /api/home/prs", s.handleHomePRs)
	api("GET /api/home/recent", s.handleRecent)
	api("POST /api/open", s.handleOpen)
	api("GET /api/agent", s.handleAgent)
	api("PUT /api/agent/model", s.handleDefaultModel)
	api("PUT /api/agent/agent", s.handleChooseAgent)
	api("PUT /api/agent/mode", s.handleChooseMode)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("GET /", s.static())
	return s.guard(mux)
}

// guard enforces Host, cross-site and size rules and sets security headers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		p := strconv.Itoa(s.port)
		if host != "127.0.0.1:"+p && host != "localhost:"+p {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+host {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireToken(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.validToken(r.Header.Get(tokenHeader)) {
			writeError(w, &app.Error{Status: http.StatusUnauthorized, Code: "unauthorized", Msg: "Run `lgtme open` in a terminal to get a fresh session"})
			return
		}
		h(w, r)
	})
}

func (s *Server) static() http.Handler {
	files := http.FileServerFS(s.Static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// ---- helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	var ae *app.Error
	if errors.As(err, &ae) {
		body := map[string]any{"error": ae.Msg, "code": ae.Code}
		if ae.Details != nil {
			body["details"] = ae.Details
		}
		writeJSON(w, ae.Status, body)
		return
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Request too large", "code": "too_large"})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error(), "code": "internal"})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return &app.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "Request too large"}
		}
		return &app.Error{Status: http.StatusBadRequest, Code: "bad_json", Msg: "Invalid request: " + err.Error()}
	}
	return nil
}

// canonical lower-cases owner and repo: GitHub treats them case-insensitively,
// and LGTMe keys threads, drafts and checkouts by them.
func canonical(ref github.PRRef) github.PRRef {
	ref.Owner, ref.Repo = strings.ToLower(ref.Owner), strings.ToLower(ref.Repo)
	return ref
}

func prRef(r *http.Request) (github.PRRef, error) {
	n, err := strconv.Atoi(r.PathValue("number"))
	ref, perr := github.ParsePRInput(r.PathValue("owner") + "/" + r.PathValue("repo") + "#" + r.PathValue("number"))
	if err != nil || perr != nil || n <= 0 {
		return github.PRRef{}, &app.Error{Status: http.StatusBadRequest, Code: "bad_pr", Msg: "Invalid PR reference"}
	}
	return canonical(ref), nil
}

func idParam(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, &app.Error{Status: http.StatusBadRequest, Code: "bad_id", Msg: "Invalid id"}
	}
	return id, nil
}

// ---- handlers

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	tok, ok := s.exchange(req.Key)
	if !ok {
		writeError(w, &app.Error{Status: http.StatusUnauthorized, Code: "bad_key", Msg: "This link has expired; run `lgtme open` again"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": tok})
}

// handleCLIKey gives `lgtme open` a one-time browser key and records the
// folder it was run from (used as the agent's working folder when it's a
// clone of the PR's repository). Without a PR (the home page), the folder
// applies to the PRs opened from there.
func (s *Server) handleCLIKey(w http.ResponseWriter, r *http.Request) {
	if s.CLIToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-LGTMe-CLI-Token")), []byte(s.CLIToken)) != 1 {
		writeError(w, &app.Error{Status: http.StatusUnauthorized, Code: "unauthorized", Msg: "unauthorized"})
		return
	}
	var req struct {
		LaunchDir string `json:"launchDir"`
		PR        string `json:"pr"` // owner/repo#N, or "" for the home page
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if ref, err := github.ParsePRInput(req.PR); err == nil && req.LaunchDir != "" {
		s.App.SetLaunchDir(canonical(ref).Key(), req.LaunchDir)
	} else if req.PR == "" && req.LaunchDir != "" {
		s.App.SetDefaultLaunchDir(req.LaunchDir)
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": s.IssueKey()})
}

func (s *Server) handleView(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	v, err := s.App.View(r.Context(), ref)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	ch, cancel, err := s.App.Subscribe(ref)
	if err != nil {
		writeError(w, err)
		return
	}
	defer cancel()
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, errors.New("streaming unsupported"))
		return
	}
	// Each write gets its own deadline, so a frozen tab can't pin this
	// handler: if the client stops reading, the write fails and we return.
	rc := http.NewResponseController(w)
	deadline := func() { _ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second)) }
	deadline()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	_ = enc.Encode(app.Event{Type: "ping"})
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return // dropped as too slow; the client reconnects and re-fetches
			}
			deadline()
			if err := enc.Encode(ev); err != nil {
				return
			}
			// Coalesce bursts (token deltas) into one flush.
			for drained := false; !drained; {
				select {
				case ev2, ok := <-ch:
					if !ok {
						fl.Flush()
						return
					}
					if err := enc.Encode(ev2); err != nil {
						return
					}
				default:
					drained = true
				}
			}
			fl.Flush()
		case <-ping.C:
			deadline()
			if err := enc.Encode(app.Event{Type: "ping"}); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func (s *Server) handleCreateThread(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Anchor   *store.Anchor `json:"anchor"`
		Question string        `json:"question"`
		HeadSHA  string        `json:"headSha"`
		Fresh    bool          `json:"fresh"` // ask in a separate session without the PR's conversation
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	ask := s.App.CreateThread
	if req.Fresh {
		ask = s.App.AskFresh
	}
	t, err := ask(r.Context(), ref, req.Anchor, req.Question, req.HeadSHA)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// handleDesign asks the agent for the PR's design overview; it arrives as a
// design.upserted event.
func (s *Server) handleDesign(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		HeadSHA string `json:"headSha"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	t, err := s.App.RequestDesign(r.Context(), ref, req.HeadSHA)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// handleModel chooses the model for a PR (null: follow the default; "": the
// agent's own default), optionally saving it as the default for the agent.
func (s *Server) handleModel(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Model      *string `json:"model"`
		SetDefault bool    `json:"setDefault"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	info, err := s.App.ChooseModel(r.Context(), ref, req.Model, req.SetDefault)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleTerminal(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	info, err := s.App.ContinueInTerminal(r.Context(), ref)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Question string `json:"question"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	m, err := s.App.Ask(r.Context(), id, req.Question)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.App.Stop(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) handlePermission(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Decision string `json:"decision"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if req.Decision != "allow" && req.Decision != "deny" {
		writeError(w, &app.Error{Status: http.StatusBadRequest, Code: "decision", Msg: "decision must be allow or deny"})
		return
	}
	p, err := s.App.AnswerPermission(r.PathValue("id"), req.Decision)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleProposal(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, err)
		return
	}
	switch r.PathValue("action") {
	case "accept":
		var req struct {
			Body       *string `json:"body"`
			Suggestion *string `json:"suggestion"`
		}
		if err := decode(r, &req); err != nil {
			writeError(w, err)
			return
		}
		d, err := s.App.AcceptProposal(r.Context(), id, req.Body, req.Suggestion)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, d)
	case "dismiss":
		p, err := s.App.DismissProposal(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, p)
	case "undo":
		p, err := s.App.UndoProposal(r.Context(), id)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, p)
	default:
		writeError(w, &app.Error{Status: http.StatusNotFound, Code: "not_found", Msg: "Unknown action"})
	}
}

func (s *Server) handleCreateDraft(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Anchor   store.Anchor `json:"anchor"`
		Body     string       `json:"body"`
		Severity string       `json:"severity"`
		HeadSHA  string       `json:"headSha"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	d, err := s.App.CreateDraft(r.Context(), ref, req.Anchor, req.Body, req.Severity, req.HeadSHA)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) handleUpdateDraft(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Body       *string `json:"body"`
		Severity   *string `json:"severity"`
		Suggestion *string `json:"suggestion"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	d, err := s.App.UpdateDraft(r.Context(), id, req.Body, req.Severity, req.Suggestion)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDeleteDraft(w http.ResponseWriter, r *http.Request) {
	id, err := idParam(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.App.DeleteDraft(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var req struct {
		Event          string  `json:"event"`
		Body           string  `json:"body"`
		DraftIDs       []int64 `json:"draftIds"`
		IncludeForeign bool    `json:"includeForeign"`
		HeadSHA        string  `json:"headSha"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.App.Submit(r.Context(), ref, req.Event, req.Body, req.DraftIDs, req.IncludeForeign, req.HeadSHA)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleFile returns a PR file's text, for rendering (e.g. Markdown).
// ?path=… &side=new|old
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	text, err := s.App.FileText(r.Context(), ref, r.URL.Query().Get("path"), r.URL.Query().Get("side"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}

// handleHighlight returns the code colours of a file's diff lines (?path=…).
func (s *Server) handleHighlight(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	h, err := s.App.Highlight(r.Context(), ref, r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// handleImage returns a raster image from the PR checkout (?path=…). The UI
// fetches it with its token and shows it as a blob: URL.
func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	ref, err := prRef(r)
	if err != nil {
		writeError(w, err)
		return
	}
	b, typ, err := s.App.FileImage(ref, r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Disposition", "attachment")
	_, _ = w.Write(b) // #nosec G705 -- raster image types only (no SVG), nosniff, served as an attachment
}
