// Package acp is a small client for the Agent Client Protocol
// (https://agentclientprotocol.com): JSON-RPC 2.0 over an agent process's
// stdin and stdout, one JSON message per line. LGTMe is the client; the agent
// (`opencode acp`, `gemini --acp`, …) is the server.
//
// The client covers what LGTMe needs: initialize, session/new, session/load
// and session/resume, session/prompt with streamed session/update
// notifications, session/cancel, session/request_permission, and switching
// models (session/set_config_option, or the unstable session/set_model). Other
// requests from the agent (file system, terminals) are refused: LGTMe doesn't
// advertise them.
package acp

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
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// ProtocolVersion is the ACP version LGTMe speaks.
const ProtocolVersion = 1

var (
	// ErrNotFound is returned by Start when the agent binary doesn't exist or
	// isn't on PATH. It wraps exec.ErrNotFound or fs.ErrNotExist.
	ErrNotFound = errors.New("agent CLI not found")
	// ErrExited is returned once the agent process has exited or was killed.
	ErrExited = errors.New("agent process exited")
)

// JSON-RPC error codes used by ACP agents.
const (
	CodeInvalidParams  = -32602
	CodeMethodNotFound = -32601
	CodeAuthRequired   = -32000
)

const (
	maxLineBytes = 16 << 20
	waitDelay    = 5 * time.Second
)

// RPCError is a JSON-RPC error returned by the agent.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("%s (code %d, %s)", e.Message, e.Code, truncate(string(e.Data), 300))
	}
	return fmt.Sprintf("%s (code %d)", e.Message, e.Code)
}

// Options configure the agent process.
type Options struct {
	Binary string   // agent CLI, e.g. "opencode"
	Args   []string // e.g. ["acp"]
	Dir    string   // working directory of the process
	Env    []string // full environment of the process
	Logger *slog.Logger

	// Permission answers session/request_permission. It runs on its own
	// goroutine and may block (e.g. while the user decides). Nil cancels
	// every request.
	Permission func(PermissionRequest) PermissionOutcome

	// StopGrace is each step of Close's escalation (stdin EOF, SIGTERM,
	// SIGKILL). Default 3 s.
	StopGrace time.Duration
}

// Client is one running agent process.
type Client struct {
	opts Options
	log  *slog.Logger
	cmd  *exec.Cmd

	stdin   io.WriteCloser
	stdout  io.Closer
	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan response
	subs    map[string]func(Update)

	exited    chan struct{}
	err       error // why the process ended; set before exited is closed
	closeOnce sync.Once
	stderr    *tail
}

type response struct {
	result json.RawMessage
	err    *RPCError
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Start launches the agent process. It lives until Close is called or it exits.
func Start(opts Options) (*Client, error) {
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
	if opts.StopGrace == 0 {
		opts.StopGrace = 3 * time.Second
	}
	// #nosec G204 -- the binary comes from LGTMe's config or PATH; arguments
	// are fixed by the adapter, never taken from PR content.
	cmd := exec.Command(opts.Binary, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = opts.Env
	// Own process group: a terminal Ctrl-C aimed at LGTMe doesn't hit the
	// agent mid-write, and Close can stop the agent together with its tools.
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
	c := &Client{
		opts:    opts,
		log:     log,
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		pending: map[int64]chan response{},
		subs:    map[string]func(Update){},
		exited:  make(chan struct{}),
		stderr:  &tail{max: 16 << 10},
	}
	cmd.Stderr = c.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", opts.Binary, err)
	}
	log.Info("agent started", "bin", opts.Binary, "pid", cmd.Process.Pid, "dir", opts.Dir)
	go c.readLoop(stdout)
	return c, nil
}

// Done is closed when the process has exited.
func (c *Client) Done() <-chan struct{} { return c.exited }

// Err returns why the process exited (nil while it runs).
func (c *Client) Err() error {
	select {
	case <-c.exited:
		return c.err
	default:
		return nil
	}
}

func (c *Client) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	for sc.Scan() {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			c.handle(line)
		}
	}
	tooLong := errors.Is(sc.Err(), bufio.ErrTooLong)
	if tooLong {
		c.signal(syscall.SIGKILL)
	}
	waitErr := c.cmd.Wait()
	switch {
	case tooLong:
		c.err = fmt.Errorf("%w: the agent wrote a line longer than %d bytes and was killed", ErrExited, maxLineBytes)
	case waitErr != nil:
		c.err = fmt.Errorf("%w: %v", ErrExited, waitErr)
		if t := lastLines(c.stderr.String(), 5); t != "" {
			c.err = fmt.Errorf("%w: %s", c.err, t)
		}
	default:
		c.err = ErrExited
	}
	c.log.Info("agent exited", "err", c.err)
	close(c.exited)
}

func (c *Client) handle(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		c.log.Warn("unparseable agent output", "err", err, "line", truncate(string(line), 300))
		return
	}
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method != "" && hasID:
		// Requests are answered on their own goroutine: a permission prompt
		// can wait minutes, and the reader must keep going.
		go c.serveRequest(m)
	case m.Method != "":
		if m.Method == "session/update" {
			c.dispatchUpdate(m.Params)
		}
	case hasID:
		var id int64
		if err := json.Unmarshal(m.ID, &id); err != nil {
			return
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- response{result: m.Result, err: m.Error}
		}
	}
}

func (c *Client) serveRequest(m message) {
	var result any
	var rpcErr *RPCError
	switch m.Method {
	case "session/request_permission":
		var req PermissionRequest
		if err := json.Unmarshal(m.Params, &req); err != nil {
			rpcErr = &RPCError{Code: CodeInvalidParams, Message: "invalid params"}
			break
		}
		out := PermissionOutcome{Outcome: "cancelled"}
		if c.opts.Permission != nil {
			out = c.opts.Permission(req)
		}
		result = map[string]any{"outcome": out}
	default:
		rpcErr = &RPCError{Code: CodeMethodNotFound, Message: "method not supported by LGTMe: " + m.Method}
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
	if rpcErr != nil {
		reply["error"] = rpcErr
	} else {
		reply["result"] = result
	}
	if err := c.write(reply); err != nil {
		c.log.Debug("reply to agent request", "method", m.Method, "err", err)
	}
}

func (c *Client) dispatchUpdate(params json.RawMessage) {
	var n struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &n) != nil {
		return
	}
	u, err := parseUpdate(n.SessionID, n.Update)
	if err != nil {
		c.log.Debug("unparseable session update", "err", err)
		return
	}
	c.mu.Lock()
	f := c.subs[n.SessionID]
	c.mu.Unlock()
	if f != nil {
		f(u)
	}
}

// Subscribe delivers a session's updates to f (on the reader goroutine, so
// f must not block) until the returned function is called. One subscriber
// per session; a new one replaces the old.
func (c *Client) Subscribe(sessionID string, f func(Update)) func() {
	c.mu.Lock()
	c.subs[sessionID] = f
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.subs, sessionID)
		c.mu.Unlock()
	}
}

func (c *Client) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.exited:
		return c.err
	default:
	}
	_, err = c.stdin.Write(b)
	return err
}

// Call sends a request and decodes the result into out (if non-nil). It
// returns an *RPCError for an error response, ctx's error if ctx ends
// first (the request is abandoned, not cancelled), or an error wrapping
// ErrExited if the process ends.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan response, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	drop := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		drop()
		if e := c.Err(); e != nil {
			return e
		}
		return fmt.Errorf("%w: write %s: %v", ErrExited, method, err)
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if out != nil && len(r.result) > 0 {
			if err := json.Unmarshal(r.result, out); err != nil {
				return fmt.Errorf("decode %s result: %w", method, err)
			}
		}
		return nil
	case <-c.exited:
		drop()
		return c.err
	case <-ctx.Done():
		drop()
		return ctx.Err()
	}
}

// Notify sends a notification (no response).
func (c *Client) Notify(method string, params any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// ---- protocol methods

// InitializeResult is the agent's answer to initialize.
type InitializeResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession         bool                       `json:"loadSession"`
		SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	AgentInfo struct {
		Name    string `json:"name"`
		Title   string `json:"title"`
		Version string `json:"version"`
	} `json:"agentInfo"`
}

// Supports reports whether sessionCapabilities advertises name (e.g.
// "resume", "additionalDirectories").
func (r InitializeResult) Supports(name string) bool {
	v, ok := r.AgentCapabilities.SessionCapabilities[name]
	return ok && string(v) != "null" && string(v) != "false"
}

// Initialize negotiates the protocol. LGTMe offers no file system or
// terminal: the agent uses its own tools, which go through permissions.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	var r InitializeResult
	err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]any{"name": "lgtme", "title": "LGTMe"},
	}, &r)
	if err == nil && r.ProtocolVersion != ProtocolVersion {
		err = fmt.Errorf("the agent speaks ACP version %d; LGTMe needs version %d", r.ProtocolVersion, ProtocolVersion)
	}
	return r, err
}

// EnvVar is an environment variable for an MCP server.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServer is a stdio MCP server the agent should start for the session.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []EnvVar `json:"env"`
}

// SessionParams are the parameters of session/new, session/load and
// session/resume (SessionID is empty for session/new).
type SessionParams struct {
	SessionID             string      `json:"sessionId,omitempty"`
	Cwd                   string      `json:"cwd"`
	AdditionalDirectories []string    `json:"additionalDirectories,omitempty"`
	MCPServers            []MCPServer `json:"mcpServers"`
}

// NewSession creates a session.
func (c *Client) NewSession(ctx context.Context, p SessionParams) (SessionInfo, error) {
	if p.MCPServers == nil {
		p.MCPServers = []MCPServer{}
	}
	var r SessionInfo
	if err := c.Call(ctx, "session/new", p, &r); err != nil {
		return SessionInfo{}, err
	}
	if r.SessionID == "" {
		return SessionInfo{}, errors.New("the agent returned no session id")
	}
	return r, nil
}

// ResumeSession reopens a session: session/resume (no history replay) or,
// with load, session/load (the agent replays the history as updates, which
// are dropped unless someone subscribed). The result's SessionID is p's.
func (c *Client) ResumeSession(ctx context.Context, p SessionParams, load bool) (SessionInfo, error) {
	if p.MCPServers == nil {
		p.MCPServers = []MCPServer{}
	}
	method := "session/resume"
	if load {
		method = "session/load"
	}
	var r SessionInfo
	if err := c.Call(ctx, method, p, &r); err != nil {
		return SessionInfo{}, err
	}
	r.SessionID = p.SessionID
	return r, nil
}

// SetConfigOption changes a session config option
// (session/set_config_option) and returns the complete new list.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]ConfigOption, error) {
	var r struct {
		ConfigOptions []ConfigOption `json:"configOptions"`
	}
	err := c.Call(ctx, "session/set_config_option", map[string]any{"sessionId": sessionID, "configId": configID, "value": value}, &r)
	return r.ConfigOptions, err
}

// SetModel switches a session's model with the unstable session/set_model
// (Gemini CLI; agents that offer configOptions use SetConfigOption).
func (c *Client) SetModel(ctx context.Context, sessionID, modelID string) error {
	return c.Call(ctx, "session/set_model", map[string]any{"sessionId": sessionID, "modelId": modelID}, nil)
}

// ContentBlock is a piece of a prompt.
type ContentBlock struct {
	Type        string       `json:"type"`
	Text        string       `json:"text,omitempty"`
	Annotations *Annotations `json:"annotations,omitempty"`
}

// Annotations say who a content block is for.
type Annotations struct {
	Audience []string `json:"audience,omitempty"` // "user", "assistant"
}

// PromptResult ends a turn.
type PromptResult struct {
	StopReason string `json:"stopReason"` // end_turn, max_tokens, max_turn_requests, refusal, cancelled
}

// Prompt sends a user message and returns when the turn ends. Updates for
// the session arrive through Subscribe meanwhile. Cancelling ctx only
// abandons the wait; send Cancel to ask the agent to stop.
func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock) (PromptResult, error) {
	var r PromptResult
	err := c.Call(ctx, "session/prompt", map[string]any{"sessionId": sessionID, "prompt": blocks}, &r)
	return r, err
}

// Cancel asks the agent to stop the session's running turn (a
// notification; the prompt then ends with stopReason "cancelled").
func (c *Client) Cancel(sessionID string) error {
	return c.Notify("session/cancel", map[string]any{"sessionId": sessionID})
}

// Close ends the process: stdin EOF, then SIGTERM, then SIGKILL to its
// process group, each after StopGrace. Close always returns.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		go func() {
			c.writeMu.Lock()
			_ = c.stdin.Close()
			c.writeMu.Unlock()
		}()
		if c.waitExit(c.opts.StopGrace) {
			return
		}
		c.signal(syscall.SIGTERM)
		if c.waitExit(c.opts.StopGrace) {
			return
		}
		c.signal(syscall.SIGKILL)
		if c.waitExit(c.opts.StopGrace) {
			return
		}
		c.log.Warn("agent stdout still open after SIGKILL; closing it")
		_ = c.stdout.Close()
		<-c.exited
	})
	<-c.exited
	return nil
}

// Kill stops the process group at once.
func (c *Client) Kill() {
	c.signal(syscall.SIGKILL)
}

func (c *Client) signal(sig syscall.Signal) {
	select {
	case <-c.exited:
		return
	default:
	}
	_ = syscall.Kill(-c.cmd.Process.Pid, sig)
}

func (c *Client) waitExit(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-c.exited:
		return true
	case <-t.C:
		return false
	}
}

// ---- helpers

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
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
