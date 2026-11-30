package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/review/submit"
	"github.com/akshaysangma/lgtme/internal/store"
)

func (a *App) proposalPR(ctx context.Context, id int64) (*prState, *store.Proposal, error) {
	p, err := a.cfg.Store.Proposal(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, errf(http.StatusNotFound, "not_found", "Proposal not found")
	}
	if err != nil {
		return nil, nil, err
	}
	ps, err := a.byKey(p.PRKey)
	if err != nil {
		return nil, nil, errf(http.StatusConflict, "not_loaded", "Reload the PR page")
	}
	return ps, p, nil
}

// AcceptProposal turns a proposal into a draft, optionally with edited text
// and an edited suggested change ("" removes it).
func (a *App) AcceptProposal(ctx context.Context, id int64, body, suggestion *string) (*store.Draft, error) {
	ps, p, err := a.proposalPR(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.State != "proposed" {
		return nil, errf(http.StatusConflict, "state", "This proposal is already %s", p.State)
	}
	text := p.Body
	if body != nil {
		text = strings.TrimSpace(*body)
		if text == "" {
			return nil, errf(http.StatusBadRequest, "empty", "The comment can't be empty")
		}
	}
	sug, err := a.editedSuggestion(ps, p.Anchor, p.Suggestion, suggestion)
	if err != nil {
		return nil, err
	}
	orig, origSug := p.Body, p.Suggestion
	d, err := a.cfg.Store.AcceptProposal(ctx, id, store.Draft{PRKey: p.PRKey, Anchor: p.Anchor, Severity: p.Severity, Body: text, OriginalBody: &orig, Source: "agent", CommitSHA: p.CommitSHA,
		Suggestion: sug, OriginalSuggestion: &origSug})
	if errors.Is(err, store.ErrStateChanged) {
		return nil, errf(http.StatusConflict, "state", "This proposal was already handled")
	}
	if err != nil {
		return nil, err
	}
	p.State, p.DraftID = "accepted", &d.ID
	ps.hub.publish("draft.upserted", d)
	ps.hub.publish("proposal.upserted", p)
	return d, nil
}

func (a *App) DismissProposal(ctx context.Context, id int64) (*store.Proposal, error) {
	ps, p, err := a.proposalPR(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.State != "proposed" {
		return nil, errf(http.StatusConflict, "state", "This proposal is already %s", p.State)
	}
	if err := a.cfg.Store.MoveProposal(ctx, id, "proposed", "dismissed"); errors.Is(err, store.ErrStateChanged) {
		return nil, errf(http.StatusConflict, "state", "This proposal was already handled")
	} else if err != nil {
		return nil, err
	}
	p.State = "dismissed"
	ps.hub.publish("proposal.upserted", p)
	return p, nil
}

// UndoProposal returns an accepted or dismissed proposal to "proposed".
func (a *App) UndoProposal(ctx context.Context, id int64) (*store.Proposal, error) {
	ps, p, err := a.proposalPR(ctx, id)
	if err != nil {
		return nil, err
	}
	switch p.State {
	case "accepted":
		// Deleting the draft also returns its proposal to "proposed".
		if p.DraftID != nil {
			if err := a.cfg.Store.DeleteDraft(ctx, *p.DraftID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			ps.hub.publish("draft.deleted", map[string]int64{"id": *p.DraftID})
		}
		if err := a.cfg.Store.SetProposalState(ctx, id, "proposed", nil); err != nil {
			return nil, err
		}
	case "dismissed":
		if err := a.cfg.Store.MoveProposal(ctx, id, "dismissed", "proposed"); errors.Is(err, store.ErrStateChanged) {
			return nil, errf(http.StatusConflict, "state", "This proposal was already handled")
		} else if err != nil {
			return nil, err
		}
	default:
		return nil, errf(http.StatusConflict, "state", "This proposal can't be undone (it's %s)", p.State)
	}
	p.State, p.DraftID = "proposed", nil
	ps.hub.publish("proposal.upserted", p)
	return p, nil
}

// CreateDraft adds the user's own comment on a selection. seenHead is the
// head the user is looking at ("" to skip the check).
func (a *App) CreateDraft(ctx context.Context, ref github.PRRef, anchor store.Anchor, body, severity, seenHead string) (*store.Draft, error) {
	ps, err := a.loaded(ctx, ref, seenHead)
	if err != nil {
		return nil, err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, errf(http.StatusBadRequest, "empty", "The comment can't be empty")
	}
	if severity == "" {
		severity = "minor"
	}
	if !severities[severity] {
		return nil, errf(http.StatusBadRequest, "severity", "Unknown severity %q", severity)
	}
	ps.mu.Lock()
	files, head := ps.files, ps.meta.HeadSHA
	ps.mu.Unlock()
	if err := diff.Validate(files, toDiffAnchor(anchor), ""); err != nil {
		return nil, errf(http.StatusBadRequest, "bad_anchor", "That selection isn't in the PR's diff: %v", err)
	}
	d, err := a.cfg.Store.AddDraft(ctx, store.Draft{PRKey: ps.key, Anchor: anchor, Severity: severity, Body: body, Source: "you", CommitSHA: head})
	if err != nil {
		return nil, err
	}
	ps.hub.publish("draft.upserted", d)
	return d, nil
}

// editedSuggestion returns the suggested change after an edit (nil keeps
// cur; "" removes it), cleaned and capped like the agent's (cleanSuggestion).
// Only lines GitHub can apply a suggestion to take one. ps may be nil (the PR
// isn't loaded): then a wrapping fence is removed without checking the lines.
func (a *App) editedSuggestion(ps *prState, an store.Anchor, cur string, edit *string) (string, error) {
	if edit == nil {
		return cur, nil
	}
	var files []diff.File
	if ps != nil {
		ps.mu.Lock()
		files = ps.files
		ps.mu.Unlock()
	}
	s, err := cleanSuggestion(*edit, anchoredLines(files, toDiffAnchor(an)))
	if errors.Is(err, errSuggestionTooLong) {
		return "", errf(http.StatusBadRequest, "too_long", "A suggested change is limited to %d lines and 20,000 characters", maxSuggestionLines)
	}
	if s == "" {
		return "", nil
	}
	if !submit.Suggestible(toDiffAnchor(an)) {
		return "", errf(http.StatusBadRequest, "not_suggestible", "GitHub can only apply suggested changes to lines in the PR's new version")
	}
	return s, nil
}

func (a *App) UpdateDraft(ctx context.Context, id int64, body, severity, suggestion *string) (*store.Draft, error) {
	d, err := a.cfg.Store.Draft(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errf(http.StatusNotFound, "not_found", "Draft not found")
	}
	if err != nil {
		return nil, err
	}
	nb, ns := d.Body, d.Severity
	if body != nil {
		nb = strings.TrimSpace(*body)
		if nb == "" {
			return nil, errf(http.StatusBadRequest, "empty", "The comment can't be empty")
		}
	}
	if severity != nil {
		if !severities[*severity] {
			return nil, errf(http.StatusBadRequest, "severity", "Unknown severity %q", *severity)
		}
		ns = *severity
	}
	ps, _ := a.byKey(d.PRKey)
	sug, err := a.editedSuggestion(ps, d.Anchor, d.Suggestion, suggestion)
	if err != nil {
		return nil, err
	}
	d, err = a.cfg.Store.UpdateDraft(ctx, id, nb, ns, sug)
	if err != nil {
		return nil, err
	}
	if ps, err := a.byKey(d.PRKey); err == nil {
		ps.hub.publish("draft.upserted", d)
	}
	return d, nil
}

func (a *App) DeleteDraft(ctx context.Context, id int64) error {
	d, err := a.cfg.Store.Draft(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return errf(http.StatusNotFound, "not_found", "Draft not found")
	}
	if err != nil {
		return err
	}
	props, err := a.cfg.Store.Proposals(ctx, d.PRKey)
	if err != nil {
		return err
	}
	if err := a.cfg.Store.DeleteDraft(ctx, id); err != nil {
		return err
	}
	if ps, err := a.byKey(d.PRKey); err == nil {
		ps.hub.publish("draft.deleted", map[string]int64{"id": id})
		for _, p := range props {
			if p.DraftID != nil && *p.DraftID == id {
				p.State, p.DraftID = "proposed", nil
				ps.hub.publish("proposal.upserted", p)
			}
		}
	}
	return nil
}

// SubmitResult is returned to the UI after posting a review.
type SubmitResult struct {
	URL       string `json:"url"`
	Inline    int    `json:"inline"`
	BodyNotes int    `json:"bodyNotes"`
}

type journal struct {
	a  *App
	id int64
}

func (j journal) ReviewStarted(reviewID string) error {
	return j.a.cfg.Store.SetSubmissionReview(context.Background(), j.id, reviewID)
}

func (j journal) ItemDone(r submit.ItemResult) error {
	return j.a.cfg.Store.SubmissionItem(context.Background(), j.id, r.DraftID, r.ThreadID, r.Inline, r.Error)
}

// Submit posts the chosen drafts as one GitHub review.
// includeForeign publishes comments the user started on github.com in the
// same pending review (they're refused, with details, otherwise). seenHead is
// the head the user is looking at: a push they haven't seen refuses the
// review rather than post a verdict on code they didn't read.
func (a *App) Submit(ctx context.Context, ref github.PRRef, event, body string, draftIDs []int64, includeForeign bool, seenHead string) (*SubmitResult, error) {
	switch event {
	case "COMMENT", "APPROVE", "REQUEST_CHANGES":
	default:
		return nil, errf(http.StatusBadRequest, "event", "Choose Comment, Approve or Request changes")
	}
	// A review that GitHub has published must be recorded even if the
	// browser goes away, so don't let the request's cancellation stop us.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	// Always check the head against GitHub right before posting.
	ps, err := a.load(ctx, ref, true)
	if err != nil {
		return nil, err
	}
	if !ps.submitMu.TryLock() {
		return nil, errf(http.StatusConflict, "submitting", "This review is already being submitted")
	}
	defer ps.submitMu.Unlock()
	ps.mu.Lock()
	meta, files := ps.meta, ps.files
	ps.mu.Unlock()
	if seenHead != "" && seenHead != meta.HeadSHA {
		return nil, errf(http.StatusConflict, "head_moved", "This PR has new commits since you loaded it. Reload to see them.")
	}
	own := meta.Author == a.viewer
	if own && event != "COMMENT" {
		return nil, errf(http.StatusBadRequest, "own_pr", "GitHub doesn't allow approving or requesting changes on your own PR; submit as Comment")
	}
	all, err := a.drafts(ctx, ps)
	if err != nil {
		return nil, err
	}
	want := map[int64]bool{}
	for _, id := range draftIDs {
		want[id] = true
	}
	var drafts []submit.Draft
	for _, d := range all {
		if !want[d.ID] {
			continue
		}
		an := toDiffAnchor(d.Anchor)
		// GitHub accepts some invalid ranges (e.g. across hunks), so validate
		// here. An outdated draft goes into the body, where its lines don't
		// need to fit the new diff.
		if err := diff.Validate(files, an, ""); err != nil && !d.Outdated {
			return nil, errf(http.StatusConflict, "bad_anchor", "A draft on %s no longer fits the diff: %v", d.Anchor.Path, err)
		}
		drafts = append(drafts, submit.Draft{ID: d.ID, Anchor: an, Body: d.Body, CommitSHA: d.CommitSHA, Suggestion: d.Suggestion})
	}
	if len(drafts) != len(want) {
		return nil, errf(http.StatusBadRequest, "drafts", "Some drafts no longer exist; reload the page")
	}
	if len(drafts) == 0 && strings.TrimSpace(body) == "" && event != "APPROVE" {
		return nil, errf(http.StatusBadRequest, "empty", "Add a summary or include at least one comment")
	}
	subID, err := a.cfg.Store.StartSubmission(ctx, ps.key, event)
	if err != nil {
		return nil, err
	}
	res, err := submit.Submit(ctx, a.cfg.GitHub, submit.Request{
		PR: ref, PRNodeID: meta.NodeID, Event: event, Body: body, Drafts: drafts, ExpectedHead: meta.HeadSHA, OwnPR: own,
		IncludeForeign: includeForeign,
	}, journal{a: a, id: subID})
	if err != nil {
		_ = a.cfg.Store.FinishSubmission(context.Background(), subID, "failed", "")
		var fe *submit.ForeignPendingError
		switch {
		case errors.As(err, &fe):
			return nil, &Error{Status: http.StatusConflict, Code: "foreign_pending", Msg: fmt.Sprintf(
				"Your pending review on GitHub already has %d comment(s) you wrote there. Submit again including them, or remove them on GitHub first.", fe.Count),
				Details: foreignDetails(fe)}
		case errors.Is(err, submit.ErrHeadMoved):
			return nil, errf(http.StatusConflict, "head_moved", "The PR has new commits since these drafts were written. Reload and re-check them.")
		case errors.Is(err, submit.ErrOwnPRVerdict):
			return nil, errf(http.StatusBadRequest, "own_pr", "GitHub doesn't allow approving or requesting changes on your own PR; submit as Comment")
		}
		return nil, errf(http.StatusBadGateway, "github", "GitHub rejected the review: %v. Submitting again continues where it stopped.", err)
	}
	_ = a.cfg.Store.FinishSubmission(context.Background(), subID, "done", res.URL)
	ids := make([]int64, len(drafts))
	for i, d := range drafts {
		ids[i] = d.ID
	}
	props, _ := a.cfg.Store.Proposals(ctx, ps.key)
	// The review is public now: record it even if the browser went away.
	if err := a.cfg.Store.MarkPosted(context.Background(), ids); err != nil {
		a.log.Warn("mark posted", "err", err)
	}
	for _, id := range ids {
		ps.hub.publish("draft.deleted", map[string]int64{"id": id})
		for _, p := range props {
			if p.DraftID != nil && *p.DraftID == id {
				p.State, p.DraftID = "posted", nil
				ps.hub.publish("proposal.upserted", p)
			}
		}
	}
	inline := 0
	for _, it := range res.Items {
		if it.Inline {
			inline++
		}
	}
	return &SubmitResult{URL: res.URL, Inline: inline, BodyNotes: res.BodyNotes}, nil
}

type foreignComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

func foreignDetails(fe *submit.ForeignPendingError) map[string]any {
	cs := make([]foreignComment, len(fe.Comments))
	for i, c := range fe.Comments {
		cs[i] = foreignComment{Path: c.Path, Line: c.Line, Body: c.Body}
	}
	return map[string]any{"reviewUrl": fe.ReviewURL, "count": fe.Count, "comments": cs}
}
