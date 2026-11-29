// Package app is LGTMe's review core: it loads PRs, prepares their
// worktrees, runs one agent session per PR, handles the agent's bridge calls
// (approvals, proposals, PR reads), and manages drafts and submission.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/prompt"
	"github.com/akshaysangma/lgtme/internal/store"
	"github.com/akshaysangma/lgtme/internal/workspace"
)

// Error is an error with an HTTP status and a stable code for the UI.
type Error struct {
	Status  int
	Code    string
	Msg     string
	Details any // optional structured details for the UI
}

func (e *Error) Error() string { return e.Msg }

func errf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Msg: fmt.Sprintf(format, args...)}
}

type Config struct {
	Store     *store.Store
	GitHub    *github.Client
	Workspace *workspace.Workspace
	Harness   agent.Harness // the agent used unless another is chosen
	// Harnesses are the installed agents that can be chosen (with Harness).
	Harnesses []agent.Harness
	// AgentFixed: LGTME_AGENT named Harness, so the choice is ignored.
	AgentFixed bool
	// Model is LGTME_AGENT_MODEL: while set, it replaces the saved default
	// model (a model chosen for a PR still wins).
	Model     string
	LaunchDir string
	// BridgeCommand returns the command the agent runs to start LGTMe's MCP
	// bridge for a session.
	BridgeCommand func(session string) []string
	Log           *slog.Logger
}

type App struct {
	cfg    Config
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	viewer string

	mu  sync.Mutex
	prs map[string]*prState

	permMu sync.Mutex
	perms  map[string]*Permission
	permN  int64

	launchMu   sync.Mutex
	launchDirs map[string]string // PR key → folder `lgtme open` ran in
	launchDir  string            // for other PRs: where `lgtme open` last ran without one

	homeMu    sync.Mutex
	home      *HomeLists // GitHub's lists for the home page, last fetched
	homeFetch sync.Mutex // held while fetching them

	harnessMu sync.Mutex
	current   agent.Harness // the agent harness() last returned

	modelMu  sync.Mutex
	defModel string  // LGTMe's saved default model for the harness ("" = the agent's own)
	catalog  catalog // what the agent last reported about its models
	mode     string  // the permission mode the agent last reported

	hlMu sync.Mutex
	hl   map[string]*Highlight // code colours by merge base, head and path

	wg sync.WaitGroup // workers and workspace preparation
}

// SetLaunchDir records the folder `lgtme open` was run from for a PR. When
// the PR's agent folder is first resolved, it's used if it's a trusted clone
// of the PR's repository.
func (a *App) SetLaunchDir(prKey, dir string) {
	a.launchMu.Lock()
	a.launchDirs[prKey] = dir
	a.launchMu.Unlock()
}

// SetDefaultLaunchDir records the folder `lgtme open` was run from without a
// PR (to open the home page). PRs opened from the home page use it the same
// way: as the agent's folder when it's a trusted clone of the PR's repository.
func (a *App) SetDefaultLaunchDir(dir string) {
	a.launchMu.Lock()
	a.launchDir = dir
	a.launchMu.Unlock()
}

func (a *App) launchDirFor(ps *prState) string {
	a.launchMu.Lock()
	defer a.launchMu.Unlock()
	if d, ok := a.launchDirs[ps.key]; ok {
		return d
	}
	if a.launchDir != "" {
		return a.launchDir
	}
	return a.cfg.LaunchDir
}

func New(ctx context.Context, cfg Config) (*App, error) {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	if err := cfg.Store.FailStaleMessages(ctx); err != nil {
		return nil, err
	}
	viewer, err := cfg.GitHub.Viewer(ctx)
	if err != nil {
		return nil, fmt.Errorf("GitHub login: %w", err)
	}
	actx, cancel := context.WithCancel(context.Background())
	a := &App{cfg: cfg, log: log, ctx: actx, cancel: cancel, viewer: viewer, prs: map[string]*prState{}, perms: map[string]*Permission{}, launchDirs: map[string]string{}}
	if err := a.loadModelSettings(ctx, a.useHarness()); err != nil {
		cancel()
		return nil, err
	}
	a.wg.Add(1)
	go a.janitor()
	return a, nil
}

const (
	evictAfter    = 30 * time.Minute
	janitorPeriod = 5 * time.Minute
)

// janitor forgets PRs nobody is using, so memory doesn't grow with every PR
// opened. Everything durable is in the store and on disk; opening the PR
// again rebuilds the state.
func (a *App) janitor() {
	defer a.wg.Done()
	t := time.NewTicker(janitorPeriod)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			a.evictIdle(time.Now())
		}
	}
}

func (a *App) evictIdle(now time.Time) {
	waiting := map[string]bool{} // PRs with a pending permission prompt
	a.permMu.Lock()
	for _, p := range a.perms {
		waiting[p.prKey] = true
	}
	a.permMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, ps := range a.prs {
		if ps.hub.subscribers() > 0 {
			continue
		}
		ps.mu.Lock()
		busy := waiting[key] || ps.worker || ps.sess != nil || ps.reserved > 0 || len(ps.queued) > 0 || ps.prepared == "starting"
		idle := ps.meta == nil || now.Sub(ps.loadedAt) > evictAfter
		ps.mu.Unlock()
		if !busy && idle && ps.submitMu.TryLock() {
			delete(a.prs, key)
			ps.submitMu.Unlock()
		}
	}
}

// Close stops running turns and agent processes.
func (a *App) Close() {
	a.cancel()
	a.mu.Lock()
	prs := make([]*prState, 0, len(a.prs))
	for _, ps := range a.prs {
		prs = append(prs, ps)
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, ps := range prs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ps.closeSession()
		}()
	}
	wg.Wait()
	a.wg.Wait()
}

// ---- per-PR state

type prState struct {
	ref github.PRRef
	key string
	hub *hub

	loadMu   sync.Mutex // serializes GitHub refreshes
	submitMu sync.Mutex // one submit at a time per PR
	mu       sync.Mutex
	meta     *github.PR
	files    []diff.File
	defBr    string
	loadedAt time.Time

	wsState  string // preparing | ready | error
	wsMsg    string
	wsReady  chan struct{}
	checkout *workspace.Checkout
	home     *workspace.Home
	prepared string // head SHA the checkout was prepared for

	agentState string // idle | starting | busy | error
	agentErr   string
	sessMu     sync.Mutex // held while opening or closing the agent process
	sess       agent.Session
	sessHead   string // head the session was last told about
	sessModel  string // the model sess was opened with or last switched to
	sessAgent  string // the agent and permission mode sess was opened with
	// lastSess is the PR's conversation (open, or stored for resuming); nil
	// if there is none. lastLoaded: it was read from the store.
	lastSess   *store.AgentSession
	lastLoaded bool

	modelLoaded bool
	prModel     *string // the PR's own model choice (nil: follow the default; "": the agent's own default)
	modelErr    string  // why the model was last refused

	jobs     chan *job
	worker   bool
	current  *job
	queued   []*job
	reserved int // queue slots taken by questions being stored
	permList []*Permission
}

func (ps *prState) closeSession() {
	ps.sessMu.Lock()
	defer ps.sessMu.Unlock()
	ps.mu.Lock()
	s := ps.sess
	ps.sess = nil
	ps.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (a *App) state(ref github.PRRef) *prState {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := ref.Key()
	ps, ok := a.prs[key]
	if !ok {
		ps = &prState{ref: ref, key: key, hub: newHub(), wsState: "preparing", wsReady: make(chan struct{}), agentState: "idle"}
		a.prs[key] = ps
	}
	return ps
}

func (a *App) byKey(key string) (*prState, error) {
	a.mu.Lock()
	ps, ok := a.prs[key]
	a.mu.Unlock()
	if ok {
		ps.mu.Lock()
		ok = ps.meta != nil // a subscriber alone doesn't load the PR
		ps.mu.Unlock()
	}
	if !ok {
		return nil, fmt.Errorf("LGTMe doesn't have %s open", key)
	}
	return ps, nil
}

const freshFor = 30 * time.Second

// load fetches (or refreshes) a PR from GitHub. Fresh data (< 30 s) is
// reused. If GitHub fails but LGTMe already has the PR, the cached copy is
// returned (unless force), so reading and drafting keep working offline.
func (a *App) load(ctx context.Context, ref github.PRRef, force bool) (*prState, error) {
	ps := a.state(ref)
	ps.loadMu.Lock()
	defer ps.loadMu.Unlock()
	ps.mu.Lock()
	cached, defBr := ps.meta != nil, ps.defBr
	fresh := cached && time.Since(ps.loadedAt) < freshFor
	ps.mu.Unlock()
	if fresh && !force {
		return ps, nil
	}

	var (
		wg                sync.WaitGroup
		meta              *github.PR
		files             []diff.File
		errPR, errF, errB error
	)
	wg.Add(2)
	go func() { defer wg.Done(); meta, errPR = a.cfg.GitHub.GetPR(ctx, ref) }()
	go func() { defer wg.Done(); files, errF = a.cfg.GitHub.PRFiles(ctx, ref) }()
	if defBr == "" { // the default branch practically never changes
		wg.Add(1)
		go func() { defer wg.Done(); defBr, errB = a.defaultBranch(ctx, ref) }()
	}
	wg.Wait()
	if err := errors.Join(errPR, errF, errB); err != nil {
		var ge *github.GraphQLError
		var ae *github.APIError
		if errors.As(err, &ge) && ge.HasType("NOT_FOUND") || errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return nil, errf(http.StatusNotFound, "not_found", "%s doesn't exist, or your GitHub login can't see it", ref)
		}
		if cached && !force {
			a.log.Warn("refresh failed; using cached PR", "pr", ps.key, "err", err)
			return ps, nil
		}
		return nil, errf(http.StatusBadGateway, "github", "Couldn't load %s from GitHub: %v", ref, err)
	}
	ps.mu.Lock()
	prev := ""
	if ps.meta != nil {
		prev = ps.meta.HeadSHA
	}
	ps.meta, ps.files, ps.defBr, ps.loadedAt = meta, files, defBr, time.Now()
	// prepared is "" (never or failed), "starting" (in progress) or the head SHA.
	needPrep := ps.prepared != "starting" && ps.prepared != meta.HeadSHA
	ps.mu.Unlock()
	if prev != "" && prev != meta.HeadSHA {
		ps.hub.publish("pr.updated", map[string]string{"headSha": meta.HeadSHA, "previousHeadSha": prev})
	}
	if needPrep {
		a.prepare(ps)
	}
	return ps, nil
}

// loaded returns the PR as LGTMe already has it, for actions on what the user
// is looking at: they must not wait on GitHub. Stale data is refreshed in the
// background (a new head is announced with pr.updated). If seenHead is set
// and isn't the current head, the user is looking at old code.
func (a *App) loaded(ctx context.Context, ref github.PRRef, seenHead string) (*prState, error) {
	ps, err := a.byKey(ref.Key())
	if err != nil {
		if ps, err = a.load(ctx, ref, false); err != nil {
			return nil, err
		}
	} else {
		ps.mu.Lock()
		stale := time.Since(ps.loadedAt) >= freshFor
		ps.mu.Unlock()
		if stale {
			a.wg.Add(1)
			go func() {
				defer a.wg.Done()
				rctx, cancel := context.WithTimeout(a.ctx, time.Minute)
				defer cancel()
				_, _ = a.load(rctx, ref, false)
			}()
		}
	}
	ps.mu.Lock()
	head := ps.meta.HeadSHA
	ps.mu.Unlock()
	if seenHead != "" && seenHead != head {
		return nil, errf(http.StatusConflict, "head_moved", "This PR has new commits since you loaded it. Reload to see them.")
	}
	return ps, nil
}

func (a *App) defaultBranch(ctx context.Context, ref github.PRRef) (string, error) {
	var out struct {
		Repository struct {
			DefaultBranchRef struct {
				Name string `json:"name"`
			} `json:"defaultBranchRef"`
		} `json:"repository"`
	}
	err := a.cfg.GitHub.GraphQL(ctx, `query($o:String!,$r:String!){repository(owner:$o,name:$r){defaultBranchRef{name}}}`,
		map[string]any{"o": ref.Owner, "r": ref.Repo}, &out)
	return out.Repository.DefaultBranchRef.Name, err
}

// prepare (re)builds the PR worktree and the agent's working folder in the background.
func (a *App) prepare(ps *prState) {
	ps.mu.Lock()
	if ps.prepared == "starting" {
		ps.mu.Unlock()
		return
	}
	meta, defBr, home := ps.meta, ps.defBr, ps.home
	ps.wsState, ps.wsMsg, ps.prepared = "preparing", "", "starting"
	select {
	case <-ps.wsReady:
		ps.wsReady = make(chan struct{})
	default:
	}
	ready := ps.wsReady
	ps.mu.Unlock()
	ps.hub.publish("workspace.state", ps.workspaceInfo())

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
		defer cancel()
		co, err := a.cfg.Workspace.Prepare(ctx, workspace.PR{Owner: ps.ref.Owner, Repo: ps.ref.Repo, Number: ps.ref.Number, HeadSHA: meta.HeadSHA, BaseRef: meta.BaseRef})
		// The agent's folder is chosen once per PR: changing it would lose
		// the agent's conversation (sessions are tied to their folder).
		if err == nil && home == nil {
			home, err = a.cfg.Workspace.ResolveHome(ctx, ps.ref.Owner, ps.ref.Repo, defBr, a.launchDirFor(ps), prompt.HomeInstructions(ps.ref.Owner, ps.ref.Repo))
		}
		ps.mu.Lock()
		if err != nil {
			ps.wsState, ps.wsMsg, ps.prepared = "error", err.Error(), ""
			a.log.Warn("workspace", "pr", ps.key, "err", err)
		} else {
			ps.wsState, ps.checkout, ps.home, ps.prepared = "ready", co, home, meta.HeadSHA
			ps.wsMsg = home.Reason
			if home.Reason != "" {
				a.log.Info("agent folder: LGTMe's clean folder", "pr", ps.key, "why", home.Reason)
			}
		}
		close(ready)
		ps.mu.Unlock()
		ps.hub.publish("workspace.state", ps.workspaceInfo())
		ps.hub.publish("agent.state", a.agentInfo(ps)) // its resume command needs the folders
	}()
}

type WorkspaceInfo struct {
	State    string `json:"state"`
	Message  string `json:"message,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Home     string `json:"home,omitempty"`
	HomeKind string `json:"homeKind,omitempty"` // clone | clean
}

func (ps *prState) workspaceInfo() WorkspaceInfo {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	w := WorkspaceInfo{State: ps.wsState, Message: ps.wsMsg}
	if ps.checkout != nil {
		w.Worktree = ps.checkout.Dir
	}
	if ps.home != nil {
		w.Home, w.HomeKind = ps.home.Dir, ps.home.Source
	}
	return w
}

type AgentInfo struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// SessionID is the PR's conversation: the open session's, else the one
	// the next question resumes.
	SessionID string `json:"sessionId,omitempty"`
	// ResumeCommand continues the conversation in a terminal (agents that
	// support it): cd into the agent's folder, then the agent's own resume
	// command. It holds local paths: it's shown to the local user only.
	ResumeCommand string `json:"resumeCommand,omitempty"`
	// PermissionMode is the open session's permission mode, as the agent CLI
	// reports it (see agent.ModeReporter).
	PermissionMode string `json:"permissionMode,omitempty"`
	// Model is the model picker's state.
	Model *ModelState `json:"model,omitempty"`
}

func (a *App) agentInfo(ps *prState) AgentInfo {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	h := a.harness()
	info := AgentInfo{Name: h.Name(), State: ps.agentState, Error: ps.agentErr}
	if ps.sess != nil && strings.HasPrefix(ps.sessAgent, h.ID()+"\x00") { // not another agent's, open until the next question
		info.SessionID = ps.sess.ID()
		if mr, ok := ps.sess.(agent.ModeReporter); ok {
			info.PermissionMode = mr.PermissionMode()
		}
	} else if ps.lastSess != nil && ps.home != nil && ps.lastSess.Cwd == ps.home.Dir {
		info.SessionID = ps.lastSess.SessionID // what the next question resumes
	}
	if tr, ok := h.(agent.TerminalResumer); ok && info.SessionID != "" && ps.home != nil && ps.checkout != nil {
		if c := tr.ResumeCommand(info.SessionID, ps.checkout.Dir); c != "" {
			info.ResumeCommand = "cd " + agent.ShellQuote(ps.home.Dir) + " && " + c
		}
	}
	info.Model = a.modelStateLocked(ps)
	return info
}

// loadLastSession reads the PR's stored conversation once, so its id shows
// before the agent is started again.
func (a *App) loadLastSession(ctx context.Context, ps *prState) error {
	ps.mu.Lock()
	done := ps.lastLoaded
	ps.mu.Unlock()
	if done {
		return nil
	}
	stored, err := a.cfg.Store.AgentSession(ctx, ps.key, a.harness().ID())
	if errors.Is(err, store.ErrNotFound) {
		stored, err = nil, nil
	}
	if err != nil {
		return err
	}
	ps.mu.Lock()
	if !ps.lastLoaded { // a session opened meanwhile is newer
		ps.lastSess, ps.lastLoaded = stored, true
	}
	ps.mu.Unlock()
	return nil
}

func (a *App) setAgentState(ps *prState, state, errText string) {
	ps.mu.Lock()
	ps.agentState, ps.agentErr = state, errText
	ps.mu.Unlock()
	ps.hub.publish("agent.state", a.agentInfo(ps))
}

// ---- view

type PRInfo struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Author  string `json:"author"`
	BaseRef string `json:"baseRef"`
	HeadRef string `json:"headRef"`
	HeadSHA string `json:"headSha"`
	IsOwn   bool   `json:"isOwn"`
	Body    string `json:"body"`
	Viewer  string `json:"viewer"`
}

type View struct {
	PR          PRInfo           `json:"pr"`
	Files       []diff.File      `json:"files"`
	Threads     []store.Thread   `json:"threads"`
	Proposals   []store.Proposal `json:"proposals"`
	Drafts      []store.Draft    `json:"drafts"`
	Permissions []Permission     `json:"permissions"`
	Design      *DesignReport    `json:"design"` // the latest design overview, or null
	Agent       AgentInfo        `json:"agent"`
	Workspace   WorkspaceInfo    `json:"workspace"`
	// Seq is the last event this view includes; apply only later events.
	Seq int64 `json:"seq"`
}

// View loads a PR and everything LGTMe knows about it.
func (a *App) View(ctx context.Context, ref github.PRRef) (*View, error) {
	ps, err := a.load(ctx, ref, false)
	if err != nil {
		return nil, err
	}
	a.useHarness()
	if err := a.ensurePRModel(ctx, ps); err != nil {
		return nil, err
	}
	if err := a.loadLastSession(ctx, ps); err != nil {
		return nil, err
	}
	// Take seq and the streaming message (whose text is saved only
	// periodically) together; everything else is re-read from the store, and
	// events after seq are idempotent upserts or deltas to that message.
	// Lock order: hub before ps.mu (nothing publishes while holding ps.mu).
	var live *store.Message
	seq := ps.hub.read(func() {
		ps.mu.Lock()
		cur := ps.current
		ps.mu.Unlock()
		if cur != nil {
			c := snapshot(cur.msg)
			live = &c
		}
	})
	threads, err := a.cfg.Store.Threads(ctx, ps.key)
	if err != nil {
		return nil, err
	}
	props, err := a.cfg.Store.Proposals(ctx, ps.key)
	if err != nil {
		return nil, err
	}
	drafts, err := a.drafts(ctx, ps)
	if err != nil {
		return nil, err
	}
	design, err := a.design(ctx, ps)
	if err != nil {
		return nil, err
	}
	ps.mu.Lock()
	m := ps.meta
	files := ps.files
	list := append([]*Permission(nil), ps.permList...)
	ps.mu.Unlock()
	a.touchRecent(ctx, ps.key, m)
	perms := make([]Permission, len(list))
	a.permMu.Lock()
	for i, p := range list {
		perms[i] = *p
	}
	a.permMu.Unlock()
	if threads == nil {
		threads = []store.Thread{}
	}
	if live != nil {
		for i := range threads {
			for k := range threads[i].Messages {
				if threads[i].Messages[k].ID == live.ID {
					threads[i].Messages[k] = *live
				}
			}
		}
	}
	return &View{
		PR: PRInfo{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number, Title: m.Title, URL: m.URL, Author: m.Author,
			BaseRef: m.BaseRef, HeadRef: m.HeadRef, HeadSHA: m.HeadSHA, IsOwn: m.Author == a.viewer, Body: m.Body, Viewer: a.viewer},
		Files: files, Threads: threads, Proposals: props, Drafts: drafts, Permissions: perms, Design: design,
		Agent: a.agentInfo(ps), Workspace: ps.workspaceInfo(), Seq: seq,
	}, nil
}

func (a *App) drafts(ctx context.Context, ps *prState) ([]store.Draft, error) {
	ds, err := a.cfg.Store.Drafts(ctx, ps.key)
	if err != nil {
		return nil, err
	}
	ps.mu.Lock()
	head := ""
	if ps.meta != nil {
		head = ps.meta.HeadSHA
	}
	ps.mu.Unlock()
	for i := range ds {
		ds[i].Outdated = head != "" && ds[i].CommitSHA != head
	}
	return ds, nil
}

// Subscribe streams a PR's events. Clients subscribe before fetching the
// View, so this works for a PR that hasn't been loaded yet.
func (a *App) Subscribe(ref github.PRRef) (<-chan Event, func(), error) {
	ch, cancel := a.state(ref).hub.subscribe()
	return ch, cancel, nil
}

// ---- helpers shared by the handlers

func (a *App) prForThread(ctx context.Context, threadID int64) (*prState, *store.Thread, error) {
	t, err := a.cfg.Store.Thread(ctx, threadID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, errf(http.StatusNotFound, "not_found", "Thread not found")
	}
	if err != nil {
		return nil, nil, err
	}
	ps, err := a.byKey(t.PRKey)
	if err != nil {
		return nil, nil, errf(http.StatusConflict, "not_loaded", "Reload the PR page")
	}
	return ps, t, nil
}

func toDiffAnchor(a store.Anchor) diff.Anchor {
	return diff.Anchor{Path: a.Path, FileLevel: a.FileLevel, StartSide: diff.Side(a.StartSide), StartLine: a.StartLine, Side: diff.Side(a.Side), Line: a.Line}
}

func toStoreAnchor(a diff.Anchor) store.Anchor {
	return store.Anchor{Path: a.Path, FileLevel: a.FileLevel, StartSide: string(a.StartSide), StartLine: a.StartLine, Side: string(a.Side), Line: a.Line}
}
