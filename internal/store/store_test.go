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

// A version-4 database (before design reports) is backed up and migrated.
func TestMigrateDesignReports(t *testing.T) {
	ctx := context.Background()
	_, path := openTemp(t)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP TABLE design_reports`, `UPDATE meta SET value = '4' WHERE key = 'schema_version'`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(path + ".bak-v4"); err != nil {
		t.Fatalf("no backup before migrating: %v", err)
	}
	var v int
	if err := s.db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).Scan(&v); err != nil || v != len(migrations) || v != 5 {
		t.Fatalf("schema_version = %d, %v", v, err)
	}
	if _, err := s.PutDesignReport(ctx, DesignReport{PRKey: "o/r/1", HeadSHA: "a", JSON: "{}"}); err != nil {
		t.Fatalf("design_reports after migrating: %v", err)
	}
}

func TestDesignReports(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	const pr = "o/r/1"
	if _, err := s.DesignReport(ctx, pr, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty: %v", err)
	}
	th, _ := s.CreateThread(ctx, pr, "design", nil)
	r1, err := s.PutDesignReport(ctx, DesignReport{PRKey: pr, HeadSHA: "a", ThreadID: th.ID, JSON: `{"n":1}`})
	if err != nil || r1.ID == 0 || r1.CreatedAt.IsZero() {
		t.Fatalf("put = %+v, %v", r1, err)
	}
	// A report without a thread (reported outside a turn) is fine.
	if _, err := s.PutDesignReport(ctx, DesignReport{PRKey: pr, HeadSHA: "a", JSON: `{"n":2}`}); err != nil {
		t.Fatal(err)
	}
	got, err := s.DesignReport(ctx, pr, "a")
	if err != nil || got.JSON != `{"n":2}` || got.ThreadID != 0 || got.HeadSHA != "a" {
		t.Fatalf("latest for head a = %+v, %v", got, err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM design_reports WHERE pr_key = ?`, pr).Scan(&n)
	if n != 1 {
		t.Fatalf("%d reports kept for one head, want 1", n)
	}
	// The head moved: the old report is still returned (shown as outdated).
	if got, _ := s.DesignReport(ctx, pr, "b"); got == nil || got.HeadSHA != "a" {
		t.Fatalf("for head b = %+v", got)
	}
	s.PutDesignReport(ctx, DesignReport{PRKey: pr, HeadSHA: "b", ThreadID: th.ID, JSON: `{"n":3}`})
	if got, _ := s.DesignReport(ctx, pr, "b"); got.JSON != `{"n":3}` || got.ThreadID != th.ID {
		t.Fatalf("for head b = %+v", got)
	}
	// The head went back to a: the report for a wins over the newer one for b.
	if got, _ := s.DesignReport(ctx, pr, "a"); got.HeadSHA != "a" {
		t.Fatalf("for head a again = %+v", got)
	}
	if _, err := s.DesignReport(ctx, "o/r/2", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another PR: %v", err)
	}
}
