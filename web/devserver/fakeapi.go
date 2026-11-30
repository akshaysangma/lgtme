//go:build devserver || e2e

// Package devserver serves the built web UI with a fake LGTMe API, so the
// frontend can be developed and tested without GitHub, an agent or the real
// server. Answers are scripted: a first question about some lines streams tool
// steps, asks for a permission (and waits for it), then streams text and two
// proposals; a design request reports a scripted design overview. It follows
// the contract in docs/design/thin-slice.md.
package devserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Wire types (docs/design/thin-slice.md).

type Line struct {
	K  string `json:"k"`
	O  int    `json:"o,omitempty"`
	N  int    `json:"n,omitempty"`
	T  string `json:"t"`
	NN bool   `json:"nn,omitempty"`
}

type Hunk struct {
	Header string `json:"header"`
	Lines  []Line `json:"lines"`
}

type File struct {
	Path      string `json:"path"`
	PrevPath  string `json:"prevPath,omitempty"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	TooLarge  bool   `json:"tooLarge,omitempty"`
	Hunks     []Hunk `json:"hunks"`
}

type Anchor struct {
	Path      string `json:"path"`
	FileLevel bool   `json:"fileLevel,omitempty"`
	StartSide string `json:"startSide,omitempty"`
	StartLine int    `json:"startLine,omitempty"`
	Side      string `json:"side,omitempty"`
	Line      int    `json:"line,omitempty"`
}

type Tool struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}

type Message struct {
	ID       string  `json:"id"`
	ThreadID string  `json:"threadId"`
	Role     string  `json:"role"`
	Text     string  `json:"text"`
	Status   string  `json:"status"`
	Tools    []Tool  `json:"tools"`
	Error    string  `json:"error,omitempty"`
	CostUSD  float64 `json:"costUsd,omitempty"`
	Model    string  `json:"model,omitempty"`
}

type Thread struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind"`
	Anchor   *Anchor    `json:"anchor"`
	Fresh    bool       `json:"fresh,omitempty"` // answered in a separate session; takes one question
	Messages []*Message `json:"messages"`
	pr       string
}

type Permission struct {
	ID        string `json:"id"`
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId"`
	Tool      string `json:"tool"`
	Summary   string `json:"summary"`
	Detail    string `json:"detail,omitempty"`
	State     string `json:"state"` // pending | allowed | denied | cancelled
	pr        string
	decided   chan string
}

type Proposal struct {
	ID        string `json:"id"`
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId"`
	Anchor    Anchor `json:"anchor"`
	Severity  string `json:"severity"`
	Body      string `json:"body"`
	Evidence  string `json:"evidence"`
	State     string `json:"state"`
	DraftID   *int64 `json:"draftId,omitempty"`
	// Suggestion is the agent's replacement for the anchored lines.
	Suggestion string `json:"suggestion,omitempty"`
	SideRemark bool   `json:"sideRemark,omitempty"`
	pr         string
}

type Draft struct {
	ID         int64  `json:"id"`
	Anchor     Anchor `json:"anchor"`
	Severity   string `json:"severity"`
	Body       string `json:"body"`
	Source     string `json:"source"`
	Suggestion string `json:"suggestion,omitempty"`
	Unedited   bool   `json:"unedited"`
	Outdated   bool   `json:"outdated"`
	pr         string
	original   string
	origSugg   string
}

// unedited: the comment, or a suggested change, is still the agent's.
func (d *Draft) unedited() bool {
	if d.Source != "agent" {
		return false
	}
	return strings.TrimSpace(d.Body) == strings.TrimSpace(d.original) || d.Suggestion != "" && d.Suggestion == d.origSugg
}

type PRInfo struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Author  string `json:"author"`
	BaseRef string `json:"baseRef"`
	HeadRef string `json:"headRef"`
	HeadSha string `json:"headSha"`
	IsOwn   bool   `json:"isOwn"`
	Body    string `json:"body"`
}

type AgentState struct {
	Name           string      `json:"name"`
	State          string      `json:"state"`
	Error          string      `json:"error,omitempty"`
	PermissionMode string      `json:"permissionMode,omitempty"` // as the agent CLI reports it
	SessionID      string      `json:"sessionId,omitempty"`
	ResumeCommand  string      `json:"resumeCommand,omitempty"`
	Model          *ModelState `json:"model,omitempty"`
}

type WorkspaceState struct {
	State    string `json:"state"`
	Message  string `json:"message,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Home     string `json:"home,omitempty"`
	HomeKind string `json:"homeKind,omitempty"` // clone | clean
}

// DesignItem, DesignStep and DesignReport are the design overview (report_design).
type DesignItem struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Change     string `json:"change"`
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Side       string `json:"side,omitempty"`
	Signature  string `json:"signature,omitempty"`
	Note       string `json:"note,omitempty"`
	Unanchored bool   `json:"unanchored,omitempty"`
}

type DesignStep struct {
	Label      string `json:"label"`
	Path       string `json:"path,omitempty"`
	Line       int    `json:"line,omitempty"`
	Side       string `json:"side,omitempty"`
	Unanchored bool   `json:"unanchored,omitempty"`
}

type DesignReport struct {
	HeadSha   string       `json:"headSha"`
	ThreadID  string       `json:"threadId,omitempty"`
	CreatedAt time.Time    `json:"createdAt"`
	Summary   string       `json:"summary"`
	Items     []DesignItem `json:"items"`
	Flow      []DesignStep `json:"flow"`
	Concerns  []string     `json:"concerns"`
	Outdated  bool         `json:"outdated"`
}

type PRView struct {
	PR          PRInfo         `json:"pr"`
	Files       []File         `json:"files"`
	Threads     []*Thread      `json:"threads"`
	Proposals   []*Proposal    `json:"proposals"`
	Drafts      []*Draft       `json:"drafts"`
	Permissions []*Permission  `json:"permissions"`
	Design      *DesignReport  `json:"design"`
	Agent       AgentState     `json:"agent"`
	Workspace   WorkspaceState `json:"workspace"`
	Seq         int64          `json:"seq"`
}

// SubmitRequest is what the UI posted to /submit (recorded for tests).
type SubmitRequest struct {
	Event          string `json:"event"`
	Body           string `json:"body"`
	DraftIDs       []any  `json:"draftIds"`
	IncludeForeign bool   `json:"includeForeign"`
	HeadSha        string `json:"headSha"`
}

// ForeignComment is a comment written on github.com in the user's pending review.
type ForeignComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

// Options tune the fake. Zero values give the defaults used by the dev server.
type Options struct {
	Step           time.Duration // pause between scripted steps (default 450ms)
	Chunk          time.Duration // pause between streamed text chunks (default 25ms)
	WorkspaceDelay time.Duration // "preparing" → "ready" (default 1.5s)
	Ping           time.Duration // keep-alive interval (default 15s)
	SubmitDelay    time.Duration // how long a submit takes
	PatchDelay     time.Duration // delay before answering a draft PATCH (after applying it)
	DecideDelay    time.Duration // delay before a permission answer is applied and replied to

	Files        []File // the diff (default: the fixture PR)
	Answer       string // the answer to a first question about lines (default: the fixture's)
	NoPermission bool   // skip the permission step in that answer (and propose one finding)
	NoSeed       bool   // start without the earlier conversation and drafts
	WithDoc      bool   // add a modified Markdown document (DocPath) to the diff
	WithClutter  bool   // add linter settings (LintPath) and a changelog: config and docs files

	// The model picker: Agent is "" (Claude Code: sonnet, opus, haiku and any
	// name), "opencode" (a long list, switched live) or "codex" (no terminal
	// resume command, otherwise like Claude Code). EnvModel acts as
	// LGTME_AGENT_MODEL; ModelSwitch overrides what a switch does (live,
	// resume, none). A model containing "bogus" is refused when asked.
	Agent       string
	EnvModel    string
	ModelSwitch string
	// AgentFixed acts as LGTME_AGENT: the home page can't choose the agent.
	AgentFixed bool
}

// Server is the fake API plus the static UI.
type Server struct {
	opt  Options
	dist fs.FS
	mux  *http.ServeMux

	agentMu sync.Mutex // one answer at a time, like a single agent session

	mu           sync.Mutex
	keys         map[string]bool
	tokens       map[string]bool
	seq          int64
	nextID       int
	subs         map[chan []byte]bool
	prs          map[string]*PRInfo
	files        []File
	threads      map[string]*Thread
	threadOrder  []string
	perms        map[string]*Permission
	props        map[string]*Proposal
	propOrder    []string
	drafts       map[int64]*Draft
	nextDraft    int64
	cancels      map[string]context.CancelFunc
	ctxs         map[string]context.Context
	agent        AgentState
	workspace    WorkspaceState
	submits      []SubmitRequest
	views        int
	failViews    int
	held         [][]byte
	hold         bool
	foreign      []ForeignComment
	design       map[string]*DesignReport // by PR
	home         homeState
	prModels     map[string]*string // by PR: nil follows the default
	defModel     string
	modeChoice   string // the permission mode chosen on the home page ("": the CLI's own settings)
	activeModel  string
	modelErr     map[string]string // by PR
	modelReqs    []ModelRequest
	lastPR       string   // the PR last viewed, for agent.state events
	terminals    int      // POST …/terminal calls
	terminalBusy bool     // RefuseTerminal
	hlReqs       []string // paths of code-colour requests, in order
	hlFail       int      // colour requests still to fail
}

// Worktree is where the fake says it checked the PR out (tool steps mention it).
const Worktree = "/home/dev/.lgtme/wt/acme/payments/482"

// New returns a fake server for the UI files in dist.
func New(dist fs.FS, opt Options) *Server {
	if opt.Step == 0 {
		opt.Step = 450 * time.Millisecond
	}
	if opt.Chunk == 0 {
		opt.Chunk = 25 * time.Millisecond
	}
	if opt.WorkspaceDelay == 0 {
		opt.WorkspaceDelay = 1500 * time.Millisecond
	}
	if opt.Ping == 0 {
		opt.Ping = 15 * time.Second
	}
	s := &Server{
		opt: opt, dist: dist,
		keys: map[string]bool{}, tokens: map[string]bool{}, subs: map[chan []byte]bool{},
		threads: map[string]*Thread{}, perms: map[string]*Permission{}, props: map[string]*Proposal{},
		drafts: map[int64]*Draft{}, cancels: map[string]context.CancelFunc{}, ctxs: map[string]context.Context{},
		agent:     AgentState{Name: "Claude Code", State: "idle", PermissionMode: "default"},
		workspace: WorkspaceState{State: "preparing"},
		files:     opt.Files,
		prs:       map[string]*PRInfo{},
		design:    map[string]*DesignReport{},
		prModels:  map[string]*string{},
		modelErr:  map[string]string{},
	}
	switch opt.Agent {
	case "opencode":
		s.agent.Name = "OpenCode"
	case "codex":
		s.agent.Name = "Codex"
	}
	for _, p := range []PRInfo{
		{Owner: "acme", Repo: "payments", Number: 482, Title: "Add retrying HTTP client for upstream fetches", Author: "priya-k", BaseRef: "main", HeadRef: "priya/retrying-fetch", HeadSha: "9c41e7a2b8d4e6f0a13c5b7d9e1f2a3b4c5d6e7f", Body: prBody},
		{Owner: "acme", Repo: "payments", Number: 479, Title: "Idempotency keys for refund requests", Author: "you", BaseRef: "main", HeadRef: "you/idempotency", HeadSha: "4b1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d", IsOwn: true, Body: "Adds idempotency keys."},
	} {
		p.URL = fmt.Sprintf("https://github.com/%s/%s/pull/%d", p.Owner, p.Repo, p.Number)
		s.prs[prKey(p.Owner, p.Repo, p.Number)] = &p
	}
	if s.files == nil {
		s.files = fixtureFiles()
	}
	if opt.WithDoc {
		s.files = append(s.files, docFile())
	}
	if opt.WithClutter {
		s.files = append(s.files, clutterFiles()...)
	}
	if !opt.NoSeed {
		s.seed("acme/payments/482")
		s.seed("acme/payments/479")
	}
	s.initHome()
	time.AfterFunc(opt.WorkspaceDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.workspace = WorkspaceState{State: "ready", Worktree: Worktree, Home: CleanHome, HomeKind: "clean"}
		s.emit("workspace.state", s.workspace)
		s.emit("agent.state", s.agentFor(s.lastPR))
	})
	s.routes()
	return s
}

func prKey(o, r string, n int) string { return fmt.Sprintf("%s/%s/%d", o, r, n) }

// seed adds an earlier PR-level conversation and two drafts.
func (s *Server) seed(pr string) {
	th := &Thread{ID: s.id("t"), Kind: "pr", pr: pr}
	q := &Message{ID: s.id("m"), ThreadID: th.ID, Role: "user", Text: "Give me a quick map of this PR before I dive in.", Status: "done", Tools: []Tool{}}
	a := &Message{ID: s.id("m"), ThreadID: th.ID, Role: "agent", Text: mapAnswer, Status: "done", CostUSD: 0.21, Tools: []Tool{
		{ID: s.id("x"), Name: "Bash", Summary: "git diff --stat origin/main...HEAD", Status: "done"},
		{ID: s.id("x"), Name: "Read", Summary: Worktree + "/internal/fetch/retry.go", Status: "done"},
		{ID: s.id("x"), Name: "Read", Summary: Worktree + "/internal/fetch/backoff.go", Status: "done"},
		{ID: s.id("x"), Name: "Grep", Summary: "NewRetryingClient", Status: "done"},
	}}
	th.Messages = []*Message{q, a}
	s.threads[th.ID] = th
	s.threadOrder = append(s.threadOrder, th.ID)
	d1 := s.newDraft(pr, Anchor{Path: "internal/fetch/backoff.go", Side: "RIGHT", Line: 19}, "major", randBugBody, "agent")
	p := &Proposal{ID: s.id("p"), ThreadID: th.ID, MessageID: a.ID, Anchor: d1.Anchor, Severity: "major", Body: randBugBody, Evidence: "`rand.Int64N(0)` panics: \"invalid argument to Int64N\".", State: "accepted", DraftID: &d1.ID, pr: pr}
	s.props[p.ID] = p
	s.propOrder = append(s.propOrder, p.ID)
	s.newDraft(pr, Anchor{Path: "internal/fetch/fetch.go", Side: "RIGHT", Line: 51}, "nit", "Consider `dec.DisallowUnknownFields()` here so upstream schema drift fails loudly.", "you")
}

func (s *Server) id(prefix string) string {
	s.nextID++
	return prefix + strconv.Itoa(s.nextID)
}

func (s *Server) newDraft(pr string, a Anchor, sev, body, source string) *Draft {
	s.nextDraft++
	d := &Draft{ID: s.nextDraft, Anchor: a, Severity: sev, Body: body, Source: source, Unedited: source == "agent", pr: pr, original: body}
	s.drafts[d.ID] = d
	return d
}

// NewKey returns a one-time key for POST /api/session (the #k= fragment).
func (s *Server) NewKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	k := hex.EncodeToString(b)
	s.mu.Lock()
	s.keys[k] = true
	s.mu.Unlock()
	return k
}

// Submits returns the reviews submitted so far.
func (s *Server) Submits() []SubmitRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.submits)
}

// DraftSuggestion returns a draft's suggested change.
func (s *Server) DraftSuggestion(id int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.drafts[id]; ok {
		return d.Suggestion
	}
	return ""
}

// DraftBody returns a draft's body and whether it is still unedited AI text.
func (s *Server) DraftBody(id int64) (string, bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.drafts[id]
	if !ok {
		return "", false, false
	}
	return d.Body, d.Unedited, true
}

// Views counts PRView fetches (the UI re-fetches on every reconnect).
func (s *Server) Views() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.views
}

// DropStreams ends every open event stream, as a server restart would.
func (s *Server) DropStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.subs {
		delete(s.subs, c)
		close(c)
	}
}

// SetFiles replaces the diff (the next PRView has it).
func (s *Server) SetFiles(f []File) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files = f
}

// Files returns the diff.
func (s *Server) Files() []File {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.files)
}

// FailViews makes the next n PRView fetches fail with a 502, like GitHub being unreachable.
func (s *Server) FailViews(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failViews = n
}

// SetHead moves every PR's head to sha (new commits) and announces it with pr.updated.
func (s *Server) SetHead(sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.prs {
		prev := p.HeadSha
		p.HeadSha = sha
		if prev != sha && p.Number == 482 {
			s.emit("pr.updated", map[string]string{"headSha": sha, "previousHeadSha": prev})
		}
	}
	for _, d := range s.drafts {
		d.Outdated = true
	}
}

// HoldEvents stops delivering events (they queue) until ReleaseEvents, as if the stream stalled.
func (s *Server) HoldEvents() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hold = true
}

// ReleaseEvents delivers the held events.
func (s *Server) ReleaseEvents() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hold = false
	for _, b := range s.held {
		s.send(b)
	}
	s.held = nil
}

// SetForeign puts comments written on github.com into the user's pending review:
// a submit without includeForeign is refused with foreign_pending.
func (s *Server) SetForeign(cs []ForeignComment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.foreign = cs
}

// AddThread adds a finished thread (a question and its answer) to a PR.
func (s *Server) AddThread(pr string, a *Anchor, question, answer string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	th := &Thread{ID: s.id("t"), Kind: "pr", Anchor: a, pr: pr}
	if a != nil {
		th.Kind = "lines"
	}
	th.Messages = []*Message{
		{ID: s.id("m"), ThreadID: th.ID, Role: "user", Text: question, Status: "done", Tools: []Tool{}},
		{ID: s.id("m"), ThreadID: th.ID, Role: "agent", Text: answer, Status: "done", Tools: []Tool{}},
	}
	s.threads[th.ID] = th
	s.threadOrder = append(s.threadOrder, th.ID)
	s.emit("thread.upserted", th)
	return th.ID
}

// AddDraft adds a comment of your own to a PR's drafts and announces it.
func (s *Server) AddDraft(pr string, a Anchor, body string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.newDraft(pr, a, "minor", body, "you")
	s.emit("draft.upserted", d)
	return d.ID
}

// AddFinding adds a proposed comment to a thread, as the agent would, and announces it.
func (s *Server) AddFinding(threadID string, a Anchor, body string) string {
	return s.AddSuggestion(threadID, a, body, "")
}

// AddSuggestion adds a proposed comment with a suggested change ("" for none).
func (s *Server) AddSuggestion(threadID string, a Anchor, body, suggestion string) string {
	return s.addProposal(threadID, &Proposal{Anchor: a, Body: body, Suggestion: suggestion})
}

// AddSideRemark adds a proposed comment the agent marked as a side remark.
func (s *Server) AddSideRemark(threadID string, a Anchor, body string) string {
	return s.addProposal(threadID, &Proposal{Anchor: a, Body: body, SideRemark: true})
}

func (s *Server) addProposal(threadID string, p *Proposal) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	th := s.threads[threadID]
	p.ID, p.ThreadID, p.MessageID, p.Severity, p.Evidence, p.State, p.pr = s.id("p"), threadID, th.Messages[len(th.Messages)-1].ID, "major", "e", "proposed", th.pr
	s.props[p.ID] = p
	s.propOrder = append(s.propOrder, p.ID)
	s.emit("proposal.upserted", p)
	return p.ID
}

// AddPermission adds a pending permission request to a thread, as the agent would, and announces it.
func (s *Server) AddPermission(threadID, summary string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	th := s.threads[threadID]
	p := &Permission{ID: s.id("perm"), ThreadID: threadID, MessageID: th.Messages[len(th.Messages)-1].ID, Tool: "Bash", Summary: summary,
		State: "pending", pr: th.pr, decided: make(chan string, 1)}
	s.perms[p.ID] = p
	s.emit("permission.upserted", p)
	return p.ID
}

// SetWorkspace changes the workspace state and announces it.
func (s *Server) SetWorkspace(state, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspace = WorkspaceState{State: state, Message: message}
	s.emit("workspace.state", s.workspace)
}

// SetHome sets the agent's working folder of a ready workspace (kind "clone"
// or "clean", and why the clone wasn't used) and announces it.
func (s *Server) SetHome(kind, dir, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspace = WorkspaceState{State: "ready", Worktree: Worktree, Home: dir, HomeKind: kind, Message: reason}
	s.emit("workspace.state", s.workspace)
	s.emit("agent.state", s.agentFor(s.lastPR))
}

// SetPermissionMode sets the agent's permission mode (as if the agent CLI reported it) and announces it.
func (s *Server) SetPermissionMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agent.PermissionMode = mode
	s.emit("agent.state", s.agentFor(s.lastPR))
}

// SetAgentError puts the agent into the error state (or back to idle with "").
func (s *Server) SetAgentError(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agent = AgentState{Name: s.agent.Name, State: "idle", PermissionMode: s.agent.PermissionMode}
	if msg != "" {
		s.agent.State, s.agent.Error = "error", msg
	}
	s.emit("agent.state", s.agentFor(s.lastPR))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// ---------------------------------------------------------------- plumbing

type apiErr struct {
	status  int
	code    string
	msg     string
	details any
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, e apiErr) {
	body := map[string]any{"error": e.msg, "code": e.code}
	if e.details != nil {
		body["details"] = e.details
	}
	writeJSON(w, e.status, body)
}

// emit records an event; the caller holds s.mu, so data is marshalled consistently.
func (s *Server) emit(typ string, data any) {
	s.seq++
	b, _ := json.Marshal(map[string]any{"seq": s.seq, "type": typ, "data": data})
	b = append(b, '\n')
	if s.hold {
		s.held = append(s.held, b)
		return
	}
	s.send(b)
}

func (s *Server) send(b []byte) {
	for c := range s.subs {
		select {
		case c <- b:
		default: // too slow: drop it; the client reconnects and re-fetches
			delete(s.subs, c)
			close(c)
		}
	}
}

func (s *Server) routes() {
	m := http.NewServeMux()
	static := http.FileServerFS(s.dist)
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		static.ServeHTTP(w, r)
	})
	m.HandleFunc("POST /api/session", s.session)
	api := func(pattern string, h func(http.ResponseWriter, *http.Request) (any, *apiErr)) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			ok := s.tokens[r.Header.Get("X-LGTMe-Token")]
			s.mu.Unlock()
			if !ok {
				fail(w, apiErr{status: http.StatusUnauthorized, code: "unauthorized", msg: "missing or invalid token"})
				return
			}
			v, e := h(w, r)
			if e != nil {
				fail(w, *e)
				return
			}
			if v != nil {
				writeJSON(w, http.StatusOK, v)
			}
		})
	}
	api("GET /api/prs/{o}/{r}/{n}", s.view)
	api("GET /api/prs/{o}/{r}/{n}/events", s.events)
	api("POST /api/prs/{o}/{r}/{n}/threads", s.createThread)
	api("POST /api/prs/{o}/{r}/{n}/design", s.requestDesign)
	api("PUT /api/prs/{o}/{r}/{n}/model", s.chooseModel)
	api("POST /api/prs/{o}/{r}/{n}/terminal", s.continueInTerminal)
	api("POST /api/threads/{id}/ask", s.ask)
	api("POST /api/threads/{id}/stop", s.stop)
	api("POST /api/permissions/{id}", s.decide)
	api("POST /api/proposals/{id}/{action}", s.proposalAction)
	api("POST /api/prs/{o}/{r}/{n}/drafts", s.createDraft)
	api("PATCH /api/drafts/{id}", s.patchDraft)
	api("DELETE /api/drafts/{id}", s.deleteDraft)
	api("POST /api/prs/{o}/{r}/{n}/submit", s.submit)
	api("GET /api/prs/{o}/{r}/{n}/file", s.fileText)
	api("GET /api/prs/{o}/{r}/{n}/highlight", s.highlightFile)
	api("GET /api/home/prs", s.homePRs)
	api("GET /api/home/recent", s.recent)
	api("POST /api/open", s.openPR)
	api("GET /api/agent", s.agentOverview)
	api("PUT /api/agent/model", s.setDefaultModel)
	api("PUT /api/agent/agent", s.chooseAgent)
	api("PUT /api/agent/mode", s.chooseMode)
	m.HandleFunc("GET /api/prs/{o}/{r}/{n}/image", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		ok := s.tokens[r.Header.Get("X-LGTMe-Token")]
		s.mu.Unlock()
		preparing := s.notPrepared()
		switch {
		case !ok:
			fail(w, apiErr{status: http.StatusUnauthorized, code: "unauthorized", msg: "missing or invalid token"})
		case preparing != nil:
			fail(w, *preparing)
		case r.URL.Query().Get("path") != "docs/retry-flow.png":
			fail(w, apiErr{status: http.StatusNotFound, code: "not_found", msg: "no such image"})
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(docImagePNG())
		}
	})
	s.mux = m
}

// decode reads a request body as the real server does: unknown fields are refused.
func decode(r *http.Request, v any) *apiErr {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return &apiErr{status: http.StatusBadRequest, code: "bad_json", msg: "Invalid request: " + err.Error()}
	}
	return nil
}

func (s *Server) pr(r *http.Request) (string, *PRInfo, *apiErr) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		return "", nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: "bad PR number"}
	}
	k := prKey(r.PathValue("o"), r.PathValue("r"), n)
	p, ok := s.prs[k]
	if !ok {
		return "", nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: fmt.Sprintf("%s/%s#%d doesn't exist, or your GitHub login can't see it", r.PathValue("o"), r.PathValue("r"), n)}
	}
	return k, p, nil
}

// ---------------------------------------------------------------- handlers

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}
	if e := decode(r, &req); e != nil {
		fail(w, *e)
		return
	}
	s.mu.Lock()
	ok := s.keys[req.Key]
	delete(s.keys, req.Key)
	var tok string
	if ok {
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		tok = hex.EncodeToString(b)
		s.tokens[tok] = true
	}
	s.mu.Unlock()
	if !ok {
		fail(w, apiErr{status: http.StatusUnauthorized, code: "bad_key", msg: "unknown or used key"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": tok})
}

func (s *Server) view(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, p, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	s.views++
	s.home.opened[k] = time.Now()
	if s.failViews > 0 {
		s.failViews--
		return nil, &apiErr{status: http.StatusBadGateway, code: "github", msg: fmt.Sprintf("Couldn't load %s from GitHub: dial tcp: i/o timeout", k)}
	}
	s.lastPR = k
	v := PRView{PR: *p, Files: s.files, Agent: s.agentFor(k), Workspace: s.workspace, Seq: s.seq,
		Threads: []*Thread{}, Proposals: []*Proposal{}, Drafts: []*Draft{}, Permissions: []*Permission{}}
	for _, id := range s.threadOrder {
		if t := s.threads[id]; t.pr == k {
			v.Threads = append(v.Threads, t)
		}
	}
	for _, id := range s.propOrder {
		if p := s.props[id]; p.pr == k {
			v.Proposals = append(v.Proposals, p)
		}
	}
	ids := make([]int64, 0, len(s.drafts))
	for id := range s.drafts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if d := s.drafts[id]; d.pr == k {
			v.Drafts = append(v.Drafts, d)
		}
	}
	for _, p := range s.perms {
		if p.pr == k {
			v.Permissions = append(v.Permissions, p)
		}
	}
	if d := s.design[k]; d != nil {
		c := *d
		c.Outdated = d.HeadSha != p.HeadSha
		v.Design = &c
	}
	// Marshal under the lock: the answer goroutines mutate these objects.
	b, _ := json.Marshal(v)
	return json.RawMessage(b), nil
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	_, _, e := s.pr(r)
	if e != nil {
		s.mu.Unlock()
		return nil, e
	}
	c := make(chan []byte, 1024)
	s.subs[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.subs[c] {
			delete(s.subs, c)
			close(c)
		}
		s.mu.Unlock()
	}()
	fl, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if fl != nil {
		fl.Flush()
	}
	ping := time.NewTicker(s.opt.Ping)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil, nil
		case <-ping.C:
			_, _ = w.Write([]byte("{\"type\":\"ping\"}\n"))
		case b, ok := <-c:
			if !ok {
				return nil, nil
			}
			_, _ = w.Write(b)
		}
		if fl != nil {
			fl.Flush()
		}
	}
}

func (s *Server) createThread(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Anchor   *Anchor `json:"anchor"`
		Question string  `json:"question"`
		HeadSha  string  `json:"headSha"`
		Fresh    bool    `json:"fresh"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if strings.TrimSpace(req.Question) == "" {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: "empty question"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, p, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	if e := headMoved(p, req.HeadSha); e != nil {
		return nil, e
	}
	th := &Thread{ID: s.id("t"), Kind: "pr", Anchor: req.Anchor, Fresh: req.Fresh, pr: k}
	if req.Anchor != nil {
		th.Kind = "lines"
	}
	q, m := s.question(th, req.Question)
	th.Messages = []*Message{q, m}
	s.threads[th.ID] = th
	s.threadOrder = append(s.threadOrder, th.ID)
	s.emit("thread.upserted", th)
	s.start(th, m, true)
	b, _ := json.Marshal(th)
	return json.RawMessage(b), nil
}

// requestDesign starts a design thread; the scripted agent answers it with
// a design overview (design.upserted). A request still running is reused.
func (s *Server) requestDesign(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		HeadSha string `json:"headSha"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, p, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	if e := headMoved(p, req.HeadSha); e != nil {
		return nil, e
	}
	for i := len(s.threadOrder) - 1; i >= 0; i-- {
		th := s.threads[s.threadOrder[i]]
		if th.pr != k || th.Kind != "design" {
			continue
		}
		running := false
		for _, m := range th.Messages {
			if m.Role == "agent" {
				running = m.Status == "queued" || m.Status == "streaming"
				break
			}
		}
		if running {
			b, _ := json.Marshal(th)
			return json.RawMessage(b), nil
		}
		break
	}
	th := &Thread{ID: s.id("t"), Kind: "design", pr: k}
	q, m := s.question(th, "Explain the design of this PR.")
	th.Messages = []*Message{q, m}
	s.threads[th.ID] = th
	s.threadOrder = append(s.threadOrder, th.ID)
	s.emit("thread.upserted", th)
	s.start(th, m, true)
	b, _ := json.Marshal(th)
	return json.RawMessage(b), nil
}

// headMoved refuses work done against an old head (the UI sends the head it shows).
func headMoved(p *PRInfo, seen string) *apiErr {
	if seen != "" && seen != p.HeadSha {
		return &apiErr{status: http.StatusConflict, code: "head_moved", msg: "The PR has new commits since you loaded it. Reload to see them."}
	}
	return nil
}

func (s *Server) ask(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Question string `json:"question"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	th, ok := s.threads[r.PathValue("id")]
	if !ok {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "no such thread"}
	}
	if th.Fresh {
		return nil, &apiErr{status: http.StatusBadRequest, code: "fresh", msg: "A fresh-context thread takes one question"}
	}
	q, m := s.question(th, req.Question)
	th.Messages = append(th.Messages, q, m)
	s.emit("message.upserted", q)
	s.emit("message.upserted", m)
	s.start(th, m, false)
	b, _ := json.Marshal(q)
	return json.RawMessage(b), nil
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.cancels[r.PathValue("id")]; c != nil {
		c()
	}
	return map[string]any{}, nil
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Decision string `json:"decision"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if req.Decision != "allow" && req.Decision != "deny" {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: "decision must be allow or deny"}
	}
	time.Sleep(s.opt.DecideDelay) // a busy server
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.perms[r.PathValue("id")]
	if !ok || p.State != "pending" {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "That request was already answered or has expired"}
	}
	p.State = map[string]string{"allow": "allowed", "deny": "denied"}[req.Decision]
	s.emit("permission.upserted", p)
	p.decided <- req.Decision
	b, _ := json.Marshal(p)
	return json.RawMessage(b), nil
}

func (s *Server) proposalAction(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Body       *string `json:"body"`
		Suggestion *string `json:"suggestion"`
	}
	if r.ContentLength != 0 {
		if e := decode(r, &req); e != nil {
			return nil, e
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.props[r.PathValue("id")]
	if !ok {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "no such proposal"}
	}
	conflict := &apiErr{status: http.StatusConflict, code: "conflict", msg: "the proposal is " + p.State}
	switch r.PathValue("action") {
	case "accept":
		if p.State != "proposed" {
			return nil, conflict
		}
		body := p.Body
		if req.Body != nil && strings.TrimSpace(*req.Body) != "" {
			body = *req.Body
		}
		d := s.newDraft(p.pr, p.Anchor, p.Severity, body, "agent")
		d.original, d.Suggestion, d.origSugg = p.Body, p.Suggestion, p.Suggestion
		if req.Suggestion != nil {
			d.Suggestion = strings.TrimRight(*req.Suggestion, "\n")
		}
		d.Unedited = d.unedited()
		p.State = "accepted"
		p.DraftID = &d.ID
		s.emit("draft.upserted", d)
		s.emit("proposal.upserted", p)
		b, _ := json.Marshal(d)
		return json.RawMessage(b), nil
	case "dismiss":
		if p.State != "proposed" {
			return nil, conflict
		}
		p.State = "dismissed"
	case "undo":
		switch p.State {
		case "accepted":
			if p.DraftID != nil {
				delete(s.drafts, *p.DraftID)
				s.emit("draft.deleted", map[string]int64{"id": *p.DraftID})
			}
			p.DraftID = nil
		case "dismissed":
		default:
			return nil, conflict
		}
		p.State = "proposed"
	default:
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "unknown action"}
	}
	s.emit("proposal.upserted", p)
	b, _ := json.Marshal(p)
	return json.RawMessage(b), nil
}

var severities = map[string]bool{"blocker": true, "major": true, "minor": true, "nit": true}

func (s *Server) createDraft(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Anchor   Anchor `json:"anchor"`
		Body     string `json:"body"`
		Severity string `json:"severity"`
		HeadSha  string `json:"headSha"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if strings.TrimSpace(req.Body) == "" || !severities[req.Severity] || req.Anchor.Path == "" {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: "anchor, body and severity are required"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, p, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	if e := headMoved(p, req.HeadSha); e != nil {
		return nil, e
	}
	d := s.newDraft(k, req.Anchor, req.Severity, req.Body, "you")
	s.emit("draft.upserted", d)
	b, _ := json.Marshal(d)
	return json.RawMessage(b), nil
}

func (s *Server) draft(r *http.Request) (*Draft, *apiErr) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	d, ok := s.drafts[id]
	if err != nil || !ok {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "no such draft"}
	}
	return d, nil
}

func (s *Server) patchDraft(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Body       *string `json:"body"`
		Severity   *string `json:"severity"`
		Suggestion *string `json:"suggestion"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	s.mu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			s.mu.Unlock()
		}
	}()
	d, e := s.draft(r)
	if e != nil {
		return nil, e
	}
	if req.Severity != nil {
		if !severities[*req.Severity] {
			return nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: "bad severity"}
		}
		d.Severity = *req.Severity
	}
	if req.Body != nil {
		d.Body = *req.Body
	}
	if req.Suggestion != nil {
		d.Suggestion = strings.TrimRight(*req.Suggestion, "\n")
	}
	d.Unedited = d.unedited()
	s.emit("draft.upserted", d)
	b, _ := json.Marshal(d)
	unlocked = true
	s.mu.Unlock()
	time.Sleep(s.opt.PatchDelay) // a slow reply: it can arrive after later changes
	return json.RawMessage(b), nil
}

func (s *Server) deleteDraft(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, e := s.draft(r)
	if e != nil {
		return nil, e
	}
	delete(s.drafts, d.ID)
	s.emit("draft.deleted", map[string]int64{"id": d.ID})
	for _, p := range s.props {
		if p.DraftID != nil && *p.DraftID == d.ID {
			p.DraftID = nil
			p.State = "proposed"
			s.emit("proposal.upserted", p)
		}
	}
	return map[string]any{}, nil
}

func (s *Server) inDiff(a Anchor) bool {
	for _, f := range s.files {
		if f.Path != a.Path {
			continue
		}
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				if (a.Side == "LEFT" && l.K != "add" && l.O == a.Line) || (a.Side != "LEFT" && l.K != "del" && l.N == a.Line) {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req SubmitRequest
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if strings.Contains(req.Body, "simulate:submitting") {
		return nil, &apiErr{status: http.StatusConflict, code: "submitting", msg: "This review is already being submitted"}
	}
	time.Sleep(s.opt.SubmitDelay)
	s.mu.Lock()
	defer s.mu.Unlock()
	k, p, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	switch req.Event {
	case "COMMENT", "APPROVE", "REQUEST_CHANGES":
	default:
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: "event must be COMMENT, APPROVE or REQUEST_CHANGES"}
	}
	if e := headMoved(p, req.HeadSha); e != nil {
		return nil, e
	}
	if p.IsOwn && req.Event != "COMMENT" {
		return nil, &apiErr{status: http.StatusUnprocessableEntity, code: "own_pr", msg: "GitHub doesn't allow approving or requesting changes on your own PR"}
	}
	if strings.Contains(req.Body, "simulate:head_moved") {
		return nil, &apiErr{status: http.StatusConflict, code: "head_moved", msg: "the PR has new commits since these drafts were written"}
	}
	if strings.Contains(req.Body, "simulate:moved_while_posting") {
		return nil, &apiErr{status: http.StatusConflict, code: "moved_while_posting", msg: "The PR changed while posting: your review was left pending on GitHub (" + p.URL + "), with 1 comment(s) GitHub may have put on the wrong lines. Reload and submit again: they go into the review body."}
	}
	if strings.Contains(req.Body, "simulate:github") {
		return nil, &apiErr{status: http.StatusBadGateway, code: "github", msg: "GitHub returned 502 Bad Gateway"}
	}
	if len(s.foreign) > 0 && !req.IncludeForeign {
		return nil, &apiErr{status: http.StatusConflict, code: "foreign_pending",
			msg:     fmt.Sprintf("Your pending review on GitHub already has %d comment(s) you wrote there. Submit again including them, or remove them on GitHub first.", len(s.foreign)),
			details: map[string]any{"reviewUrl": p.URL + "/files", "count": len(s.foreign), "comments": s.foreign}}
	}
	var ds []*Draft
	for _, raw := range req.DraftIDs {
		id, err := strconv.ParseInt(fmt.Sprint(raw), 10, 64)
		d, ok := s.drafts[id]
		if err != nil || !ok || d.pr != k {
			return nil, &apiErr{status: http.StatusBadRequest, code: "bad_request", msg: fmt.Sprintf("unknown draft %v", raw)}
		}
		ds = append(ds, d)
	}
	s.submits = append(s.submits, req)
	s.foreign = nil
	inline, notes := 0, 0
	for _, d := range ds {
		if s.inDiff(d.Anchor) && !d.Outdated {
			inline++
		} else {
			notes++
		}
		delete(s.drafts, d.ID)
		s.emit("draft.deleted", map[string]int64{"id": d.ID})
		for _, pp := range s.props {
			if pp.DraftID != nil && *pp.DraftID == d.ID {
				pp.State = "posted"
				pp.DraftID = nil
				s.emit("proposal.upserted", pp)
			}
		}
	}
	return map[string]any{"url": fmt.Sprintf("%s#pullrequestreview-%d", p.URL, 1000+len(s.submits)), "inline": inline, "bodyNotes": notes}, nil
}

// ---------------------------------------------------------------- the scripted agent

// question is a question and its queued answer, as the real server stores them.
func (s *Server) question(th *Thread, text string) (q, m *Message) {
	q = &Message{ID: s.id("m"), ThreadID: th.ID, Role: "user", Text: text, Status: "done", Tools: []Tool{}}
	m = &Message{ID: s.id("m"), ThreadID: th.ID, Role: "agent", Status: "queued", Tools: []Tool{}}
	return q, m
}

func (s *Server) start(th *Thread, m *Message, first bool) {
	// Questions asked while the agent is busy queue behind it; Stop cancels
	// everything queued on the thread, and the next question starts afresh.
	ctx := s.ctxs[th.ID]
	if ctx == nil || ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		s.ctxs[th.ID] = ctx
		s.cancels[th.ID] = cancel
	}
	go s.answer(ctx, th, m, first)
}

func (s *Server) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Server) answer(ctx context.Context, th *Thread, m *Message, first bool) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()

	s.mu.Lock()
	if ctx.Err() != nil {
		m.Status, m.Error = "stopped", "Stopped"
		s.emit("message.upserted", m)
		s.mu.Unlock()
		return
	}
	m.Status = "streaming"
	s.emit("message.upserted", m)
	s.agent.State = "busy"
	s.emit("agent.state", s.agentFor(th.pr))
	model := s.reportedModel(th.pr)
	refused := strings.Contains(model, "bogus")
	s.mu.Unlock()

	finish := func(status string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range m.Tools {
			if m.Tools[i].Status == "running" {
				m.Tools[i].Status = "error"
			}
		}
		for _, p := range s.perms {
			if p.MessageID == m.ID && p.State == "pending" {
				p.State = "denied"
				if status == "stopped" {
					p.State = "cancelled" // Stop while it was pending: not a denial
				}
				s.emit("permission.upserted", p)
			}
		}
		m.Status = status
		if status == "done" {
			m.CostUSD, m.Model = 0.04, model
			s.activeModel = model
			delete(s.modelErr, th.pr)
		}
		if status == "error" {
			m.Error = s.agent.Name + " couldn't use that model. Pick another one in the model menu at the top, then ask again. Details: There's an issue with the selected model (" + model + "). It may not exist or you may not have access to it."
			s.modelErr[th.pr] = "There's an issue with the selected model (" + model + "). It may not exist or you may not have access to it."
		}
		s.emit("message.upserted", m)
		s.agent.State = "idle"
		s.emit("agent.state", s.agentFor(th.pr))
	}

	afterTool := false // like the app: text after a tool call starts a new paragraph
	tool := func(name, summary string) int {
		s.mu.Lock()
		afterTool = true
		m.Tools = append(m.Tools, Tool{ID: s.id("x"), Name: name, Summary: summary, Status: "running"})
		i := len(m.Tools) - 1
		s.emit("message.upserted", m)
		s.mu.Unlock()
		return i
	}
	toolDone := func(i int, status string) {
		s.mu.Lock()
		m.Tools[i].Status = status
		s.emit("message.upserted", m)
		s.mu.Unlock()
	}
	stream := func(text string) bool {
		s.mu.Lock()
		if afterTool && m.Text != "" && !strings.HasSuffix(m.Text, "\n\n") {
			text = strings.Repeat("\n", 2-min(1, len(m.Text)-len(strings.TrimRight(m.Text, "\n")))) + text
		}
		afterTool = false
		s.mu.Unlock()
		for len(text) > 0 {
			n := min(len(text), 14)
			for n < len(text) && text[n]&0xC0 == 0x80 { // keep UTF-8 sequences whole
				n++
			}
			chunk := text[:n]
			text = text[n:]
			if !s.sleep(ctx, s.opt.Chunk) {
				return false
			}
			s.mu.Lock()
			m.Text += chunk
			s.emit("message.delta", map[string]string{"messageId": m.ID, "text": chunk})
			s.mu.Unlock()
		}
		return true
	}

	path := ""
	if th.Anchor != nil {
		path = Worktree + "/" + th.Anchor.Path
	}
	if !s.sleep(ctx, s.opt.Step) {
		finish("stopped")
		return
	}
	if refused {
		finish("error")
		return
	}
	switch {
	case th.Kind == "design" && first:
		for _, t := range [][2]string{{"pr_diff", "PR diff"}, {"pr_file", "PR file internal/fetch/retry.go"}, {"Grep", "NewRetryingClient " + Worktree}} {
			i := tool(t[0], t[1])
			if !s.sleep(ctx, s.opt.Step) {
				finish("stopped")
				return
			}
			toolDone(i, "done")
		}
		i := tool("report_design", "")
		s.mu.Lock()
		d := fixtureDesign(s.files)
		if s.opt.WithClutter {
			// A declaration in a file reviewers often hide (the tests).
			d.Items = append(d.Items, DesignItem{Kind: "function", Name: "TestRetryOn5xx", Change: "added", Path: "internal/fetch/retry_test.go",
				Line: lineOf(retryTestGo, "func TestRetryOn5xx"), Side: "RIGHT", Signature: "func TestRetryOn5xx(t *testing.T)", Note: "The only test: 5xx twice, then success."})
		}
		d.HeadSha, d.ThreadID, d.CreatedAt = s.prs[th.pr].HeadSha, th.ID, time.Now()
		s.design[th.pr] = d
		s.emit("design.upserted", d)
		s.mu.Unlock()
		toolDone(i, "done")
		if !stream(designAnswer) {
			finish("stopped")
			return
		}
	case th.Kind == "pr" || th.Kind == "design":
		i := tool("Bash", "git diff --stat origin/main...HEAD")
		if !s.sleep(ctx, s.opt.Step) {
			finish("stopped")
			return
		}
		toolDone(i, "done")
		if !stream(prAnswer) {
			finish("stopped")
			return
		}
	case !first:
		if !stream(followupIntro) {
			finish("stopped")
			return
		}
		i := tool("Read", path)
		if !s.sleep(ctx, s.opt.Step) {
			finish("stopped")
			return
		}
		toolDone(i, "done")
		if !stream(followupAnswer) {
			finish("stopped")
			return
		}
	case s.opt.NoPermission:
		ans := linesAnswer
		if s.opt.Answer != "" {
			ans = s.opt.Answer
		}
		if !stream(ans) {
			finish("stopped")
			return
		}
		s.mu.Lock()
		pp := &Proposal{ID: s.id("p"), ThreadID: th.ID, MessageID: m.ID, Severity: "major", Anchor: *th.Anchor, Body: "A finding about `these lines`.", Evidence: "e", State: "proposed", pr: th.pr}
		s.props[pp.ID] = pp
		s.propOrder = append(s.propOrder, pp.ID)
		s.emit("proposal.upserted", pp)
		s.mu.Unlock()
	default:
		for _, t := range [][3]string{
			{"Grep", "\\.Do\\( " + Worktree, "done"},
			{"Read", path, "done"},
			{"Read", Worktree + "/internal/fetch/doc.go", "error"}, // a harmless miss
		} {
			i := tool(t[0], t[1])
			if !s.sleep(ctx, s.opt.Step) {
				finish("stopped")
				return
			}
			toolDone(i, t[2])
		}
		i := tool("Bash", "go test ./internal/fetch/ -run Retry -v")
		s.mu.Lock()
		p := &Permission{ID: s.id("perm"), ThreadID: th.ID, MessageID: m.ID, Tool: "Bash", Summary: "go test ./internal/fetch/ -run Retry -v",
			Detail: "cd " + Worktree + " && GOFLAGS=-mod=mod go test ./internal/fetch/ -run Retry -v -count=1 -timeout 120s",
			State:  "pending", pr: th.pr, decided: make(chan string, 1)}
		s.perms[p.ID] = p
		s.emit("permission.upserted", p)
		s.mu.Unlock()
		var decision string
		select {
		case decision = <-p.decided:
		case <-ctx.Done():
			finish("stopped")
			return
		}
		if decision != "deny" {
			if !s.sleep(ctx, s.opt.Step) {
				finish("stopped")
				return
			}
			toolDone(i, "done")
		} else {
			toolDone(i, "error")
		}
		if !stream(linesAnswer) {
			finish("stopped")
			return
		}
		a := *th.Anchor
		end := Anchor{Path: a.Path, Side: a.Side, Line: a.Line}
		for _, pp := range []*Proposal{
			{Severity: "blocker", Anchor: a, Body: "`req` is reused across attempts, so its body is consumed on the first try. Recreate it per attempt with `req.GetBody()` (and fail fast if it's nil), or only retry idempotent methods.", Evidence: "`cmd/sync/main.go:23` POSTs a JSON body through this client."},
			{Severity: "major", Anchor: end, Body: "`429 Too Many Requests` is treated as success and `Retry-After` is ignored. Retry 429 too, honouring `Retry-After` capped at `MaxDelay`.", Evidence: "`resp.StatusCode < 500` returns early for every 4xx."},
		} {
			if !s.sleep(ctx, s.opt.Step/2) {
				finish("stopped")
				return
			}
			s.mu.Lock()
			pp.ID, pp.ThreadID, pp.MessageID, pp.State, pp.pr = s.id("p"), th.ID, m.ID, "proposed", th.pr
			s.props[pp.ID] = pp
			s.propOrder = append(s.propOrder, pp.ID)
			s.emit("proposal.upserted", pp)
			s.mu.Unlock()
		}
	}
	finish("done")
}

// notPrepared is the real server's answer for a file before the checkout is ready.
func (s *Server) notPrepared() *apiErr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace.State != "ready" {
		return &apiErr{status: http.StatusServiceUnavailable, code: "preparing", msg: "The PR checkout isn't ready yet"}
	}
	return nil
}

// fileText serves the Markdown document's text (new or old side).
func (s *Server) fileText(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	if _, _, e := s.pr(r); e != nil {
		return nil, e
	}
	if r.URL.Query().Get("path") != DocPath {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: "not in the PR"}
	}
	if e := s.notPrepared(); e != nil {
		return nil, e
	}
	if r.URL.Query().Get("side") == "old" {
		return map[string]string{"text": docOld}, nil
	}
	return map[string]string{"text": docNew}, nil
}
