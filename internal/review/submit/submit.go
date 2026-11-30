// Package submit posts a set of drafts to GitHub as one review, through the
// viewer's pending review, so that an interrupted submit can resume without
// duplicating comments. The GitHub behaviour it relies on is recorded in
// docs/spikes/github-review.md.
//
// Reconcile rules. Every draft LGTMe posts ends with a hidden marker
// `<!-- lgtme:draft:<id> -->`: in its thread's first comment, or in the
// review body when GitHub couldn't place it on the diff. Before writing
// anything, Submit reads all of the viewer's reviews and review threads on
// the PR (every page) and:
//
//   - A draft whose marker and text are in one of the viewer's submitted
//     reviews is already posted (a submit whose response was lost): it isn't
//     posted again and its item has AlreadyPosted set. The text has to match
//     too because draft IDs can be reused once a posted draft is deleted. If
//     every draft is already posted, Submit writes nothing and returns the
//     most recent of those reviews.
//   - The viewer's pending review is reused. A thread in it that carries a
//     requested draft's marker is kept: its body is updated if the draft was
//     edited, and it's deleted and posted again if its anchor or commit no
//     longer match. Threads for drafts that aren't requested (deselected,
//     deleted, already posted elsewhere) or that repeat a draft are deleted.
//   - Comments in the pending review without a marker were written on
//     github.com. Submit stops with *ForeignPendingError before writing
//     anything, unless Request.IncludeForeign is set; then they're published
//     with the review.
//
// Every write is a single mutation that is never retried; a failed or lost
// write is reconciled by the next call. Calls for the same PR are serialised
// within the process.
package submit

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
)

type Draft struct {
	ID        int64
	Anchor    diff.Anchor
	Body      string
	CommitSHA string
	// Suggestion replaces the anchored lines ("" for none). It is posted as a
	// ```suggestion block when GitHub can apply it (Suggestible), and as plain
	// text otherwise.
	Suggestion string
}

func (d Draft) outdated(head string) bool { return d.CommitSHA != "" && d.CommitSHA != head }

type Request struct {
	PR       github.PRRef
	PRNodeID string
	Event    string // COMMENT | APPROVE | REQUEST_CHANGES
	Body     string
	Drafts   []Draft
	// ExpectedHead is the PR head the caller saw. A draft written on another
	// commit goes into the review body: its lines may have moved.
	ExpectedHead string
	OwnPR        bool
	// IncludeForeign publishes the comments in the viewer's pending review
	// that weren't written in LGTMe. Without it Submit returns
	// *ForeignPendingError when there are any.
	IncludeForeign bool
}

// ItemResult is the outcome of one draft. Inline is false when GitHub
// couldn't place it on the diff and it went into the review body instead.
// AlreadyPosted means it was found in a review that is already submitted
// and wasn't posted again. Error is set on an inline thread GitHub anchored
// to a different commit than the expected head.
type ItemResult struct {
	DraftID       int64
	ThreadID      string
	Inline        bool
	AlreadyPosted bool
	Error         string
}

// Result describes the submitted review. BodyNotes counts the items that are
// in a review body rather than inline.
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

// ForeignComment is a comment in the viewer's pending review that wasn't
// written in LGTMe. Line is 0 for a file-level comment; Body is shortened.
type ForeignComment struct {
	Path string
	Line int
	Body string
}

// ForeignPendingError reports that the viewer's pending review holds
// comments not written in LGTMe, which submitting would publish. Count is
// the total; Comments lists the first few.
type ForeignPendingError struct {
	ReviewURL string
	Count     int
	Comments  []ForeignComment
}

func (e *ForeignPendingError) Error() string {
	return fmt.Sprintf("your pending review on GitHub has %d comment(s) not written in LGTMe; submitting would publish them", e.Count)
}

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
	reviewsQuery = `query LgtmeReviews($o: String!, $r: String!, $n: Int!, $after: String) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    reviews(first: 100, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes { id url state body viewerDidAuthor }
    }
  } }
}`
	threadsQuery = `query LgtmeReviewThreads($o: String!, $r: String!, $n: Int!, $after: String) {
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    reviewThreads(first: 100, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes {
        id path line startLine diffSide startDiffSide subjectType
        comments(first: 1) { nodes { id body viewerDidAuthor commit { oid } pullRequestReview { id } } }
      }
    }
  } }
}`
	pendingCommentsQuery = `query LgtmePendingComments($id: ID!, $after: String) {
  node(id: $id) { ... on PullRequestReview {
    comments(first: 100, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes { id body path line }
    }
  } }
}`
	reviewStateQuery = `query LgtmeReviewState($id: ID!) {
  node(id: $id) { ... on PullRequestReview { id url state } }
}`
	addReviewMutation = `mutation LgtmeAddReview($in: AddPullRequestReviewInput!) {
  addPullRequestReview(input: $in) { pullRequestReview { id url state } }
}`
	addThreadMutation = `mutation LgtmeAddThread($in: AddPullRequestReviewThreadInput!) {
  addPullRequestReviewThread(input: $in) { thread { id comments(first: 1) { nodes { id commit { oid } } } } }
}`
	updateCommentMutation = `mutation LgtmeUpdateComment($in: UpdatePullRequestReviewCommentInput!) {
  updatePullRequestReviewComment(input: $in) { pullRequestReviewComment { id } }
}`
	deleteCommentMutation = `mutation LgtmeDeleteComment($in: DeletePullRequestReviewCommentInput!) {
  deletePullRequestReviewComment(input: $in) { pullRequestReview { id } }
}`
	submitMutation = `mutation LgtmeSubmitReview($in: SubmitPullRequestReviewInput!) {
  submitPullRequestReview(input: $in) { pullRequestReview { id url state } }
}`
)

// maxPages bounds each reconcile scan (100 nodes per page). A PR with more
// is refused rather than reconciled from a partial view.
const maxPages = 50

// maxForeignListed bounds ForeignPendingError.Comments.
const maxForeignListed = 20

func marker(id int64) string { return fmt.Sprintf("<!-- lgtme:draft:%d -->", id) }

// bodyMarker identifies a review without drafts, which has no draft marker
// to find it by after a lost response.
func bodyMarker(req Request) string {
	return fmt.Sprintf("<!-- lgtme:review:%s:%s -->", req.Event, req.ExpectedHead)
}

var markerRE = regexp.MustCompile(`<!-- lgtme:draft:(\d+) -->`)

// draftID returns the draft of a comment body: its last marker, the one
// LGTMe appended.
func draftID(body string) (int64, bool) {
	m := markerRE.FindAllStringSubmatch(body, -1)
	if len(m) == 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(m[len(m)-1][1], 10, 64)
	return id, err == nil
}

func threadBody(d Draft) string {
	body := strings.TrimRight(d.Body, " \t\r\n")
	if d.Suggestion != "" {
		body += "\n\n" + suggestion(d.Suggestion, Suggestible(d.Anchor))
	}
	return body + "\n\n" + marker(d.ID)
}

// Suggestible reports whether GitHub can apply a suggested change on an
// anchor: lines (not a file) in the PR's new version (RIGHT), which in one
// hunk are one continuous range.
func Suggestible(a diff.Anchor) bool {
	return !a.FileLevel && a.Side == diff.Right && startSide(a) == diff.Right
}

// WithSuggestionText appends a suggested change to a comment as plain text,
// for places where GitHub can't apply it.
func WithSuggestionText(body, code string) string {
	return strings.TrimRight(body, " \t\r\n") + "\n\n" + suggestion(code, false)
}

// suggestion formats a suggested change: a ```suggestion block GitHub offers
// to apply, or (applicable false) a plain code block. The fence is longer
// than any backtick run in the code, so code with fences can't close it.
func suggestion(code string, applicable bool) string {
	code = strings.TrimRight(strings.ReplaceAll(code, "\r\n", "\n"), "\n")
	run, longest := 0, 0
	for _, c := range code {
		if c == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	if applicable {
		return fence + "suggestion\n" + code + "\n" + fence
	}
	return "Suggested change:\n\n" + fence + "\n" + code + "\n" + fence
}

// normalize makes bodies comparable whatever GitHub did to line endings and
// outer whitespace.
func normalize(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

var prLocks sync.Map // PR → chan struct{} of capacity 1

func lockPR(ctx context.Context, ref github.PRRef) (func(), error) {
	v, _ := prLocks.LoadOrStore(ref.String(), make(chan struct{}, 1))
	ch := v.(chan struct{})
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Submit posts req.Drafts as one review and submits it:
//
//  1. Re-read the PR head; if it isn't ExpectedHead, return ErrHeadMoved.
//  2. On the viewer's own PR only COMMENT is allowed (ErrOwnPRVerdict).
//  3. Reconcile with what is already on GitHub (see the package comment).
//     If every draft is already in a submitted review (for a review without
//     drafts: the latest, if it has the same body, event and head), return it.
//  4. Reuse the viewer's pending review, or create one. Delete its stale
//     threads, update edited ones, and add each remaining draft as a
//     thread. A draft written on an older commit, or one GitHub can't
//     anchor (thread null, no error), goes into the review body. The journal is told after the review is known and
//     after every draft.
//  5. If GitHub anchored a new thread on another commit, the head moved
//     while posting: return ErrHeadMoved and leave the review pending.
//  6. Submit the review with the body and notes.
//
// When a write fails, the error is returned with the partial result;
// calling Submit again continues without duplicating anything.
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
	unlock, err := lockPR(ctx, req.PR)
	if err != nil {
		return nil, err
	}
	defer unlock()

	// 1–4: read, reconcile, then find or create the pending review. If
	// creating it fails because one appeared meanwhile (only one pending
	// review per PR), read again and adopt it.
	var (
		s         *snapshot
		p         plan
		res       = &Result{}
		createErr error
	)
	for {
		if s, err = read(ctx, gh, req); err != nil {
			return nil, err
		}
		p = makePlan(s, req)
		if p.latest >= 0 && len(p.posted) == len(req.Drafts) {
			return alreadySubmitted(s, p, req, j)
		}
		if s.pending != nil {
			break
		}
		if createErr != nil {
			return nil, createErr
		}
		rev, err := addReview(ctx, gh, s.prID, s.head)
		if err == nil {
			s.pending = &rev
			break
		}
		createErr = fmt.Errorf("creating the pending review: %w", err)
	}
	if len(s.foreign) > 0 && !req.IncludeForeign {
		n := min(len(s.foreign), maxForeignListed)
		return nil, &ForeignPendingError{ReviewURL: s.pending.URL, Count: len(s.foreign), Comments: s.foreign[:n:n]}
	}
	res.ReviewID, res.URL = s.pending.ID, s.pending.URL
	if err := j.ReviewStarted(res.ReviewID); err != nil {
		return res, fmt.Errorf("journal: %w", err)
	}

	for _, th := range p.remove {
		if err := deleteComment(ctx, gh, th.commentID); err != nil {
			return res, fmt.Errorf("removing a stale comment from the pending review: %w", err)
		}
	}

	var notes []string
	headMoved := false
	for _, d := range req.Drafts {
		var item ItemResult
		if at, ok := p.posted[d.ID]; ok {
			item = ItemResult{DraftID: d.ID, ThreadID: at.threadID, Inline: at.threadID != "", AlreadyPosted: true}
		} else if th, ok := p.keep[d.ID]; ok {
			if body := threadBody(d); normalize(th.body) != normalize(body) {
				if err := updateComment(ctx, gh, th.commentID, body); err != nil {
					return res, fmt.Errorf("updating draft %d: %w", d.ID, err)
				}
			}
			item = ItemResult{DraftID: d.ID, ThreadID: th.id, Inline: true}
		} else if d.outdated(s.head) {
			item = ItemResult{DraftID: d.ID}
			notes = append(notes, note(d))
		} else {
			item, err = addThread(ctx, gh, res.ReviewID, d, s.head)
			if err != nil {
				return res, fmt.Errorf("posting draft %d: %w", d.ID, err)
			}
			if !item.Inline {
				notes = append(notes, note(d))
			}
		}
		headMoved = headMoved || item.Error != ""
		res.Items = append(res.Items, item)
		if err := j.ItemDone(item); err != nil {
			return res, fmt.Errorf("journal: %w", err)
		}
	}
	res.BodyNotes = countNotes(res.Items)
	if headMoved {
		return res, fmt.Errorf("%w while posting; the review was left pending", ErrHeadMoved)
	}

	// 6. Submit.
	rev, err := submitReview(ctx, gh, res.ReviewID, req.Event, submittedBody(req, notes))
	if err != nil {
		// The submit may have been applied with the response lost: if the
		// review is no longer pending, it went through.
		got, rerr := readReview(ctx, gh, res.ReviewID)
		if rerr != nil || got.State == "" || got.State == "PENDING" {
			return res, fmt.Errorf("submitting the review: %w", err)
		}
		rev = got
	}
	res.State = rev.State
	if rev.URL != "" {
		res.URL = rev.URL
	}
	return res, nil
}

// alreadySubmitted is the result when every draft is in a submitted review.
func alreadySubmitted(s *snapshot, p plan, req Request, j Journal) (*Result, error) {
	rev := s.submitted[p.latest]
	res := &Result{ReviewID: rev.ID, URL: rev.URL, State: rev.State}
	if err := j.ReviewStarted(rev.ID); err != nil {
		return res, fmt.Errorf("journal: %w", err)
	}
	for _, d := range req.Drafts {
		at := p.posted[d.ID]
		item := ItemResult{DraftID: d.ID, ThreadID: at.threadID, Inline: at.threadID != "", AlreadyPosted: true}
		res.Items = append(res.Items, item)
		if err := j.ItemDone(item); err != nil {
			return res, fmt.Errorf("journal: %w", err)
		}
	}
	res.BodyNotes = countNotes(res.Items)
	return res, nil
}

func countNotes(items []ItemResult) int {
	n := 0
	for _, it := range items {
		if !it.Inline {
			n++
		}
	}
	return n
}

type review struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	State string `json:"state"`
	Body  string `json:"body"`
}

// thread is one of the viewer's review threads, described by its first
// comment.
type thread struct {
	id, commentID, reviewID, body, commit string
	path, side, startSide                 string
	line, startLine                       int
	fileLevel                             bool
}

// snapshot is what reconcile works from.
type snapshot struct {
	prID, head string
	pending    *review
	submitted  []review // the viewer's submitted reviews, oldest first
	threads    []thread // threads the viewer started, in any review
	foreign    []ForeignComment
}

// read loads the PR, checks it against req (head, node id, own-PR verdict)
// and then reads everything reconcile needs.
func read(ctx context.Context, gh *github.Client, req Request) (*snapshot, error) {
	s, viewerDidAuthor, err := readPR(ctx, gh, req.PR)
	if err != nil {
		return nil, err
	}
	if s.head != req.ExpectedHead {
		return nil, fmt.Errorf("%w (head is %.7s, drafts were written on %.7s)", ErrHeadMoved, s.head, req.ExpectedHead)
	}
	if req.PRNodeID != "" && req.PRNodeID != s.prID {
		return nil, fmt.Errorf("submit: PR node id %s doesn't match %s (%s)", req.PRNodeID, req.PR, s.prID)
	}
	if (req.OwnPR || viewerDidAuthor) && req.Event != "COMMENT" {
		return nil, ErrOwnPRVerdict
	}
	if err := readReviews(ctx, gh, req.PR, s); err != nil {
		return nil, fmt.Errorf("reading your reviews on %s: %w", req.PR, err)
	}
	if err := readThreads(ctx, gh, req.PR, s); err != nil {
		return nil, fmt.Errorf("reading the review threads on %s: %w", req.PR, err)
	}
	if s.pending != nil {
		if err := readForeign(ctx, gh, s); err != nil {
			return nil, fmt.Errorf("reading your pending review: %w", err)
		}
	}
	return s, nil
}

func readPR(ctx context.Context, gh *github.Client, ref github.PRRef) (*snapshot, bool, error) {
	var out struct {
		Repository *struct {
			PullRequest *struct {
				ID              string `json:"id"`
				HeadRefOid      string `json:"headRefOid"`
				ViewerDidAuthor bool   `json:"viewerDidAuthor"`
				Reviews         struct {
					Nodes []struct {
						review
						ViewerDidAuthor bool `json:"viewerDidAuthor"`
					} `json:"nodes"`
				} `json:"reviews"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := gh.GraphQL(ctx, prQuery, map[string]any{"o": ref.Owner, "r": ref.Repo, "n": ref.Number}, &out); err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", ref, err)
	}
	if out.Repository == nil || out.Repository.PullRequest == nil {
		return nil, false, fmt.Errorf("%s not found", ref)
	}
	pr := out.Repository.PullRequest
	s := &snapshot{prID: pr.ID, head: pr.HeadRefOid}
	for _, r := range pr.Reviews.Nodes {
		if r.ViewerDidAuthor {
			s.pending = &review{ID: r.ID, URL: r.URL, State: "PENDING"}
			break
		}
	}
	return s, pr.ViewerDidAuthor, nil
}

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

var errTooManyPages = fmt.Errorf("more than %d pages; too many to reconcile safely", maxPages)

// paginate calls page with the cursor until it reports no next page.
func paginate(page func(after any) (pageInfo, error)) error {
	var after any
	for range maxPages {
		pi, err := page(after)
		if err != nil {
			return err
		}
		if !pi.HasNextPage {
			return nil
		}
		after = pi.EndCursor
	}
	return errTooManyPages
}

func readReviews(ctx context.Context, gh *github.Client, ref github.PRRef, s *snapshot) error {
	return paginate(func(after any) (pageInfo, error) {
		var out struct {
			Repository *struct {
				PullRequest *struct {
					Reviews struct {
						PageInfo pageInfo `json:"pageInfo"`
						Nodes    []struct {
							review
							ViewerDidAuthor bool `json:"viewerDidAuthor"`
						} `json:"nodes"`
					} `json:"reviews"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"o": ref.Owner, "r": ref.Repo, "n": ref.Number, "after": after}
		if err := gh.GraphQL(ctx, reviewsQuery, vars, &out); err != nil {
			return pageInfo{}, err
		}
		if out.Repository == nil || out.Repository.PullRequest == nil {
			return pageInfo{}, fmt.Errorf("%s not found", ref)
		}
		rs := out.Repository.PullRequest.Reviews
		for _, r := range rs.Nodes {
			if r.ViewerDidAuthor && r.State != "PENDING" {
				s.submitted = append(s.submitted, r.review)
			}
		}
		return rs.PageInfo, nil
	})
}

func readThreads(ctx context.Context, gh *github.Client, ref github.PRRef, s *snapshot) error {
	return paginate(func(after any) (pageInfo, error) {
		var out struct {
			Repository *struct {
				PullRequest *struct {
					ReviewThreads struct {
						PageInfo pageInfo `json:"pageInfo"`
						Nodes    []struct {
							ID            string `json:"id"`
							Path          string `json:"path"`
							Line          *int   `json:"line"`
							StartLine     *int   `json:"startLine"`
							DiffSide      string `json:"diffSide"`
							StartDiffSide string `json:"startDiffSide"`
							SubjectType   string `json:"subjectType"`
							Comments      struct {
								Nodes []struct {
									ID              string `json:"id"`
									Body            string `json:"body"`
									ViewerDidAuthor bool   `json:"viewerDidAuthor"`
									Commit          *struct {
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
			return pageInfo{}, err
		}
		if out.Repository == nil || out.Repository.PullRequest == nil {
			return pageInfo{}, fmt.Errorf("%s not found", ref)
		}
		rt := out.Repository.PullRequest.ReviewThreads
		for _, n := range rt.Nodes {
			if len(n.Comments.Nodes) == 0 {
				continue
			}
			c := n.Comments.Nodes[0]
			if !c.ViewerDidAuthor || c.PullRequestReview == nil {
				continue
			}
			th := thread{
				id: n.ID, commentID: c.ID, reviewID: c.PullRequestReview.ID, body: c.Body,
				path: n.Path, side: n.DiffSide, startSide: n.StartDiffSide, fileLevel: n.SubjectType == "FILE",
			}
			if c.Commit != nil {
				th.commit = c.Commit.Oid
			}
			if n.Line != nil {
				th.line = *n.Line
			}
			if n.StartLine != nil {
				th.startLine = *n.StartLine
			}
			s.threads = append(s.threads, th)
		}
		return rt.PageInfo, nil
	})
}

// readForeign lists the comments of the pending review that carry no marker
// (threads and replies started on github.com).
func readForeign(ctx context.Context, gh *github.Client, s *snapshot) error {
	return paginate(func(after any) (pageInfo, error) {
		var out struct {
			Node *struct {
				Comments *struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						Body string `json:"body"`
						Path string `json:"path"`
						Line *int   `json:"line"`
					} `json:"nodes"`
				} `json:"comments"`
			} `json:"node"`
		}
		if err := gh.GraphQL(ctx, pendingCommentsQuery, map[string]any{"id": s.pending.ID, "after": after}, &out); err != nil {
			return pageInfo{}, err
		}
		if out.Node == nil || out.Node.Comments == nil {
			return pageInfo{}, fmt.Errorf("review %s not found", s.pending.ID)
		}
		for _, c := range out.Node.Comments.Nodes {
			if _, ok := draftID(c.Body); ok {
				continue
			}
			fc := ForeignComment{Path: c.Path, Body: excerpt(c.Body)}
			if c.Line != nil {
				fc.Line = *c.Line
			}
			s.foreign = append(s.foreign, fc)
		}
		return out.Node.Comments.PageInfo, nil
	})
}

func excerpt(s string) string {
	const limit = 140
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + "…"
}

func readReview(ctx context.Context, gh *github.Client, id string) (review, error) {
	var out struct {
		Node *review `json:"node"`
	}
	if err := gh.GraphQL(ctx, reviewStateQuery, map[string]any{"id": id}, &out); err != nil {
		return review{}, err
	}
	if out.Node == nil {
		return review{}, fmt.Errorf("review %s not found", id)
	}
	return *out.Node, nil
}

// postedAt locates a draft in a submitted review: its thread, or "" when it
// is a note in the review body.
type postedAt struct {
	threadID string
	review   int // index in snapshot.submitted
}

type plan struct {
	posted map[int64]postedAt // in a submitted review
	keep   map[int64]thread   // pending threads still matching their draft (body aside)
	remove []thread           // pending threads to delete
	latest int                // the latest submitted review holding a posted draft, or this body-only review
}

func makePlan(s *snapshot, req Request) plan {
	p := plan{posted: map[int64]postedAt{}, keep: map[int64]thread{}, latest: -1}
	reviewIdx := map[string]int{}
	for i, r := range s.submitted {
		reviewIdx[r.ID] = i
	}
	drafts := map[int64]Draft{}
	for _, d := range req.Drafts {
		drafts[d.ID] = d
		at, ok := findPosted(s, reviewIdx, d)
		if !ok {
			continue
		}
		p.posted[d.ID] = at
		p.latest = max(p.latest, at.review)
	}
	// A review without drafts is already posted only if it is the viewer's
	// latest: an earlier one with the same body may have been followed by
	// another verdict that this one now replaces, or dismissed.
	if n := len(s.submitted); len(req.Drafts) == 0 && n > 0 && s.submitted[n-1].State != "DISMISSED" &&
		normalize(s.submitted[n-1].Body) == normalize(submittedBody(req, nil)) {
		p.latest = n - 1
	}
	if s.pending == nil {
		return p
	}
	for _, th := range s.threads {
		if th.reviewID != s.pending.ID {
			continue
		}
		id, ok := draftID(th.body)
		if !ok {
			continue // foreign: reported from the review's comments
		}
		d, wanted := drafts[id]
		_, posted := p.posted[id]
		_, dup := p.keep[id]
		if !wanted || posted || dup || d.outdated(s.head) || th.commit != s.head || !sameAnchor(th, d.Anchor) {
			p.remove = append(p.remove, th)
			continue
		}
		p.keep[id] = th
	}
	return p
}

func findPosted(s *snapshot, reviewIdx map[string]int, d Draft) (postedAt, bool) {
	body := normalize(threadBody(d))
	for _, th := range s.threads {
		if i, ok := reviewIdx[th.reviewID]; ok && normalize(th.body) == body {
			return postedAt{threadID: th.id, review: i}, true
		}
	}
	n := normalize(note(d))
	for i := len(s.submitted) - 1; i >= 0; i-- {
		if strings.Contains(normalize(s.submitted[i].Body), n) {
			return postedAt{review: i}, true
		}
	}
	return postedAt{}, false
}

// sameAnchor reports whether a thread is where the draft would be posted.
// A single-line thread may report startLine equal to line and no start side.
func sameAnchor(th thread, a diff.Anchor) bool {
	if th.path != a.Path || th.fileLevel != a.FileLevel {
		return false
	}
	if a.FileLevel {
		return true
	}
	side := func(s string) string {
		if s == "" {
			return string(diff.Right)
		}
		return s
	}
	start, sSide := a.Line, string(a.Side)
	if a.StartLine != 0 {
		start, sSide = a.StartLine, string(startSide(a))
	}
	thStart, thSSide := th.line, th.side
	if th.startLine != 0 {
		thStart = th.startLine
	}
	if th.startSide != "" {
		thSSide = th.startSide
	}
	return th.line == a.Line && side(th.side) == side(string(a.Side)) &&
		thStart == start && side(thSSide) == side(sSide)
}

func addReview(ctx context.Context, gh *github.Client, prID, head string) (review, error) {
	var out struct {
		AddPullRequestReview *struct {
			PullRequestReview review `json:"pullRequestReview"`
		} `json:"addPullRequestReview"`
	}
	err := gh.Mutate(ctx, addReviewMutation, map[string]any{"in": map[string]any{
		"pullRequestId": prID,
		"commitOID":     head,
	}}, &out)
	if err != nil {
		return review{}, err
	}
	if out.AddPullRequestReview == nil || out.AddPullRequestReview.PullRequestReview.ID == "" {
		return review{}, errors.New("GitHub returned no review")
	}
	return out.AddPullRequestReview.PullRequestReview, nil
}

func submitReview(ctx context.Context, gh *github.Client, reviewID, event, body string) (review, error) {
	var out struct {
		SubmitPullRequestReview *struct {
			PullRequestReview review `json:"pullRequestReview"`
		} `json:"submitPullRequestReview"`
	}
	err := gh.Mutate(ctx, submitMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewId": reviewID,
		"event":               event,
		"body":                body,
	}}, &out)
	if err != nil {
		return review{}, err
	}
	if out.SubmitPullRequestReview == nil {
		return review{}, errors.New("GitHub returned no review")
	}
	return out.SubmitPullRequestReview.PullRequestReview, nil
}

func updateComment(ctx context.Context, gh *github.Client, commentID, body string) error {
	var out struct {
		UpdatePullRequestReviewComment *struct {
			PullRequestReviewComment *struct {
				ID string `json:"id"`
			} `json:"pullRequestReviewComment"`
		} `json:"updatePullRequestReviewComment"`
	}
	err := gh.Mutate(ctx, updateCommentMutation, map[string]any{"in": map[string]any{
		"pullRequestReviewCommentId": commentID,
		"body":                       body,
	}}, &out)
	if err != nil {
		return err
	}
	if out.UpdatePullRequestReviewComment == nil || out.UpdatePullRequestReviewComment.PullRequestReviewComment == nil {
		return errors.New("GitHub returned no comment")
	}
	return nil
}

// deleteComment deletes a pending thread through its only LGTMe comment. A
// comment that is already gone (NOT_FOUND) counts as deleted: deleted nodes
// can still be listed for a few seconds.
func deleteComment(ctx context.Context, gh *github.Client, commentID string) error {
	var out struct {
		DeletePullRequestReviewComment *struct{} `json:"deletePullRequestReviewComment"`
	}
	err := gh.Mutate(ctx, deleteCommentMutation, map[string]any{"in": map[string]any{"id": commentID}}, &out)
	var gqlErr *github.GraphQLError
	if errors.As(err, &gqlErr) && gqlErr.HasType("NOT_FOUND") {
		return nil
	}
	return err
}

func addThread(ctx context.Context, gh *github.Client, reviewID string, d Draft, head string) (ItemResult, error) {
	a := d.Anchor
	in := map[string]any{
		"pullRequestReviewId": reviewID,
		"path":                a.Path,
		"body":                threadBody(d),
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

// note is a draft in the review body. A suggested change there is plain
// text: GitHub applies suggestions only from comments on the diff.
func note(d Draft) string {
	body := strings.TrimSpace(d.Body)
	if d.Suggestion != "" {
		body += "\n\n" + suggestion(d.Suggestion, false)
	}
	return fmt.Sprintf("**`%s`**\n\n%s\n\n%s", location(d.Anchor), body, marker(d.ID))
}

func submittedBody(req Request, notes []string) string {
	if len(req.Drafts) == 0 {
		return strings.TrimSpace(strings.TrimSpace(req.Body) + "\n\n" + bodyMarker(req))
	}
	return reviewBody(req.Body, notes)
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
