// Package policy decides which agent tool calls run without asking: read-only
// inspection inside the PR worktree or the agent's folder is allowed, anything
// else asks the user, and writes outside those folders are denied.
//
// Evaluate is pure: paths are handled lexically (cleaned and joined, never
// looked up on disk), so symlinks are not followed.
package policy

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

// Decision is what happens to a tool call.
type Decision string

// The possible decisions.
const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

// Request is one tool call the agent wants to make.
type Request struct {
	// Tool is the agent's tool name: Bash, Read, Grep, Glob, LS, Edit, Write,
	// MultiEdit, NotebookEdit, WebFetch, WebSearch, mcp__<server>__<tool>, …
	Tool string
	// Input is the tool's input as sent by the agent.
	Input map[string]any
	// Worktree is the absolute path of the PR worktree (read-only inspection allowed).
	Worktree string
	// Home is the agent's working folder (reads allowed, writes ask). It is
	// also the agent's starting directory.
	Home string
}

// Verdict is the decision with a one-line Summary of the call for the UI and
// the Reason for the decision.
type Verdict struct {
	Decision Decision
	Reason   string
	Summary  string
}

const (
	reasonReadOnly     = "read-only command inside the allowed folders"
	reasonReadInside   = "reads inside the allowed folders"
	reasonWritesAsk    = "writes need your approval"
	reasonOwnTool      = "LGTMe's own tool"
	reasonOtherMCP     = "tools from other MCP servers need your approval"
	reasonNetwork      = "network access needs your approval"
	reasonSubAgent     = "sub-agents need your approval"
	reasonUnknownTool  = "unknown tool"
	reasonMissingPath  = "the tool call has no usable path"
	reasonBadPathInput = "a path input isn't a string"
	reasonTilde        = "the path uses ~ (your home folder), which is outside the allowed folders"
)

// Evaluate decides what to do with a tool call.
func Evaluate(r Request) Verdict {
	s := newScope(r)
	switch r.Tool {
	case "Bash":
		return s.bash()
	case "Read", "Grep", "Glob", "LS":
		return s.read()
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return s.write()
	case "WebFetch":
		return Verdict{Ask, reasonNetwork, "Fetch " + oneLine(str(r.Input, "url"))}
	case "WebSearch":
		return Verdict{Ask, reasonNetwork, "Search the web: " + oneLine(str(r.Input, "query"))}
	case "Task", "Agent":
		sum := "Start a sub-agent"
		if d := str(r.Input, "description"); d != "" {
			sum += ": " + oneLine(d)
		}
		return Verdict{Ask, reasonSubAgent, sum}
	}
	if server, tool, ok := mcpName(r.Tool); ok {
		sum := oneLine(fmt.Sprintf("Use %s tool %s", server, tool))
		if server == "lgtme" {
			return Verdict{Allow, reasonOwnTool, sum}
		}
		return Verdict{Ask, reasonOtherMCP, sum}
	}
	return Verdict{Ask, reasonUnknownTool, oneLine("Use " + r.Tool)}
}

// mcpName splits mcp__<server>__<tool>.
func mcpName(name string) (server, tool string, ok bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return "", "", false
	}
	server, tool, ok = strings.Cut(rest, "__")
	if !ok || server == "" || tool == "" {
		return "", "", false
	}
	return server, tool, true
}

// scope holds the allowed folders of one request.
type scope struct {
	req      Request
	worktree string // cleaned, or "" if unusable
	home     string // cleaned, or "" if unusable
}

func newScope(r Request) *scope {
	return &scope{req: r, worktree: cleanRoot(r.Worktree), home: cleanRoot(r.Home)}
}

// cleanRoot returns the cleaned absolute root, or "" if p can't be a root.
func cleanRoot(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// inside reports whether the cleaned absolute path p is within an allowed folder.
func (s *scope) inside(p string) bool {
	return within(s.worktree, p) || within(s.home, p)
}

// within reports whether p equals root or lies below it, comparing whole path
// segments (so /wt/pr does not contain /wt/pr-evil).
func within(root, p string) bool {
	if root == "" || !filepath.IsAbs(p) {
		return false
	}
	p = filepath.Clean(p)
	if p == root {
		return true
	}
	if root == string(filepath.Separator) {
		return true
	}
	return strings.HasPrefix(p, root+string(filepath.Separator))
}

// resolve makes p absolute against dir and cleans it. It returns "" when p is
// relative and there is no directory to resolve it against.
func resolve(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, p)
}

// display shortens an absolute path for a summary: worktree paths become
// <worktree name>/<rel>, agent-folder paths become relative.
func (s *scope) display(p string) string {
	if within(s.worktree, p) {
		rel, err := filepath.Rel(s.worktree, p)
		if err == nil {
			if rel == "." {
				return filepath.Base(s.worktree)
			}
			return filepath.Join(filepath.Base(s.worktree), rel)
		}
	}
	if within(s.home, p) {
		if rel, err := filepath.Rel(s.home, p); err == nil {
			return rel
		}
	}
	return p
}

// read handles Read, Grep, Glob and LS.
func (s *scope) read() Verdict {
	in := s.req.Input
	base := s.home
	var paths []string // resolved absolute paths to check
	var shown string

	keys := []string{"file_path", "path", "notebook_path"}
	for _, k := range keys {
		v, present := in[k]
		if !present || v == nil {
			continue
		}
		p, ok := v.(string)
		if !ok {
			return Verdict{Ask, reasonBadPathInput, s.readSummary("")}
		}
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "~") {
			return Verdict{Ask, reasonTilde, s.readSummary(p)}
		}
		abs := resolve(s.home, p)
		if abs == "" {
			return Verdict{Ask, reasonMissingPath, s.readSummary(p)}
		}
		paths = append(paths, abs)
		if k == "path" {
			base = abs
		}
		if shown == "" {
			shown = s.display(abs)
		}
	}
	if s.req.Tool == "Glob" {
		// A Glob pattern is relative to its path (or the working folder);
		// a pattern like ../../etc/* or /etc/* reaches outside it.
		if v, present := in["pattern"]; present && v != nil {
			pat, ok := v.(string)
			if !ok {
				return Verdict{Ask, reasonBadPathInput, s.readSummary("")}
			}
			if strings.HasPrefix(pat, "~") {
				return Verdict{Ask, reasonTilde, s.readSummary(shown)}
			}
			if pat != "" {
				abs := resolve(base, pat)
				if abs == "" {
					return Verdict{Ask, reasonMissingPath, s.readSummary(pat)}
				}
				paths = append(paths, abs)
			}
		}
	}
	if len(paths) == 0 {
		// No path means the working folder.
		if s.home == "" {
			return Verdict{Ask, reasonMissingPath, s.readSummary("")}
		}
		paths = append(paths, s.home)
	}
	sum := s.readSummary(shown)
	for _, p := range paths {
		if !s.inside(p) {
			return Verdict{Ask, "reads outside the allowed folders: " + p, sum}
		}
	}
	return Verdict{Allow, reasonReadInside, sum}
}

func (s *scope) readSummary(shown string) string {
	in := s.req.Input
	where := ""
	if shown != "" {
		where = " in " + shown
	}
	switch s.req.Tool {
	case "Read":
		if shown == "" {
			return "Read a file"
		}
		return oneLine("Read " + shown)
	case "Grep":
		return oneLine(fmt.Sprintf("Search for %q%s", str(in, "pattern"), where))
	case "Glob":
		return oneLine("Find files " + str(in, "pattern") + where)
	default: // LS
		if shown == "" {
			shown = "the working folder"
		}
		return oneLine("List " + shown)
	}
}

// write handles Edit, Write, MultiEdit and NotebookEdit.
func (s *scope) write() Verdict {
	verb := "Edit "
	switch s.req.Tool {
	case "Write":
		verb = "Write "
	case "NotebookEdit":
		verb = "Edit notebook "
	}
	key := "file_path"
	if s.req.Tool == "NotebookEdit" {
		key = "notebook_path"
	}
	v, present := s.req.Input[key]
	p, ok := v.(string)
	if !present || !ok || p == "" {
		return Verdict{Ask, reasonMissingPath, strings.TrimSpace(verb) + " a file"}
	}
	if strings.HasPrefix(p, "~") {
		// The agent may expand ~ to your home folder, which is outside.
		return Verdict{Deny, "writes outside the allowed folders are blocked: " + p, oneLine(verb + p)}
	}
	abs := resolve(s.home, p)
	if abs == "" {
		return Verdict{Ask, reasonMissingPath, oneLine(verb + p)}
	}
	sum := oneLine(verb + s.display(abs))
	if !s.inside(abs) {
		return Verdict{Deny, "writes outside the allowed folders are blocked: " + abs, sum}
	}
	return Verdict{Ask, reasonWritesAsk, sum}
}

// str returns in[key] if it is a string.
func str(in map[string]any, key string) string {
	s, _ := in[key].(string)
	return s
}

const maxSummary = 160

// oneLine collapses whitespace (including newlines) and shortens s for the UI.
func oneLine(s string) string {
	s = strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
	if r := []rune(s); len(r) > maxSummary {
		s = string(r[:maxSummary-1]) + "…"
	}
	return s
}
