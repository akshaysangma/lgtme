package submit

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
)

var ref = github.PRRef{Owner: "o", Repo: "r", Number: 1}

func threeDrafts() []Draft {
	return []Draft{
		{ID: 11, Anchor: diff.Anchor{Path: "fetch.go", Side: diff.Right, Line: 10}, Body: "Single line.", CommitSHA: "aaa111"},
		{ID: 12, Anchor: diff.Anchor{Path: "fetch.go", StartSide: diff.Left, StartLine: 20, Side: diff.Right, Line: 25}, Body: "Multi line.\n"},
		{ID: 13, Anchor: diff.Anchor{Path: "backoff.go", FileLevel: true}, Body: "Whole file."},
	}
}

func request(event string, drafts ...Draft) Request {
	return Request{PR: ref, PRNodeID: "PR_kw1", Event: event, Body: "Looks good overall.", Drafts: drafts, ExpectedHead: "aaa111"}
}

func run(t *testing.T, f *fakeGitHub, req Request, j *journal) (*Result, error) {
	t.Helper()
	from := f.mark()
	res, err := Submit(context.Background(), f.client(), req, j)
	f.assertNoRetries(from)
	return res, err
}

func TestSubmitHappyPath(t *testing.T) {
	f := newFake(t)
	j := &journal{}
	res, err := run(t, f, request("APPROVE", threeDrafts()...), j)
	if err != nil {
		t.Fatal(err)
	}
	wantItems := []ItemResult{
		{DraftID: 11, ThreadID: "PRRT_1", Inline: true},
		{DraftID: 12, ThreadID: "PRRT_2", Inline: true},
		{DraftID: 13, ThreadID: "PRRT_3", Inline: true},
	}
	want := &Result{ReviewID: "PRR_1", URL: "https://github.com/o/r/pull/1#pullrequestreview-1001", State: "APPROVED", Items: wantItems}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("Result:\n got %+v\nwant %+v", res, want)
	}
	if !reflect.DeepEqual(j.started, []string{"PRR_1"}) || !reflect.DeepEqual(j.items, wantItems) {
		t.Errorf("journal: started %v, items %+v", j.started, j.items)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	var ops []string
	for _, m := range f.mutations {
		ops = append(ops, strings.Fields(m)[0])
	}
	if got := strings.Join(ops, " "); got != "addPullRequestReview addPullRequestReviewThread addPullRequestReviewThread addPullRequestReviewThread submitPullRequestReview" {
		t.Errorf("mutations: %s", got)
	}
	wantIn := []map[string]any{
		{"pullRequestReviewId": "PRR_1", "path": "fetch.go", "subjectType": "LINE", "line": float64(10), "side": "RIGHT",
			"body": "Single line.\n\n<!-- lgtme:draft:11 -->"},
		{"pullRequestReviewId": "PRR_1", "path": "fetch.go", "subjectType": "LINE", "line": float64(25), "side": "RIGHT",
			"startLine": float64(20), "startSide": "LEFT", "body": "Multi line.\n\n<!-- lgtme:draft:12 -->"},
		{"pullRequestReviewId": "PRR_1", "path": "backoff.go", "subjectType": "FILE",
			"body": "Whole file.\n\n<!-- lgtme:draft:13 -->"},
	}
	for i, th := range f.threads {
		if !reflect.DeepEqual(th.in, wantIn[i]) {
			t.Errorf("thread %d input:\n got %v\nwant %v", i, th.in, wantIn[i])
		}
	}
	r := f.reviews[0]
	if r.state != "APPROVED" || r.body != "Looks good overall." {
		t.Errorf("review %+v", r)
	}
}

func TestSubmitNullThreadGoesToBody(t *testing.T) {
	f := newFake(t)
	j := &journal{}
	drafts := []Draft{
		{ID: 1, Anchor: diff.Anchor{Path: "fetch.go", Side: diff.Right, Line: 10}, Body: "Fine."},
		{ID: 2, Anchor: diff.Anchor{Path: "fetch.go", StartSide: diff.Right, StartLine: 990, Side: diff.Right, Line: 999}, Body: "Past the end of the file."},
		{ID: 3, Anchor: diff.Anchor{Path: "bad.go", FileLevel: true}, Body: "Not in the PR."},
		{ID: 4, Anchor: diff.Anchor{Path: "fetch.go", Side: diff.Left, Line: 999}, Body: "Old side."},
	}
	res, err := run(t, f, request("COMMENT", drafts...), j)
	if err != nil {
		t.Fatal(err)
	}
	wantItems := []ItemResult{{DraftID: 1, ThreadID: "PRRT_1", Inline: true}, {DraftID: 2}, {DraftID: 3}, {DraftID: 4}}
	if !reflect.DeepEqual(res.Items, wantItems) || !reflect.DeepEqual(j.items, wantItems) {
		t.Errorf("items %+v, journal %+v", res.Items, j.items)
	}
	if res.BodyNotes != 3 || res.State != "COMMENTED" {
		t.Errorf("Result %+v", res)
	}
	want := "Looks good overall.\n\n" + NotesHeading + "\n\n" +
		"**`fetch.go:L990–L999`**\n\nPast the end of the file.\n\n<!-- lgtme:draft:2 -->\n\n" +
		"**`bad.go`**\n\nNot in the PR.\n\n<!-- lgtme:draft:3 -->\n\n" +
		"**`fetch.go:L999 (old)`**\n\nOld side.\n\n<!-- lgtme:draft:4 -->"
	if got := f.reviews[0].body; got != want {
		t.Errorf("review body:\n%s\nwant:\n%s", got, want)
	}
}

func TestSubmitHeadMoved(t *testing.T) {
	f := newFake(t)
	j := &journal{}
	req := request("COMMENT", threeDrafts()...)
	req.ExpectedHead = "old000"
	res, err := run(t, f, req, j)
	if !errors.Is(err, ErrHeadMoved) || res != nil {
		t.Fatalf("Submit = %+v, %v; want ErrHeadMoved", res, err)
	}
	if n := f.mutationCount(); n != 0 || len(j.started)+len(j.items) != 0 {
		t.Errorf("%d mutations, journal %+v", n, j)
	}
}

// A draft written before the last push goes into the review body, since its
// lines may have moved; the others are posted inline as usual.
func TestSubmitOutdatedDraftGoesToBody(t *testing.T) {
	f := newFake(t)
	ds := threeDrafts()
	ds[0].CommitSHA = "old000"
	res, err := run(t, f, request("COMMENT", ds...), &journal{})
	if err != nil {
		t.Fatal(err)
	}
	if it := res.Items[0]; it.Inline || it.ThreadID != "" || res.BodyNotes != 1 || len(f.threads) != 2 {
		t.Fatalf("result %+v with %d threads", res, len(f.threads))
	}
	if !strings.Contains(f.reviews[0].body, note(ds[0])) {
		t.Errorf("review body lacks the outdated draft:\n%s", f.reviews[0].body)
	}
}

func TestSubmitOwnPRVerdict(t *testing.T) {
	for _, tc := range []struct {
		event           string
		ownPR, ghAuthor bool
		wantErr         bool
	}{
		{"APPROVE", true, true, true},
		{"REQUEST_CHANGES", true, true, true},
		{"APPROVE", false, true, true}, // GitHub says it's yours even if the caller didn't
		{"APPROVE", true, false, true}, // the caller says so
		{"COMMENT", true, true, false},
	} {
		f := newFake(t)
		f.viewerDidAuthor = tc.ghAuthor
		req := request(tc.event, threeDrafts()...)
		req.OwnPR = tc.ownPR
		_, err := run(t, f, req, &journal{})
		if tc.wantErr {
			if !errors.Is(err, ErrOwnPRVerdict) {
				t.Errorf("%+v: err = %v, want ErrOwnPRVerdict", tc, err)
			}
			if n := f.mutationCount(); n != 0 {
				t.Errorf("%+v: %d mutations before the own-PR check", tc, n)
			}
		} else if err != nil {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestSubmitReusesPendingReview(t *testing.T) {
	f := newFake(t)
	// Another, submitted review whose thread carries draft 12's marker with
	// another text: an earlier draft whose ID was reused, so draft 12 is
	// still posted.
	old := f.newReview("COMMENTED")
	f.newThread(old.id, "Earlier.\n\n<!-- lgtme:draft:12 -->", "aaa111", nil)
	pending := f.newReview("PENDING")
	f.newThread(old.id, "Unrelated.", "aaa111", nil)
	f.newThread(old.id, "Also unrelated.", "aaa111", nil)
	f.newThread(pending.id, "Single line.\n\n<!-- lgtme:draft:11 -->", "aaa111", // third page
		map[string]any{"path": "fetch.go", "subjectType": "LINE", "line": 10, "side": "RIGHT"})

	j := &journal{}
	res, err := run(t, f, request("COMMENT", threeDrafts()...), j)
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count("addPullRequestReview"); n != 0 {
		t.Errorf("addPullRequestReview called %d times with a pending review present", n)
	}
	if n := f.count("addPullRequestReviewThread"); n != 2 {
		t.Errorf("addPullRequestReviewThread called %d times, want 2 (draft 11 is already posted)", n)
	}
	if n := f.count("updatePullRequestReviewComment") + f.count("deletePullRequestReviewComment"); n != 0 {
		t.Errorf("%d updates or deletes of an unchanged pending thread", n)
	}
	if f.count("reviewThreads") < 2 {
		t.Errorf("reviewThreads read %d times: paging not followed", f.count("reviewThreads"))
	}
	wantItems := []ItemResult{
		{DraftID: 11, ThreadID: "PRRT_4", Inline: true},
		{DraftID: 12, ThreadID: "PRRT_5", Inline: true},
		{DraftID: 13, ThreadID: "PRRT_6", Inline: true},
	}
	if res.ReviewID != pending.id || res.URL != pending.url || !reflect.DeepEqual(res.Items, wantItems) {
		t.Errorf("Result %+v", res)
	}
	if !reflect.DeepEqual(j.started, []string{pending.id}) || !reflect.DeepEqual(j.items, wantItems) {
		t.Errorf("journal %+v", j)
	}
	if pending.state != "COMMENTED" {
		t.Errorf("pending review state %s", pending.state)
	}
}

func TestSubmitResumesAfterMutationError(t *testing.T) {
	f := newFake(t)
	f.fail = func(op string, n int) int {
		if op == "addPullRequestReviewThread" && n == 2 {
			return http.StatusBadGateway
		}
		return 0
	}
	req := request("COMMENT", threeDrafts()...)
	j := &journal{}
	res, err := run(t, f, req, j)
	var apiErr *github.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadGateway {
		t.Fatalf("first Submit err = %v, want the 502", err)
	}
	if res == nil || res.ReviewID != "PRR_1" || len(res.Items) != 1 {
		t.Errorf("partial result %+v", res)
	}
	if !reflect.DeepEqual(j.started, []string{"PRR_1"}) || !reflect.DeepEqual(j.items, []ItemResult{{DraftID: 11, ThreadID: "PRRT_1", Inline: true}}) {
		t.Errorf("journal after the failure: %+v", j)
	}
	if n := f.count("addPullRequestReviewThread"); n != 2 {
		t.Errorf("addPullRequestReviewThread sent %d times, want 2 (the failed one not retried)", n)
	}
	if n := f.count("submitPullRequestReview"); n != 0 {
		t.Errorf("submitted despite the failure")
	}

	j2 := &journal{}
	res, err = run(t, f, req, j2)
	if err != nil {
		t.Fatalf("second Submit: %v", err)
	}
	if n := f.count("addPullRequestReview"); n != 1 {
		t.Errorf("addPullRequestReview sent %d times in total, want 1", n)
	}
	if len(f.reviews) != 1 || len(f.threads) != 3 {
		t.Fatalf("%d reviews and %d threads, want 1 and 3", len(f.reviews), len(f.threads))
	}
	drafts := map[string]bool{}
	for _, th := range f.threads {
		m := markerRE.FindString(th.body)
		if drafts[m] {
			t.Errorf("draft posted twice: %s", m)
		}
		drafts[m] = true
	}
	wantItems := []ItemResult{
		{DraftID: 11, ThreadID: "PRRT_1", Inline: true},
		{DraftID: 12, ThreadID: "PRRT_2", Inline: true},
		{DraftID: 13, ThreadID: "PRRT_3", Inline: true},
	}
	if res.ReviewID != "PRR_1" || res.State != "COMMENTED" || !reflect.DeepEqual(res.Items, wantItems) {
		t.Errorf("Result %+v", res)
	}
	if !reflect.DeepEqual(j2.started, []string{"PRR_1"}) || !reflect.DeepEqual(j2.items, wantItems) {
		t.Errorf("journal after resuming: %+v", j2)
	}
}

func TestSubmitNeverRetriesMutations(t *testing.T) {
	for _, op := range []string{"addPullRequestReview", "addPullRequestReviewThread", "submitPullRequestReview"} {
		t.Run(op, func(t *testing.T) {
			f := newFake(t)
			f.fail = func(o string, n int) int {
				if o == op {
					return http.StatusServiceUnavailable
				}
				return 0
			}
			_, err := run(t, f, request("COMMENT", threeDrafts()...), &journal{})
			if err == nil {
				t.Fatal("Submit succeeded despite the failing mutation")
			}
			if n := f.count(op); n != 1 {
				t.Errorf("%s sent %d times, want exactly 1", op, n)
			}
		})
	}
}

// A lost addPullRequestReview response: the review was created, so Submit
// finds it again instead of creating a second one.
func TestSubmitAdoptsReviewAfterLostResponse(t *testing.T) {
	f := newFake(t)
	f.fail = func(op string, n int) int {
		if op == "addPullRequestReview" {
			return -http.StatusGatewayTimeout
		}
		return 0
	}
	res, err := run(t, f, request("COMMENT", threeDrafts()...), &journal{})
	if err != nil {
		t.Fatal(err)
	}
	if f.count("addPullRequestReview") != 1 || len(f.reviews) != 1 || res.ReviewID != f.reviews[0].id || len(f.threads) != 3 {
		t.Errorf("result %+v with %d reviews and %d threads", res, len(f.reviews), len(f.threads))
	}
}

// GitHub anchors a new thread on another commit: the head moved while
// posting. The review isn't submitted; once the drafts are re-checked
// against the new head, the next Submit reuses what is still valid.
func TestSubmitCommitMismatch(t *testing.T) {
	f := newFake(t)
	f.threadCommit = "bbb222"
	j := &journal{}
	res, err := run(t, f, request("COMMENT", threeDrafts()...), j)
	if !errors.Is(err, ErrHeadMoved) {
		t.Fatalf("err = %v, want ErrHeadMoved", err)
	}
	if res == nil || len(res.Items) != 3 || len(j.items) != 3 {
		t.Fatalf("partial result %+v, journal %+v", res, j.items)
	}
	if it := res.Items[0]; !it.Inline || it.ThreadID == "" || !strings.Contains(it.Error, "bbb222") {
		t.Errorf("item %+v: want inline with a commit-mismatch error", it)
	}
	if f.count("submitPullRequestReview") != 0 || f.reviews[0].state != "PENDING" {
		t.Fatalf("submitted although the head moved (review %+v)", f.reviews[0])
	}

	// The drafts were re-checked against bbb222, the new head. Draft 11's
	// thread is already on bbb222 and is kept; draft 12 was re-anchored, so
	// its thread is replaced.
	f.head, f.threadCommit = "bbb222", ""
	ds := threeDrafts()
	ds[0].CommitSHA = "bbb222"
	ds[1].Anchor.Line = 26
	req := request("COMMENT", ds...)
	req.ExpectedHead = "bbb222"
	res, err = run(t, f, req, &journal{})
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "COMMENTED" || len(f.reviews) != 1 || len(f.threads) != 3 {
		t.Fatalf("result %+v; %d reviews, %d threads", res, len(f.reviews), len(f.threads))
	}
	if f.count("deletePullRequestReviewComment") != 1 || f.count("addPullRequestReviewThread") != 4 {
		t.Errorf("deletes %d, adds %d; want 1 and 4", f.count("deletePullRequestReviewComment"), f.count("addPullRequestReviewThread"))
	}
	for _, it := range res.Items {
		if it.Error != "" || !it.Inline {
			t.Errorf("item %+v", it)
		}
	}
	assertPublished(t, f, map[int64]string{11: "Single line.", 12: "Multi line.", 13: "Whole file."})
}

// After the head moved while posting, a draft still written on the old head
// goes into the body: its pending thread, which GitHub put on the new head,
// is deleted rather than published at a line nobody checked.
func TestSubmitCommitMismatchOutdatedDraft(t *testing.T) {
	f := newFake(t)
	f.threadCommit = "bbb222"
	if _, err := run(t, f, request("COMMENT", threeDrafts()...), &journal{}); !errors.Is(err, ErrHeadMoved) {
		t.Fatalf("err = %v, want ErrHeadMoved", err)
	}
	f.head, f.threadCommit = "bbb222", ""
	req := request("COMMENT", threeDrafts()...)
	req.ExpectedHead = "bbb222"
	res, err := run(t, f, req, &journal{})
	if err != nil {
		t.Fatal(err)
	}
	if f.count("deletePullRequestReviewComment") != 1 || res.Items[0].Inline || res.BodyNotes != 1 {
		t.Errorf("deletes %d, result %+v", f.count("deletePullRequestReviewComment"), res)
	}
	assertPublished(t, f, map[int64]string{12: "Multi line.", 13: "Whole file."})
}

func TestSubmitJournalFailureStops(t *testing.T) {
	f := newFake(t)
	_, err := run(t, f, request("COMMENT", threeDrafts()...), &journal{failAt: 1})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	if n := f.count("addPullRequestReviewThread"); n != 1 {
		t.Errorf("%d threads posted after the journal failed, want 1", n)
	}
	if f.count("submitPullRequestReview") != 0 {
		t.Error("submitted after the journal failed")
	}
}

func TestSubmitRejectsBadRequests(t *testing.T) {
	f := newFake(t)
	for name, req := range map[string]Request{
		"unknown event":    request("LGTM"),
		"no expected head": {PR: ref, Event: "COMMENT"},
		"duplicate drafts": request("COMMENT", threeDrafts()[0], threeDrafts()[0]),
		"wrong PR node id": {PR: ref, PRNodeID: "PR_other", Event: "COMMENT", ExpectedHead: "aaa111"},
	} {
		if _, err := Submit(context.Background(), f.client(), req, nil); err == nil {
			t.Errorf("%s: Submit succeeded", name)
		}
	}
	if n := f.mutationCount(); n != 0 {
		t.Errorf("%d mutations for invalid requests", n)
	}
}

func TestLocation(t *testing.T) {
	for _, tc := range []struct {
		a    diff.Anchor
		want string
	}{
		{diff.Anchor{Path: "a.go", Side: diff.Right, Line: 3}, "a.go:L3"},
		{diff.Anchor{Path: "a.go", StartLine: 3, Side: diff.Right, Line: 3}, "a.go:L3"},
		{diff.Anchor{Path: "a.go", StartLine: 1, Side: diff.Right, Line: 3}, "a.go:L1–L3"},
		{diff.Anchor{Path: "a.go", StartSide: diff.Left, StartLine: 1, Side: diff.Left, Line: 3}, "a.go:L1 (old)–L3 (old)"},
		{diff.Anchor{Path: "a.go", StartSide: diff.Left, StartLine: 3, Side: diff.Right, Line: 3}, "a.go:L3 (old)–L3"},
		{diff.Anchor{Path: "a.go", FileLevel: true}, "a.go"},
	} {
		if got := location(tc.a); got != tc.want {
			t.Errorf("location(%+v) = %q, want %q", tc.a, got, tc.want)
		}
	}
}

// A suggested change is a ```suggestion block on RIGHT lines, which GitHub
// can apply; elsewhere, and in the review body, it is plain text.
func TestSubmitSuggestions(t *testing.T) {
	f := newFake(t)
	drafts := []Draft{
		{ID: 1, Anchor: diff.Anchor{Path: "fetch.go", StartSide: diff.Right, StartLine: 9, Side: diff.Right, Line: 10}, Body: "Use the helper.", Suggestion: "a := b()\nreturn a\n"},
		{ID: 2, Anchor: diff.Anchor{Path: "fetch.go", Side: diff.Left, Line: 4}, Body: "Old side.", Suggestion: "x := 1"},
		{ID: 3, Anchor: diff.Anchor{Path: "fetch.go", Side: diff.Right, Line: 999}, Body: "Off the diff.", Suggestion: "y := 2"},
		{ID: 4, Anchor: diff.Anchor{Path: "fetch.go", Side: diff.Right, Line: 12}, Body: "Fenced.", Suggestion: "s := \"```\""},
	}
	if _, err := run(t, f, request("COMMENT", drafts...), &journal{}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{
		"Use the helper.\n\n```suggestion\na := b()\nreturn a\n```\n\n<!-- lgtme:draft:1 -->",
		"Old side.\n\nSuggested change:\n\n```\nx := 1\n```\n\n<!-- lgtme:draft:2 -->",
		"Fenced.\n\n````suggestion\ns := \"```\"\n````\n\n<!-- lgtme:draft:4 -->",
	}
	if len(f.threads) != len(want) { // draft 3 isn't placed: it goes to the body
		t.Fatalf("%d threads, want %d", len(f.threads), len(want))
	}
	for i, th := range f.threads {
		if got := th.in["body"]; got != want[i] {
			t.Errorf("thread %d body:\n%v\nwant:\n%s", i, got, want[i])
		}
	}
	body := f.reviews[0].body
	if !strings.Contains(body, "**`fetch.go:L999`**\n\nOff the diff.\n\nSuggested change:\n\n```\ny := 2\n```\n\n<!-- lgtme:draft:3 -->") {
		t.Errorf("review body:\n%s", body)
	}
}

func TestSuggestible(t *testing.T) {
	for _, tc := range []struct {
		a    diff.Anchor
		want bool
	}{
		{diff.Anchor{Path: "a.go", Side: diff.Right, Line: 3}, true},
		{diff.Anchor{Path: "a.go", StartLine: 1, Side: diff.Right, Line: 3}, true},
		{diff.Anchor{Path: "a.go", StartSide: diff.Right, StartLine: 1, Side: diff.Right, Line: 3}, true},
		{diff.Anchor{Path: "a.go", StartSide: diff.Left, StartLine: 1, Side: diff.Right, Line: 3}, false},
		{diff.Anchor{Path: "a.go", Side: diff.Left, Line: 3}, false},
		{diff.Anchor{Path: "a.go", FileLevel: true}, false},
	} {
		if got := Suggestible(tc.a); got != tc.want {
			t.Errorf("Suggestible(%+v) = %v, want %v", tc.a, got, tc.want)
		}
	}
}
