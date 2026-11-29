// Package store persists LGTMe's review state in SQLite.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a record doesn't exist.
var ErrNotFound = errors.New("not found")

// ErrNewerSchema means the database was written by a newer LGTMe.
var ErrNewerSchema = errors.New("this database was created by a newer version of LGTMe; update LGTMe (or restore the backup made before the upgrade)")

// Anchor mirrors diff.Anchor's JSON so the store doesn't depend on the diff package.
type Anchor struct {
	Path      string `json:"path"`
	FileLevel bool   `json:"fileLevel,omitempty"`
	StartSide string `json:"startSide,omitempty"`
	StartLine int    `json:"startLine,omitempty"`
	Side      string `json:"side,omitempty"`
	Line      int    `json:"line,omitempty"`
}

type Thread struct {
	ID     int64   `json:"id"`
	PRKey  string  `json:"-"`
	Kind   string  `json:"kind"` // pr | lines
	Anchor *Anchor `json:"anchor"`
	// Fresh: a one-question thread answered in a separate agent session that
	// doesn't see the PR's conversation.
	Fresh     bool      `json:"fresh,omitempty"`
	Messages  []Message `json:"messages"`
	CreatedAt time.Time `json:"-"`
}

type Tool struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Status  string `json:"status"` // running | done | error
}

type Message struct {
	ID        int64     `json:"id"`
	ThreadID  int64     `json:"threadId"`
	Role      string    `json:"role"` // user | agent
	Text      string    `json:"text"`
	Status    string    `json:"status"` // queued | streaming | done | error | stopped
	Tools     []Tool    `json:"tools"`
	Error     string    `json:"error,omitempty"`
	CostUSD   float64   `json:"costUsd,omitempty"`
	Model     string    `json:"model,omitempty"` // agent answers: the model that wrote it, as the agent reported it
	CreatedAt time.Time `json:"-"`
}

type Proposal struct {
	ID         int64     `json:"id"`
	ThreadID   int64     `json:"threadId"`
	PRKey      string    `json:"-"`
	Anchor     Anchor    `json:"anchor"`
	Severity   string    `json:"severity"`
	Body       string    `json:"body"`
	Evidence   string    `json:"evidence"`
	QuotedLine string    `json:"-"`
	State      string    `json:"state"` // proposed | accepted | dismissed | posted
	DraftID    *int64    `json:"draftId,omitempty"`
	MessageID  *int64    `json:"messageId,omitempty"` // agent message it was proposed in
	CommitSHA  string    `json:"-"`
	CreatedAt  time.Time `json:"-"`
	// AgentAnchor is the anchor the agent gave when its line was a little off
	// and LGTMe placed the proposal on the line it quoted instead.
	AgentAnchor *Anchor `json:"agentAnchor,omitempty"`
	// Suggestion is the agent's replacement for the anchored lines, posted as
	// a GitHub suggestion block ("" for none).
	Suggestion string `json:"suggestion,omitempty"`
	// SideRemark: the agent noticed it on the way; it isn't part of what the
	// user asked.
	SideRemark bool `json:"sideRemark,omitempty"`
}

type Draft struct {
	ID           int64   `json:"id"`
	PRKey        string  `json:"-"`
	Anchor       Anchor  `json:"anchor"`
	Severity     string  `json:"severity"`
	Body         string  `json:"body"`
	OriginalBody *string `json:"-"`
	Source       string  `json:"source"` // agent | you
	CommitSHA    string  `json:"-"`
	// Suggestion replaces the anchored lines ("" for none); OriginalSuggestion
	// is the agent's, for drafts from a proposal.
	Suggestion         string  `json:"suggestion,omitempty"`
	OriginalSuggestion *string `json:"-"`
	// Unedited: the comment or its suggested change is still the agent's text.
	Unedited  bool      `json:"unedited"`
	Outdated  bool      `json:"outdated"`
	CreatedAt time.Time `json:"-"`
}

type AgentSession struct {
	PRKey, Harness, SessionID, Cwd string
	HeadSHA                        string // the PR head the agent was last told about
}

type Store struct {
	db   *sql.DB
	path string
}

var migrations = []string{
	// 1: initial schema
	`CREATE TABLE agent_sessions (
		pr_key TEXT NOT NULL, harness TEXT NOT NULL, session_id TEXT NOT NULL, cwd TEXT NOT NULL,
		head_sha TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL,
		PRIMARY KEY (pr_key, harness));
	CREATE TABLE threads (
		id INTEGER PRIMARY KEY, pr_key TEXT NOT NULL, kind TEXT NOT NULL, anchor TEXT,
		created_at INTEGER NOT NULL);
	CREATE INDEX threads_pr ON threads(pr_key);
	CREATE TABLE messages (
		id INTEGER PRIMARY KEY, thread_id INTEGER NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
		role TEXT NOT NULL, text TEXT NOT NULL, status TEXT NOT NULL, tools TEXT NOT NULL DEFAULT '[]',
		error TEXT NOT NULL DEFAULT '', cost_usd REAL NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
	CREATE INDEX messages_thread ON messages(thread_id);
	CREATE TABLE drafts (
		id INTEGER PRIMARY KEY, pr_key TEXT NOT NULL, anchor TEXT NOT NULL, severity TEXT NOT NULL,
		body TEXT NOT NULL, original_body TEXT, source TEXT NOT NULL, commit_sha TEXT NOT NULL,
		created_at INTEGER NOT NULL);
	CREATE INDEX drafts_pr ON drafts(pr_key);
	CREATE TABLE proposals (
		id INTEGER PRIMARY KEY, thread_id INTEGER NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
		pr_key TEXT NOT NULL, anchor TEXT NOT NULL, severity TEXT NOT NULL, body TEXT NOT NULL,
		evidence TEXT NOT NULL, quoted_line TEXT NOT NULL, state TEXT NOT NULL,
		draft_id INTEGER REFERENCES drafts(id) ON DELETE SET NULL, commit_sha TEXT NOT NULL,
		created_at INTEGER NOT NULL);
	CREATE INDEX proposals_pr ON proposals(pr_key);
	CREATE TABLE submissions (
		id INTEGER PRIMARY KEY, pr_key TEXT NOT NULL, review_id TEXT NOT NULL DEFAULT '',
		event TEXT NOT NULL, state TEXT NOT NULL, url TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
	CREATE TABLE submission_items (
		submission_id INTEGER NOT NULL REFERENCES submissions(id) ON DELETE CASCADE,
		draft_id INTEGER NOT NULL, thread_id TEXT NOT NULL DEFAULT '', inline INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '', PRIMARY KEY (submission_id, draft_id));`,
	// 2: the agent message a proposal was made during.
	`ALTER TABLE proposals ADD COLUMN message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL;`,
	// 3: actions the user allowed for a whole PR ("Allow for this PR").
	`CREATE TABLE allowed_actions (
		pr_key TEXT NOT NULL, action TEXT NOT NULL, created_at INTEGER NOT NULL,
		PRIMARY KEY (pr_key, action));`,
	// 4: posted drafts are kept (marked) rather than deleted, so their ids
	// (used in GitHub markers) are never reused for new drafts.
	`ALTER TABLE drafts ADD COLUMN posted_at INTEGER;`,
	// 5: the agent's design overview of a PR (report_design), kept per head.
	`CREATE TABLE design_reports (
		id INTEGER PRIMARY KEY, pr_key TEXT NOT NULL, head_sha TEXT NOT NULL,
		thread_id INTEGER REFERENCES threads(id) ON DELETE SET NULL,
		json TEXT NOT NULL, created_at INTEGER NOT NULL);
	CREATE INDEX design_reports_pr ON design_reports(pr_key, head_sha);`,
	// 6: PRs opened in LGTMe, for the home page. PRs with threads or drafts
	// from before are listed too (their titles fill in when next opened).
	`CREATE TABLE recent_prs (
		pr_key TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '',
		url TEXT NOT NULL DEFAULT '', is_draft INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT '',
		opened_at INTEGER NOT NULL);
	INSERT OR IGNORE INTO recent_prs(pr_key, opened_at)
		SELECT pr_key, MAX(at) FROM (SELECT pr_key, created_at AS at FROM threads UNION ALL SELECT pr_key, created_at FROM drafts)
		GROUP BY pr_key;`,
	// 7: the anchor the agent gave, when LGTMe placed the proposal by its quoted line instead.
	`ALTER TABLE proposals ADD COLUMN agent_anchor TEXT;`,
	// 8: model picker: LGTMe's settings (the default model per agent), the
	// model chosen for a PR, and the model that wrote each answer.
	`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL);
	CREATE TABLE pr_models (
		pr_key TEXT NOT NULL, harness TEXT NOT NULL, model TEXT NOT NULL, updated_at INTEGER NOT NULL,
		PRIMARY KEY (pr_key, harness));
	ALTER TABLE messages ADD COLUMN model TEXT NOT NULL DEFAULT '';`,
	// 9: suggested changes: the replacement for a proposal's or draft's lines.
	`ALTER TABLE proposals ADD COLUMN suggestion TEXT NOT NULL DEFAULT '';
	ALTER TABLE drafts ADD COLUMN suggestion TEXT NOT NULL DEFAULT '';
	ALTER TABLE drafts ADD COLUMN original_suggestion TEXT;`,
	// 10: findings the agent noticed outside the question (side remarks), and
	// threads answered in a fresh session.
	`ALTER TABLE proposals ADD COLUMN side_remark INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE threads ADD COLUMN fresh INTEGER NOT NULL DEFAULT 0;`,
}

// Open opens (and migrates) the database at path. Before applying migrations
// to an existing database it copies it to path+".bak-v<old>".
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: SQLite has a single writer, and this keeps per-connection
	// pragmas and transactions simple for a single-user app.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	var v int
	err := s.db.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'schema_version'`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if v > len(migrations) {
		return ErrNewerSchema
	}
	if v == len(migrations) {
		return nil
	}
	if v > 0 {
		if err := s.backup(fmt.Sprintf("%s.bak-v%d", s.path, v)); err != nil {
			return fmt.Errorf("backup before migration: %w", err)
		}
	}
	for i := v; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, i+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) backup(dst string) error {
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return err
	}
	in, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- backup path under LGTMe's data folder
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func now() int64 { return time.Now().UnixMilli() }

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---- agent sessions

func (s *Store) AgentSession(ctx context.Context, prKey, harness string) (*AgentSession, error) {
	var a AgentSession
	err := s.db.QueryRowContext(ctx, `SELECT pr_key, harness, session_id, cwd, head_sha FROM agent_sessions WHERE pr_key = ? AND harness = ?`, prKey, harness).
		Scan(&a.PRKey, &a.Harness, &a.SessionID, &a.Cwd, &a.HeadSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &a, err
}

// AllowAction remembers that the user allowed an action for a whole PR.
func (s *Store) AllowAction(ctx context.Context, prKey, action string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO allowed_actions(pr_key, action, created_at) VALUES(?, ?, ?)`, prKey, action, now())
	return err
}

// ActionAllowed reports whether the user allowed an action for the PR.
func (s *Store) ActionAllowed(ctx context.Context, prKey, action string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM allowed_actions WHERE pr_key = ? AND action = ?`, prKey, action).Scan(&n)
	return n > 0, err
}

// DeleteAgentSession forgets a PR's stored session, so the next open starts fresh.
func (s *Store) DeleteAgentSession(ctx context.Context, prKey, harness string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM agent_sessions WHERE pr_key = ? AND harness = ?`, prKey, harness)
	return err
}

func (s *Store) PutAgentSession(ctx context.Context, a AgentSession) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_sessions(pr_key, harness, session_id, cwd, head_sha, created_at, last_used_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(pr_key, harness) DO UPDATE SET session_id = excluded.session_id, cwd = excluded.cwd, head_sha = excluded.head_sha, last_used_at = excluded.last_used_at`,
		a.PRKey, a.Harness, a.SessionID, a.Cwd, a.HeadSHA, now(), now())
	return err
}

// ---- settings and models

// Setting returns one of LGTMe's settings; ErrNotFound if it isn't set.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// PutSetting saves a setting.
func (s *Store) PutSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key, value, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, now())
	return err
}

// DeleteSetting removes a setting (no error if it wasn't set).
func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key)
	return err
}

// PRModel returns the model chosen for a PR with an agent; ok is false when
// none was chosen (the PR follows the default). "" with ok means the agent's
// own default.
func (s *Store) PRModel(ctx context.Context, prKey, harness string) (model string, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT model FROM pr_models WHERE pr_key = ? AND harness = ?`, prKey, harness).Scan(&model)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return model, err == nil, err
}

// PutPRModel saves the model chosen for a PR.
func (s *Store) PutPRModel(ctx context.Context, prKey, harness, model string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pr_models(pr_key, harness, model, updated_at) VALUES(?, ?, ?, ?)
		ON CONFLICT(pr_key, harness) DO UPDATE SET model = excluded.model, updated_at = excluded.updated_at`, prKey, harness, model, now())
	return err
}

// DeletePRModel forgets a PR's model choice, so it follows the default again.
func (s *Store) DeletePRModel(ctx context.Context, prKey, harness string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM pr_models WHERE pr_key = ? AND harness = ?`, prKey, harness)
	return err
}

// ---- threads and messages

func (s *Store) CreateThread(ctx context.Context, prKey, kind string, anchor *Anchor) (*Thread, error) {
	return s.createThread(ctx, prKey, kind, anchor, false)
}

// CreateFreshThread starts a thread answered in a fresh session (Thread.Fresh).
func (s *Store) CreateFreshThread(ctx context.Context, prKey, kind string, anchor *Anchor) (*Thread, error) {
	return s.createThread(ctx, prKey, kind, anchor, true)
}

func (s *Store) createThread(ctx context.Context, prKey, kind string, anchor *Anchor, fresh bool) (*Thread, error) {
	var a sql.NullString
	if anchor != nil {
		a = sql.NullString{String: toJSON(anchor), Valid: true}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO threads(pr_key, kind, anchor, created_at, fresh) VALUES(?, ?, ?, ?, ?)`, prKey, kind, a, now(), fresh)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Thread{ID: id, PRKey: prKey, Kind: kind, Anchor: anchor, Fresh: fresh, Messages: []Message{}}, nil
}

func (s *Store) Thread(ctx context.Context, id int64) (*Thread, error) {
	ts, err := s.threads(ctx, `WHERE t.id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(ts) == 0 {
		return nil, ErrNotFound
	}
	return &ts[0], nil
}

// Threads returns a PR's threads with their messages, oldest first.
func (s *Store) Threads(ctx context.Context, prKey string) ([]Thread, error) {
	return s.threads(ctx, `WHERE t.pr_key = ?`, prKey)
}

func (s *Store) threads(ctx context.Context, where string, arg any) ([]Thread, error) {
	// #nosec G202 -- where is one of two constant clauses; values are bound
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.pr_key, t.kind, t.anchor, t.created_at, t.fresh FROM threads t `+where+` ORDER BY t.id`, arg)
	if err != nil {
		return nil, err
	}
	var out []Thread
	idx := map[int64]int{}
	for rows.Next() {
		var t Thread
		var a sql.NullString
		var created int64
		if err := rows.Scan(&t.ID, &t.PRKey, &t.Kind, &a, &created, &t.Fresh); err != nil {
			rows.Close()
			return nil, err
		}
		if a.Valid {
			t.Anchor = &Anchor{}
			if err := json.Unmarshal([]byte(a.String), t.Anchor); err != nil {
				rows.Close()
				return nil, err
			}
		}
		t.CreatedAt = time.UnixMilli(created)
		t.Messages = []Message{}
		idx[t.ID] = len(out)
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	// #nosec G202 -- where is one of two constant clauses; values are bound
	mrows, err := s.db.QueryContext(ctx, `SELECT m.id, m.thread_id, m.role, m.text, m.status, m.tools, m.error, m.cost_usd, m.model, m.created_at
		FROM messages m JOIN threads t ON t.id = m.thread_id `+where+` ORDER BY m.id`, arg)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		m, err := scanMessage(mrows)
		if err != nil {
			return nil, err
		}
		if i, ok := idx[m.ThreadID]; ok {
			out[i].Messages = append(out[i].Messages, *m)
		}
	}
	return out, mrows.Err()
}

type scanner interface{ Scan(...any) error }

func scanMessage(r scanner) (*Message, error) {
	var m Message
	var tools string
	var created int64
	if err := r.Scan(&m.ID, &m.ThreadID, &m.Role, &m.Text, &m.Status, &tools, &m.Error, &m.CostUSD, &m.Model, &created); err != nil {
		return nil, err
	}
	m.Tools = []Tool{}
	if err := json.Unmarshal([]byte(tools), &m.Tools); err != nil {
		return nil, err
	}
	m.CreatedAt = time.UnixMilli(created)
	return &m, nil
}

func (s *Store) AddMessage(ctx context.Context, m Message) (*Message, error) {
	if m.Tools == nil {
		m.Tools = []Tool{}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO messages(thread_id, role, text, status, tools, error, cost_usd, model, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ThreadID, m.Role, m.Text, m.Status, toJSON(m.Tools), m.Error, m.CostUSD, m.Model, now())
	if err != nil {
		return nil, err
	}
	m.ID, _ = res.LastInsertId()
	m.CreatedAt = time.Now()
	return &m, nil
}

// UpdateMessage replaces a message's mutable fields.
func (s *Store) UpdateMessage(ctx context.Context, m Message) error {
	if m.Tools == nil {
		m.Tools = []Tool{}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE messages SET text = ?, status = ?, tools = ?, error = ?, cost_usd = ?, model = ? WHERE id = ?`,
		m.Text, m.Status, toJSON(m.Tools), m.Error, m.CostUSD, m.Model, m.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FailStaleMessages marks messages left queued or streaming by a previous run as stopped.
func (s *Store) FailStaleMessages(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE messages SET status = 'stopped', error = 'LGTMe restarted before this finished' WHERE status IN ('queued', 'streaming')`)
	return err
}

// ---- proposals and drafts

func (s *Store) AddProposal(ctx context.Context, p Proposal) (*Proposal, error) {
	var agent sql.NullString
	if p.AgentAnchor != nil {
		agent = sql.NullString{String: toJSON(*p.AgentAnchor), Valid: true}
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO proposals(thread_id, pr_key, anchor, severity, body, evidence, quoted_line, state, commit_sha, created_at, message_id, agent_anchor, suggestion, side_remark)
		VALUES(?, ?, ?, ?, ?, ?, ?, 'proposed', ?, ?, ?, ?, ?, ?)`,
		p.ThreadID, p.PRKey, toJSON(p.Anchor), p.Severity, p.Body, p.Evidence, p.QuotedLine, p.CommitSHA, now(), p.MessageID, agent, p.Suggestion, p.SideRemark)
	if err != nil {
		return nil, err
	}
	p.ID, _ = res.LastInsertId()
	p.State = "proposed"
	return &p, nil
}

const proposalCols = `id, thread_id, pr_key, anchor, severity, body, evidence, quoted_line, state, draft_id, commit_sha, created_at, message_id, agent_anchor, suggestion, side_remark`

func scanProposal(r scanner) (*Proposal, error) {
	var p Proposal
	var anchor string
	var draft, msg sql.NullInt64
	var agent sql.NullString
	var created int64
	if err := r.Scan(&p.ID, &p.ThreadID, &p.PRKey, &anchor, &p.Severity, &p.Body, &p.Evidence, &p.QuotedLine, &p.State, &draft, &p.CommitSHA, &created, &msg, &agent, &p.Suggestion, &p.SideRemark); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(anchor), &p.Anchor); err != nil {
		return nil, err
	}
	if agent.Valid {
		p.AgentAnchor = &Anchor{}
		if err := json.Unmarshal([]byte(agent.String), p.AgentAnchor); err != nil {
			return nil, err
		}
	}
	if draft.Valid {
		p.DraftID = &draft.Int64
	}
	if msg.Valid {
		p.MessageID = &msg.Int64
	}
	p.CreatedAt = time.UnixMilli(created)
	return &p, nil
}

func (s *Store) Proposal(ctx context.Context, id int64) (*Proposal, error) {
	p, err := scanProposal(s.db.QueryRowContext(ctx, `SELECT `+proposalCols+` FROM proposals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Store) Proposals(ctx context.Context, prKey string) ([]Proposal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+proposalCols+` FROM proposals WHERE pr_key = ? ORDER BY id`, prKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Proposal{}
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) SetProposalState(ctx context.Context, id int64, state string, draftID *int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE proposals SET state = ?, draft_id = ? WHERE id = ?`, state, draftID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrStateChanged means a proposal wasn't in the state the caller expected.
var ErrStateChanged = errors.New("the proposal's state changed")

// AcceptProposal atomically moves a proposal from "proposed" to "accepted"
// and creates its draft, so concurrent accepts can't create two drafts.
func (s *Store) AcceptProposal(ctx context.Context, id int64, d Draft) (*Draft, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE proposals SET state = 'accepted' WHERE id = ? AND state = 'proposed'`, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrStateChanged
	}
	res, err = tx.ExecContext(ctx, `INSERT INTO drafts(pr_key, anchor, severity, body, original_body, source, commit_sha, created_at, suggestion, original_suggestion) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.PRKey, toJSON(d.Anchor), d.Severity, d.Body, d.OriginalBody, d.Source, d.CommitSHA, now(), d.Suggestion, d.OriginalSuggestion)
	if err != nil {
		return nil, err
	}
	d.ID, _ = res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `UPDATE proposals SET draft_id = ? WHERE id = ?`, d.ID, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	d.Unedited = d.unedited()
	return &d, nil
}

// MoveProposal changes a proposal's state only if it is currently from.
func (s *Store) MoveProposal(ctx context.Context, id int64, from, to string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE proposals SET state = ? WHERE id = ? AND state = ?`, to, id, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrStateChanged
	}
	return nil
}

func (s *Store) AddDraft(ctx context.Context, d Draft) (*Draft, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO drafts(pr_key, anchor, severity, body, original_body, source, commit_sha, created_at, suggestion, original_suggestion) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.PRKey, toJSON(d.Anchor), d.Severity, d.Body, d.OriginalBody, d.Source, d.CommitSHA, now(), d.Suggestion, d.OriginalSuggestion)
	if err != nil {
		return nil, err
	}
	d.ID, _ = res.LastInsertId()
	d.Unedited = d.unedited()
	return &d, nil
}

// unedited reports whether the draft still holds the agent's text: its
// comment, or a suggested change the user didn't touch.
func (d *Draft) unedited() bool {
	if d.OriginalBody != nil && *d.OriginalBody == d.Body {
		return true
	}
	return d.Suggestion != "" && d.OriginalSuggestion != nil && *d.OriginalSuggestion == d.Suggestion
}

const draftCols = `id, pr_key, anchor, severity, body, original_body, source, commit_sha, created_at, suggestion, original_suggestion`

func scanDraft(r scanner) (*Draft, error) {
	var d Draft
	var anchor string
	var orig, origSug sql.NullString
	var created int64
	if err := r.Scan(&d.ID, &d.PRKey, &anchor, &d.Severity, &d.Body, &orig, &d.Source, &d.CommitSHA, &created, &d.Suggestion, &origSug); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(anchor), &d.Anchor); err != nil {
		return nil, err
	}
	if orig.Valid {
		d.OriginalBody = &orig.String
	}
	if origSug.Valid {
		d.OriginalSuggestion = &origSug.String
	}
	d.Unedited = d.unedited()
	d.CreatedAt = time.UnixMilli(created)
	return &d, nil
}

func (s *Store) Draft(ctx context.Context, id int64) (*Draft, error) {
	d, err := scanDraft(s.db.QueryRowContext(ctx, `SELECT `+draftCols+` FROM drafts WHERE id = ? AND posted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) Drafts(ctx context.Context, prKey string) ([]Draft, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+draftCols+` FROM drafts WHERE pr_key = ? AND posted_at IS NULL ORDER BY id`, prKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Draft{}
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateDraft(ctx context.Context, id int64, body, severity, suggestion string) (*Draft, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE drafts SET body = ?, severity = ?, suggestion = ? WHERE id = ? AND posted_at IS NULL`, body, severity, suggestion, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.Draft(ctx, id)
}

// DeleteDraft removes a draft and returns any proposal that pointed to it to "proposed".
func (s *Store) DeleteDraft(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE proposals SET state = 'proposed', draft_id = NULL WHERE draft_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM drafts WHERE id = ? AND posted_at IS NULL`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// ---- submissions

func (s *Store) StartSubmission(ctx context.Context, prKey, event string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO submissions(pr_key, event, state, created_at) VALUES(?, ?, 'running', ?)`, prKey, event, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) SetSubmissionReview(ctx context.Context, id int64, reviewID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE submissions SET review_id = ? WHERE id = ?`, reviewID, id)
	return err
}

func (s *Store) SubmissionItem(ctx context.Context, id, draftID int64, threadID string, inline bool, errText string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO submission_items(submission_id, draft_id, thread_id, inline, error) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(submission_id, draft_id) DO UPDATE SET thread_id = excluded.thread_id, inline = excluded.inline, error = excluded.error`,
		id, draftID, threadID, inline, errText)
	return err
}

func (s *Store) FinishSubmission(ctx context.Context, id int64, state, url string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE submissions SET state = ?, url = ? WHERE id = ?`, state, url, id)
	return err
}

// MarkPosted removes drafts that were posted to GitHub and marks the
// proposals they came from as "posted", in one transaction.
func (s *Store) MarkPosted(ctx context.Context, draftIDs []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range draftIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE proposals SET state = 'posted', draft_id = NULL WHERE draft_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE drafts SET posted_at = ? WHERE id = ?`, now(), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- recently opened PRs

// RecentPR is a PR opened in LGTMe, with what LGTMe holds for it.
type RecentPR struct {
	PRKey    string
	Title    string
	Author   string
	URL      string
	IsDraft  bool
	State    string // OPEN, CLOSED or MERGED; "" if not known yet
	OpenedAt time.Time
	Drafts   int // unsubmitted drafts
	Threads  int // AI threads
}

// TouchRecentPR records that a PR was opened now, with its latest details.
func (s *Store) TouchRecentPR(ctx context.Context, r RecentPR) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO recent_prs(pr_key, title, author, url, is_draft, state, opened_at) VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(pr_key) DO UPDATE SET title = excluded.title, author = excluded.author, url = excluded.url,
			is_draft = excluded.is_draft, state = excluded.state, opened_at = excluded.opened_at`,
		r.PRKey, r.Title, r.Author, r.URL, r.IsDraft, r.State, now())
	return err
}

// RecentPRs returns the most recently opened PRs, newest first.
func (s *Store) RecentPRs(ctx context.Context, limit int) ([]RecentPR, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.pr_key, r.title, r.author, r.url, r.is_draft, r.state, r.opened_at,
			(SELECT COUNT(*) FROM drafts d WHERE d.pr_key = r.pr_key AND d.posted_at IS NULL),
			(SELECT COUNT(*) FROM threads t WHERE t.pr_key = r.pr_key)
		FROM recent_prs r ORDER BY r.opened_at DESC, r.pr_key LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecentPR{}
	for rows.Next() {
		var r RecentPR
		var opened int64
		if err := rows.Scan(&r.PRKey, &r.Title, &r.Author, &r.URL, &r.IsDraft, &r.State, &opened, &r.Drafts, &r.Threads); err != nil {
			return nil, err
		}
		r.OpenedAt = time.UnixMilli(opened)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---- design reports

// DesignReport is a stored design overview. JSON is the report as the app
// built it; the store doesn't look inside.
type DesignReport struct {
	ID        int64
	PRKey     string
	HeadSHA   string
	ThreadID  int64 // 0 if it wasn't reported during a thread
	JSON      string
	CreatedAt time.Time
}

// PutDesignReport stores a PR's design overview for a head, replacing any
// earlier one for the same head.
func (s *Store) PutDesignReport(ctx context.Context, r DesignReport) (*DesignReport, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM design_reports WHERE pr_key = ? AND head_sha = ?`, r.PRKey, r.HeadSHA); err != nil {
		return nil, err
	}
	thread := sql.NullInt64{Int64: r.ThreadID, Valid: r.ThreadID != 0}
	created := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO design_reports(pr_key, head_sha, thread_id, json, created_at) VALUES(?, ?, ?, ?, ?)`,
		r.PRKey, r.HeadSHA, thread, r.JSON, created)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	r.ID, _ = res.LastInsertId()
	r.CreatedAt = time.UnixMilli(created)
	return &r, nil
}

// DesignReport returns a PR's design overview: the latest one for head if
// there is one, else the latest for any earlier head (the caller shows it as
// outdated). ErrNotFound if the PR has none.
func (s *Store) DesignReport(ctx context.Context, prKey, head string) (*DesignReport, error) {
	var r DesignReport
	var thread sql.NullInt64
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT id, pr_key, head_sha, thread_id, json, created_at FROM design_reports
		WHERE pr_key = ? ORDER BY head_sha = ? DESC, id DESC LIMIT 1`, prKey, head).
		Scan(&r.ID, &r.PRKey, &r.HeadSHA, &thread, &r.JSON, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ThreadID = thread.Int64
	r.CreatedAt = time.UnixMilli(created)
	return &r, nil
}
