// Package codexapp drives a local `codex app-server` process: JSON-RPC 2.0
// without the "jsonrpc" field, one JSON message per line over stdio
// (https://github.com/openai/codex/tree/main/codex-rs/app-server).
//
// LGTMe never talks to OpenAI directly: it runs the unmodified `codex`
// binary, which authenticates with whatever the user logged in with.
package codexapp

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
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

var (
	// ErrClosed is returned once the connection can no longer be used: the
	// process exited, was killed, or Close was called.
	ErrClosed = errors.New("codex app-server exited")
	// ErrNotFound is returned by Start when the CLI binary doesn't exist or
	// isn't on PATH. It wraps the underlying exec.ErrNotFound or
	// fs.ErrNotExist.
	ErrNotFound = errors.New("codex CLI not found")
)

const (
	// maxLineBytes caps one line of stdout. A longer line kills the process
	// instead of growing the buffer without bound.
	maxLineBytes = 32 << 20
	// maxQueued caps notifications nobody has read yet.
	maxQueued = 1 << 16
	// waitDelay bounds how long Wait waits for stderr to close after the
	// process exits (a grandchild may still hold it open).
	waitDelay = 5 * time.Second
)

// RPCError is a JSON-RPC error, sent or received.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

// Standard JSON-RPC error codes.
const (
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
)

// Notification is a message from the server without an id.
type Notification struct {
	Method string
	Params json.RawMessage
}

// Request is a request from the server (approvals and the like).
type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// Handler answers a server request. Each request runs on its own goroutine,
// so a handler may block (e.g. while a person decides); ctx is cancelled when
// the connection closes.
type Handler func(ctx context.Context, req Request) (result any, err *RPCError)

type Options struct {
	Binary string // defaults to "codex"
	Args   []string
	Dir    string   // working directory of the process
	Env    []string // nil inherits lgtme's environment
	// Handler answers server requests; nil answers every request with a
	// "method not found" error.
	Handler Handler
	// Observe, if set, sees every notification on the reader goroutine
	// before it is queued. It must not block.
	Observe func(Notification)
	Logger  *slog.Logger
	// StopGrace is each step of Close's escalation (stdin EOF, SIGTERM,
	// SIGKILL); default 5s.
	StopGrace time.Duration
}

// message is one line on the wire.
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

// Conn is one `codex app-server` process.
type Conn struct {
	opts Options
	log  *slog.Logger

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Closer
	stderr *tail

	// ctx is cancelled when the connection fails or closes; server request
	// handlers run under it.
	ctx    context.Context
	cancel context.CancelFunc

	exited chan struct{}
	err    error // set before exited is closed

	failMu  sync.Mutex
	failErr error // why the connection was failed, before the process exited

	writeMu sync.Mutex

	protocolWarned atomic.Bool

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan message
	queue   []Notification
	ready   chan struct{} // has a value when queue may be non-empty
}

// Start launches the server. The process lives until Close is called or it
// exits.
func Start(opts Options) (*Conn, error) {
	if opts.Binary == "" {
		opts.Binary = "codex"
	}
	if opts.StopGrace <= 0 {
		opts.StopGrace = 5 * time.Second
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

	// #nosec G204 -- Binary comes from lgtme's config or exec.LookPath, and the
	// arguments are built by lgtme, not taken from PR content.
	cmd := exec.Command(opts.Binary, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = opts.Env
	// Own process group so a terminal Ctrl-C aimed at lgtme doesn't kill Codex
	// mid-write, and so Close can signal Codex together with its tools.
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
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		opts:    opts,
		log:     log,
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  &tail{max: 16 << 10},
		ctx:     ctx,
		cancel:  cancel,
		exited:  make(chan struct{}),
		pending: map[int64]chan message{},
		ready:   make(chan struct{}, 1),
	}
	cmd.Stderr = c.stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start %s: %w", opts.Binary, err)
	}
	log.Info("codex app-server started", "pid", cmd.Process.Pid, "dir", opts.Dir)
	go c.readLoop(stdout)
	return c, nil
}

// Done is closed once the process has exited.
func (c *Conn) Done() <-chan struct{} { return c.exited }

// Err returns why the connection can no longer be used (nil while it can).
func (c *Conn) Err() error {
	select {
	case <-c.exited:
		return c.err
	default:
	}
	c.failMu.Lock()
	defer c.failMu.Unlock()
	return c.failErr
}

// fail marks the connection unusable. The first reason wins.
func (c *Conn) fail(err error) {
	c.failMu.Lock()
	if c.failErr == nil {
		c.failErr = err
	}
	c.failMu.Unlock()
	c.cancel()
}

// Kill marks the connection dead with err and SIGKILLs its process group.
func (c *Conn) Kill(err error) {
	c.log.Warn("killing codex", "reason", err)
	c.fail(err)
	c.signal(syscall.SIGKILL)
}

func (c *Conn) signal(sig syscall.Signal) {
	select {
	case <-c.exited:
		return
	default:
	}
	_ = syscall.Kill(-c.cmd.Process.Pid, sig)
}

// Stderr returns the last lines the process wrote to stderr.
func (c *Conn) Stderr() string { return c.stderr.String() }

func (c *Conn) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			c.handleLine(line)
		}
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		c.Kill(fmt.Errorf("%w: codex wrote an output line longer than %d bytes", ErrClosed, maxLineBytes))
	}
	// Nothing more will be read: unblock Wait if a grandchild holds stdout.
	waitErr := c.cmd.Wait()
	c.failMu.Lock()
	failed := c.failErr
	c.failMu.Unlock()
	switch {
	case failed != nil:
		c.err = failed
	case waitErr != nil:
		c.err = fmt.Errorf("%w: %v", ErrClosed, waitErr)
		if t := lastLines(c.stderr.String(), 5); t != "" {
			c.err = fmt.Errorf("%w: %s", c.err, t)
		}
	default:
		c.err = ErrClosed
	}
	c.log.Info("codex app-server exited", "err", c.err)
	c.cancel()
	close(c.exited)
	c.mu.Lock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	c.mu.Unlock()
	c.signalReady()
}

func (c *Conn) handleLine(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		c.protocolWarn("unparseable codex output", "err", err, "line", truncate(string(line), 300))
		return
	}
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method != "" && hasID:
		go c.serve(Request{ID: m.ID, Method: m.Method, Params: m.Params})
	case m.Method != "":
		n := Notification{Method: m.Method, Params: m.Params}
		if c.opts.Observe != nil {
			c.opts.Observe(n)
		}
		c.mu.Lock()
		over := len(c.queue) >= maxQueued
		if !over {
			c.queue = append(c.queue, n)
		}
		c.mu.Unlock()
		if over {
			c.Kill(fmt.Errorf("%w: more than %d unread codex notifications", ErrClosed, maxQueued))
			return
		}
		c.signalReady()
	case hasID:
		id, err := strconv.ParseInt(string(m.ID), 10, 64)
		if err != nil {
			c.protocolWarn("codex response with an unknown id", "id", string(m.ID))
			return
		}
		c.mu.Lock()
		ch, ok := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ok {
			ch <- m // buffered
		}
	case m.Error != nil:
		// An error that answers no request: Codex couldn't parse or route
		// something LGTMe sent. Nothing waits for it, so it's only logged.
		c.protocolWarn("codex reported a protocol error", "code", m.Error.Code, "message", m.Error.Message)
	default:
		c.protocolWarn("codex message without method or id", "line", truncate(string(line), 300))
	}
}

// protocolWarn logs malformed traffic: the first time as a warning, then at
// debug level, so a misbehaving server can't flood the log.
func (c *Conn) protocolWarn(msg string, args ...any) {
	if c.protocolWarned.CompareAndSwap(false, true) {
		c.log.Warn(msg+" (further protocol errors are logged at debug level)", args...)
		return
	}
	c.log.Debug(msg, args...)
}

func (c *Conn) signalReady() {
	select {
	case c.ready <- struct{}{}:
	default:
	}
}

// serve answers one server request.
func (c *Conn) serve(req Request) {
	var result any
	var rerr *RPCError
	if c.opts.Handler == nil {
		rerr = &RPCError{Code: CodeMethodNotFound, Message: "lgtme does not handle " + req.Method}
	} else {
		result, rerr = c.opts.Handler(c.ctx, req)
	}
	out := map[string]any{"id": req.ID}
	if rerr != nil {
		out["error"] = rerr
	} else {
		if result == nil {
			result = struct{}{}
		}
		out["result"] = result
	}
	if err := c.write(out); err != nil {
		c.log.Warn("couldn't answer codex request", "method", req.Method, "err", err)
	}
}

func (c *Conn) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.Err(); err != nil {
		return err
	}
	if _, err := c.stdin.Write(b); err != nil {
		// Part of the message may have been written; the stream can't be
		// trusted any more.
		err = fmt.Errorf("%w: write to codex: %v", ErrClosed, err)
		go c.Kill(err)
		return err
	}
	return nil
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	m := map[string]any{"method": method}
	if params != nil {
		m["params"] = params
	}
	return c.write(m)
}

// Call sends a request and waits for its response, decoding the result into
// result (if non-nil). An error response is returned as *RPCError. If the
// process exits first, the error wraps ErrClosed.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan message, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	m := map[string]any{"id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	if err := c.write(m); err != nil {
		forget()
		return err
	}
	select {
	case resp, ok := <-ch:
		if !ok {
			return c.closedErr()
		}
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, result); err != nil {
				return fmt.Errorf("codex %s: decode result: %w", method, err)
			}
		}
		return nil
	case <-c.exited:
		forget()
		return c.closedErr()
	case <-ctx.Done():
		forget()
		return ctx.Err()
	}
}

func (c *Conn) closedErr() error {
	if err := c.Err(); err != nil {
		return err
	}
	return ErrClosed
}

// Pop returns the oldest unread notification, if any.
func (c *Conn) Pop() (Notification, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) == 0 {
		return Notification{}, false
	}
	n := c.queue[0]
	c.queue[0] = Notification{}
	c.queue = c.queue[1:]
	if len(c.queue) > 0 {
		c.signalReady()
	}
	return n, true
}

// Ready receives a value when notifications may be waiting (call Pop until
// it reports none), and after the process exits.
func (c *Conn) Ready() <-chan struct{} { return c.ready }

// Close ends the connection: stdin EOF, then SIGTERM, then SIGKILL, both sent
// to the whole process group. Close always returns.
func (c *Conn) Close() error {
	c.fail(ErrClosed)
	// Writes can block on a full pipe, so they don't hold up the escalation.
	go func() {
		c.writeMu.Lock()
		_ = c.stdin.Close()
		c.writeMu.Unlock()
	}()
	if c.waitExit(c.opts.StopGrace) {
		return nil
	}
	c.signal(syscall.SIGTERM)
	if c.waitExit(c.opts.StopGrace) {
		return nil
	}
	c.signal(syscall.SIGKILL)
	if c.waitExit(c.opts.StopGrace) {
		return nil
	}
	// A process outside the group still holds stdout open: stop reading so
	// Wait can run (WaitDelay bounds it from there).
	c.log.Warn("codex's stdout is still open after SIGKILL; closing it")
	_ = c.stdout.Close()
	<-c.exited
	return nil
}

func (c *Conn) waitExit(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-c.exited:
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
