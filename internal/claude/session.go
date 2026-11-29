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
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

var (
	// ErrSessionNotFound is returned when resuming a session ID that Claude
	// Code no longer has on disk.
	ErrSessionNotFound = errors.New("claude session not found")
	// ErrClosed is returned once the session can no longer be used: the
	// process exited, was killed, or Close was called.
	ErrClosed = errors.New("claude process exited")
	// ErrBusy is returned when a turn is already running.
	ErrBusy = errors.New("claude is still answering the previous question")
	// ErrNotFound is returned by Start when the CLI binary doesn't exist or
	// isn't on PATH. It wraps the underlying exec.ErrNotFound or
	// fs.ErrNotExist.
	ErrNotFound = errors.New("claude CLI not found")
)

const (
	// maxLineBytes caps one line of stdout. A longer line kills the session
	// instead of growing the buffer without bound.
	maxLineBytes = 16 << 20
	// waitDelay bounds how long Wait waits for stderr to close after the
	// process exits (a grandchild may still hold it open).
	waitDelay = 5 * time.Second
	// interruptGrace is how long a turn waits for its result after an
	// interrupt before the process is killed.
	interruptGrace = 3 * time.Second
)

type Options struct {
	Binary    string // defaults to "claude"
	Dir       string // working directory of the process (LGTMe's agent home folder, never the PR worktree)
	SessionID string // UUID
	Resume    bool   // resume SessionID instead of creating it

	// PermissionPrompts is "none" (default: anything that would prompt is
	// denied) or "host" (prompts go to --permission-prompt-tool / the SDK host).
	PermissionPrompts string

	AppendSystemPrompt string
	PermissionMode     string // "" lets Claude Code decide
	AllowedTools       []string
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
	if o.AppendSystemPrompt != "" {
		a = append(a, "--append-system-prompt", o.AppendSystemPrompt)
	}
	if o.PermissionMode != "" {
		a = append(a, "--permission-mode", o.PermissionMode)
	}
	if len(o.AllowedTools) > 0 {
		a = append(a, "--allowedTools", strings.Join(o.AllowedTools, ","))
	}
	if o.Model != "" {
		a = append(a, "--model", o.Model)
	}
	return append(a, o.ExtraArgs...)
}

// Session is one long-lived `claude -p` process. Messages are written to its
// stdin as stream-json and events are read from its stdout.
//
// Once a turn is abandoned (the process ignores an interrupt) or the process
// exits, the session is dead: every later Turn returns an error wrapping
// ErrClosed, and the caller starts a new process with Resume to continue.
type Session struct {
	opts Options
	log  *slog.Logger

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Closer

	events chan Event
	exited chan struct{}
	err    error // set before exited is closed

	// closing is closed once nobody will read events any more (Close was
	// called or the process is being killed), so the reader never blocks.
	closing   chan struct{}
	closeOnce sync.Once
	failMu    sync.Mutex
	failErr   error // why closing was closed

	// interruptGrace is how long a turn waits for the result after an
	// interrupt before killing the process; stopGrace is each step of
	// Close's escalation (stdin EOF, SIGTERM, SIGKILL).
	interruptGrace time.Duration
	stopGrace      time.Duration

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
	if _, err := exec.LookPath(opts.Binary); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return nil, fmt.Errorf("start %s: %w", opts.Binary, err)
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
	// mid-write, and so Close can signal Claude together with its tools.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = waitDelay

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	s := &Session{
		opts:           opts,
		log:            log,
		cmd:            cmd,
		stdin:          stdin,
		stdout:         stdout,
		events:         make(chan Event, 1024),
		exited:         make(chan struct{}),
		closing:        make(chan struct{}),
		interruptGrace: interruptGrace,
		stopGrace:      5 * time.Second,
		stderr:         &tail{max: 16 << 10},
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

// Err returns why the session can no longer be used (nil while it can).
func (s *Session) Err() error {
	select {
	case <-s.exited:
		return s.err
	default:
	}
	s.failMu.Lock()
	defer s.failMu.Unlock()
	return s.failErr
}

// fail marks the session unusable and stops delivering events. The first
// reason wins.
func (s *Session) fail(err error) {
	s.failMu.Lock()
	if s.failErr == nil {
		s.failErr = err
	}
	s.failMu.Unlock()
	s.closeOnce.Do(func() { close(s.closing) })
}

// kill marks the session dead and SIGKILLs its process group.
func (s *Session) kill(err error) {
	s.log.Warn("killing claude", "reason", err)
	s.fail(err)
	s.signal(syscall.SIGKILL)
}

// signal sends sig to the process group, unless the process already exited.
func (s *Session) signal(sig syscall.Signal) {
	select {
	case <-s.exited:
		return
	default:
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, sig)
}

func (s *Session) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	for sc.Scan() {
		if line := sc.Bytes(); len(bytes.TrimSpace(line)) > 0 {
			s.handleLine(line)
		}
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		s.kill(fmt.Errorf("%w: claude wrote an output line longer than %d bytes", ErrClosed, maxLineBytes))
	}
	waitErr := s.cmd.Wait()
	stderr := s.stderr.String()
	s.failMu.Lock()
	failed := s.failErr
	s.failMu.Unlock()
	switch {
	case strings.Contains(stderr, "No conversation found"):
		s.err = ErrSessionNotFound
	case failed != nil:
		s.err = failed
	case waitErr != nil:
		s.err = fmt.Errorf("%w: %v", ErrClosed, waitErr)
		if tail := lastLines(stderr, 5); tail != "" {
			s.err = fmt.Errorf("%w: %s", s.err, tail)
		}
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
		// leave the CLI blocked waiting on an answer. Written from another
		// goroutine so a full stdin pipe can't stall the reader.
		s.log.Warn("unsupported control request from claude", "request", string(ev.Request))
		go func() {
			_ = s.writeJSON(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "error",
					"request_id": ev.RequestID,
					"error":      "lgtme does not handle this request",
				},
			})
		}()
		return
	case "control_response", "keep_alive":
		return
	}
	select {
	case s.events <- ev:
	case <-s.closing:
	}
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
// the turn to wind down; if it doesn't, the process is killed and Turn returns
// an error wrapping ErrClosed. A turn never returns while its result is still
// outstanding and the session is usable, so the next message can't land
// mid-turn.
func (s *Session) Turn(ctx context.Context, text string, onEvent func(Event)) (Event, error) {
	if !s.turnMu.TryLock() {
		return Event{}, ErrBusy
	}
	defer s.turnMu.Unlock()
	if err := s.Err(); err != nil {
		return Event{}, err
	}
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
		// Part of the message may have been written; the stream can't be
		// trusted any more.
		err = fmt.Errorf("%w: send to claude: %v", ErrClosed, err)
		s.kill(err)
		return Event{}, err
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
		case <-s.closing:
			return Event{}, s.Err()
		case <-done:
			s.log.Info("interrupting turn", "reason", ctx.Err())
			_ = s.Interrupt()
			done = nil
			deadline = time.After(s.interruptGrace)
		case <-deadline:
			err := fmt.Errorf("%w: claude did not stop within %s of an interrupt and was killed", ErrClosed, s.interruptGrace)
			s.kill(err)
			return Event{}, err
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

// Close ends the session: a running turn returns at once, then the process
// gets stdin EOF (after an interrupt if a turn was running), then SIGTERM, then
// SIGKILL, both sent to its whole process group. Close always returns.
func (s *Session) Close() error {
	busy := s.busy.Load()
	s.fail(ErrClosed)
	// Writes can block on a full pipe, so they don't hold up the escalation.
	go func() {
		if busy {
			_ = s.Interrupt()
		}
		s.writeMu.Lock()
		_ = s.stdin.Close()
		s.writeMu.Unlock()
	}()

	if s.waitExit(s.stopGrace) {
		return nil
	}
	s.signal(syscall.SIGTERM)
	if s.waitExit(s.stopGrace) {
		return nil
	}
	s.signal(syscall.SIGKILL)
	if s.waitExit(s.stopGrace) {
		return nil
	}
	// A process outside the group still holds stdout open: stop reading so
	// Wait can run (WaitDelay bounds it from there).
	s.log.Warn("claude's stdout is still open after SIGKILL; closing it")
	_ = s.stdout.Close()
	<-s.exited
	return nil
}

func (s *Session) waitExit(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.exited:
		return true
	case <-t.C:
		return false
	}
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

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
