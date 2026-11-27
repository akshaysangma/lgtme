package submit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/akshaysangma/lgtme/internal/github"
)

// fakeGitHub is a small stateful model of GitHub's pending-review GraphQL
// API, with the behaviour measured in docs/spikes/github-review.md: one
// pending review per PR, `thread: null` without an error for anchors it
// can't place, UNPROCESSABLE verdicts on your own PR.
type fakeGitHub struct {
	t   *testing.T
	srv *httptest.Server

	mu              sync.Mutex
	prID, head      string
	viewerDidAuthor bool
	threadCommit    string                       // commit reported on new threads; "" = head
	canAnchor       func(in map[string]any) bool // false → thread: null
	// fail returns an HTTP status to answer the n-th call (1-based) of op
	// with, without acting on it; 0 handles the call normally. A negative
	// status acts on the call first and then fails (a lost response).
	fail func(op string, n int) int

	reviews   []*fakeReview
	threads   []*fakeThread
	opCount   map[string]int
	mutations []string // op + input JSON, in order
	pageSize  int
}

type fakeReview struct {
	id, url, state, body, event string
	viewer                      bool
}

type fakeThread struct {
	id, reviewID, body, commit string
	in                         map[string]any
}

func newFake(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{
		t: t, prID: "PR_kw1", head: "aaa111",
		canAnchor: func(in map[string]any) bool { return in["path"] != "bad.go" && in["line"] != float64(999) },
		fail:      func(string, int) int { return 0 },
		opCount:   map[string]int{},
		pageSize:  2, // small, to exercise reviewThreads paging
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) client() *github.Client { return github.NewWithBaseURL("tok", f.srv.URL) }

var mutationField = regexp.MustCompile(`^\s*mutation\b[^{]*\{\s*(\w+)`)

// operation names the request by its mutation (root field), or the query by
// what it reads.
func operation(query string) (op string, mutation bool) {
	if m := mutationField.FindStringSubmatch(query); m != nil {
		return m[1], true
	}
	switch {
	case strings.Contains(query, "reviewThreads("):
		return "reviewThreads", false
	case strings.Contains(query, "reviews(states: [PENDING]"):
		return "pullRequest", false
	}
	return "unknown", false
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/graphql" || r.Method != http.MethodPost {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
		return
	}
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Errorf("decoding request: %v", err)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	op, isMutation := operation(req.Query)
	f.opCount[op]++
	in, _ := req.Variables["in"].(map[string]any)
	if isMutation {
		b, _ := json.Marshal(in)
		f.mutations = append(f.mutations, op+" "+string(b))
	}
	status := f.fail(op, f.opCount[op])
	if status > 0 {
		w.WriteHeader(status)
		return
	}
	var resp any
	switch op {
	case "pullRequest":
		resp = f.queryPR()
	case "reviewThreads":
		resp = f.queryThreads(req.Variables)
	case "addPullRequestReview":
		resp = f.addReview(in)
	case "addPullRequestReviewThread":
		resp = f.addThread(in)
	case "submitPullRequestReview":
		resp = f.submit(in)
	default:
		f.t.Errorf("unexpected operation in %q", req.Query)
		resp = gqlError("bad", "unknown operation")
	}
	if status < 0 {
		w.WriteHeader(-status)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func data(v any) map[string]any { return map[string]any{"data": v} }

func gqlError(field, typ string, msg ...string) map[string]any {
	m := typ
	if len(msg) > 0 {
		m = msg[0]
	}
	return map[string]any{
		"data":   map[string]any{field: nil},
		"errors": []any{map[string]any{"type": typ, "path": []any{field}, "message": m}},
	}
}

func (f *fakeGitHub) pending() *fakeReview {
	for _, r := range f.reviews {
		if r.state == "PENDING" && r.viewer {
			return r
		}
	}
	return nil
}

func (f *fakeGitHub) review(id string) *fakeReview {
	for _, r := range f.reviews {
		if r.id == id {
			return r
		}
	}
	return nil
}

func (f *fakeGitHub) queryPR() any {
	nodes := []any{}
	if p := f.pending(); p != nil {
		nodes = append(nodes, map[string]any{"id": p.id, "url": p.url, "viewerDidAuthor": true})
	}
	return data(map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"id": f.prID, "headRefOid": f.head, "viewerDidAuthor": f.viewerDidAuthor,
		"reviews": map[string]any{"nodes": nodes},
	}}})
}

func (f *fakeGitHub) queryThreads(vars map[string]any) any {
	start := 0
	if c, ok := vars["after"].(string); ok {
		start, _ = strconv.Atoi(c)
	}
	end := min(start+f.pageSize, len(f.threads))
	nodes := []any{}
	for _, th := range f.threads[start:end] {
		nodes = append(nodes, map[string]any{"id": th.id, "comments": map[string]any{"nodes": []any{map[string]any{
			"body": th.body, "commit": map[string]any{"oid": th.commit}, "pullRequestReview": map[string]any{"id": th.reviewID},
		}}}})
	}
	return data(map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"reviewThreads": map[string]any{
		"pageInfo": map[string]any{"hasNextPage": end < len(f.threads), "endCursor": strconv.Itoa(end)},
		"nodes":    nodes,
	}}}})
}

func (f *fakeGitHub) newReview(state string) *fakeReview {
	n := len(f.reviews) + 1
	r := &fakeReview{
		id:     fmt.Sprintf("PRR_%d", n),
		url:    fmt.Sprintf("https://github.com/o/r/pull/1#pullrequestreview-%d", 1000+n),
		state:  state,
		viewer: true,
	}
	f.reviews = append(f.reviews, r)
	return r
}

func (f *fakeGitHub) newThread(reviewID, body, commit string, in map[string]any) *fakeThread {
	th := &fakeThread{id: fmt.Sprintf("PRRT_%d", len(f.threads)+1), reviewID: reviewID, body: body, commit: commit, in: in}
	f.threads = append(f.threads, th)
	return th
}

func (f *fakeGitHub) addReview(in map[string]any) any {
	if in["pullRequestId"] != f.prID || in["commitOID"] != f.head {
		f.t.Errorf("addPullRequestReview input %v", in)
	}
	if f.pending() != nil {
		return gqlError("addPullRequestReview", "UNPROCESSABLE", "User can only have one pending review per pull request")
	}
	r := f.newReview("PENDING")
	return data(map[string]any{"addPullRequestReview": map[string]any{"pullRequestReview": map[string]any{
		"id": r.id, "url": r.url, "state": r.state,
	}}})
}

func (f *fakeGitHub) addThread(in map[string]any) any {
	id, _ := in["pullRequestReviewId"].(string)
	if id == "" {
		f.t.Errorf("addPullRequestReviewThread without pullRequestReviewId: %v", in)
	}
	r := f.review(id)
	if r == nil || r.state != "PENDING" {
		return gqlError("addPullRequestReviewThread", "NOT_FOUND", "Could not resolve to a node with the global id of '"+id+"'.")
	}
	if !f.canAnchor(in) {
		return data(map[string]any{"addPullRequestReviewThread": map[string]any{"thread": nil}})
	}
	commit := f.threadCommit
	if commit == "" {
		commit = f.head
	}
	body, _ := in["body"].(string)
	th := f.newThread(id, body, commit, in)
	return data(map[string]any{"addPullRequestReviewThread": map[string]any{"thread": map[string]any{
		"id":       th.id,
		"comments": map[string]any{"nodes": []any{map[string]any{"id": "C_" + th.id, "commit": map[string]any{"oid": commit}}}},
	}}})
}

func (f *fakeGitHub) submit(in map[string]any) any {
	id, _ := in["pullRequestReviewId"].(string)
	r := f.review(id)
	if r == nil {
		return gqlError("submitPullRequestReview", "NOT_FOUND")
	}
	event, _ := in["event"].(string)
	if f.viewerDidAuthor && event != "COMMENT" {
		return gqlError("submitPullRequestReview", "UNPROCESSABLE", "Can not approve your own pull request")
	}
	if r.state != "PENDING" {
		return gqlError("submitPullRequestReview", "UNPROCESSABLE", "Could not comment pull request review.")
	}
	r.event = event
	r.body, _ = in["body"].(string)
	r.state = map[string]string{"COMMENT": "COMMENTED", "APPROVE": "APPROVED", "REQUEST_CHANGES": "CHANGES_REQUESTED"}[event]
	return data(map[string]any{"submitPullRequestReview": map[string]any{"pullRequestReview": map[string]any{
		"id": r.id, "url": r.url, "state": r.state,
	}}})
}

func (f *fakeGitHub) count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opCount[op]
}

func (f *fakeGitHub) mutationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.mutations)
}

// mark returns the position to check retries from (one Submit call).
func (f *fakeGitHub) mark() int { return f.mutationCount() }

// assertNoRetries fails if any mutation since from was sent twice.
func (f *fakeGitHub) assertNoRetries(from int) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	for _, m := range f.mutations[from:] {
		if seen[m] {
			f.t.Errorf("mutation sent twice in one Submit: %s", m)
		}
		seen[m] = true
	}
}

// journal records what Submit reports.
type journal struct {
	started []string
	items   []ItemResult
	failAt  int // ItemDone call (1-based) that fails; 0 = never
}

func (j *journal) ReviewStarted(id string) error {
	j.started = append(j.started, id)
	return nil
}

func (j *journal) ItemDone(r ItemResult) error {
	j.items = append(j.items, r)
	if len(j.items) == j.failAt {
		return fmt.Errorf("disk full")
	}
	return nil
}
