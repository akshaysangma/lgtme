package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/gitenv"
	"github.com/akshaysangma/lgtme/internal/review/submit"
	"github.com/akshaysangma/lgtme/internal/store"
)

// Bridge returns the handler for the agent's MCP bridge calls.
func (a *App) Bridge() bridge.Handler { return bridgeHandler{a} }

type bridgeHandler struct{ a *App }

// workspaceFor returns the PR's checkout and agent folder; bridge calls only
// happen during turns, after the workspace is ready.
func (a *App) workspaceFor(session string) (*prState, string, string, error) {
	ps, err := a.byKey(session)
	if err != nil {
		return nil, "", "", err
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.checkout == nil || ps.home == nil {
		return nil, "", "", errors.New("the PR checkout isn't ready yet")
	}
	return ps, ps.checkout.Dir, ps.home.Dir, nil
}

func decision(allow bool, input map[string]any, message string) string {
	var b []byte
	if allow {
		if input == nil {
			input = map[string]any{}
		}
		b, _ = json.Marshal(map[string]any{"behavior": "allow", "updatedInput": input})
	} else {
		b, _ = json.Marshal(map[string]any{"behavior": "deny", "message": message})
	}
	return string(b)
}

var severities = map[string]bool{"blocker": true, "major": true, "minor": true, "nit": true}

func (h bridgeHandler) Approve(ctx context.Context, session string, args bridge.ApproveArgs) (string, error) {
	allow, msg := h.a.approve(ctx, session, args.ToolName, args.Input)
	return decision(allow, args.Input, msg), nil
}

func (h bridgeHandler) Propose(ctx context.Context, session string, args bridge.ProposeArgs) (string, error) {
	a := h.a
	ps, err := a.byKey(session)
	if err != nil {
		return "", err
	}
	sev := strings.ToLower(strings.TrimSpace(args.Severity))
	if !severities[sev] {
		return "", fmt.Errorf("severity must be one of blocker, major, minor, nit (got %q)", args.Severity)
	}
	body := strings.TrimSpace(args.Body)
	if body == "" || len(body) > 20000 {
		return "", errors.New("body must be non-empty and under 20,000 characters")
	}
	side := diff.Side(strings.ToUpper(strings.TrimSpace(args.Side)))
	an := diff.Anchor{Path: strings.TrimPrefix(args.Path, "./"), Side: side, Line: args.EndLine}
	if args.StartLine != 0 && args.StartLine != args.EndLine {
		an.StartSide, an.StartLine = side, args.StartLine
	}
	ps.mu.Lock()
	files, head := ps.files, ""
	if ps.meta != nil {
		head = ps.meta.HeadSHA
	}
	var threadID int64
	var msgID *int64
	if ps.current != nil {
		threadID = ps.current.threadID
		id := ps.current.msg.ID
		msgID = &id
	}
	ps.mu.Unlock()
	var agentAnchor *store.Anchor
	if err := diff.Validate(files, an, args.QuotedLine); err != nil {
		var ae *diff.AnchorError
		if moved, ok := diff.Reanchor(files, an, args.QuotedLine); ok {
			// The line number was a little off; the quoted text says where.
			given := toStoreAnchor(an)
			agentAnchor, an = &given, moved
		} else if errors.As(err, &ae) && ae.Suggest != nil {
			return "", fmt.Errorf("couldn't anchor the comment: %s. Did you mean %s side %s line %d? Call the tool again with the corrected anchor", ae.Reason, ae.Suggest.Path, ae.Suggest.Side, ae.Suggest.Line)
		} else {
			return "", fmt.Errorf("couldn't anchor the comment: %v. Anchor it to lines that appear in the PR's diff (see pr_diff)%s", err, diffRanges(files, an))
		}
	}
	sug, err := cleanSuggestion(args.Suggestion, anchoredLines(files, an))
	if errors.Is(err, errSuggestionTooLong) {
		return "", fmt.Errorf("suggestion is too long (at most %d lines): keep suggestions to small, exact fixes, or describe the change in body", maxSuggestionLines)
	}
	asText := ""
	if sug != "" && !submit.Suggestible(an) {
		// GitHub can't apply a suggestion here (removed lines): keep the fix as text.
		body = submit.WithSuggestionText(body, sug)
		sug, asText = "", " The suggestion is on removed lines, so GitHub can't apply it; it was added to the comment as text."
	}
	if threadID == 0 {
		t, err := a.cfg.Store.CreateThread(ctx, ps.key, "pr", nil)
		if err != nil {
			return "", err
		}
		threadID = t.ID
		ps.hub.publish("thread.upserted", t)
	}
	sa := toStoreAnchor(an)
	existing, err := a.cfg.Store.Proposals(ctx, ps.key)
	if err != nil {
		return "", err
	}
	for _, p := range existing {
		if p.Anchor == sa && p.Body == body && p.Suggestion == sug && p.State != "dismissed" {
			return fmt.Sprintf("Already proposed as P-%d; not added again.", p.ID), nil
		}
	}
	p, err := a.cfg.Store.AddProposal(ctx, store.Proposal{ThreadID: threadID, PRKey: ps.key, Anchor: sa, Severity: sev, Body: body,
		Evidence: strings.TrimSpace(args.Evidence), QuotedLine: args.QuotedLine, CommitSHA: head, MessageID: msgID, AgentAnchor: agentAnchor, Suggestion: sug, SideRemark: args.SideRemark})
	if err != nil {
		return "", err
	}
	ps.hub.publish("proposal.upserted", p)
	moved := ""
	if agentAnchor != nil {
		moved = fmt.Sprintf(" (line %d, where the quoted text is, not line %d)", an.Line, agentAnchor.Line)
	}
	return fmt.Sprintf("Recorded as proposal P-%d on %s line %d%s. The user will review it; don't repeat it or say it was posted.%s", p.ID, an.Path, an.Line, moved, asText), nil
}

const maxSuggestionLines = 50

var errSuggestionTooLong = errors.New("suggestion too long")

// cleanSuggestion normalises a suggested change: line endings, trailing
// newlines, and a code fence wrapped around the whole of it. anchored are the
// lines it replaces (nil if unknown): when they start or end with a fence
// line themselves (a code block in a Markdown file), the suggestion's fences
// are real code and are kept. Large suggestions are refused with
// errSuggestionTooLong: a suggestion should be a small, exact fix.
func cleanSuggestion(s string, anchored []string) (string, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if len(anchored) == 0 || fence(anchored[0]) == "" && fence(anchored[len(anchored)-1]) == "" {
		s = unwrapFence(s)
	}
	s = strings.TrimRight(s, "\n")
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	if strings.Count(s, "\n")+1 > maxSuggestionLines || len(s) > 20000 {
		return "", errSuggestionTooLong
	}
	return s, nil
}

// fence returns the fence a line opens or closes (a run of 3+ backticks or
// tildes, indented at most 3 spaces), or "".
func fence(line string) string {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || len(t) < 3 || t[0] != '`' && t[0] != '~' {
		return ""
	}
	n := len(t) - len(strings.TrimLeft(t, t[:1]))
	if n < 3 {
		return ""
	}
	return t[:n]
}

// unwrapFence removes a fence around the whole of s: the first line opens it,
// the last line closes it, and no line in between would close it first.
func unwrapFence(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) < 2 {
		return s
	}
	open := fence(lines[0])
	closes := func(l string) bool {
		f := fence(l)
		return f != "" && f[0] == open[0] && len(f) >= len(open) && strings.TrimSpace(l) == f
	}
	if open == "" || !closes(lines[len(lines)-1]) {
		return s
	}
	for _, l := range lines[1 : len(lines)-1] {
		if closes(l) {
			return s
		}
	}
	return strings.Join(lines[1:len(lines)-1], "\n")
}

// anchoredLines returns the text of the lines a suggestion on an anchor
// would replace (RIGHT lines start to end), or nil.
func anchoredLines(files []diff.File, an diff.Anchor) []string {
	if !submit.Suggestible(an) {
		return nil
	}
	start := an.StartLine
	if start == 0 {
		start = an.Line
	}
	for _, f := range files {
		if f.Path != an.Path {
			continue
		}
		var out []string
		for n := start; n <= an.Line; n++ {
			t, ok := f.LineText(diff.Right, n)
			if !ok {
				return nil
			}
			out = append(out, t)
		}
		return out
	}
	return nil
}

// diffRanges lists the lines of an anchor's file that can take a comment on
// its side, e.g. "; RIGHT lines of a.md in the diff: 1-6, 12-15".
func diffRanges(files []diff.File, an diff.Anchor) string {
	if an.Side != diff.Left && an.Side != diff.Right {
		return ""
	}
	for _, f := range files {
		if f.Path != an.Path {
			continue
		}
		var parts []string
		for _, h := range f.Hunks {
			lo, hi := 0, 0
			for _, l := range h.Lines {
				n := l.New
				if an.Side == diff.Left {
					n = l.Old
				}
				if n == 0 || (an.Side == diff.Right && l.Kind == diff.Del) || (an.Side == diff.Left && l.Kind == diff.Add) {
					continue
				}
				if lo == 0 {
					lo = n
				}
				hi = n
			}
			switch {
			case lo == 0:
			case lo == hi:
				parts = append(parts, strconv.Itoa(lo))
			default:
				parts = append(parts, fmt.Sprintf("%d-%d", lo, hi))
			}
		}
		if len(parts) == 0 || len(parts) > 50 {
			return ""
		}
		return fmt.Sprintf("; %s lines of %s in the diff: %s", an.Side, an.Path, strings.Join(parts, ", "))
	}
	return ""
}

const maxToolOutput = 256 << 10

func (h bridgeHandler) PRDiff(ctx context.Context, session string, args bridge.PRDiffArgs) (string, error) {
	ps, wt, _, err := h.a.workspaceFor(session)
	if err != nil {
		return "", err
	}
	ps.mu.Lock()
	mb := ps.checkout.MergeBase
	ps.mu.Unlock()
	gitArgs := []string{"-C", wt, "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv", mb, "HEAD"}
	if args.Path != "" {
		p := filepath.Clean(args.Path)
		if !filepath.IsLocal(p) {
			return "", errors.New("path must be relative to the repository root")
		}
		gitArgs = append(gitArgs, "--", p)
	}
	cmd := exec.CommandContext(ctx, "git", gitArgs...) // #nosec G204 -- fixed binary; path validated as local
	cmd.Env = gitenv.With(os.Environ(), gitenv.Hardening...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("git diff failed: %v", err)
	}
	// Read at most one byte past the limit, then stop git: a huge diff is
	// never held in memory.
	out, rerr := io.ReadAll(io.LimitReader(stdout, maxToolOutput+1))
	truncated := len(out) > maxToolOutput
	if truncated {
		_ = cmd.Process.Kill()
	}
	werr := cmd.Wait()
	if rerr != nil || werr != nil && !truncated {
		return "", fmt.Errorf("git diff failed: %v", errors.Join(rerr, werr))
	}
	if truncated {
		return string(out[:maxToolOutput]) + "\n[diff truncated; ask for a single file with path]", nil
	}
	if len(out) == 0 {
		return "No changes.", nil
	}
	return string(out), nil
}

func (h bridgeHandler) PRFile(ctx context.Context, session string, args bridge.PRFileArgs) (string, error) {
	_, wt, _, err := h.a.workspaceFor(session)
	if err != nil {
		return "", err
	}
	p := filepath.Clean(args.Path)
	if !filepath.IsLocal(p) {
		return "", errors.New("path must be relative to the repository root")
	}
	// os.Root confines access to the worktree, including through symlinks.
	root, err := os.OpenRoot(wt)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(p)
	if err != nil {
		return "", fmt.Errorf("can't open %s in the PR: %v", p, err)
	}
	defer f.Close()
	var b strings.Builder
	sc := bufio.NewScanner(io.LimitReader(f, 4<<20))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		if args.StartLine > 0 && n < args.StartLine {
			continue
		}
		if args.EndLine > 0 && n > args.EndLine {
			break
		}
		fmt.Fprintf(&b, "%6d  %s\n", n, sc.Text())
		if b.Len() > maxToolOutput {
			b.WriteString("[file truncated; ask for a line range]\n")
			break
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("can't read %s: %v", p, err)
	}
	if b.Len() == 0 {
		return "(no lines in that range)", nil
	}
	return b.String(), nil
}
