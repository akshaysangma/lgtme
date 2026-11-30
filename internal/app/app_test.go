package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/paths"
	"github.com/akshaysangma/lgtme/internal/store"
	"github.com/akshaysangma/lgtme/internal/workspace"
)

// ---- fixtures

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// remote makes a repo whose PR #1 changes a.go line 2.
func remote(t *testing.T) (dir, head string) {
	dir = filepath.Join(t.TempDir(), "remote")
	os.MkdirAll(dir, 0o755)
	git(t, dir, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc A() int { return 1 }\n"), 0o644)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "base")
	git(t, dir, "checkout", "-qb", "pr")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc A() int { return 2 }\n"), 0o644)
	git(t, dir, "commit", "-qam", "change")
	head = git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "update-ref", "refs/pull/1/head", head)
	git(t, dir, "checkout", "-q", "main")
	return dir, head
}

const patch = "@@ -1,3 +1,3 @@\n package a\n \n-func A() int { return 1 }\n+func A() int { return 2 }"

// threadCommit, when set, is the commit the fake GitHub anchors new review
// threads on, as when the PR head moves while a review is posted.
var threadCommit atomic.Value

func fakeGitHub(t *testing.T, head *atomic.Value, author string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/1/files") {
			json.NewEncoder(w).Encode([]map[string]any{{"filename": "a.go", "status": "modified", "additions": 1, "deletions": 1, "patch": patch}})
			return
		}
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		switch {
		// The review mutations Submit sends (its reads find nothing posted yet).
		case strings.Contains(q, "LgtmeAddReview"):
			io.WriteString(w, `{"data":{"addPullRequestReview":{"pullRequestReview":{"id":"PRR_1","url":"https://github.com/o/r/pull/1#pullrequestreview-1","state":"PENDING"}}}}`)
		case strings.Contains(q, "LgtmeAddThread"):
			commit := head.Load().(string)
			if c, _ := threadCommit.Load().(string); c != "" {
				commit = c
			}
			fmt.Fprintf(w, `{"data":{"addPullRequestReviewThread":{"thread":{"id":"PRRT_1","comments":{"nodes":[{"id":"C_1","commit":{"oid":%q}}]}}}}}`, commit)
		case strings.Contains(q, "LgtmeSubmitReview"):
			io.WriteString(w, `{"data":{"submitPullRequestReview":{"pullRequestReview":{"id":"PRR_1","url":"https://github.com/o/r/pull/1#pullrequestreview-1","state":"COMMENTED"}}}}`)
		case strings.Contains(q, "viewer { login }"):
			io.WriteString(w, `{"data":{"viewer":{"login":"me"}}}`)
		case strings.Contains(q, "defaultBranchRef"):
			io.WriteString(w, `{"data":{"repository":{"defaultBranchRef":{"name":"main"}}}}`)
		case strings.Contains(q, "pullRequest("):
			pr := map[string]any{"id": "PR_1", "number": 1, "title": "Change A", "url": "https://github.com/o/r/pull/1", "state": "OPEN",
				"updatedAt": time.Now().Format(time.RFC3339), "body": "desc", "headRefOid": head.Load().(string), "headRefName": "pr", "baseRefName": "main",
				"author": map[string]any{"login": author}, "repository": map[string]any{"name": "r", "owner": map[string]any{"login": "o"}},
				"latestOpinionatedReviews": map[string]any{"nodes": []any{}}, "reviewRequests": map[string]any{"nodes": []any{}}, "commits": map[string]any{"nodes": []any{}}}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": pr}}})
		default:
			http.Error(w, "unexpected request: "+q, http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ---- fake agent

type fakeHarness struct {
	app    *App
	opens  atomic.Int32
	closes atomic.Int32
	lostOn atomic.Bool                // first Ask of a resumed session reports session lost
	dieOn  atomic.Bool                // next Ask reports the process died
	dieMid atomic.Bool                // next Ask streams some text, then the process dies
	block  bool                       // Ask blocks until cancelled
	script func(on func(agent.Event)) // if set, Ask sends these events instead
	mu     sync.Mutex
	specs  []agent.Spec
	asked  []string
}

func (f *fakeHarness) Name() string { return "Fake Agent" }
func (f *fakeHarness) ID() string   { return "fake" }
func (f *fakeHarness) Open(ctx context.Context, spec agent.Spec) (agent.Session, error) {
	f.opens.Add(1)
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.mu.Unlock()
	id := spec.ResumeID
	if id == "" {
		id = "sess-" + time.Now().Format("150405.000000000")
	}
	return &fakeSession{f: f, id: id, resumed: spec.ResumeID != "", key: spec.Key}, nil
}

type fakeSession struct {
	f       *fakeHarness
	id, key string
	resumed bool
}

func (s *fakeSession) ID() string   { return s.id }
func (s *fakeSession) Close() error { s.f.closes.Add(1); return nil }
func (s *fakeSession) Ask(ctx context.Context, prompt string, on func(agent.Event)) (agent.Result, error) {
	s.f.mu.Lock()
	s.f.asked = append(s.f.asked, prompt)
	s.f.mu.Unlock()
	if s.resumed && s.f.lostOn.CompareAndSwap(true, false) {
		return agent.Result{}, agent.ErrSessionLost
	}
	if s.f.dieOn.CompareAndSwap(true, false) {
		return agent.Result{IsError: true, ErrorKind: "session_dead"}, agent.ErrSessionDead
	}
	if s.f.dieMid.CompareAndSwap(true, false) {
		on(agent.Event{Kind: agent.TextDelta, Text: "Half an ans"})
		return agent.Result{Text: "Half an ans", IsError: true, ErrorKind: "session_dead"}, agent.ErrSessionDead
	}
	if s.f.block {
		<-ctx.Done()
		return agent.Result{IsError: true, ErrorKind: "cancelled"}, nil
	}
	if s.f.script != nil {
		s.f.script(on)
		return agent.Result{}, nil
	}
	on(agent.Event{Kind: agent.TextDelta, Text: "Looking at it. "})
	on(agent.Event{Kind: agent.ToolStart, ToolID: "t1", ToolName: "mcp__lgtme__pr_diff", Summary: "PR diff"})
	h := s.f.app.Bridge()
	d, err := h.PRDiff(ctx, s.key, bridge.PRDiffArgs{Path: "a.go"})
	if err != nil || !strings.Contains(d, "+func A() int { return 2 }") {
		return agent.Result{}, errors.New("pr_diff: " + d)
	}
	on(agent.Event{Kind: agent.ToolEnd, ToolID: "t1"})
	if _, err := h.Propose(ctx, s.key, bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 3, EndLine: 3, QuotedLine: "func A() int { return 2 }", Severity: "minor", Body: "Why 2?", Evidence: "magic number"}); err != nil {
		return agent.Result{}, err
	}
	// A wrong anchor is reported back to the agent with a suggestion.
	if _, err := h.Propose(ctx, s.key, bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 1, EndLine: 1, QuotedLine: "func A() int { return 1 }", Severity: "minor", Body: "x", Evidence: "y"}); err == nil || !strings.Contains(err.Error(), "LEFT line 3") {
		return agent.Result{}, errors.New("expected an anchor error")
	}
	dec, _ := h.Approve(ctx, s.key, bridge.ApproveArgs{ToolName: "WebFetch", Input: map[string]any{"url": "https://example.com"}})
	on(agent.Event{Kind: agent.TextDelta, Text: "Done: " + dec})
	return agent.Result{Text: "", CostUSD: 0.01}, nil
}

// ---- harness

// The test harness denies permission prompts automatically unless manualPerms is set.
var autoAllow, manualPerms atomic.Bool

type env struct {
	app    *App
	h      *fakeHarness
	ref    github.PRRef
	head   string
	ghHead *atomic.Value // the head the fake GitHub reports
}

func newEnv(t *testing.T, author string) *env {
	t.Helper()
	dir, head := remote(t)
	var ghHead atomic.Value
	ghHead.Store(head)
	gh := fakeGitHub(t, &ghHead, author)
	l := paths.Layout{Root: filepath.Join(t.TempDir(), "lgtme")}
	if err := l.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(l.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &fakeHarness{}
	a, err := New(context.Background(), Config{
		Store: st, GitHub: github.NewWithBaseURL("tok", gh.URL),
		Workspace:     &workspace.Workspace{Layout: l, RemoteURL: func(string, string) string { return dir }},
		Harness:       h,
		BridgeCommand: func(s string) []string { return []string{"lgtme", "mcp-bridge", "--session", s} },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	h.app = a
	autoAnswer(a)
	return &env{app: a, h: h, ref: github.PRRef{Owner: "o", Repo: "r", Number: 1}, head: head, ghHead: &ghHead}
}

// autoAnswer answers the fake agent's permission prompts (its WebFetch needs
// approval) with autoAllow, unless manualPerms is set.
func autoAnswer(a *App) {
	go func() {
		for {
			a.permMu.Lock()
			for id := range a.perms {
				if manualPerms.Load() {
					break
				}
				select {
				case a.perms[id].answer <- autoAllow.Load():
				default:
				}
			}
			a.permMu.Unlock()
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
}

// waitFor polls cond until it's true or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *env) view(t *testing.T) *View {
	t.Helper()
	v, err := e.app.View(context.Background(), e.ref)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// ---- tests

func TestAskStreamsProposesAndAsksPermission(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	v := e.view(t)
	if v.PR.Title != "Change A" || len(v.Files) != 1 || v.PR.IsOwn {
		t.Fatalf("view = %+v", v.PR)
	}
	events, cancel, err := e.app.Subscribe(e.ref)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	var seen []string
	var streamed strings.Builder // the deltas, as the UI appends them
	var seenMu sync.Mutex
	go func() {
		for ev := range events {
			seenMu.Lock()
			seen = append(seen, ev.Type)
			if d, ok := ev.Data.(map[string]any); ok && ev.Type == "message.delta" {
				streamed.WriteString(d["text"].(string))
			}
			seenMu.Unlock()
		}
	}()
	th, err := e.app.CreateThread(ctx, e.ref, &store.Anchor{Path: "a.go", Side: "RIGHT", Line: 3}, "Is this right?", "")
	if err != nil {
		t.Fatal(err)
	}
	var agentMsg store.Message
	waitFor(t, "agent answer", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		if got != nil && len(got.Messages) == 2 && got.Messages[1].Status != "queued" && got.Messages[1].Status != "streaming" {
			agentMsg = got.Messages[1]
			return true
		}
		return false
	})
	if agentMsg.Status != "done" || !strings.Contains(agentMsg.Text, "Looking at it.") || !strings.Contains(agentMsg.Text, `"deny"`) {
		t.Fatalf("agent message = %+v", agentMsg)
	}
	// Text before and after the tool call are separate paragraphs (#65).
	if !strings.HasPrefix(agentMsg.Text, "Looking at it. \n\nDone: ") {
		t.Fatalf("segments run together: %q", agentMsg.Text)
	}
	waitFor(t, "the deltas to add up to the saved text", func() bool {
		seenMu.Lock()
		defer seenMu.Unlock()
		return streamed.String() == agentMsg.Text
	})
	if len(agentMsg.Tools) != 1 || agentMsg.Tools[0].Status != "done" || agentMsg.Tools[0].Name != "pr_diff" {
		t.Fatalf("tools = %+v", agentMsg.Tools)
	}
	// The first prompt carried the PR context and the selected code.
	e.h.mu.Lock()
	first := e.h.asked[0]
	spec := e.h.specs[0]
	e.h.mu.Unlock()
	if !strings.Contains(first, "PR context") || !strings.Contains(first, "func A() int { return 2 }") || !strings.Contains(first, "Is this right?") {
		t.Fatalf("first prompt:\n%s", first)
	}
	if spec.Cwd == spec.Worktree || !strings.Contains(spec.Worktree, filepath.Join("wt", "o", "r", "1")) {
		t.Fatalf("the PR worktree must not be the agent's working folder: %+v", spec)
	}

	v = e.view(t)
	if len(v.Proposals) != 1 || v.Proposals[0].State != "proposed" || v.Proposals[0].Anchor.Line != 3 {
		t.Fatalf("proposals = %+v", v.Proposals)
	}
	if m := v.Proposals[0].MessageID; m == nil || *m != agentMsg.ID {
		t.Fatalf("proposal messageId = %v, want %d", m, agentMsg.ID)
	}
	if v.Seq == 0 {
		t.Fatal("view has no seq")
	}
	if len(v.Permissions) != 1 || v.Permissions[0].State != "denied" {
		t.Fatalf("permissions = %+v", v.Permissions)
	}
	seenMu.Lock()
	got := strings.Join(seen, " ")
	seenMu.Unlock()
	for _, want := range []string{"message.delta", "proposal.upserted", "permission.upserted", "agent.state"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %s event in %s", want, got)
		}
	}

	// Accept with edits → draft; undo → back to proposed and no draft.
	edited := "Why is this 2 now?"
	d, err := e.app.AcceptProposal(ctx, v.Proposals[0].ID, &edited, nil)
	if err != nil || d.Body != edited || d.Unedited {
		t.Fatalf("accept = %+v, %v", d, err)
	}
	if _, err := e.app.AcceptProposal(ctx, v.Proposals[0].ID, nil, nil); err == nil {
		t.Fatal("accepting twice should fail")
	}
	if p, err := e.app.UndoProposal(ctx, v.Proposals[0].ID); err != nil || p.State != "proposed" {
		t.Fatalf("undo = %+v, %v", p, err)
	}
	if v = e.view(t); len(v.Drafts) != 0 {
		t.Fatalf("drafts after undo = %+v", v.Drafts)
	}

	// A second question reuses the session and doesn't resend the PR context.
	if _, err := e.app.Ask(ctx, th.ID, "And now?"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second answer", func() bool {
		e.h.mu.Lock()
		defer e.h.mu.Unlock()
		return len(e.h.asked) == 2
	})
	e.h.mu.Lock()
	second := e.h.asked[1]
	e.h.mu.Unlock()
	if strings.Contains(second, "PR context") || e.h.opens.Load() != 1 {
		t.Fatalf("second prompt resent context or reopened (opens=%d):\n%s", e.h.opens.Load(), second)
	}
}

// "Ask fresh" answers in a new session opened like the PR's (same folders,
// instructions, model and bridge) but not resumed, closed after the answer;
// the PR's session and its stored id are untouched, and the thread takes no
// follow-ups.
func TestAskFresh(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	sel := &store.Anchor{Path: "a.go", Side: "RIGHT", Line: 3}
	answered := func(id int64) bool {
		got, _ := e.app.cfg.Store.Thread(ctx, id)
		return got != nil && len(got.Messages) == 2 && got.Messages[1].Status == "done"
	}
	main, err := e.app.CreateThread(ctx, e.ref, sel, "Is this right?", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "main answer", func() bool { return answered(main.ID) })
	stored, err := e.app.cfg.Store.AgentSession(ctx, e.ref.Key(), "fake")
	if err != nil {
		t.Fatal(err)
	}
	// Dismiss the main thread's finding, so the fresh session's identical one isn't a duplicate.
	if _, err := e.app.DismissProposal(ctx, e.view(t).Proposals[0].ID); err != nil {
		t.Fatal(err)
	}

	fresh, err := e.app.AskFresh(ctx, e.ref, sel, "Is this right?", "")
	if err != nil || !fresh.Fresh || fresh.ID == main.ID {
		t.Fatalf("fresh thread = %+v, %v", fresh, err)
	}
	waitFor(t, "fresh answer", func() bool { return answered(fresh.ID) })
	e.h.mu.Lock()
	specs, asked := append([]agent.Spec(nil), e.h.specs...), append([]string(nil), e.h.asked...)
	e.h.mu.Unlock()
	if len(specs) != 2 || specs[1].ResumeID != "" {
		t.Fatalf("the fresh question must open a new session: %+v", specs)
	}
	m, f := specs[0], specs[1]
	if f.Cwd != m.Cwd || f.Worktree != m.Worktree || f.Instructions != m.Instructions || f.Model != m.Model || strings.Join(f.Bridge, " ") != strings.Join(m.Bridge, " ") || f.Approve == nil {
		t.Fatalf("fresh spec %+v differs from the PR's %+v", f, m)
	}
	if p := asked[1]; !strings.Contains(p, "PR context") || !strings.Contains(p, "func A() int { return 2 }") || !strings.Contains(p, "Is this right?") {
		t.Fatalf("fresh prompt:\n%s", p)
	}
	if n := e.h.closes.Load(); n != 1 {
		t.Fatalf("%d sessions closed, want the fresh one only", n)
	}
	if got, _ := e.app.cfg.Store.AgentSession(ctx, e.ref.Key(), "fake"); got.SessionID != stored.SessionID {
		t.Fatalf("the PR's stored session changed: %q → %q", stored.SessionID, got.SessionID)
	}
	var inFresh bool
	for _, p := range e.view(t).Proposals {
		inFresh = inFresh || p.ThreadID == fresh.ID && p.State == "proposed"
	}
	if !inFresh {
		t.Fatal("the fresh answer's finding isn't in its thread")
	}
	if _, err := e.app.Ask(ctx, fresh.ID, "And now?"); err == nil {
		t.Fatal("a fresh thread should refuse follow-ups")
	}

	// The PR's session goes on: no reopen, no PR context again.
	if _, err := e.app.Ask(ctx, main.ID, "And now?"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "follow-up", func() bool {
		e.h.mu.Lock()
		defer e.h.mu.Unlock()
		return len(e.h.asked) == 3
	})
	e.h.mu.Lock()
	third := e.h.asked[2]
	e.h.mu.Unlock()
	if strings.Contains(third, "PR context") || e.h.opens.Load() != 2 {
		t.Fatalf("the PR's session was disturbed (opens=%d):\n%s", e.h.opens.Load(), third)
	}
}

// A side remark is a finding like any other, marked as such: the agent
// proposes what it mentions, and the user adds it in one click (#61).
func TestProposeSideRemark(t *testing.T) {
	e := newEnv(t, "someone")
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })
	if _, err := e.app.Bridge().Propose(context.Background(), e.ref.Key(), bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 3, EndLine: 3,
		QuotedLine: "func A() int { return 2 }", Severity: "nit", Body: "Unrelated, but…", Evidence: "e", SideRemark: true}); err != nil {
		t.Fatal(err)
	}
	props := e.view(t).Proposals
	if len(props) != 1 || !props[0].SideRemark || props[0].State != "proposed" {
		t.Fatalf("proposals = %+v", props)
	}
	// One click makes it a draft, with the agent's severity: no other agent turn.
	d, err := e.app.AcceptProposal(context.Background(), props[0].ID, nil, nil)
	if err != nil || d.Severity != "nit" || d.Body != "Unrelated, but…" {
		t.Fatalf("draft = %+v, %v", d, err)
	}
}

func TestStopInterruptsAndDropsQueued(t *testing.T) {
	e := newEnv(t, "someone")
	e.h.block = true
	ctx := context.Background()
	e.view(t)
	th, err := e.app.CreateThread(ctx, e.ref, nil, "first", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.Ask(ctx, th.ID, "second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first question running", func() bool {
		e.h.mu.Lock()
		defer e.h.mu.Unlock()
		return len(e.h.asked) == 1
	})
	if err := e.app.Stop(ctx, th.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both stopped", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		n := 0
		for _, m := range got.Messages {
			if m.Role == "agent" && m.Status == "stopped" {
				n++
			}
		}
		return n == 2
	})
	time.Sleep(100 * time.Millisecond)
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if len(e.h.asked) != 1 {
		t.Fatalf("the queued question still ran: %d asks", len(e.h.asked))
	}
}

func TestLostSessionIsReplaced(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	// Pretend an earlier run left a session behind.
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })
	home := ps.workspaceInfo().Home
	e.app.cfg.Store.PutAgentSession(ctx, store.AgentSession{PRKey: e.ref.Key(), Harness: "fake", SessionID: "old", Cwd: home, HeadSHA: e.head})
	e.h.lostOn.Store(true)

	th, err := e.app.CreateThread(ctx, e.ref, nil, "hello", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answer", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && got.Messages[1].Status == "done"
	})
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if e.h.opens.Load() != 2 || e.h.specs[0].ResumeID != "old" || e.h.specs[1].ResumeID != "" {
		t.Fatalf("specs = %+v", e.h.specs)
	}
	if !strings.Contains(e.h.asked[len(e.h.asked)-1], "PR context") {
		t.Fatal("the new session must get the PR context")
	}
}

// The UI subscribes before it fetches the view; a subscriber alone must not
// make the PR count as loaded.
func TestSubscribeBeforeView(t *testing.T) {
	e := newEnv(t, "someone")
	ch, cancel, err := e.app.Subscribe(e.ref)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if _, err := e.app.byKey(e.ref.Key()); err == nil {
		t.Fatal("a subscribed but unloaded PR must not be usable")
	}
	e.view(t)
	select {
	case ev := <-ch:
		if ev.Type != "workspace.state" {
			t.Fatalf("first event %s", ev.Type)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the early subscriber got no events")
	}
}

// Actions on what the user sees don't wait on GitHub, and are refused if the
// user is looking at an older head; a refresh that sees a new head says so.
func TestHeadMoved(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	ch, cancel, _ := e.app.Subscribe(e.ref)
	defer cancel()
	e.ghHead.Store(strings.Repeat("b", 40))
	ps, _ := e.app.byKey(e.ref.Key())
	ps.mu.Lock()
	ps.loadedAt = time.Time{} // stale
	ps.mu.Unlock()
	// Uses the cached PR (old head) and refreshes in the background.
	if _, err := e.app.CreateThread(ctx, e.ref, nil, "q", e.head); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for got := false; !got; {
		select {
		case ev := <-ch:
			got = ev.Type == "pr.updated"
		case <-deadline:
			t.Fatal("no pr.updated event")
		}
	}
	_, err := e.app.CreateDraft(ctx, e.ref, store.Anchor{Path: "a.go", Side: "RIGHT", Line: 3}, "x", "", e.head)
	var ae *Error
	if !errors.As(err, &ae) || ae.Code != "head_moved" {
		t.Fatalf("err = %v", err)
	}
}

// A crashed agent process is reopened with the same session and the question retried.
func TestDeadSessionIsResumed(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	e.h.dieOn.Store(true)
	th, err := e.app.CreateThread(ctx, e.ref, nil, "hello", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answer", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && got.Messages[1].Status == "done"
	})
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if e.h.opens.Load() != 2 || e.h.specs[1].ResumeID == "" {
		t.Fatalf("want a resume of the first session, got specs %+v", e.h.specs)
	}
}

// A process that dies mid-answer ends it as an error, keeping what streamed;
// the question isn't asked again.
func TestDeadSessionMidAnswer(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	e.h.dieMid.Store(true)
	th, err := e.app.CreateThread(ctx, e.ref, nil, "hello", "")
	if err != nil {
		t.Fatal(err)
	}
	var got *store.Thread
	waitFor(t, "answer", func() bool {
		got, _ = e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 2 && got.Messages[1].Status != "queued" && got.Messages[1].Status != "streaming"
	})
	if m := got.Messages[1]; m.Status != "error" || m.Text != "Half an ans" {
		t.Errorf("message %q %q", m.Status, m.Text)
	}
	e.h.mu.Lock()
	defer e.h.mu.Unlock()
	if len(e.h.asked) != 1 {
		t.Errorf("asked %d times", len(e.h.asked))
	}
}

// Whatever Claude Code asks about becomes a card, including what LGTMe used
// to decide alone (a read in the PR worktree, a write outside its folders);
// the agent gets the user's answer.
func TestApproveAsksTheUser(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	h := e.app.Bridge()
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })
	wt := ps.workspaceInfo().Worktree
	manualPerms.Store(true)
	defer manualPerms.Store(false)
	for _, c := range []struct {
		tool     string
		input    map[string]any
		decision string
		summary  string
	}{
		{"Read", map[string]any{"file_path": filepath.Join(wt, "a.go")}, "deny", "Read " + filepath.Base(wt) + "/a.go"},
		{"Write", map[string]any{"file_path": "/etc/hosts", "content": "x"}, "allow", "Write /etc/hosts"},
		{"Bash", map[string]any{"command": "go test ./..."}, "allow", "Run: go test ./..."},
	} {
		done := make(chan string, 1)
		go func() {
			dec, _ := h.Approve(ctx, e.ref.Key(), bridge.ApproveArgs{ToolName: c.tool, Input: c.input})
			done <- dec
		}()
		var p *Permission
		waitFor(t, "card for "+c.tool, func() bool {
			e.app.permMu.Lock()
			defer e.app.permMu.Unlock()
			for _, q := range e.app.perms {
				p = q
			}
			return p != nil
		})
		if p.Summary != c.summary || p.State != "pending" {
			t.Fatalf("%s: card = %+v", c.tool, p)
		}
		got, err := e.app.AnswerPermission(p.ID, c.decision)
		if err != nil || got.State != map[string]string{"allow": "allowed", "deny": "denied"}[c.decision] {
			t.Fatalf("%s: answer = %+v, %v", c.tool, got, err)
		}
		if dec := <-done; !strings.Contains(dec, `"behavior":"`+c.decision+`"`) {
			t.Fatalf("%s: the agent got %s, want %s", c.tool, dec, c.decision)
		}
	}
}

// A line number that's a little off is corrected from the quoted text; the
// proposal records the anchor the agent gave.
func TestProposeReanchorsByQuotedLine(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	h := e.app.Bridge()
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })
	text, err := h.Propose(ctx, e.ref.Key(), bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 1, EndLine: 1,
		QuotedLine: "func A() int { return 2 }", Severity: "minor", Body: "Why 2?", Evidence: "magic number"})
	if err != nil || !strings.Contains(text, "line 3, where the quoted text is, not line 1") {
		t.Fatalf("propose = %q, %v", text, err)
	}
	props := e.view(t).Proposals
	if len(props) != 1 {
		t.Fatalf("proposals = %+v", props)
	}
	p := props[0]
	if p.Anchor.Line != 3 || p.Anchor.StartLine != 0 || p.AgentAnchor == nil || p.AgentAnchor.Line != 1 {
		t.Fatalf("anchor %+v, agent anchor %+v", p.Anchor, p.AgentAnchor)
	}
	// No quoted text nearby: the agent is told which lines it can use.
	_, err = h.Propose(ctx, e.ref.Key(), bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 7, EndLine: 7,
		QuotedLine: "not in the file", Severity: "minor", Body: "b", Evidence: "e"})
	if err == nil || !strings.Contains(err.Error(), "RIGHT lines of a.go in the diff: 1-3") {
		t.Fatalf("err = %v", err)
	}
}

// A suggested change is kept on RIGHT lines (editable when accepted) and
// folded into the comment as text on removed lines.
func TestProposeSuggestion(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	h := e.app.Bridge()
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })
	if _, err := h.Propose(ctx, e.ref.Key(), bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 3, EndLine: 3,
		QuotedLine: "func A() int { return 2 }", Severity: "minor", Body: "Name it.", Evidence: "e",
		Suggestion: "```go\nfunc A() int { return answer }\n```\n"}); err != nil {
		t.Fatal(err)
	}
	text, err := h.Propose(ctx, e.ref.Key(), bridge.ProposeArgs{Path: "a.go", Side: "LEFT", StartLine: 3, EndLine: 3,
		QuotedLine: "func A() int { return 1 }", Severity: "minor", Body: "Old.", Evidence: "e", Suggestion: "x"})
	if err != nil || !strings.Contains(text, "added to the comment as text") {
		t.Fatalf("propose on LEFT = %q, %v", text, err)
	}
	if _, err := h.Propose(ctx, e.ref.Key(), bridge.ProposeArgs{Path: "a.go", Side: "RIGHT", StartLine: 3, EndLine: 3,
		QuotedLine: "func A() int { return 2 }", Severity: "minor", Body: "Big.", Evidence: "e", Suggestion: strings.Repeat("x\n", 60)}); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("a large suggestion should be refused: %v", err)
	}
	props := e.view(t).Proposals
	if len(props) != 2 || props[0].Suggestion != "func A() int { return answer }" {
		t.Fatalf("proposals = %+v", props)
	}
	if props[1].Suggestion != "" || props[1].Body != "Old.\n\nSuggested change:\n\n```\nx\n```" {
		t.Fatalf("LEFT proposal = %+v", props[1])
	}
	// The comment edited but the suggestion not: still unedited AI text.
	body := "My words."
	d, err := e.app.AcceptProposal(ctx, props[0].ID, &body, nil)
	if err != nil || d.Suggestion != props[0].Suggestion || !d.Unedited {
		t.Fatalf("accept = %+v, %v", d, err)
	}
	sug := "func A() int { return theAnswer }\r\n"
	if d, err = e.app.UpdateDraft(ctx, d.ID, nil, nil, &sug); err != nil || d.Suggestion != "func A() int { return theAnswer }" || d.Unedited {
		t.Fatalf("edit suggestion = %+v, %v", d, err)
	}
	// Edits are cleaned and capped like the agent's suggestions.
	long := strings.Repeat("x\n", 60)
	if _, err := e.app.UpdateDraft(ctx, d.ID, nil, nil, &long); err == nil || !strings.Contains(err.Error(), "50 lines") {
		t.Fatalf("a 60-line suggestion edit should be refused: %v", err)
	}
	fenced := "```go\nfunc A() int { return 42 }\n```"
	if d, err = e.app.UpdateDraft(ctx, d.ID, nil, nil, &fenced); err != nil || d.Suggestion != "func A() int { return 42 }" {
		t.Fatalf("fenced edit = %+v, %v", d, err)
	}
	// A draft on removed lines can't take one.
	left, err := e.app.AcceptProposal(ctx, props[1].ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.UpdateDraft(ctx, left.ID, nil, nil, &sug); err == nil {
		t.Fatal("a suggestion on LEFT lines should be refused")
	}
}

func TestIdlePRsAreForgotten(t *testing.T) {
	e := newEnv(t, "someone")
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })
	// A subscriber keeps it; an idle, unwatched PR is dropped.
	_, cancel, _ := e.app.Subscribe(e.ref)
	e.app.evictIdle(time.Now().Add(time.Hour))
	if _, err := e.app.byKey(e.ref.Key()); err != nil {
		t.Fatal("a watched PR was evicted")
	}
	cancel()
	e.app.evictIdle(time.Now().Add(time.Hour))
	if _, err := e.app.byKey(e.ref.Key()); err == nil {
		t.Fatal("an idle PR was kept")
	}
	// Opening it again works.
	e.view(t)
}

func TestOwnPRCanOnlyComment(t *testing.T) {
	e := newEnv(t, "me")
	e.view(t)
	_, err := e.app.Submit(context.Background(), e.ref, "APPROVE", "lgtm", nil, false, "")
	var ae *Error
	if !errors.As(err, &ae) || ae.Code != "own_pr" {
		t.Fatalf("err = %v", err)
	}
}

// Submit posts the chosen drafts and marks them posted; it refuses before
// writing anything when a draft no longer fits the diff or no longer
// exists, when there is nothing to post, or on a push the user hasn't seen.
func TestSubmit(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	add := func(line int, commit string) int64 {
		t.Helper()
		d, err := e.app.cfg.Store.AddDraft(ctx, store.Draft{PRKey: e.ref.Key(), Anchor: store.Anchor{Path: "a.go", Side: "RIGHT", Line: line}, Severity: "minor", Body: "x", Source: "you", CommitSHA: commit})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	var ae *Error
	for name, c := range map[string]struct {
		body   string
		drafts []int64
		seen   string
		code   string
	}{
		"off the diff": {drafts: []int64{add(99, e.head)}, code: "bad_anchor"},
		"gone":         {drafts: []int64{12345}, code: "drafts"},
		"empty":        {code: "empty"},
		"unseen push":  {drafts: []int64{add(3, e.head)}, seen: strings.Repeat("9", 40), code: "head_moved"},
	} {
		if _, err := e.app.Submit(ctx, e.ref, "COMMENT", c.body, c.drafts, false, c.seen); !errors.As(err, &ae) || ae.Code != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	// A draft written before the last push goes into the body even when its
	// line is gone from the new diff.
	inline, outdated := add(3, e.head), add(99, strings.Repeat("0", 40))
	res, err := e.app.Submit(ctx, e.ref, "COMMENT", "", []int64{inline, outdated}, false, e.head)
	if err != nil {
		t.Fatal(err)
	}
	if res.Inline != 1 || res.BodyNotes != 1 {
		t.Errorf("result %+v", res)
	}
	left, _ := e.app.cfg.Store.Drafts(ctx, e.ref.Key())
	for _, d := range left {
		if d.ID == inline || d.ID == outdated {
			t.Errorf("draft %d is still a draft after posting", d.ID)
		}
	}

	// The head moves while posting: the user hears that a pending review was
	// left on GitHub, and how many comments to check.
	threadCommit.Store(strings.Repeat("b", 40))
	t.Cleanup(func() { threadCommit.Store("") })
	_, err = e.app.Submit(ctx, e.ref, "COMMENT", "", []int64{add(3, e.head)}, false, "")
	if !errors.As(err, &ae) || ae.Code != "moved_while_posting" || !strings.Contains(ae.Msg, "left pending on GitHub (https://github.com/o/r/pull/1#pullrequestreview-1), with 1 comment(s)") {
		t.Errorf("head moved while posting: %v", err)
	}
}

func TestFileTextAndImages(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })

	if s, err := e.app.FileText(ctx, e.ref, "a.go", "new"); err != nil || !strings.Contains(s, "return 2") {
		t.Fatalf("new = %q, %v", s, err)
	}
	if s, err := e.app.FileText(ctx, e.ref, "a.go", "old"); err != nil || !strings.Contains(s, "return 1") {
		t.Fatalf("old = %q, %v", s, err)
	}
	for _, p := range []string{"../etc/passwd", "/etc/passwd", ""} {
		if _, err := e.app.FileText(ctx, e.ref, p, "new"); err == nil {
			t.Errorf("path %q was read", p)
		}
	}
	var ae *Error
	if _, err := e.app.FileText(ctx, e.ref, "nope.md", "new"); !errors.As(err, &ae) || ae.Status != 404 {
		t.Errorf("missing file: %v", err)
	}
	if _, _, err := e.app.FileImage(e.ref, "logo.svg"); !errors.As(err, &ae) || ae.Code != "not_image" {
		t.Errorf("svg: %v", err)
	}
	wt := ps.workspaceInfo().Worktree
	os.WriteFile(filepath.Join(wt, "pic.png"), []byte("\x89PNG\r\n\x1a\n"), 0o644)
	if b, typ, err := e.app.FileImage(e.ref, "pic.png"); err != nil || typ != "image/png" || len(b) != 8 {
		t.Errorf("png = %d bytes, %q, %v", len(b), typ, err)
	}
}

func TestHighlight(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	e.view(t)
	ps, _ := e.app.byKey(e.ref.Key())
	waitFor(t, "workspace", func() bool { return ps.workspaceInfo().State == "ready" })

	h, err := e.app.Highlight(ctx, e.ref, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	// Removed line 3 on the old side; the context lines and the added line on the new side.
	if len(h.Old) != 1 || h.Old[3] == nil || h.Skip != "" {
		t.Errorf("old = %v, skip %q", h.Old, h.Skip)
	}
	if h.New[1] == nil || h.New[3] == nil || h.New[2] != nil {
		t.Errorf("new = %v", h.New)
	}
	// "func A() int { return 2 }": func is a keyword, A a function, int a type, 2 a number.
	if got, want := fmt.Sprint(h.New[3]), "[1 4 0 1 6 1 0 3 5 3 0 3 1 6 0 1 4 1]"; got != want {
		t.Errorf("runs of line 3 = %s, want %s", got, want)
	}
	if again, _ := e.app.Highlight(ctx, e.ref, "a.go"); again != h {
		t.Error("the second request wasn't served from the cache")
	}
	var ae *Error
	if _, err := e.app.Highlight(ctx, e.ref, "nope.go"); !errors.As(err, &ae) || ae.Status != 404 {
		t.Errorf("a file outside the diff: %v", err)
	}
	if _, err := e.app.Highlight(ctx, e.ref, "../a.go"); !errors.As(err, &ae) || ae.Code != "bad_path" {
		t.Errorf("a path outside the repository: %v", err)
	}
}

func TestSegmentBreak(t *testing.T) {
	for _, tc := range []struct{ prev, next, want string }{
		{"", "b", ""},
		{"a.", "b", "\n\n"},
		{"a.\n", "b", "\n"},
		{"a.\n\n", "b", ""},
		// Codex and ACP agents already start the text after a tool with "\n\n".
		{"a.", "\n\nb", ""},
		{"a.", "\nb", "\n"},
		{"a.\n", "\nb", ""},
	} {
		if got := segmentBreak(tc.prev, tc.next); got != tc.want {
			t.Errorf("segmentBreak(%q, %q) = %q, want %q", tc.prev, tc.next, got, tc.want)
		}
	}
}

// A harness that separates the text after a tool itself (Codex, ACP) gets no
// second break: the boundary is one blank line.
func TestSegmentBreakWithHarnessSeparator(t *testing.T) {
	e := newEnv(t, "someone")
	e.h.script = func(on func(agent.Event)) {
		on(agent.Event{Kind: agent.TextDelta, Text: "Before."})
		on(agent.Event{Kind: agent.ToolStart, ToolID: "t1", ToolName: "Read", Summary: "a.go"})
		on(agent.Event{Kind: agent.ToolEnd, ToolID: "t1"})
		on(agent.Event{Kind: agent.TextDelta, Text: "\n\nAfter."})
	}
	ctx := context.Background()
	e.view(t)
	th, err := e.app.CreateThread(ctx, e.ref, nil, "Q?", "")
	if err != nil {
		t.Fatal(err)
	}
	var text string
	waitFor(t, "answer", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		if got != nil && len(got.Messages) == 2 && got.Messages[1].Status == "done" {
			text = got.Messages[1].Text
			return true
		}
		return false
	})
	if text != "Before.\n\nAfter." {
		t.Fatalf("text = %q", text)
	}
}

// A fence wrapped around the whole suggestion is removed, unless the lines
// it replaces are fence lines themselves (a code block in a Markdown file).
func TestCleanSuggestion(t *testing.T) {
	md := []string{"```go", "x := 1", "```"}
	for _, tc := range []struct {
		name, in string
		anchored []string
		want     string
	}{
		{"plain", "x := 2\r\n\n", []string{"x := 1"}, "x := 2"},
		{"wrapped", "```go\nx := 2\n```\n", []string{"x := 1"}, "x := 2"},
		{"wrapped, lines unknown", "~~~\nx := 2\n~~~", nil, "x := 2"},
		{"markdown code block", "```go\nx := 2\n```", md, "```go\nx := 2\n```"},
		{"ends with a fence line", "y\n```", []string{"y", "```"}, "y\n```"},
		{"two blocks", "```\na\n```\ntext\n```\nb\n```", []string{"x"}, "```\na\n```\ntext\n```\nb\n```"},
		{"longer outer fence", "````md\n```\ncode\n```\n````", []string{"x"}, "```\ncode\n```"},
		{"inline backticks", "`a` + `b`", []string{"x"}, "`a` + `b`"},
	} {
		got, err := cleanSuggestion(tc.in, tc.anchored)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	if _, err := cleanSuggestion(strings.Repeat("x\n", maxSuggestionLines+1), nil); !errors.Is(err, errSuggestionTooLong) {
		t.Errorf("too long: %v", err)
	}
}
