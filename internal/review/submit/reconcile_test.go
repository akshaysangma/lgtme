package submit

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/diff"
)

// assertPublished checks that the submitted reviews hold exactly one thread
// per wanted draft, with its current text.
func assertPublished(t *testing.T, f *fakeGitHub, want map[int64]string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	got := map[int64]string{}
	for _, th := range f.threads {
		if f.review(th.reviewID).state == "PENDING" {
			continue
		}
		id, ok := draftID(th.body)
		if !ok {
			continue
		}
		if _, dup := got[id]; dup {
			t.Errorf("draft %d published twice", id)
		}
		got[id] = strings.TrimSuffix(th.body, "\n\n"+marker(id))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("published drafts:\n got %v\nwant %v", got, want)
	}
}

func (f *fakeGitHub) ops(from int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ops []string
	for _, m := range f.mutations[from:] {
		ops = append(ops, strings.Fields(m)[0])
	}
	return strings.Join(ops, " ")
}

// lostSubmit makes GitHub apply the first submitPullRequestReview but lose
// its response; confirm says whether the follow-up read of the review works.
func lostSubmit(f *fakeGitHub, confirm bool) {
	f.fail = func(op string, n int) int {
		switch {
		case op == "submitPullRequestReview" && n == 1:
			return -http.StatusBadGateway
		case op == "reviewState" && !confirm:
			return http.StatusForbidden
		}
		return 0
	}
}

// A review without drafts whose submit was applied but lost, with the
// read-back failing too, isn't posted again by the retry. The same review
// after another verdict, or a dismissal, is a new one.
func TestSubmitBodyOnlyLostIsNotPostedTwice(t *testing.T) {
	f := newFake(t)
	lostSubmit(f, false)
	req := request("APPROVE")
	req.Body = "Looks good."
	if _, err := run(t, f, req); err == nil {
		t.Fatal("the lost submit reported success")
	}
	res, err := run(t, f, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.reviews) != 1 || res.ReviewID != f.reviews[0].id || res.State != "APPROVED" {
		t.Fatalf("result %+v with %d reviews", res, len(f.reviews))
	}
	if b := f.reviews[0].body; !strings.HasPrefix(b, "Looks good.\n\n<!-- lgtme:review:") {
		t.Errorf("body %q", b)
	}
	// Request changes, then the same approval again: a new review.
	changes := req
	changes.Event = "REQUEST_CHANGES"
	for _, next := range []Request{changes, req} {
		if _, err := run(t, f, next); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.reviews) != 3 || f.reviews[2].state != "APPROVED" {
		t.Errorf("%d reviews, want 3 ending in an approval", len(f.reviews))
	}
	f.reviews[2].state = "DISMISSED"
	if _, err := run(t, f, req); err != nil || len(f.reviews) != 4 {
		t.Errorf("approving again after a dismissal: %d reviews, %v", len(f.reviews), err)
	}
}

// A submit that GitHub refused leaves the review pending; the retry keeps
// every pending thread, the multi-line one included, and only submits.
func TestSubmitRetryKeepsPendingThreads(t *testing.T) {
	f := newFake(t)
	f.fail = func(op string, n int) int {
		if op == "submitPullRequestReview" && n == 1 {
			return http.StatusBadGateway
		}
		return 0
	}
	req := request("COMMENT", threeDrafts()...)
	if _, err := run(t, f, req); err == nil {
		t.Fatal("the refused submit reported success")
	}
	from := f.mark()
	if _, err := run(t, f, req); err != nil {
		t.Fatal(err)
	}
	if ops := f.ops(from); ops != "submitPullRequestReview" {
		t.Errorf("the retry sent %q, want only the submit", ops)
	}
	assertPublished(t, f, map[int64]string{11: "Single line.", 12: "Multi line.", 13: "Whole file."})
}

func noteDraft() Draft {
	return Draft{ID: 14, Anchor: diff.Anchor{Path: "bad.go", FileLevel: true}, Body: "Not in the PR."}
}

// The submit was applied but its response lost: Submit reads the review
// back and reports success instead of an error that invites a re-submit.
func TestSubmitLostSubmitResponseIsConfirmed(t *testing.T) {
	f := newFake(t)
	lostSubmit(f, true)
	res, err := run(t, f, request("COMMENT", threeDrafts()...))
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "COMMENTED" || res.URL != f.reviews[0].url || f.count("submitPullRequestReview") != 1 {
		t.Errorf("result %+v after %d submits", res, f.count("submitPullRequestReview"))
	}
}

// H2: the submit was applied, its response lost and it couldn't be
// confirmed (e.g. the request was cancelled). Submitting again must not
// post the drafts a second time: it returns the published review.
func TestSubmitAfterLostSubmitDoesNotDoublePost(t *testing.T) {
	f := newFake(t)
	lostSubmit(f, false)
	drafts := append(threeDrafts(), noteDraft())
	req := request("COMMENT", drafts...)
	if _, err := run(t, f, req); err == nil {
		t.Fatal("first Submit succeeded; want the lost response reported")
	}
	published := f.reviews[0]
	if published.state != "COMMENTED" {
		t.Fatalf("review %+v", published)
	}

	f.fail = func(string, int) int { return 0 }
	from := f.mark()
	res, err := run(t, f, req)
	if err != nil {
		t.Fatal(err)
	}
	if ops := f.ops(from); ops != "" {
		t.Errorf("mutations on the second Submit: %s", ops)
	}
	wantItems := []ItemResult{
		{DraftID: 11, ThreadID: "PRRT_1", Inline: true, AlreadyPosted: true},
		{DraftID: 12, ThreadID: "PRRT_2", Inline: true, AlreadyPosted: true},
		{DraftID: 13, ThreadID: "PRRT_3", Inline: true, AlreadyPosted: true},
		{DraftID: 14, AlreadyPosted: true},
	}
	want := &Result{ReviewID: published.id, URL: published.url, State: "COMMENTED", Items: wantItems, BodyNotes: 1}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("Result:\n got %+v\nwant %+v", res, want)
	}
	if len(f.reviews) != 1 || len(f.threads) != 3 {
		t.Errorf("%d reviews, %d threads", len(f.reviews), len(f.threads))
	}
	assertPublished(t, f, map[int64]string{11: "Single line.", 12: "Multi line.", 13: "Whole file."})
}

// Some drafts went out in a review whose response was lost; the next
// Submit adds a new draft. Only the new one is posted.
func TestSubmitSkipsDraftsPublishedEarlier(t *testing.T) {
	f := newFake(t)
	lostSubmit(f, false)
	ds := threeDrafts()
	if _, err := run(t, f, request("COMMENT", ds[:2]...)); err == nil {
		t.Fatal("first Submit succeeded")
	}
	f.fail = func(string, int) int { return 0 }
	res, err := run(t, f, request("COMMENT", ds...))
	if err != nil {
		t.Fatal(err)
	}
	wantItems := []ItemResult{
		{DraftID: 11, ThreadID: "PRRT_1", Inline: true, AlreadyPosted: true},
		{DraftID: 12, ThreadID: "PRRT_2", Inline: true, AlreadyPosted: true},
		{DraftID: 13, ThreadID: "PRRT_3", Inline: true},
	}
	if res.ReviewID != "PRR_2" || res.State != "COMMENTED" || !reflect.DeepEqual(res.Items, wantItems) {
		t.Errorf("Result %+v", res)
	}
	assertPublished(t, f, map[int64]string{11: "Single line.", 12: "Multi line.", 13: "Whole file."})
}

// H4 (a, b): a submit fails part-way; the user edits one draft and
// deselects another. The pending review must publish the edited text and
// not the deselected draft.
func TestSubmitResumeUpdatesEditedAndRemovesDeselected(t *testing.T) {
	f := newFake(t)
	f.fail = func(op string, n int) int {
		if op == "addPullRequestReviewThread" && n == 3 {
			return http.StatusBadGateway
		}
		return 0
	}
	ds := threeDrafts()
	if _, err := run(t, f, request("COMMENT", ds...)); err == nil {
		t.Fatal("first Submit succeeded")
	}
	f.fail = func(string, int) int { return 0 }
	ds[0].Body = "EDITED: I was wrong about this, please ignore."
	from := f.mark()
	res, err := run(t, f, request("COMMENT", ds[0], ds[2]))
	if err != nil {
		t.Fatal(err)
	}
	if ops := f.ops(from); ops != "deletePullRequestReviewComment updatePullRequestReviewComment addPullRequestReviewThread submitPullRequestReview" {
		t.Errorf("mutations: %s", ops)
	}
	f.mu.Lock()
	upd := f.mutations[from+1]
	f.mu.Unlock()
	if !strings.Contains(upd, `"pullRequestReviewCommentId":"C_PRRT_1"`) || !strings.Contains(upd, "EDITED") {
		t.Errorf("update input: %s", upd)
	}
	wantItems := []ItemResult{{DraftID: 11, ThreadID: "PRRT_1", Inline: true}, {DraftID: 13, ThreadID: "PRRT_3", Inline: true}}
	if !reflect.DeepEqual(res.Items, wantItems) || res.State != "COMMENTED" {
		t.Errorf("Result %+v", res)
	}
	assertPublished(t, f, map[int64]string{11: "EDITED: I was wrong about this, please ignore.", 13: "Whole file."})
}

// Pending threads that duplicate a draft, or whose draft already went out
// in a submitted review, are removed; one that is already gone (deleted
// nodes linger in listings) doesn't fail the submit.
func TestSubmitRemovesDuplicatePendingThreads(t *testing.T) {
	f := newFake(t)
	ds := threeDrafts()
	old := f.newReview("COMMENTED")
	f.newThread(old.id, threadBody(ds[1]), "aaa111", nil)
	pending := f.newReview("PENDING")
	at := map[string]any{"path": "fetch.go", "subjectType": "LINE", "line": 10, "side": "RIGHT"}
	f.newThread(pending.id, threadBody(ds[0]), "aaa111", at)
	f.newThread(pending.id, threadBody(ds[0]), "aaa111", at)  // duplicate
	f.newThread(pending.id, threadBody(ds[1]), "aaa111", nil) // posted in old
	f.newThread(pending.id, "Gone.\n\n"+marker(99), "aaa111", nil).ghost = true

	res, err := run(t, f, request("COMMENT", ds...))
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count("deletePullRequestReviewComment"); n != 3 {
		t.Errorf("%d deletes, want 3", n)
	}
	wantItems := []ItemResult{
		{DraftID: 11, ThreadID: "PRRT_2", Inline: true},
		{DraftID: 12, ThreadID: "PRRT_1", Inline: true, AlreadyPosted: true},
		{DraftID: 13, ThreadID: "PRRT_6", Inline: true},
	}
	if !reflect.DeepEqual(res.Items, wantItems) || res.ReviewID != pending.id {
		t.Errorf("Result %+v", res)
	}
	assertPublished(t, f, map[int64]string{11: "Single line.", 12: "Multi line.", 13: "Whole file."})
}

// H4 (c): a pending review the user started on github.com, with a comment
// and a reply of their own, isn't published without being asked.
func TestSubmitForeignPendingComments(t *testing.T) {
	f := newFake(t)
	old := f.newReview("COMMENTED")
	published := f.newThread(old.id, "Published earlier.", "aaa111", nil)
	pending := f.newReview("PENDING")
	f.newThread(pending.id, "half-written note to self,\nnot ready", "aaa111",
		map[string]any{"path": "fetch.go", "subjectType": "LINE", "line": 7, "side": "RIGHT"})
	f.newReply(published, pending.id, "A reply I haven't sent yet.")

	req := request("COMMENT", threeDrafts()[0])
	res, err := run(t, f, req)
	var fe *ForeignPendingError
	if !errors.As(err, &fe) || res != nil {
		t.Fatalf("Submit = %+v, %v; want *ForeignPendingError", res, err)
	}
	want := &ForeignPendingError{ReviewURL: pending.url, Count: 2, Comments: []ForeignComment{
		{Path: "fetch.go", Line: 7, Body: "half-written note to self, not ready"},
		{Path: "other.go", Line: 1, Body: "A reply I haven't sent yet."},
	}}
	if !reflect.DeepEqual(fe, want) {
		t.Errorf("error:\n got %+v\nwant %+v", fe, want)
	}
	if n := f.mutationCount(); n != 0 {
		t.Errorf("%d mutations", n)
	}

	req.IncludeForeign = true
	if res, err = run(t, f, req); err != nil {
		t.Fatal(err)
	}
	if pending.state != "COMMENTED" || len(f.threads) != 3 || len(f.replies) != 1 || res.ReviewID != pending.id {
		t.Errorf("review %+v, %d threads, %d replies", pending, len(f.threads), len(f.replies))
	}
}

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("é", 200)
	if got := excerpt(long); len([]rune(got)) != 140 || !strings.HasSuffix(got, "…") {
		t.Errorf("excerpt of a long body: %q", got)
	}
	if got := excerpt("  a\n\tb  "); got != "a b" {
		t.Errorf("excerpt = %q", got)
	}
}

// Two Submits for the same PR at once (double click, two tabs): the second
// waits for the first and then finds everything posted.
func TestSubmitConcurrentCallsDoNotDoublePost(t *testing.T) {
	f := newFake(t)
	// Hold the first thread until the other call has read the PR (or give up
	// after a while, which is what happens when calls are serialised).
	var once sync.Once
	secondRead := make(chan struct{})
	reads := 0
	var mu sync.Mutex
	f.before = func(op string) {
		switch op {
		case "pullRequest":
			mu.Lock()
			reads++
			if reads == 2 {
				close(secondRead)
			}
			mu.Unlock()
		case "addPullRequestReviewThread":
			once.Do(func() {
				select {
				case <-secondRead:
				case <-time.After(300 * time.Millisecond):
				}
			})
		}
	}
	var wg sync.WaitGroup
	results := make([]*Result, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = Submit(context.Background(), f.client(), request("COMMENT", threeDrafts()...))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Submit %d: %v", i, err)
		}
	}
	if len(f.reviews) != 1 || len(f.threads) != 3 || f.count("submitPullRequestReview") != 1 {
		t.Fatalf("%d reviews, %d threads, %d submits", len(f.reviews), len(f.threads), f.count("submitPullRequestReview"))
	}
	if results[0].URL != results[1].URL {
		t.Errorf("URLs differ: %s, %s", results[0].URL, results[1].URL)
	}
}

func TestSubmitCancelledWhileWaitingForAnotherCall(t *testing.T) {
	f := newFake(t)
	unlock, err := lockPR(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Submit(ctx, f.client(), request("COMMENT", threeDrafts()...)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}
