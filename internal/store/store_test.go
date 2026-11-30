package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	if p.AgentAnchor != nil {
		t.Fatalf("agent anchor = %+v, want none", p.AgentAnchor)
	}
	moved, err := s.AddProposal(ctx, Proposal{ThreadID: th.ID, PRKey: pr, Anchor: *a, Severity: "nit", Body: "moved", QuotedLine: "x", CommitSHA: "abc",
		AgentAnchor: &Anchor{Path: a.Path, Side: "RIGHT", Line: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Proposal(ctx, moved.ID); got.AgentAnchor == nil || got.AgentAnchor.Line != 3 {
		t.Fatalf("agent anchor round trip: %+v", got)
	}
	orig := p.Body
	d, err := s.AddDraft(ctx, Draft{PRKey: pr, Anchor: p.Anchor, Severity: p.Severity, Body: p.Body, OriginalBody: &orig, Source: "agent", CommitSHA: "abc"})
	if err != nil || !d.Unedited {
		t.Fatalf("draft = %+v, %v", d, err)
	}
	if err := s.SetProposalState(ctx, p.ID, "accepted", &d.ID); err != nil {
		t.Fatal(err)
	}
	d2, err := s.UpdateDraft(ctx, d.ID, "fix this please", "major", "")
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

func TestSuggestions(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	pr := "o/r/1"
	a := Anchor{Path: "a.go", Side: "RIGHT", Line: 5}
	th, _ := s.CreateThread(ctx, pr, "lines", &a)
	p, err := s.AddProposal(ctx, Proposal{ThreadID: th.ID, PRKey: pr, Anchor: a, Severity: "minor", Body: "fix", QuotedLine: "x", CommitSHA: "abc", Suggestion: "y := 2"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Proposal(ctx, p.ID); got.Suggestion != "y := 2" {
		t.Fatalf("proposal suggestion = %q", got.Suggestion)
	}
	body, sug := p.Body, p.Suggestion
	d, err := s.AcceptProposal(ctx, p.ID, Draft{PRKey: pr, Anchor: a, Severity: "minor", Body: body, OriginalBody: &body, Source: "agent", CommitSHA: "abc", Suggestion: sug, OriginalSuggestion: &sug})
	if err != nil || !d.Unedited || d.Suggestion != sug {
		t.Fatalf("draft = %+v, %v", d, err)
	}
	// Editing the comment leaves the agent's suggested change: still unedited AI text.
	d, err = s.UpdateDraft(ctx, d.ID, "my words", "minor", sug)
	if err != nil || !d.Unedited {
		t.Fatalf("comment edited, suggestion not: %+v, %v", d, err)
	}
	d, err = s.UpdateDraft(ctx, d.ID, "my words", "minor", "y := 3")
	if err != nil || d.Unedited || d.Suggestion != "y := 3" {
		t.Fatalf("both edited: %+v, %v", d, err)
	}
	d, err = s.UpdateDraft(ctx, d.ID, "my words", "minor", "")
	if err != nil || d.Unedited || d.Suggestion != "" {
		t.Fatalf("suggestion removed: %+v, %v", d, err)
	}
}

func TestSideRemarksAndFreshThreads(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	a := Anchor{Path: "a.go", Side: "RIGHT", Line: 5}
	th, err := s.CreateFreshThread(ctx, "o/r/1", "lines", &a)
	if err != nil || !th.Fresh {
		t.Fatalf("fresh thread = %+v, %v", th, err)
	}
	plain, _ := s.CreateThread(ctx, "o/r/1", "pr", nil)
	ts, err := s.Threads(ctx, "o/r/1")
	if err != nil || len(ts) != 2 || !ts[0].Fresh || ts[1].Fresh || ts[1].ID != plain.ID {
		t.Fatalf("threads = %+v, %v", ts, err)
	}
	p, err := s.AddProposal(ctx, Proposal{ThreadID: th.ID, PRKey: "o/r/1", Anchor: a, Severity: "minor", Body: "b", QuotedLine: "x", CommitSHA: "abc", SideRemark: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Proposal(ctx, p.ID); !got.SideRemark {
		t.Fatalf("side remark lost: %+v", got)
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

// A version-4 database (before design reports and the model picker) is
// backed up and migrated.
func TestMigrateDesignReports(t *testing.T) {
	ctx := context.Background()
	_, path := openTemp(t)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// Undo every migration after 4.
	for _, q := range []string{`DROP TABLE design_reports`, `DROP TABLE recent_prs`, `ALTER TABLE proposals DROP COLUMN agent_anchor`,
		`DROP TABLE settings`, `DROP TABLE pr_models`, `ALTER TABLE messages DROP COLUMN model`,
		`ALTER TABLE proposals DROP COLUMN suggestion`, `ALTER TABLE drafts DROP COLUMN suggestion`, `ALTER TABLE drafts DROP COLUMN original_suggestion`,
		`ALTER TABLE proposals DROP COLUMN side_remark`, `ALTER TABLE threads DROP COLUMN fresh`,
		`UPDATE meta SET value = '4' WHERE key = 'schema_version'`} {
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
	if err := s.db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).Scan(&v); err != nil || v != len(migrations) || v != 11 {
		t.Fatalf("schema_version = %d, %v", v, err)
	}
	if _, err := s.PutDesignReport(ctx, DesignReport{PRKey: "o/r/1", HeadSHA: "a", JSON: "{}"}); err != nil {
		t.Fatalf("design_reports after migrating: %v", err)
	}
	if err := s.PutPRModel(ctx, "o/r/1", "claude-code", "haiku"); err != nil {
		t.Fatalf("pr_models after migrating: %v", err)
	}
	th, _ := s.CreateThread(ctx, "o/r/1", "pr", nil)
	if _, err := s.AddMessage(ctx, Message{ThreadID: th.ID, Role: "agent", Status: "done", Model: "haiku"}); err != nil {
		t.Fatalf("messages.model after migrating: %v", err)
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

// A version-5 database (before recent_prs) gets it, filled from the PRs it
// already has threads or drafts for.
func TestMigrateRecentPRs(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	s.CreateThread(ctx, "o/r/1", "pr", nil)
	s.AddDraft(ctx, Draft{PRKey: "o/r/2", Anchor: Anchor{Path: "a.go"}, Severity: "nit", Body: "x", Source: "you", CommitSHA: "abc"})
	s.Close()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// Undo every migration after 5.
	for _, q := range []string{`DROP TABLE recent_prs`, `ALTER TABLE proposals DROP COLUMN agent_anchor`,
		`DROP TABLE settings`, `DROP TABLE pr_models`, `ALTER TABLE messages DROP COLUMN model`,
		`ALTER TABLE proposals DROP COLUMN suggestion`, `ALTER TABLE drafts DROP COLUMN suggestion`, `ALTER TABLE drafts DROP COLUMN original_suggestion`,
		`ALTER TABLE proposals DROP COLUMN side_remark`, `ALTER TABLE threads DROP COLUMN fresh`,
		`UPDATE meta SET value = '5' WHERE key = 'schema_version'`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	if err := s.db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).Scan(&v); err != nil || v != len(migrations) {
		t.Fatalf("schema_version = %d, %v", v, err)
	}
	if _, err := s.AddProposal(ctx, Proposal{ThreadID: 1, PRKey: "o/r/1", Anchor: Anchor{Path: "a.go"}, Severity: "nit", Body: "x", CommitSHA: "abc",
		AgentAnchor: &Anchor{Path: "a.go", Side: "RIGHT", Line: 2}}); err != nil {
		t.Fatalf("agent_anchor after migrating: %v", err)
	}
	rs, err := s.RecentPRs(ctx, 10)
	if err != nil || len(rs) != 2 {
		t.Fatalf("recent after migrating = %+v, %v", rs, err)
	}
	got := map[string]RecentPR{}
	for _, r := range rs {
		got[r.PRKey] = r
	}
	if got["o/r/1"].Threads != 1 || got["o/r/2"].Drafts != 1 || got["o/r/1"].Title != "" || got["o/r/2"].OpenedAt.IsZero() {
		t.Fatalf("recent after migrating = %+v", rs)
	}
}

func TestRecentPRs(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if rs, err := s.RecentPRs(ctx, 10); err != nil || len(rs) != 0 {
		t.Fatalf("empty = %+v, %v", rs, err)
	}
	if err := s.TouchRecentPR(ctx, RecentPR{PRKey: "o/r/1", Title: "One", Author: "a", URL: "u1", State: "OPEN", IsDraft: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	s.TouchRecentPR(ctx, RecentPR{PRKey: "o/r/2", Title: "Two", State: "OPEN"})
	s.CreateThread(ctx, "o/r/1", "pr", nil)
	d1, _ := s.AddDraft(ctx, Draft{PRKey: "o/r/1", Anchor: Anchor{Path: "a.go"}, Severity: "nit", Body: "x", Source: "you", CommitSHA: "abc"})
	s.AddDraft(ctx, Draft{PRKey: "o/r/1", Anchor: Anchor{Path: "a.go"}, Severity: "nit", Body: "y", Source: "you", CommitSHA: "abc"})
	s.MarkPosted(ctx, []int64{d1.ID}) // posted drafts don't count
	rs, err := s.RecentPRs(ctx, 10)
	if err != nil || len(rs) != 2 || rs[0].PRKey != "o/r/2" || rs[1].Drafts != 1 || rs[1].Threads != 1 || !rs[1].IsDraft || rs[1].Title != "One" {
		t.Fatalf("recent = %+v, %v", rs, err)
	}
	// Opening again moves it to the top with the latest details.
	time.Sleep(2 * time.Millisecond)
	s.TouchRecentPR(ctx, RecentPR{PRKey: "o/r/1", Title: "One (renamed)", State: "MERGED"})
	rs, _ = s.RecentPRs(ctx, 1)
	if len(rs) != 1 || rs[0].PRKey != "o/r/1" || rs[0].Title != "One (renamed)" || rs[0].State != "MERGED" || rs[0].IsDraft {
		t.Fatalf("after reopening = %+v", rs)
	}
}

func TestSettingsAndModels(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	if _, err := s.Setting(ctx, "model.default.claude-code"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unset setting: %v", err)
	}
	if err := s.PutSetting(ctx, "model.default.claude-code", "sonnet"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSetting(ctx, "model.default.claude-code", "haiku"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PRModel(ctx, "o/r/1", "claude-code"); ok {
		t.Fatal("PR model set before it was chosen")
	}
	// "" is a choice too: the agent's own default.
	for _, m := range []string{"opus", ""} {
		if err := s.PutPRModel(ctx, "o/r/1", "claude-code", m); err != nil {
			t.Fatal(err)
		}
		if got, ok, err := s.PRModel(ctx, "o/r/1", "claude-code"); err != nil || !ok || got != m {
			t.Fatalf("PR model = %q, %v, %v; want %q", got, ok, err, m)
		}
	}
	if _, ok, _ := s.PRModel(ctx, "o/r/1", "opencode"); ok {
		t.Fatal("a PR's model leaked to another agent")
	}
	th, _ := s.CreateThread(ctx, "o/r/1", "pr", nil)
	m, _ := s.AddMessage(ctx, Message{ThreadID: th.ID, Role: "agent", Status: "streaming"})
	m.Status, m.Model = "done", "claude-haiku-5-5"
	if err := s.UpdateMessage(ctx, *m); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Everything survives a restart.
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, err := s.Setting(ctx, "model.default.claude-code"); err != nil || v != "haiku" {
		t.Fatalf("setting after reopen = %q, %v", v, err)
	}
	if got, ok, _ := s.PRModel(ctx, "o/r/1", "claude-code"); !ok || got != "" {
		t.Fatalf("PR model after reopen = %q, %v", got, ok)
	}
	if got, _ := s.Thread(ctx, th.ID); got.Messages[0].Model != "claude-haiku-5-5" {
		t.Fatalf("message model = %q", got.Messages[0].Model)
	}
	if err := s.DeletePRModel(ctx, "o/r/1", "claude-code"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSetting(ctx, "model.default.claude-code"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PRModel(ctx, "o/r/1", "claude-code"); ok {
		t.Fatal("deleted PR model still set")
	}
	if _, err := s.Setting(ctx, "model.default.claude-code"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted setting: %v", err)
	}
}
