// Package claude drives a local Claude Code CLI process in stream-json mode.
//
// lgtme never talks to the Anthropic API directly: it runs the unmodified
// `claude` binary, which authenticates with whatever the user logged in with
// (Claude subscription or API key).
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var (
	// ErrSessionNotFound is returned when resuming a session ID that Claude
	// Code no longer has on disk.
	ErrSessionNotFound = errors.New("claude session not found")
	// ErrClosed is returned when the process has exited.
	ErrClosed = errors.New("claude process exited")
	// ErrBusy is returned when a turn is already running.
	ErrBusy = errors.New("claude is still answering the previous question")
)

type Options struct {
	Binary    string // defaults to "claude"
	Dir       string // working directory (the PR worktree)
	SessionID string // UUID
	Resume    bool   // resume SessionID instead of creating it
	Name      string // display name for /resume pickers

	// PermissionPrompts is "none" (default: anything that would prompt is
	// denied) or "host" (prompts go to --permission-prompt-tool / the SDK host).
	PermissionPrompts string

	// SettingSources limits which settings files load. lgtme uses "user" for
	// untrusted PR checkouts so repo-provided hooks and MCP servers never run.
	SettingSources string

	AppendSystemPrompt string
	PermissionMode     string // "" lets Claude Code decide
	AllowedTools       []string
	DisallowedTools    []string
	AddDirs            []string
	Model              string
	ExtraArgs          []string

	Logger *slog.Logger
}

func (o Options) args() []string {
	a := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
	}
	// Default: no human is attached to stdin, so anything that would need an
	// approval prompt is denied instead of hanging the session.
	prompts := o.PermissionPrompts
	if prompts == "" {
		prompts = "none"
	}
	a = append(a, "--permission-prompts", prompts)
	if o.Resume {
		a = append(a, "--resume", o.SessionID)
	} else {
		a = append(a, "--session-id", o.SessionID)
	}
	if o.Name != "" {
		a = append(a, "--name", o.Name)
	}
	if o.SettingSources != "" {
		a = append(a, "--setting-sources", o.SettingSources)
	}
	if o.AppendSystemPrompt != "" {
		a = append(a, "--append-system-prompt", o.AppendSystemPrompt)
	}
	if o.PermissionMode != "" {
		a = append(a, "--permission-mode", o.PermissionMode)
	}
	if len(o.AllowedTools) > 0 {
		a = append(a, "--allowedTools", strings.Join(o.AllowedTools, ","))
	}
	if len(o.DisallowedTools) > 0 {
		a = append(a, "--disallowedTools", strings.Join(o.DisallowedTools, ","))
	}
	for _, d := range o.AddDirs {
		a = append(a, "--add-dir", d)
	}
	if o.Model != "" {
		a = append(a, "--model", o.Model)
	}
	return append(a, o.ExtraArgs...)
}

// Session is one long-lived `claude -p` process. Messages are written to its
// stdin as stream-json and events are read from its stdout.
type Session struct {
	opts Options
	log  *slog.Logger

	cmd   *exec.Cmd
	stdin io.WriteCloser

	events chan Event
	exited chan struct{}
	err    error // set before exited is closed

	stderr  *tail
	writeMu sync.Mutex
	turnMu  sync.Mutex
	reqSeq  atomic.Int64
	busy    atomic.Bool
}

// Start launches the CLI. The process lives until Close is called or it exits.
func Start(opts Options) (*Session, error) {
	if opts.Binary == "" {
		opts.Binary = "claude"
	}
	if opts.SessionID == "" {
		return nil, errors.New("claude: SessionID is required")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	log = log.With("session", opts.SessionID)

	// #nosec G204 -- Binary comes from lgtme's config or exec.LookPath, and the
	// arguments are built by args(), not taken from PR content.
	cmd := exec.Command(opts.Binary, opts.args()...)
	cmd.Dir = opts.Dir
	cmd.Env = AgentEnv(os.Environ())
	// Own process group so a terminal Ctrl-C aimed at lgtme doesn't kill Claude
	// mid-write; lgtme interrupts and stops it explicitly.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	s := &Session{
		opts:   opts,
		log:    log,
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan Event, 1024),
		exited: make(chan struct{}),
		stderr: &tail{max: 16 << 10},
	}
	cmd.Stderr = s.stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", opts.Binary, err)
	}
	log.Info("claude started", "pid", cmd.Process.Pid, "resume", opts.Resume, "dir", opts.Dir)
	go s.readLoop(stdout)
	return s, nil
}

func (s *Session) ID() string { return s.opts.SessionID }

// Busy reports whether a turn is in progress.
func (s *Session) Busy() bool { return s.busy.Load() }

// Exited is closed when the process has exited.
func (s *Session) Exited() <-chan struct{} { return s.exited }

// Err returns why the process exited (nil while running).
func (s *Session) Err() error {
	select {
	case <-s.exited:
		return s.err
	default:
		return nil
	}
}

func (s *Session) readLoop(stdout io.Reader) {
	r := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			s.handleLine(line)
		}
		if err != nil {
			break
		}
	}
	waitErr := s.cmd.Wait()
	stderr := s.stderr.String()
	switch {
	case strings.Contains(stderr, "No conversation found"):
		s.err = ErrSessionNotFound
	case waitErr != nil:
		s.err = fmt.Errorf("%w: %v: %s", ErrClosed, waitErr, lastLines(stderr, 5))
	default:
		s.err = ErrClosed
	}
	s.log.Info("claude exited", "err", s.err)
	close(s.exited)
	close(s.events)
}

func (s *Session) handleLine(line []byte) {
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil {
		s.log.Warn("unparseable claude output", "err", err, "line", truncate(string(line), 300))
		return
	}
	ev.Raw = append(json.RawMessage(nil), bytes.TrimSpace(line)...)

	switch ev.Type {
	case "control_request":
		// With --permission-prompts none nothing should ask us, but never
		// leave the CLI blocked waiting on an answer.
		s.log.Warn("unsupported control request from claude", "request", string(ev.Request))
		_ = s.writeJSON(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "error",
				"request_id": ev.RequestID,
				"error":      "lgtme does not handle this request",
			},
		})
		return
	case "control_response", "keep_alive":
		return
	}
	s.events <- ev
}

func (s *Session) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.exited:
		return s.err
	default:
	}
	_, err = s.stdin.Write(b)
	return err
}

// Interrupt asks Claude to stop the current turn. The turn still ends with a
// result event.
func (s *Session) Interrupt() error {
	id := fmt.Sprintf("lgtme-%d", s.reqSeq.Add(1))
	return s.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": id,
		"request":    map[string]any{"subtype": "interrupt"},
	})
}

// Turn sends one user message and calls onEvent for every event until the
// turn's result arrives. Cancelling ctx interrupts Claude and waits briefly for
// the turn to wind down.
func (s *Session) Turn(ctx context.Context, text string, onEvent func(Event)) (Event, error) {
	if !s.turnMu.TryLock() {
		return Event{}, ErrBusy
	}
	defer s.turnMu.Unlock()
	s.busy.Store(true)
	defer s.busy.Store(false)

	s.drainStale()

	msg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
		"parent_tool_use_id": nil,
	}
	if err := s.writeJSON(msg); err != nil {
		if e := s.Err(); e != nil {
			return Event{}, e
		}
		return Event{}, fmt.Errorf("send to claude: %w", err)
	}

	done := ctx.Done()
	var deadline <-chan time.Time
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return Event{}, s.Err()
			}
			if onEvent != nil {
				onEvent(ev)
			}
			if ev.Type == "result" {
				if ctx.Err() != nil {
					return ev, ctx.Err()
				}
				if ev.IsError && ev.NumTurns == 0 {
					// Startup failures (e.g. resuming a missing session) emit an
					// error result and then exit; the reason is only on stderr.
					select {
					case <-s.exited:
						if errors.Is(s.err, ErrSessionNotFound) {
							return ev, ErrSessionNotFound
						}
					case <-time.After(2 * time.Second):
					}
				}
				return ev, nil
			}
		case <-done:
			s.log.Info("interrupting turn", "reason", ctx.Err())
			_ = s.Interrupt()
			done = nil
			deadline = time.After(15 * time.Second)
		case <-deadline:
			return Event{}, fmt.Errorf("claude did not stop after interrupt: %w", ctx.Err())
		}
	}
}

// drainStale discards events produced between turns (e.g. background task
// notifications) so they aren't attributed to the next question.
func (s *Session) drainStale() {
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return
			}
			s.log.Debug("discarding event between turns", "type", ev.Type, "subtype", ev.Subtype)
		default:
			return
		}
	}
}

// Close ends the session gracefully: close stdin, then SIGTERM, then SIGKILL.
func (s *Session) Close() error {
	if s.busy.Load() {
		_ = s.Interrupt()
	}
	s.writeMu.Lock()
	_ = s.stdin.Close()
	s.writeMu.Unlock()

	select {
	case <-s.exited:
		return nil
	case <-time.After(5 * time.Second):
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.exited:
		return nil
	case <-time.After(5 * time.Second):
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	<-s.exited
	return nil
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
