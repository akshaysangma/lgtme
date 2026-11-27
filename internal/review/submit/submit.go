// Package submit posts a set of drafts to GitHub as one review, through the
// viewer's pending review, so that an interrupted submit can resume without
// duplicating comments. The GitHub behaviour it relies on is recorded in
// docs/spikes/github-review.md.
package submit

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
)

type Draft struct {
	ID        int64
	Anchor    diff.Anchor
	Body      string
	CommitSHA string
}

type Request struct {
	PR           github.PRRef
	PRNodeID     string
	Event        string // COMMENT | APPROVE | REQUEST_CHANGES
	Body         string
	Drafts       []Draft
	ExpectedHead string // head SHA the drafts were made against
	OwnPR        bool
}

// ItemResult is the outcome of one draft. Inline is false when GitHub
// couldn't place it on the diff and it went into the review body instead.
// Error is set on an inline thread that needs attention (it was anchored to
// a different commit than the expected head).
type ItemResult struct {
	DraftID  int64
	ThreadID string
	Inline   bool
	Error    string
}

type Result struct {
	ReviewID, URL, State string
	Items                []ItemResult
	BodyNotes            int
}

// Journal is persisted by the caller, so a crash can resume.
type Journal interface {
	ReviewStarted(reviewID string) error
	ItemDone(r ItemResult) error
}

type nopJournal struct{}

func (nopJournal) ReviewStarted(string) error { return nil }
func (nopJournal) ItemDone(ItemResult) error  { return nil }

var (
	ErrHeadMoved    = errors.New("the PR has new commits since these drafts were written")
	ErrOwnPRVerdict = errors.New("GitHub doesn't allow approving or requesting changes on your own PR")
)

// NotesHeading introduces the drafts that couldn't be placed on the diff in
// the review body.
const NotesHeading = "### Comments that couldn't be placed on the diff"

const (
	prQuery = `query LgtmeSubmitPR($o: String!, $r: String!, $n: Int!) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    id headRefOid viewerDidAuthor
    reviews(states: [PENDING], first: 10) { nodes { id url viewerDidAuthor } }
  } }
}`
	threadsQuery = `query LgtmeReviewThreads($o: String!, $r: String!, $n: Int!, $after: String) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    reviewThreads(first: 100, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes { id comments(first: 1) { nodes { body commit { oid } pullRequestReview { id } } } }
    }
  } }
}`
	addReviewMutation = `mutation LgtmeAddReview($in: AddPullRequestReviewInput!) {
  addPullRequestReview(input: $in) { pullRequestReview { id url state } }
}`
	addThreadMutation = `mutation LgtmeAddThread($in: AddPullRequestReviewThreadInput!) {
  addPullRequestReviewThread(input: $in) { thread { id comments(first: 1) { nodes { id commit { oid } } } } }
}`
	submitMutation = `mutation LgtmeSubmitReview($in: SubmitPullRequestReviewInput!) {
  submitPullRequestReview(input: $in) { pullRequestReview { id url state } }
}`
)

// maxThreadPages bounds the reconcile scan (100 threads per page).
const maxThreadPages = 50

func marker(id int64) string { return fmt.Sprintf("<!-- lgtme:draft:%d -->", id) }

var markerRE = regexp.MustCompile(`<!-- lgtme:draft:(\d+) -->`)

// Submit posts req.Drafts as one review and submits it:
//
//  1. Re-read the PR head; if it isn't ExpectedHead (or a draft was written
//     on another commit), return ErrHeadMoved.
//  2. On the viewer's own PR only COMMENT is allowed (ErrOwnPRVerdict).
//  3. Reuse the viewer's pending review, skipping drafts whose marker is
//     already in one of its threads, or create one.
//  4. Add each remaining draft as a thread. A draft GitHub can't anchor
//     (thread null, no error) goes into the review body. The journal is
//     told after the review is known and after every draft.
//  5. Submit the review with the body and notes.
//
// Every write is a single, never-retried mutation. When a write fails, the
// error is returned with the partial result; calling Submit again reuses the
// pending review and continues without duplicating threads.
func Submit(ctx context.Context, gh *github.Client, req Request, j Journal) (*Result, error) {
	switch req.Event {
	case "COMMENT", "APPROVE", "REQUEST_CHANGES":
	default:
		return nil, fmt.Errorf("unknown review event %q", req.Event)
	}
	if req.ExpectedHead == "" {
		return nil, errors.New("submit: the expected head commit is required")
	}
	if j == nil {
		j = nopJournal{}
	}
	seen := map[int64]bool{}
	for _, d := range req.Drafts {
		if seen[d.ID] {
			return nil, fmt.Errorf("submit: draft %d is listed twice", d.ID)
		}
		seen[d.ID] = true
	}

	// 1. Head check.
	st, err := readPR(ctx, gh, req.PR)
	if err != nil {
		return nil, err
	}
	if st.head != req.ExpectedHead {
		return nil, fmt.Errorf("%w (head is %.7s, drafts were written on %.7s)", ErrHeadMoved, st.head, req.ExpectedHead)
	}
	for _, d := range req.Drafts {
		if d.CommitSHA != "" && d.CommitSHA != req.ExpectedHead {
			return nil, fmt.Errorf("%w (draft %d was written on %.7s, head is %.7s)", ErrHeadMoved, d.ID, d.CommitSHA, st.head)
		}
	}
	if req.PRNodeID != "" && req.PRNodeID != st.id {
		return nil, fmt.Errorf("submit: PR node id %s doesn't match %s (%s)", req.PRNodeID, req.PR, st.id)
	}

	// 2. Own-PR verdict.
	if (req.OwnPR || st.viewerDidAuthor) && req.Event != "COMMENT" {
		return nil, ErrOwnPRVerdict
	}

	// 3. Find or create the pending review.
	res := &Result{}
	posted := map[int64]existingThread{}
	if st.pending == nil {
		rev, err := addReview(ctx, gh, st.id, st.head)
		if err != nil {
			// Only one pending review per PR: if one appeared meanwhile, adopt it.
			again, rerr := readPR(ctx, gh, req.PR)
			if rerr != nil || again.pending == nil {
				return nil, fmt.Errorf("creating the pending review: %w", err)
			}
			st.pending = again.pending
		} else {
			res.ReviewID, res.URL = rev.ID, rev.URL
		}
	}
	if st.pending != nil {
		res.ReviewID, res.URL = st.pending.ID, st.pending.URL
		if posted, err = reconcile(ctx, gh, req.PR, res.ReviewID); err != nil {
			return nil, err
		}
	}
	if err := j.ReviewStarted(res.ReviewID); err != nil {
		return res, fmt.Errorf("journal: %w", err)
	}

	// 4. One thread per draft.
	var notes []string
	for _, d := range req.Drafts {
		var item ItemResult
		if th, ok := posted[d.ID]; ok {
			item = ItemResult{DraftID: d.ID, ThreadID: th.id, Inline: true, Error: commitMismatch(th.commit, st.head)}
		} else {
			item, err = addThread(ctx, gh, res.ReviewID, d, st.head)
			if err != nil {
				return res, fmt.Errorf("posting draft %d: %w", d.ID, err)
			}
		}
		if !item.Inline {
			notes = append(notes, note(d))
		}
		res.Items = append(res.Items, item)
		if err := j.ItemDone(item); err != nil {
			return res, fmt.Errorf("journal: %w", err)
		}
	}
	res.BodyNotes = len(notes)

	// 5. Submit.
	var out struct {
		SubmitPullRequestReview *struct {
			PullRequestReview struct {
				ID    string `json:"id"`
				URL   string `json:"url"`
				State string `json:"state"`
			} `json:"pullRequestReview"`
		} `json:"submitPullRequestReview"`
	}
	err = gh.Mutate(ctx, submitMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewId": res.ReviewID,
		"event":               req.Event,
		"body":                reviewBody(req.Body, notes),
	}}, &out)
	if err != nil {
		return res, fmt.Errorf("submitting the review: %w", err)
	}
	if out.SubmitPullRequestReview == nil {
		return res, errors.New("submitting the review: GitHub returned no review")
	}
	rev := out.SubmitPullRequestReview.PullRequestReview
	res.State = rev.State
	if rev.URL != "" {
		res.URL = rev.URL
	}
	return res, nil
}

type pendingReview struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type prState struct {
	id, head        string
	viewerDidAuthor bool
	pending         *pendingReview
}

func readPR(ctx context.Context, gh *github.Client, ref github.PRRef) (prState, error) {
	var out struct {
		Repository *struct {
			PullRequest *struct {
				ID              string `json:"id"`
				HeadRefOid      string `json:"headRefOid"`
				ViewerDidAuthor bool   `json:"viewerDidAuthor"`
				Reviews         struct {
					Nodes []struct {
						pendingReview
						ViewerDidAuthor bool `json:"viewerDidAuthor"`
					} `json:"nodes"`
				} `json:"reviews"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := gh.GraphQL(ctx, prQuery, map[string]any{"o": ref.Owner, "r": ref.Repo, "n": ref.Number}, &out); err != nil {
		return prState{}, fmt.Errorf("reading %s: %w", ref, err)
	}
	if out.Repository == nil || out.Repository.PullRequest == nil {
		return prState{}, fmt.Errorf("%s not found", ref)
	}
	pr := out.Repository.PullRequest
	st := prState{id: pr.ID, head: pr.HeadRefOid, viewerDidAuthor: pr.ViewerDidAuthor}
	for _, r := range pr.Reviews.Nodes {
		if r.ViewerDidAuthor {
			st.pending = &pendingReview{ID: r.ID, URL: r.URL}
			break
		}
	}
	return st, nil
}

func addReview(ctx context.Context, gh *github.Client, prID, head string) (pendingReview, error) {
	var out struct {
		AddPullRequestReview *struct {
			PullRequestReview pendingReview `json:"pullRequestReview"`
		} `json:"addPullRequestReview"`
	}
	err := gh.Mutate(ctx, addReviewMutation, map[string]any{"in": map[string]any{
		"pullRequestId": prID,
		"commitOID":     head,
	}}, &out)
	if err != nil {
		return pendingReview{}, err
	}
	if out.AddPullRequestReview == nil || out.AddPullRequestReview.PullRequestReview.ID == "" {
		return pendingReview{}, errors.New("GitHub returned no review")
	}
	return out.AddPullRequestReview.PullRequestReview, nil
}

type existingThread struct{ id, commit string }

// reconcile maps the draft markers found in the pending review's threads to
// those threads.
func reconcile(ctx context.Context, gh *github.Client, ref github.PRRef, reviewID string) (map[int64]existingThread, error) {
	found := map[int64]existingThread{}
	var after any
	for range maxThreadPages {
		var out struct {
			Repository *struct {
				PullRequest *struct {
					ReviewThreads struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []struct {
							ID       string `json:"id"`
							Comments struct {
								Nodes []struct {
									Body   string `json:"body"`
									Commit *struct {
										Oid string `json:"oid"`
									} `json:"commit"`
									PullRequestReview *struct {
										ID string `json:"id"`
									} `json:"pullRequestReview"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"o": ref.Owner, "r": ref.Repo, "n": ref.Number, "after": after}
		if err := gh.GraphQL(ctx, threadsQuery, vars, &out); err != nil {
			return nil, fmt.Errorf("reading the pending review's threads: %w", err)
		}
		if out.Repository == nil || out.Repository.PullRequest == nil {
			return nil, fmt.Errorf("%s not found", ref)
		}
		rt := out.Repository.PullRequest.ReviewThreads
		for _, th := range rt.Nodes {
			if len(th.Comments.Nodes) == 0 {
				continue
			}
			c := th.Comments.Nodes[0]
			if c.PullRequestReview == nil || c.PullRequestReview.ID != reviewID {
				continue
			}
			commit := ""
			if c.Commit != nil {
				commit = c.Commit.Oid
			}
			for _, m := range markerRE.FindAllStringSubmatch(c.Body, -1) {
				if id, err := strconv.ParseInt(m[1], 10, 64); err == nil {
					found[id] = existingThread{id: th.ID, commit: commit}
				}
			}
		}
		if !rt.PageInfo.HasNextPage {
			return found, nil
		}
		after = rt.PageInfo.EndCursor
	}
	return found, nil
}

func addThread(ctx context.Context, gh *github.Client, reviewID string, d Draft, head string) (ItemResult, error) {
	a := d.Anchor
	in := map[string]any{
		"pullRequestReviewId": reviewID,
		"path":                a.Path,
		"body":                strings.TrimRight(d.Body, " \t\r\n") + "\n\n" + marker(d.ID),
	}
	if a.FileLevel {
		in["subjectType"] = "FILE"
	} else {
		in["subjectType"] = "LINE"
		in["line"] = a.Line
		if a.Side != "" {
			in["side"] = string(a.Side)
		}
		if start, startSide := a.StartLine, startSide(a); start != 0 && (start != a.Line || startSide != a.Side) {
			in["startLine"] = start
			if startSide != "" {
				in["startSide"] = string(startSide)
			}
		}
	}
	var out struct {
		AddPullRequestReviewThread *struct {
			Thread *struct {
				ID       string `json:"id"`
				Comments struct {
					Nodes []struct {
						Commit *struct {
							Oid string `json:"oid"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"comments"`
			} `json:"thread"`
		} `json:"addPullRequestReviewThread"`
	}
	if err := gh.Mutate(ctx, addThreadMutation, map[string]any{"in": in}, &out); err != nil {
		return ItemResult{}, err
	}
	item := ItemResult{DraftID: d.ID}
	if out.AddPullRequestReviewThread == nil || out.AddPullRequestReviewThread.Thread == nil {
		// GitHub's answer to an anchor it can't place: no thread and no error.
		return item, nil
	}
	th := out.AddPullRequestReviewThread.Thread
	item.ThreadID, item.Inline = th.ID, true
	commit := ""
	if len(th.Comments.Nodes) > 0 && th.Comments.Nodes[0].Commit != nil {
		commit = th.Comments.Nodes[0].Commit.Oid
	}
	item.Error = commitMismatch(commit, head)
	return item, nil
}

func startSide(a diff.Anchor) diff.Side {
	if a.StartSide != "" {
		return a.StartSide
	}
	return a.Side
}

func commitMismatch(got, head string) string {
	if got == head {
		return ""
	}
	if got == "" {
		return fmt.Sprintf("GitHub didn't report the commit of this comment; expected %.7s", head)
	}
	return fmt.Sprintf("GitHub anchored this comment on commit %.7s, not %.7s: the PR changed while posting, so check its line", got, head)
}

// location formats an anchor as path:Lx–Ly; old-file (LEFT) line numbers are
// marked "(old)".
func location(a diff.Anchor) string {
	if a.FileLevel {
		return a.Path
	}
	end := func(n int, s diff.Side) string {
		if s == diff.Left {
			return fmt.Sprintf("L%d (old)", n)
		}
		return fmt.Sprintf("L%d", n)
	}
	ss := startSide(a)
	if a.StartLine != 0 && (a.StartLine != a.Line || ss != a.Side) {
		return a.Path + ":" + end(a.StartLine, ss) + "–" + end(a.Line, a.Side)
	}
	return a.Path + ":" + end(a.Line, a.Side)
}

func note(d Draft) string {
	return fmt.Sprintf("**`%s`**\n\n%s\n\n%s", location(d.Anchor), strings.TrimSpace(d.Body), marker(d.ID))
}

func reviewBody(body string, notes []string) string {
	body = strings.TrimSpace(body)
	if len(notes) == 0 {
		return body
	}
	parts := []string{}
	if body != "" {
		parts = append(parts, body)
	}
	parts = append(parts, NotesHeading)
	parts = append(parts, notes...)
	return strings.Join(parts, "\n\n")
}
