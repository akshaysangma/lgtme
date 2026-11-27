//go:build spike

// Package ghreview is a throwaway spike that exercises GitHub's GraphQL
// pending-review flow against a sandbox PR and logs every request and
// response. It posts real reviews, so it is behind the `spike` build tag and
// never runs in CI. Findings are written up in docs/spikes/github-review.md.
//
// Run with:
//
//	go test -tags spike -run TestSpike -v ./internal/spikes/ghreview/
//
// Environment:
//
//	SPIKE_REPO        owner/repo (default akshaysangma/lgtme-sandbox)
//	SPIKE_PR          PR number (default 1)
//	SPIKE_OLD_COMMIT  for TestSpike8StaleCommit: a commit that is no longer the head
package ghreview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/github"
)

const (
	defaultRepo = "akshaysangma/lgtme-sandbox"
	// Head of feat/retrying-fetch before the spike pushed its second commit.
	defaultOldCommit = "07a54e9cffb8ff5e60d704a15f148f172efc297f"
)

type spike struct {
	t     *testing.T
	ctx   context.Context
	c     *github.Client
	owner string
	repo  string
	num   int
	run   string // unique per run, used in markers
}

func newSpike(t *testing.T) *spike {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	tok, src, err := github.ResolveToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("token source: %s", src)
	repo := envOr("SPIKE_REPO", defaultRepo)
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		t.Fatalf("SPIKE_REPO %q: want owner/repo", repo)
	}
	num, err := strconv.Atoi(envOr("SPIKE_PR", "1"))
	if err != nil {
		t.Fatal(err)
	}
	return &spike{
		t: t, ctx: ctx, c: github.New(tok),
		owner: owner, repo: name, num: num,
		run: time.Now().UTC().Format("20060102T150405"),
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func (s *spike) isSandbox() bool { return s.owner+"/"+s.repo == defaultRepo }

func (s *spike) marker(id string) string {
	return fmt.Sprintf("<!-- lgtme:draft:%s-%s -->", s.run, id)
}

// gqlResp is the full GraphQL response, including error types and paths that
// github.Client discards.
type gqlResp struct {
	Data   json.RawMessage   `json:"data"`
	Errors []json.RawMessage `json:"errors"`
}

func (r gqlResp) messages() string {
	var msgs []string
	for _, e := range r.Errors {
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(e, &m)
		msgs = append(msgs, m.Message)
	}
	return strings.Join(msgs, "; ")
}

var spaces = regexp.MustCompile(`\s+`)

// raw posts a GraphQL document once (never retried) and logs the exact
// request variables and the full response body.
func (s *spike) raw(label, query string, vars map[string]any) gqlResp {
	s.t.Helper()
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		s.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, "https://api.github.com/graphql", bytes.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "lgtme-spike")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("%s: %v", label, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Logf("\n### %s\nQUERY: %s\nVARIABLES: %s\nRESPONSE (HTTP %d):\n%s",
		label, strings.TrimSpace(spaces.ReplaceAllString(query, " ")), pretty(mustJSON(vars)), resp.StatusCode, pretty(data))
	var out gqlResp
	if err := json.Unmarshal(data, &out); err != nil {
		s.t.Fatalf("%s: decode: %v", label, err)
	}
	return out
}

// mutate runs a mutation that is expected to succeed and decodes its data.
func (s *spike) mutate(label, query string, vars map[string]any, out any) {
	s.t.Helper()
	r := s.raw(label, query, vars)
	if len(r.Errors) > 0 {
		s.t.Fatalf("%s: %s", label, r.messages())
	}
	if out != nil {
		if err := json.Unmarshal(r.Data, out); err != nil {
			s.t.Fatalf("%s: %v", label, err)
		}
	}
}

// viaClient repeats a mutation that is expected to fail through
// github.Client.Mutate, to record exactly what LGTMe's client surfaces.
func (s *spike) viaClient(label, query string, vars map[string]any) {
	s.t.Helper()
	var out json.RawMessage
	err := s.c.Mutate(s.ctx, query, vars, &out)
	s.t.Logf("\n### %s via github.Client.Mutate\nerr = %v\ndata = %s", label, err, string(out))
}

// read runs a query through github.Client.GraphQL and logs the result.
func (s *spike) read(label, query string, vars map[string]any, out any) {
	s.t.Helper()
	var raw json.RawMessage
	if err := s.c.GraphQL(s.ctx, query, vars, &raw); err != nil {
		s.t.Fatalf("%s: %v", label, err)
	}
	s.t.Logf("\n### %s\nQUERY: %s\nVARIABLES: %s\nDATA:\n%s",
		label, strings.TrimSpace(spaces.ReplaceAllString(query, " ")), pretty(mustJSON(vars)), pretty(raw))
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			s.t.Fatalf("%s: %v", label, err)
		}
	}
}

func (s *spike) rest(label, path, accept string) []byte {
	s.t.Helper()
	data, status := s.restStatus(label, path, accept)
	if status != http.StatusOK {
		s.t.Fatalf("%s: HTTP %d", label, status)
	}
	return data
}

func (s *spike) restStatus(label, path, accept string) ([]byte, int) {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, "https://api.github.com"+path, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token())
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "lgtme-spike")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Logf("\n### %s\nGET %s (Accept: %s)\nRESPONSE (HTTP %d, Link: %q):\n%s", label, path, accept, resp.StatusCode, resp.Header.Get("Link"), pretty(data))
	return data, resp.StatusCode
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func pretty(b []byte) string {
	var buf bytes.Buffer
	if json.Indent(&buf, b, "", "  ") != nil {
		return string(b)
	}
	return buf.String()
}

// ---- shared queries ----

const threadFields = `
  id path line startLine originalLine originalStartLine diffSide startDiffSide
  subjectType isOutdated isResolved viewerCanReply viewerCanResolve viewerCanUnresolve
  comments(first: 20) { nodes {
    id body bodyHTML state outdated line originalLine startLine subjectType
    commit { oid } originalCommit { oid }
    pullRequestReview { id state }
    url
  } }`

const reviewFields = `
  id state body bodyHTML url submittedAt viewerDidAuthor
  author { login } commit { oid }
  comments(first: 50) { totalCount nodes { id body bodyHTML path line startLine originalLine outdated subjectType } }`

type prInfo struct {
	Viewer struct {
		Login string `json:"login"`
	} `json:"viewer"`
	Repository struct {
		PullRequest struct {
			ID              string `json:"id"`
			HeadRefOid      string `json:"headRefOid"`
			ViewerDidAuthor bool   `json:"viewerDidAuthor"`
			Reviews         struct {
				TotalCount int `json:"totalCount"`
				Nodes      []struct {
					ID    string `json:"id"`
					State string `json:"state"`
				} `json:"nodes"`
			} `json:"reviews"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

func (s *spike) prInfo(label string) prInfo {
	s.t.Helper()
	q := `query($o: String!, $r: String!, $n: Int!) {
  viewer { login }
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    id number headRefOid viewerDidAuthor author { login }
    viewerLatestReview { id state }
    reviews(states: [PENDING], first: 5) { totalCount nodes {` + reviewFields + `} }
  } }
}`
	var out prInfo
	s.read(label, q, map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, &out)
	return out
}

type review struct {
	ID    string `json:"id"`
	State string `json:"state"`
	URL   string `json:"url"`
}

type thread struct {
	ID         string `json:"id"`
	IsOutdated bool   `json:"isOutdated"`
	IsResolved bool   `json:"isResolved"`
	Comments   struct {
		Nodes []struct {
			ID                string `json:"id"`
			Body              string `json:"body"`
			BodyHTML          string `json:"bodyHTML"`
			PullRequestReview struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"pullRequestReview"`
		} `json:"nodes"`
	} `json:"comments"`
}

const addReviewMutation = `mutation($in: AddPullRequestReviewInput!) {
  addPullRequestReview(input: $in) { pullRequestReview { id state url commit { oid } } }
}`

const addThreadMutation = `mutation($in: AddPullRequestReviewThreadInput!) {
  addPullRequestReviewThread(input: $in) { thread {` + threadFields + `} }
}`

const submitMutation = `mutation($in: SubmitPullRequestReviewInput!) {
  submitPullRequestReview(input: $in) { pullRequestReview { id state url submittedAt body bodyHTML } }
}`

const deleteMutation = `mutation($in: DeletePullRequestReviewInput!) {
  deletePullRequestReview(input: $in) { pullRequestReview { id state } }
}`

// createPending makes a pending review on commit, first deleting any pending
// review the viewer already has (sandbox only).
func (s *spike) createPending(label, prID, commit string) review {
	s.t.Helper()
	s.clearPending()
	var out struct {
		AddPullRequestReview struct {
			PullRequestReview review `json:"pullRequestReview"`
		} `json:"addPullRequestReview"`
	}
	s.mutate(label, addReviewMutation, map[string]any{"in": map[string]any{
		"pullRequestId": prID,
		"commitOID":     commit,
	}}, &out)
	r := out.AddPullRequestReview.PullRequestReview
	if r.State != "PENDING" {
		s.t.Errorf("new review state = %s, want PENDING", r.State)
	}
	return r
}

func (s *spike) clearPending() {
	s.t.Helper()
	info := s.prInfo("existing pending reviews")
	for _, r := range info.Repository.PullRequest.Reviews.Nodes {
		if !s.isSandbox() {
			s.t.Fatalf("viewer already has pending review %s on %s/%s#%d; refusing to delete outside the sandbox", r.ID, s.owner, s.repo, s.num)
		}
		s.mutate("delete leftover pending review", deleteMutation, map[string]any{"in": map[string]any{"pullRequestReviewId": r.ID}}, nil)
	}
}

func (s *spike) addThread(label string, in map[string]any) (thread, gqlResp) {
	s.t.Helper()
	r := s.raw(label, addThreadMutation, map[string]any{"in": in})
	var out struct {
		AddPullRequestReviewThread *struct {
			Thread *thread `json:"thread"`
		} `json:"addPullRequestReviewThread"`
	}
	if len(r.Data) > 0 {
		_ = json.Unmarshal(r.Data, &out)
	}
	if out.AddPullRequestReviewThread == nil || out.AddPullRequestReviewThread.Thread == nil {
		return thread{}, r
	}
	return *out.AddPullRequestReviewThread.Thread, r
}

// ---- 1. PR node ID, head commit, existing pending review ----

func TestSpike1QueryPR(t *testing.T) {
	s := newSpike(t)
	info := s.prInfo("1. PR id, head commitOID, viewer's PENDING reviews")
	pr := info.Repository.PullRequest
	t.Logf("viewer=%s pr=%s head=%s viewerDidAuthor=%v pending=%d",
		info.Viewer.Login, pr.ID, pr.HeadRefOid, pr.ViewerDidAuthor, pr.Reviews.TotalCount)

	// Make sure a pending review exists, then look at it from every angle.
	created := ""
	if pr.Reviews.TotalCount == 0 {
		created = s.createPending("1.1 addPullRequestReview (so there is a pending review to find)", pr.ID, pr.HeadRefOid).ID
		s.addThread("1.2 addPullRequestReviewThread", map[string]any{
			"pullRequestReviewId": created, "path": "internal/fetch/retry.go", "line": 10, "side": "RIGHT",
			"body": "LGTMe spike " + s.run + ": pending, item 1.\n\n" + s.marker("item1"),
		})
	}
	s.prInfo("1.3 PR id, head commitOID, viewer's PENDING reviews (with one present)")
	s.read("1.4 do pending reviews show up in viewerLatestReview / latestReviews / reviews(all)?", `query($o: String!, $r: String!, $n: Int!) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    viewerLatestReview { id state }
    latestReviews(first: 20) { nodes { id state author { login } } }
    latestOpinionatedReviews(first: 20) { nodes { id state author { login } } }
    reviews(last: 5) { totalCount nodes { id state author { login } } }
  } } }`, map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, nil)
	s.rest("1.5 REST reviews list", fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews?per_page=100", s.owner, s.repo, s.num), "application/vnd.github+json")
	if created != "" {
		s.mutate("1.6 cleanup: deletePullRequestReview", deleteMutation, map[string]any{"in": map[string]any{"pullRequestReviewId": created}}, nil)
	}
}

// ---- 2-5. pending review, threads, markers, submit, reply/resolve ----

// Anchors used in item 2. They are also checked against REST patches in item 9.
type anchor struct {
	id        string
	path      string
	line      int
	side      string
	startLine int
	startSide string
	file      bool
	wantOK    bool
	note      string
}

var anchors = []anchor{
	{id: "a", path: "internal/fetch/retry.go", line: 9, side: "RIGHT", wantOK: true, note: "single line, RIGHT, new file"},
	{id: "b", path: "internal/fetch/retry.go", startLine: 49, startSide: "RIGHT", line: 64, side: "RIGHT", wantOK: true, note: "multi-line RIGHT"},
	{id: "c", path: "internal/fetch/fetch.go", line: 15, side: "LEFT", wantOK: true, note: "LEFT, deleted line"},
	{id: "d", path: "internal/fetch/backoff.go", file: true, wantOK: true, note: "file-level (subjectType FILE)"},
	{id: "e1", path: "internal/fetch/fetch.go", line: 5, side: "RIGHT", wantOK: false, note: "RIGHT, unchanged line outside any hunk"},
	{id: "e2", path: "internal/fetch/fetch.go", line: 31, side: "RIGHT", wantOK: false, note: "RIGHT, line between two hunks"},
	{id: "e3", path: "internal/fetch/retry.go", line: 200, side: "RIGHT", wantOK: false, note: "RIGHT, past end of file"},
	{id: "e4", path: "internal/fetch/fetch.go", startLine: 12, startSide: "RIGHT", line: 34, side: "RIGHT", wantOK: true, note: "range spanning two hunks"},
	{id: "e5", path: "internal/fetch/fetch.go", startLine: 5, startSide: "RIGHT", line: 13, side: "RIGHT", wantOK: false, note: "range starting outside the diff, ending inside"},
	{id: "e6", path: "internal/fetch/fetch.go", line: 5, side: "LEFT", wantOK: false, note: "LEFT, unchanged line outside any hunk"},
	{id: "e7", path: "README.md", line: 1, side: "RIGHT", wantOK: false, note: "file not in the PR"},
	{id: "e8", path: "README.md", file: true, wantOK: false, note: "file-level on a file not in the PR"},
	{id: "f", path: "internal/fetch/retry.go", startLine: 66, startSide: "RIGHT", line: 72, side: "RIGHT", wantOK: true, note: "suggestion block"},
	{id: "g", path: "internal/fetch/fetch.go", line: 13, side: "LEFT", wantOK: true, note: "LEFT, unchanged context line"},
	{id: "h", path: "internal/fetch/fetch.go", startLine: 22, startSide: "LEFT", line: 26, side: "RIGHT", wantOK: true, note: "range from LEFT (deleted) to RIGHT (added)"},
}

func (a anchor) input(reviewID, body string) map[string]any {
	in := map[string]any{"pullRequestReviewId": reviewID, "path": a.path, "body": body}
	if a.file {
		in["subjectType"] = "FILE"
		return in
	}
	in["subjectType"] = "LINE"
	in["line"], in["side"] = a.line, a.side
	if a.startLine != 0 {
		in["startLine"], in["startSide"] = a.startLine, a.startSide
	}
	return in
}

func (s *spike) anchorBody(a anchor) string {
	body := fmt.Sprintf("LGTMe spike %s (%s): %s.", s.run, a.id, a.note)
	if a.id == "f" {
		body += "\n\n```suggestion\n// shouldRetry reports whether a request should be retried:\n// on any transport error or a 5xx response.\nfunc shouldRetry(resp *http.Response, err error) bool {\n\treturn err != nil || resp.StatusCode >= 500\n}\n```"
	}
	return body + "\n\n" + s.marker(a.id)
}

func TestSpike2to5PendingReviewFlow(t *testing.T) {
	s := newSpike(t)
	info := s.prInfo("2.0 PR info")
	pr := info.Repository.PullRequest

	// 2. Empty pending review.
	rev := s.createPending("2.1 addPullRequestReview (no event, no comments)", pr.ID, pr.HeadRefOid)
	t.Logf("pending review: %+v", rev)

	threads := map[string]thread{}
	for _, a := range anchors {
		th, r := s.addThread(fmt.Sprintf("2.%s addPullRequestReviewThread: %s", a.id, a.note), a.input(rev.ID, s.anchorBody(a)))
		ok := th.ID != ""
		t.Logf("RESULT %s (%s): accepted=%v errors=%q", a.id, a.note, ok, r.messages())
		if ok != a.wantOK {
			t.Errorf("anchor %s (%s): accepted=%v, expected %v", a.id, a.note, ok, a.wantOK)
		}
		if !ok {
			s.viaClient(fmt.Sprintf("2.%s", a.id), addThreadMutation, map[string]any{"in": a.input(rev.ID, s.anchorBody(a))})
		}
		if ok {
			threads[a.id] = th
		}
	}

	// A thread given only pullRequestId while a pending review exists: which review does it join?
	th, _ := s.addThread("2.i addPullRequestReviewThread with pullRequestId only (no review id)", map[string]any{
		"pullRequestId": pr.ID, "path": "cmd/sync/main.go", "line": 25, "side": "RIGHT",
		"body": "LGTMe spike " + s.run + " (i): pullRequestId only.\n\n" + s.marker("i"),
	})
	if th.ID != "" {
		got := th.Comments.Nodes[0].PullRequestReview.ID
		t.Logf("RESULT i: thread joined review %s (our pending review is %s, same=%v)", got, rev.ID, got == rev.ID)
	}

	// 3. Markers are kept in the API body and hidden in the rendered HTML.
	var node struct {
		Node struct {
			Comments struct {
				Nodes []struct {
					ID       string `json:"id"`
					Body     string `json:"body"`
					BodyHTML string `json:"bodyHTML"`
				} `json:"nodes"`
			} `json:"comments"`
		} `json:"node"`
	}
	s.read("3.1 re-query pending review comments", `query($id: ID!) { node(id: $id) { ... on PullRequestReview {`+reviewFields+`} } }`, map[string]any{"id": rev.ID}, &node)
	for _, c := range node.Node.Comments.Nodes {
		inBody := strings.Contains(c.Body, "<!-- lgtme:draft:"+s.run)
		inHTML := strings.Contains(c.BodyHTML, "lgtme:draft")
		t.Logf("RESULT marker comment=%s inBody=%v inBodyHTML=%v", c.ID, inBody, inHTML)
		if !inBody || inHTML {
			t.Errorf("comment %s: marker inBody=%v inBodyHTML=%v", c.ID, inBody, inHTML)
		}
	}
	s.read("3.2 pending threads in pullRequest.reviewThreads (viewer)", `query($o: String!, $r: String!, $n: Int!) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) { reviewThreads(last: 20) { totalCount nodes { id path isOutdated comments(first: 1) { nodes { pullRequestReview { id state } } } } } } } }`,
		map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, nil)
	if c := threads["a"].Comments.Nodes; len(c) > 0 {
		s.restStatus("3.3 REST pending comment with rendered HTML", fmt.Sprintf("/repos/%s/%s/pulls/comments/%s", s.owner, s.repo, restID(t, s, c[0].ID)), "application/vnd.github.full+json")
	}
	s.restStatus("3.4 REST comments of the pending review", fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews/%s/comments", s.owner, s.repo, s.num, restReviewID(t, s, rev.ID)), "application/vnd.github.full+json")

	// 4. Own PR: APPROVE and REQUEST_CHANGES are rejected; COMMENT works.
	for _, ev := range []string{"APPROVE", "REQUEST_CHANGES"} {
		in := map[string]any{"in": map[string]any{"pullRequestReviewId": rev.ID, "event": ev, "body": "spike " + ev}}
		r := s.raw("4. submitPullRequestReview "+ev+" on own PR", submitMutation, in)
		t.Logf("RESULT submit %s: errors=%q", ev, r.messages())
		if len(r.Errors) == 0 {
			t.Errorf("submit %s on own PR succeeded", ev)
		} else {
			s.viaClient("4. submit "+ev, submitMutation, in)
		}
	}
	s.read("4.1 pending review after rejected submits", `query($id: ID!) { node(id: $id) { ... on PullRequestReview { id state comments { totalCount } } } }`, map[string]any{"id": rev.ID}, nil)

	reviewBody := "LGTMe spike " + s.run + ": review body.\n\nNotes that couldn't be anchored:\n- `internal/fetch/fetch.go:L5` (outside the diff): example.\n\n<!-- lgtme:review:" + s.run + " -->"
	var sub struct {
		SubmitPullRequestReview struct {
			PullRequestReview struct {
				ID       string `json:"id"`
				State    string `json:"state"`
				URL      string `json:"url"`
				Body     string `json:"body"`
				BodyHTML string `json:"bodyHTML"`
			} `json:"pullRequestReview"`
		} `json:"submitPullRequestReview"`
	}
	s.mutate("4.2 submitPullRequestReview COMMENT with body", submitMutation,
		map[string]any{"in": map[string]any{"pullRequestReviewId": rev.ID, "event": "COMMENT", "body": reviewBody}}, &sub)
	got := sub.SubmitPullRequestReview.PullRequestReview
	t.Logf("RESULT submitted review: state=%s url=%s reviewMarkerInBody=%v inHTML=%v", got.State, got.URL,
		strings.Contains(got.Body, "lgtme:review"), strings.Contains(got.BodyHTML, "lgtme:review"))

	// Submitting again: what does a second submit on the same review return?
	r := s.raw("4.3 submitPullRequestReview again on the submitted review", submitMutation,
		map[string]any{"in": map[string]any{"pullRequestReviewId": rev.ID, "event": "COMMENT"}})
	t.Logf("RESULT second submit: errors=%q", r.messages())

	// 5. Reply, resolve, unresolve on thread (a).
	ta := threads["a"]
	if ta.ID == "" {
		t.Fatal("thread a missing")
	}
	threadQ := `query($id: ID!) { node(id: $id) { ... on PullRequestReviewThread {` + threadFields + `} } }`
	s.read("5.0 thread a after submit", threadQ, map[string]any{"id": ta.ID}, nil)

	var reply struct {
		AddPullRequestReviewThreadReply struct {
			Comment struct {
				ID                string `json:"id"`
				State             string `json:"state"`
				PullRequestReview struct {
					ID    string `json:"id"`
					State string `json:"state"`
					URL   string `json:"url"`
				} `json:"pullRequestReview"`
			} `json:"comment"`
		} `json:"addPullRequestReviewThreadReply"`
	}
	replyMutation := `mutation($in: AddPullRequestReviewThreadReplyInput!) {
  addPullRequestReviewThreadReply(input: $in) { comment { id state body url replyTo { id } pullRequestReview { id state url } } }
}`
	s.mutate("5.1 addPullRequestReviewThreadReply (no pullRequestReviewId)", replyMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewThreadId": ta.ID,
		"body":                      "LGTMe spike " + s.run + ": reply.\n\n" + s.marker("reply"),
	}}, &reply)
	t.Logf("RESULT reply: %+v", reply.AddPullRequestReviewThreadReply.Comment)

	resolve := `mutation($in: ResolveReviewThreadInput!) { resolveReviewThread(input: $in) { thread { id isResolved resolvedBy { login } resolutionReason viewerCanResolve viewerCanUnresolve } } }`
	unresolve := `mutation($in: UnresolveReviewThreadInput!) { unresolveReviewThread(input: $in) { thread { id isResolved resolvedBy { login } viewerCanResolve viewerCanUnresolve } } }`
	s.mutate("5.2 resolveReviewThread", resolve, map[string]any{"in": map[string]any{"threadId": ta.ID}}, nil)
	s.mutate("5.3 unresolveReviewThread", unresolve, map[string]any{"in": map[string]any{"threadId": ta.ID}}, nil)
	if tb := threads["b"]; tb.ID != "" {
		r := s.raw("5.4 resolveReviewThread with resolutionReason ADDRESSED (non-Copilot thread)", resolve,
			map[string]any{"in": map[string]any{"threadId": tb.ID, "resolutionReason": "ADDRESSED"}})
		t.Logf("RESULT resolve with reason: errors=%q", r.messages())
	}
	s.read("5.5 all review threads after reply/resolve", `query($o: String!, $r: String!, $n: Int!) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) { reviewThreads(last: 20) { nodes { id path line isResolved viewerCanReply viewerCanResolve viewerCanUnresolve comments { totalCount } } } } } }`,
		map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, nil)
}

// restReviewID returns the REST numeric id for a review node.
func restReviewID(t *testing.T, s *spike, nodeID string) string {
	var out struct {
		Node struct {
			FullDatabaseID string `json:"fullDatabaseId"`
		} `json:"node"`
	}
	s.read("REST review id lookup", `query($id: ID!) { node(id: $id) { ... on PullRequestReview { fullDatabaseId } } }`, map[string]any{"id": nodeID}, &out)
	if out.Node.FullDatabaseID == "" {
		t.Fatalf("no database id for %s", nodeID)
	}
	return out.Node.FullDatabaseID
}

// restID returns the REST numeric id for a review comment node.
func restID(t *testing.T, s *spike, nodeID string) string {
	var out struct {
		Node struct {
			FullDatabaseID string `json:"fullDatabaseId"`
		} `json:"node"`
	}
	s.read("REST id lookup", `query($id: ID!) { node(id: $id) { ... on PullRequestReviewComment { fullDatabaseId } } }`, map[string]any{"id": nodeID}, &out)
	if out.Node.FullDatabaseID == "" {
		t.Fatalf("no database id for %s", nodeID)
	}
	return out.Node.FullDatabaseID
}

// ---- 6. abort path ----

func TestSpike6Abort(t *testing.T) {
	s := newSpike(t)
	pr := s.prInfo("6.0 PR info").Repository.PullRequest
	rev := s.createPending("6.1 addPullRequestReview", pr.ID, pr.HeadRefOid)
	th, r := s.addThread("6.2 addPullRequestReviewThread", map[string]any{
		"pullRequestReviewId": rev.ID, "path": "internal/fetch/backoff.go", "line": 14, "side": "RIGHT",
		"body": "LGTMe spike " + s.run + ": abort me.\n\n" + s.marker("abort"),
	})
	if th.ID == "" {
		t.Fatalf("thread not created: %s", r.messages())
	}
	commentID := th.Comments.Nodes[0].ID

	// A reply to an already-submitted thread, placed in this pending review.
	var existing struct {
		Repository struct {
			PullRequest struct {
				ReviewThreads struct {
					Nodes []struct {
						ID string `json:"id"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	s.read("6.3 find a submitted thread", `query($o: String!, $r: String!, $n: Int!) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) { reviewThreads(first: 1) { nodes { id } } } } }`,
		map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, &existing)
	replyID := ""
	if n := existing.Repository.PullRequest.ReviewThreads.Nodes; len(n) > 0 && n[0].ID != th.ID {
		var reply struct {
			AddPullRequestReviewThreadReply struct {
				Comment struct {
					ID string `json:"id"`
				} `json:"comment"`
			} `json:"addPullRequestReviewThreadReply"`
		}
		s.mutate("6.4 addPullRequestReviewThreadReply into the pending review", `mutation($in: AddPullRequestReviewThreadReplyInput!) {
  addPullRequestReviewThreadReply(input: $in) { comment { id state pullRequestReview { id state } } }
}`, map[string]any{"in": map[string]any{
			"pullRequestReviewId":       rev.ID,
			"pullRequestReviewThreadId": n[0].ID,
			"body":                      "LGTMe spike " + s.run + ": pending reply, should vanish on abort.\n\n" + s.marker("abort-reply"),
		}}, &reply)
		replyID = reply.AddPullRequestReviewThreadReply.Comment.ID
	}

	s.mutate("6.5 deletePullRequestReview", deleteMutation, map[string]any{"in": map[string]any{"pullRequestReviewId": rev.ID}}, nil)

	ids := []string{rev.ID, th.ID, commentID}
	if replyID != "" {
		ids = append(ids, replyID)
	}
	// Deletion of the review is immediate; its threads and comments go away
	// asynchronously, so poll until every node is gone.
	start := time.Now()
	for i := 0; ; i++ {
		r = s.raw(fmt.Sprintf("6.6 nodes after delete (poll %d, +%s)", i, time.Since(start).Round(time.Millisecond)),
			`query($ids: [ID!]!) { nodes(ids: $ids) { __typename id } }`, map[string]any{"ids": ids})
		var out struct {
			Nodes []json.RawMessage `json:"nodes"`
		}
		_ = json.Unmarshal(r.Data, &out)
		alive := 0
		for _, n := range out.Nodes {
			if string(n) != "null" {
				alive++
			}
		}
		t.Logf("RESULT poll %d at +%s: %d of %d nodes still resolve; errors=%q", i, time.Since(start).Round(time.Millisecond), alive, len(ids), r.messages())
		if alive == 0 || i == 15 {
			break
		}
		time.Sleep(2 * time.Second)
	}
	info := s.prInfo("6.7 PENDING reviews after delete")
	if n := info.Repository.PullRequest.Reviews.TotalCount; n != 0 {
		t.Errorf("pending reviews after delete = %d", n)
	}
	r = s.raw("6.8 deletePullRequestReview again (already deleted)", deleteMutation, map[string]any{"in": map[string]any{"pullRequestReviewId": rev.ID}})
	t.Logf("RESULT second delete: errors=%q", r.messages())
}

// ---- 7. idempotency of addPullRequestReview ----

func TestSpike7SecondPendingReview(t *testing.T) {
	s := newSpike(t)
	pr := s.prInfo("7.0 PR info").Repository.PullRequest
	first := s.createPending("7.1 addPullRequestReview (first)", pr.ID, pr.HeadRefOid)

	in := map[string]any{"in": map[string]any{"pullRequestId": pr.ID, "commitOID": pr.HeadRefOid}}
	r := s.raw("7.2 addPullRequestReview while a pending review exists", addReviewMutation, in)
	t.Logf("RESULT second addPullRequestReview: errors=%q data=%s", r.messages(), string(r.Data))
	if len(r.Errors) > 0 {
		s.viaClient("7.2", addReviewMutation, in)
	}
	in2 := map[string]any{"in": map[string]any{"pullRequestId": pr.ID, "commitOID": pr.HeadRefOid, "body": "with a body",
		"threads": []map[string]any{{"path": "internal/fetch/retry.go", "line": 10, "side": "RIGHT", "body": "inline via threads"}}}}
	r = s.raw("7.3 addPullRequestReview with body+threads while a pending review exists", addReviewMutation, in2)
	t.Logf("RESULT third addPullRequestReview: errors=%q", r.messages())

	info := s.prInfo("7.4 PENDING reviews now")
	for _, n := range info.Repository.PullRequest.Reviews.Nodes {
		if n.ID != first.ID {
			t.Errorf("a second pending review %s exists", n.ID)
		}
		s.mutate("7.5 cleanup: deletePullRequestReview", deleteMutation, map[string]any{"in": map[string]any{"pullRequestReviewId": n.ID}}, nil)
	}

	// With no pending review: does addPullRequestReviewThread(pullRequestId) create one?
	th, r := s.addThread("7.6 addPullRequestReviewThread with pullRequestId only and no pending review", map[string]any{
		"pullRequestId": pr.ID, "path": "internal/fetch/retry.go", "line": 11, "side": "RIGHT",
		"body": "LGTMe spike " + s.run + ": implicit pending review?\n\n" + s.marker("implicit"),
	})
	if th.ID != "" {
		rv := th.Comments.Nodes[0].PullRequestReview
		t.Logf("RESULT implicit: thread created in review %s state=%s", rv.ID, rv.State)
	} else {
		t.Logf("RESULT implicit: no thread; errors=%q", r.messages())
	}
	s.prInfo("7.7 PENDING reviews now")
	s.clearPending()
}

// ---- 7b. inline threads on addPullRequestReview: all-or-nothing? ----

func TestSpike7bInlineThreads(t *testing.T) {
	s := newSpike(t)
	pr := s.prInfo("7b.0 PR info").Repository.PullRequest
	s.clearPending()
	thr := func(id, path string, line int) map[string]any {
		return map[string]any{"path": path, "line": line, "side": "RIGHT",
			"body": fmt.Sprintf("LGTMe spike %s (%s): inline thread.\n\n%s", s.run, id, s.marker(id))}
	}
	q := `mutation($in: AddPullRequestReviewInput!) {
  addPullRequestReview(input: $in) { pullRequestReview { id state commit { oid } comments(first: 10) { totalCount nodes { path line body } } } }
}`
	r := s.raw("7b.1 addPullRequestReview(threads: [valid, outside the diff])", q, map[string]any{"in": map[string]any{
		"pullRequestId": pr.ID, "commitOID": pr.HeadRefOid,
		"threads": []map[string]any{thr("v1", "internal/fetch/retry.go", 10), thr("x1", "internal/fetch/fetch.go", 5)},
	}})
	t.Logf("RESULT inline valid+invalid: errors=%q", r.messages())
	if len(r.Errors) > 0 {
		s.viaClient("7b.1", q, map[string]any{"in": map[string]any{
			"pullRequestId": pr.ID, "commitOID": pr.HeadRefOid,
			"threads": []map[string]any{thr("v1", "internal/fetch/retry.go", 10), thr("x1", "internal/fetch/fetch.go", 5)},
		}})
	}
	info := s.prInfo("7b.2 PENDING reviews after the call")
	t.Logf("RESULT pending reviews after inline valid+invalid: %d", info.Repository.PullRequest.Reviews.TotalCount)
	s.clearPending()
}

// ---- 10. draft PR ----

func TestSpike10DraftPR(t *testing.T) {
	t.Setenv("SPIKE_PR", envOr("SPIKE_DRAFT_PR", "3"))
	s := newSpike(t)
	pr := s.prInfo("10.0 draft PR info").Repository.PullRequest
	rev := s.createPending("10.1 addPullRequestReview on a draft PR", pr.ID, pr.HeadRefOid)
	th, r := s.addThread("10.2 addPullRequestReviewThread on a draft PR", map[string]any{
		"pullRequestReviewId": rev.ID, "path": "README.md", "line": 7, "side": "RIGHT", "subjectType": "LINE",
		"body": "LGTMe spike " + s.run + ": comment on a draft PR.\n\n" + s.marker("draft"),
	})
	t.Logf("RESULT draft PR thread accepted=%v errors=%q", th.ID != "", r.messages())
	var sub struct {
		SubmitPullRequestReview struct {
			PullRequestReview review `json:"pullRequestReview"`
		} `json:"submitPullRequestReview"`
	}
	s.mutate("10.3 submit COMMENT on a draft PR", submitMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewId": rev.ID, "event": "COMMENT", "body": "LGTMe spike " + s.run + ": review on a draft PR.",
	}}, &sub)
	t.Logf("RESULT draft PR review: %+v", sub.SubmitPullRequestReview.PullRequestReview)
}

// ---- 8. stale commitOID ----

func TestSpike8StaleCommit(t *testing.T) {
	s := newSpike(t)
	old := envOr("SPIKE_OLD_COMMIT", defaultOldCommit)
	pr := s.prInfo("8.0 PR info").Repository.PullRequest
	if pr.HeadRefOid == old {
		t.Skipf("head is still %s: push a commit that changes internal/fetch/retry.go first", old)
	}
	t.Logf("old commit %s, head %s", old, pr.HeadRefOid)

	rev := s.createPending("8.1 addPullRequestReview with the OLD commitOID", pr.ID, old)
	cases := []struct{ id, note string }{
		{"s1", "old line 53, changed by the new commit"},
		{"s2", "old line 59, unchanged but shifted to 60"},
		{"s3", "old line 9, unchanged and not shifted"},
		{"s4", "line 78 exists only in the new commit"},
	}
	lines := map[string]int{"s1": 53, "s2": 59, "s3": 9, "s4": 78}
	var ids []string
	for _, c := range cases {
		th, r := s.addThread("8.2 addPullRequestReviewThread "+c.id+": "+c.note, map[string]any{
			"pullRequestReviewId": rev.ID, "path": "internal/fetch/retry.go", "line": lines[c.id], "side": "RIGHT",
			"body": fmt.Sprintf("LGTMe spike %s (%s): %s.\n\n%s", s.run, c.id, c.note, s.marker(c.id)),
		})
		t.Logf("RESULT %s (%s): accepted=%v errors=%q", c.id, c.note, th.ID != "", r.messages())
		if th.ID != "" {
			ids = append(ids, th.ID)
		}
	}
	s.summarize("8.3 threads while pending", ids)
	s.mutate("8.4 submit COMMENT", submitMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewId": rev.ID, "event": "COMMENT", "body": "LGTMe spike " + s.run + ": review made on an old commitOID.",
	}}, nil)
	s.summarize("8.5 threads after submit", ids)

	// Same anchors, but passed inline to addPullRequestReview together with the old commitOID.
	s.clearPending()
	inline := func(id string, line int) map[string]any {
		return map[string]any{"path": "internal/fetch/retry.go", "line": line, "side": "RIGHT",
			"body": fmt.Sprintf("LGTMe spike %s (%s): inline thread on old commit, old line %d.\n\n%s", s.run, id, line, s.marker(id))}
	}
	var created struct {
		AddPullRequestReview struct {
			PullRequestReview struct {
				ID       string `json:"id"`
				Comments struct {
					Nodes []struct {
						ID string `json:"id"`
					} `json:"nodes"`
				} `json:"comments"`
			} `json:"pullRequestReview"`
		} `json:"addPullRequestReview"`
	}
	s.mutate("8.7 addPullRequestReview(commitOID: OLD, threads: [...])", `mutation($in: AddPullRequestReviewInput!) {
  addPullRequestReview(input: $in) { pullRequestReview { id state commit { oid } comments(first: 10) { nodes { id } } } }
}`, map[string]any{"in": map[string]any{"pullRequestId": pr.ID, "commitOID": old,
		"threads": []map[string]any{inline("s5", 53), inline("s6", 59)}}}, &created)
	ids = s.threadIDs(created.AddPullRequestReview.PullRequestReview.ID)
	s.summarize("8.8 inline threads while pending", ids)
	s.mutate("8.9 submit COMMENT", submitMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewId": created.AddPullRequestReview.PullRequestReview.ID, "event": "COMMENT",
		"body": "LGTMe spike " + s.run + ": inline threads on an old commitOID.",
	}}, nil)
	s.summarize("8.10 inline threads after submit", ids)

	// REST: pending review (no event) with commit_id = old and comments by line/side.
	data, status := s.restPost("8.11 REST POST reviews (no event, commit_id OLD)",
		fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", s.owner, s.repo, s.num), map[string]any{
			"commit_id": old,
			"comments": []map[string]any{
				{"path": "internal/fetch/retry.go", "line": 53, "side": "RIGHT", "body": "LGTMe spike " + s.run + " (s7): REST on old commit, old line 53.\n\n" + s.marker("s7")},
				{"path": "internal/fetch/retry.go", "line": 59, "side": "RIGHT", "body": "LGTMe spike " + s.run + " (s8): REST on old commit, old line 59.\n\n" + s.marker("s8")},
			},
		})
	if status == http.StatusOK {
		var rr struct {
			NodeID string `json:"node_id"`
		}
		_ = json.Unmarshal(data, &rr)
		ids = s.threadIDs(rr.NodeID)
		s.summarize("8.12 REST threads while pending", ids)
		s.mutate("8.13 submit COMMENT", submitMutation, map[string]any{"in": map[string]any{
			"pullRequestReviewId": rr.NodeID, "event": "COMMENT", "body": "LGTMe spike " + s.run + ": REST review on an old commit_id.",
		}}, nil)
		s.summarize("8.14 REST threads after submit", ids)
	}

	s.read("8.15 all PR threads after the push (outdated?)", `query($o: String!, $r: String!, $n: Int!) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) { reviewThreads(first: 50) { nodes {
    path line startLine originalLine originalStartLine diffSide isOutdated subjectType
    comments(first: 1) { nodes { bodyText commit { oid } originalCommit { oid } } } } } } } }`,
		map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, nil)
}

// TestSpike8bAfterNextPush is read-only: run it after pushing one more commit
// (one that doesn't touch retry.go) to see how GitHub re-maps the threads
// that TestSpike8StaleCommit pinned to the old commit.
func TestSpike8bAfterNextPush(t *testing.T) {
	s := newSpike(t)
	var out struct {
		Repository struct {
			PullRequest struct {
				HeadRefOid    string `json:"headRefOid"`
				ReviewThreads struct {
					Nodes []struct {
						ID string `json:"id"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	s.read("8b.1 thread ids and head", `query($o: String!, $r: String!, $n: Int!) { repository(owner: $o, name: $r) { pullRequest(number: $n) {
  headRefOid reviewThreads(first: 100) { nodes { id } } } } }`, map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, &out)
	var ids []string
	for _, n := range out.Repository.PullRequest.ReviewThreads.Nodes {
		ids = append(ids, n.ID)
	}
	t.Logf("head %s", out.Repository.PullRequest.HeadRefOid)
	s.summarize("8b.2 every thread", ids)
	s.rest("8b.3 REST review comments (position null = outdated)", fmt.Sprintf("/repos/%s/%s/pulls/%d/comments?per_page=100", s.owner, s.repo, s.num), "application/vnd.github+json")
}

// threadIDs returns the threads of a review's comments.
func (s *spike) threadIDs(reviewID string) []string {
	s.t.Helper()
	var out struct {
		Node struct {
			Comments struct {
				Nodes []struct {
					ID string `json:"id"`
				} `json:"nodes"`
			} `json:"comments"`
		} `json:"node"`
	}
	s.read("comment ids of review "+reviewID, `query($id: ID!) { node(id: $id) { ... on PullRequestReview { comments(first: 20) { nodes { id } } } } }`,
		map[string]any{"id": reviewID}, &out)
	var commentIDs []string
	for _, c := range out.Node.Comments.Nodes {
		commentIDs = append(commentIDs, c.ID)
	}
	// A comment knows its thread only through the PR's reviewThreads.
	var threads struct {
		Repository struct {
			PullRequest struct {
				ReviewThreads struct {
					Nodes []struct {
						ID       string `json:"id"`
						Comments struct {
							Nodes []struct {
								ID string `json:"id"`
							} `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	s.read("thread ids", `query($o: String!, $r: String!, $n: Int!) { repository(owner: $o, name: $r) { pullRequest(number: $n) {
  reviewThreads(first: 100) { nodes { id comments(first: 1) { nodes { id } } } } } } }`,
		map[string]any{"o": s.owner, "r": s.repo, "n": s.num}, &threads)
	var ids []string
	for _, th := range threads.Repository.PullRequest.ReviewThreads.Nodes {
		for _, c := range th.Comments.Nodes {
			for _, want := range commentIDs {
				if c.ID == want {
					ids = append(ids, th.ID)
				}
			}
		}
	}
	return ids
}

// summarize logs where each thread is anchored, one line per thread.
func (s *spike) summarize(label string, ids []string) {
	s.t.Helper()
	var out struct {
		Nodes []struct {
			Path        string `json:"path"`
			Line        *int   `json:"line"`
			OrigLine    *int   `json:"originalLine"`
			IsOutdated  bool   `json:"isOutdated"`
			DiffSide    string `json:"diffSide"`
			SubjectType string `json:"subjectType"`
			Comments    struct {
				Nodes []struct {
					BodyText       string               `json:"bodyText"`
					DiffHunk       string               `json:"diffHunk"`
					Commit         struct{ Oid string } `json:"commit"`
					OriginalCommit struct{ Oid string } `json:"originalCommit"`
				} `json:"nodes"`
			} `json:"comments"`
		} `json:"nodes"`
	}
	s.read(label, `query($ids: [ID!]!) { nodes(ids: $ids) { ... on PullRequestReviewThread {
  path line originalLine isOutdated diffSide subjectType
  comments(first: 1) { nodes { bodyText diffHunk commit { oid } originalCommit { oid } } } } } }`,
		map[string]any{"ids": ids}, &out)
	short := func(p *int) string {
		if p == nil {
			return "null"
		}
		return strconv.Itoa(*p)
	}
	for _, n := range out.Nodes {
		if len(n.Comments.Nodes) == 0 {
			continue
		}
		c := n.Comments.Nodes[0]
		hunk := strings.Split(c.DiffHunk, "\n")
		s.t.Logf("RESULT %s: %q line=%s originalLine=%s outdated=%v commit=%.7s originalCommit=%.7s anchored-on=%q",
			label, strings.SplitN(c.BodyText, ":", 2)[0], short(n.Line), short(n.OrigLine), n.IsOutdated,
			c.Commit.Oid, c.OriginalCommit.Oid, strings.TrimSpace(hunk[len(hunk)-1]))
	}
}

func (s *spike) restPost(label, path string, body any) ([]byte, int) {
	s.t.Helper()
	payload := mustJSON(body)
	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, "https://api.github.com"+path, bytes.NewReader(payload))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token())
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "lgtme-spike")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Logf("\n### %s\nPOST %s\nBODY: %s\nRESPONSE (HTTP %d):\n%s", label, path, pretty(payload), resp.StatusCode, pretty(data))
	return data, resp.StatusCode
}

// ---- 9. REST patches vs GraphQL anchors ----

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// commentable returns the lines of a unified-diff patch that can carry a
// comment, keyed by "LEFT:n" / "RIGHT:n", with the hunk index of each line.
func commentable(patch string) map[string]int {
	out := map[string]int{}
	left, right, hunk := 0, 0, -1
	for _, l := range strings.Split(patch, "\n") {
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			left, _ = strconv.Atoi(m[1])
			right, _ = strconv.Atoi(m[3])
			hunk++
			continue
		}
		if hunk < 0 || l == "" {
			continue
		}
		switch l[0] {
		case ' ':
			out[fmt.Sprintf("LEFT:%d", left)] = hunk
			out[fmt.Sprintf("RIGHT:%d", right)] = hunk
			left++
			right++
		case '-':
			out[fmt.Sprintf("LEFT:%d", left)] = hunk
			left++
		case '+':
			out[fmt.Sprintf("RIGHT:%d", right)] = hunk
			right++
		}
	}
	return out
}

func TestSpike9RESTFiles(t *testing.T) {
	s := newSpike(t)
	data := s.rest("9.1 REST pull request files", fmt.Sprintf("/repos/%s/%s/pulls/%d/files?per_page=100", s.owner, s.repo, s.num), "application/vnd.github+json")
	var files []struct {
		Filename string `json:"filename"`
		Status   string `json:"status"`
		Patch    string `json:"patch"`
	}
	if err := json.Unmarshal(data, &files); err != nil {
		t.Fatal(err)
	}
	sets := map[string]map[string]int{}
	for _, f := range files {
		sets[f.Filename] = commentable(f.Patch)
		t.Logf("%s (%s): %d commentable side:line positions", f.Filename, f.Status, len(sets[f.Filename]))
	}
	for _, a := range anchors {
		if a.file {
			_, ok := sets[a.path]
			t.Logf("anchor %-2s %-26s %-22s in REST files=%-5v GraphQL accepted=%v", a.id, a.path, "FILE", ok, a.wantOK)
			if ok != a.wantOK {
				t.Logf("MISMATCH anchor %s: REST files say %v, GraphQL accepted=%v", a.id, ok, a.wantOK)
			}
			continue
		}
		set := sets[a.path]
		endHunk, endOK := set[fmt.Sprintf("%s:%d", a.side, a.line)]
		ok := endOK
		if a.startLine != 0 {
			startHunk, startOK := set[fmt.Sprintf("%s:%d", a.startSide, a.startLine)]
			ok = ok && startOK && startHunk == endHunk
		}
		rng := fmt.Sprintf("%s:%d", a.side, a.line)
		if a.startLine != 0 {
			rng = fmt.Sprintf("%s:%d..%s", a.startSide, a.startLine, rng)
		}
		t.Logf("anchor %-2s %-26s %-22s in patch (one hunk)=%-5v GraphQL accepted=%v", a.id, a.path, rng, ok, a.wantOK)
		if ok != a.wantOK {
			t.Logf("MISMATCH anchor %s: patch says %v, GraphQL accepted=%v", a.id, ok, a.wantOK)
		}
	}
}
