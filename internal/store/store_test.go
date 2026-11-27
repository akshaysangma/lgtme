package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lgtme.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestOpenSetsPrivateModeAndIsIdempotent(t *testing.T) {
	s, path := openTemp(t)
	s.Close()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("db mode = %v, want 0600", fi.Mode().Perm())
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	s2.Close()
}

func TestRefusesNewerSchema(t *testing.T) {
	_, path := openTemp(t)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = '999' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Open(path); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("err = %v, want ErrNewerSchema", err)
	}
}

func TestThreadsMessagesProposalsDrafts(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	const pr = "o/r/1"
	a := &Anchor{Path: "a.go", Side: "RIGHT", Line: 5, StartSide: "RIGHT", StartLine: 3}
	th, err := s.CreateThread(ctx, pr, "lines", a)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := s.AddMessage(ctx, Message{ThreadID: th.ID, Role: "user", Text: "why?", Status: "done"})
	m, _ := s.AddMessage(ctx, Message{ThreadID: th.ID, Role: "agent", Status: "streaming"})
	m.Text, m.Status, m.Tools, m.CostUSD = "because", "done", []Tool{{ID: "t1", Name: "Read", Summary: "a.go", Status: "done"}}, 0.01
	if err := s.UpdateMessage(ctx, *m); err != nil {
		t.Fatal(err)
	}
	ts, err := s.Threads(ctx, pr)
	if err != nil || len(ts) != 1 || len(ts[0].Messages) != 2 {
		t.Fatalf("threads = %+v, %v", ts, err)
	}
	if ts[0].Anchor == nil || ts[0].Anchor.Line != 5 || ts[0].Messages[0].ID != q.ID || ts[0].Messages[1].Tools[0].Name != "Read" {
		t.Fatalf("round trip mismatch: %+v", ts[0])
	}

	p, err := s.AddProposal(ctx, Proposal{ThreadID: th.ID, PRKey: pr, Anchor: *a, Severity: "minor", Body: "fix", Evidence: "e", QuotedLine: "x", CommitSHA: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	orig := p.Body
	d, err := s.AddDraft(ctx, Draft{PRKey: pr, Anchor: p.Anchor, Severity: p.Severity, Body: p.Body, OriginalBody: &orig, Source: "agent", CommitSHA: "abc"})
	if err != nil || !d.Unedited {
		t.Fatalf("draft = %+v, %v", d, err)
	}
	if err := s.SetProposalState(ctx, p.ID, "accepted", &d.ID); err != nil {
		t.Fatal(err)
	}
	d2, err := s.UpdateDraft(ctx, d.ID, "fix this please", "major")
	if err != nil || d2.Unedited || d2.Severity != "major" {
		t.Fatalf("updated draft = %+v, %v", d2, err)
	}

	// Deleting a draft returns its proposal to "proposed".
	if err := s.DeleteDraft(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	p2, _ := s.Proposal(ctx, p.ID)
	if p2.State != "proposed" || p2.DraftID != nil {
		t.Fatalf("proposal after draft delete = %+v", p2)
	}

	// Posting marks the proposal posted and removes the draft.
	d3, _ := s.AddDraft(ctx, Draft{PRKey: pr, Anchor: p.Anchor, Severity: "minor", Body: "x", Source: "agent", CommitSHA: "abc"})
	s.SetProposalState(ctx, p.ID, "accepted", &d3.ID)
	if err := s.MarkPosted(ctx, []int64{d3.ID}); err != nil {
		t.Fatal(err)
	}
	p3, _ := s.Proposal(ctx, p.ID)
	ds, _ := s.Drafts(ctx, pr)
	if p3.State != "posted" || len(ds) != 0 {
		t.Fatalf("after posting: proposal %+v, drafts %d", p3, len(ds))
	}
	if _, err := s.Draft(ctx, d3.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("draft still exists: %v", err)
	}
}

func TestFailStaleMessages(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	th, _ := s.CreateThread(ctx, "o/r/1", "pr", nil)
	m, _ := s.AddMessage(ctx, Message{ThreadID: th.ID, Role: "agent", Status: "streaming"})
	if err := s.FailStaleMessages(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.Thread(ctx, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Messages[0].ID != m.ID || got.Messages[0].Status != "stopped" {
		t.Fatalf("stale message = %+v", got.Messages[0])
	}
}
