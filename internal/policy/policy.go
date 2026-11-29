// Package policy decides which agent tool calls run without asking: read-only
// inspection inside the PR worktree or the agent's folder is allowed, anything
// else asks the user, and writes outside those folders are denied.
//
// Evaluate is pure: paths are handled lexically (cleaned and joined, never
// looked up on disk), so symlinks are not followed. That is safe because the
// PR's symlinks never reach the disk: the workspace checks PRs out with
// core.symlinks=false, which writes each link as a small file holding its
// target. Symlinks in the agent's folder are the user's own.
package policy

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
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
	// Input is the tool's input as sent by the agent. Read, Edit and Write
	// also accept "file_paths", a list of every file the call touches (for
	// agents whose single call can touch several files); each is checked,
	// and the summary and detail name them all.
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
	// Detail is what the user should see before approving: the whole
	// command, the path and (the start of) the content written, the URL or
	// query, or the tool's input as JSON.
	Detail string
	// RunsCode is set for shell commands that aren't read-only, which may
	// run code from the PR (tests, builds, scripts).
	RunsCode bool
	// Unseen is set when LGTMe can't see what the call will do: the agent
	// sent no input (OpenCode's and Gemini CLI's calls to MCP tools may
	// come without arguments), or marked it with InputUnseen. Such a call
	// may only be allowed once: allowing it "for the PR" would allow it
	// with any input.
	Unseen bool
}

// InputUnseen is an input key an agent harness sets (to true) when it passes
// on a call whose real input it couldn't see; everything else in that input
// is only the agent's description of the call.
const InputUnseen = "lgtme_input_unseen"

func verdict(d Decision, reason, summary string) Verdict {
	return Verdict{Decision: d, Reason: reason, Summary: summary}
}

const (
	reasonReadOnly     = "read-only command inside the allowed folders"
	reasonReadInside   = "reads inside the allowed folders"
	reasonWritesAsk    = "writes need your approval"
	reasonOwnTool      = "LGTMe's own tool"
	reasonApproveTool  = "LGTMe's permission check is only for the agent itself"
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
	v := evaluate(r)
	v.Detail = detail(r)
	v.Unseen = unseen(r)
	return v
}

// unseen reports whether the call carries nothing that shows what it does:
// no input besides a free-text description, or a harness's InputUnseen mark.
func unseen(r Request) bool {
	if b, _ := r.Input[InputUnseen].(bool); b {
		return true
	}
	switch r.Tool {
	case "Bash":
		return strings.TrimSpace(str(r.Input, "command")) == ""
	case "WebFetch":
		return strings.TrimSpace(str(r.Input, "url")) == ""
	case "WebSearch":
		return strings.TrimSpace(str(r.Input, "query")) == ""
	}
	for k := range r.Input {
		if k != "description" && k != InputUnseen {
			return false
		}
	}
	return true
}

func evaluate(r Request) Verdict {
	s := newScope(r)
	switch r.Tool {
	case "Bash":
		return s.bash()
	case "Read", "Grep", "Glob", "LS":
		return s.read()
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return s.write()
	case "WebFetch":
		return verdict(Ask, reasonNetwork, "Fetch "+oneLine(str(r.Input, "url")))
	case "WebSearch":
		return verdict(Ask, reasonNetwork, "Search the web: "+oneLine(str(r.Input, "query")))
	case "Task", "Agent":
		sum := "Start a sub-agent"
		if d := str(r.Input, "description"); d != "" {
			sum += ": " + oneLine(d)
		}
		return verdict(Ask, reasonSubAgent, sum)
	}
	if server, tool, ok := mcpName(r.Tool); ok {
		sum := oneLine(fmt.Sprintf("Use %s tool %s", server, tool))
		if server == "lgtme" {
			switch tool {
			case "propose_comment", "pr_diff", "pr_file", "report_design":
				return verdict(Allow, reasonOwnTool, sum)
			case "approve":
				// Called directly, it would show the user a fake prompt.
				return verdict(Deny, reasonApproveTool, sum)
			}
			return verdict(Ask, reasonUnknownTool, sum)
		}
		return verdict(Ask, reasonOtherMCP, sum)
	}
	return verdict(Ask, reasonUnknownTool, oneLine("Use "+r.Tool))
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
	// anyPath makes shell path checks pass, to tell commands that are
	// read-only but reach outside the folders from ones that run code.
	anyPath bool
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

// shellInside is inside for paths in shell commands, which anyPath relaxes.
func (s *scope) shellInside(p string) bool {
	return s.anyPath || s.inside(p)
}

// isRoot reports whether the cleaned absolute path p is the worktree or the
// agent's folder itself.
func (s *scope) isRoot(p string) bool {
	return p != "" && (p == s.worktree || p == s.home)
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
			return verdict(Ask, reasonBadPathInput, s.readSummary(""))
		}
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "~") {
			return verdict(Ask, reasonTilde, s.readSummary(p))
		}
		abs := resolve(s.home, p)
		if abs == "" {
			return verdict(Ask, reasonMissingPath, s.readSummary(p))
		}
		paths = append(paths, abs)
		if k == "path" {
			base = abs
		}
		if shown == "" {
			shown = s.display(abs)
		}
	}
	extra, ok := filePaths(in)
	if !ok {
		return verdict(Ask, reasonBadPathInput, s.readSummary(""))
	}
	named := append([]string(nil), paths...) // files named by the call, not patterns
	for _, p := range extra {
		if strings.HasPrefix(p, "~") {
			return verdict(Ask, reasonTilde, s.readSummary(p))
		}
		abs := resolve(s.home, p)
		if abs == "" {
			return verdict(Ask, reasonMissingPath, s.readSummary(p))
		}
		paths = append(paths, abs)
		named = append(named, abs)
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
				return verdict(Ask, reasonBadPathInput, s.readSummary(""))
			}
			if strings.HasPrefix(pat, "~") {
				return verdict(Ask, reasonTilde, s.readSummary(shown))
			}
			if pat != "" {
				abs := resolve(base, pat)
				if abs == "" {
					return verdict(Ask, reasonMissingPath, s.readSummary(pat))
				}
				paths = append(paths, abs)
			}
		}
	}
	if len(paths) == 0 {
		// No path means the working folder.
		if s.home == "" {
			return verdict(Ask, reasonMissingPath, s.readSummary(""))
		}
		paths = append(paths, s.home)
	}
	sum := s.readSummary(shown) + more(named)
	for _, p := range paths {
		if !s.inside(p) {
			return verdict(Ask, "reads outside the allowed folders: "+p, sum)
		}
	}
	return verdict(Allow, reasonReadInside, sum)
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
	var files []string
	if v, present := s.req.Input[key]; present {
		if p, ok := v.(string); ok && p != "" {
			files = append(files, p)
		}
	}
	extra, ok := filePaths(s.req.Input)
	if !ok {
		return verdict(Ask, reasonBadPathInput, strings.TrimSpace(verb)+" a file")
	}
	files = append(files, extra...)
	if len(files) == 0 {
		return verdict(Ask, reasonMissingPath, strings.TrimSpace(verb)+" a file")
	}
	var abs []string
	for _, p := range files {
		if strings.HasPrefix(p, "~") {
			// The agent may expand ~ to your home folder, which is outside.
			return verdict(Deny, "writes outside the allowed folders are blocked: "+p, oneLine(verb+p))
		}
		a := resolve(s.home, p)
		if a == "" {
			return verdict(Ask, reasonMissingPath, oneLine(verb+p))
		}
		abs = append(abs, a)
	}
	sum := oneLine(verb + s.display(abs[0]) + more(abs))
	for _, a := range abs {
		if !s.inside(a) {
			return verdict(Deny, "writes outside the allowed folders are blocked: "+a, sum)
		}
	}
	return verdict(Ask, reasonWritesAsk, sum)
}

// filePaths returns the optional "file_paths" input: every file a call
// touches. ok is false if it isn't a list of strings.
func filePaths(in map[string]any) (paths []string, ok bool) {
	v, present := in["file_paths"]
	if !present || v == nil {
		return nil, true
	}
	switch l := v.(type) {
	case []string:
		return l, true
	case []any:
		for _, x := range l {
			p, isStr := x.(string)
			if !isStr {
				return nil, false
			}
			if p != "" {
				paths = append(paths, p)
			}
		}
		return paths, true
	}
	return nil, false
}

// more is " and N more" when paths name more than one distinct file.
func more(paths []string) string {
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
	}
	if len(seen) <= 1 {
		return ""
	}
	return fmt.Sprintf(" and %d more", len(seen)-1)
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

const (
	maxPreview = 2000    // runes of written content in a Detail
	maxJSON    = 8 << 10 // bytes of tool input in a Detail
)

// detail renders a tool call in full for the approval prompt.
func detail(r Request) string {
	in := r.Input
	switch r.Tool {
	case "Bash":
		return str(in, "command")
	case "WebFetch":
		return str(in, "url")
	case "WebSearch":
		return str(in, "query")
	case "Write", "Edit", "Read":
		if files, _ := filePaths(in); len(files) > 1 {
			return manyFiles(in, files)
		}
		switch r.Tool {
		case "Write":
			return str(in, "file_path") + "\n\n" + preview(str(in, "content"))
		case "Edit":
			return str(in, "file_path") + "\n\n" + preview(replacement(in))
		}
	case "MultiEdit":
		var b strings.Builder
		edits, _ := in["edits"].([]any)
		for i, e := range edits {
			m, _ := e.(map[string]any)
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(replacement(m))
		}
		return str(in, "file_path") + "\n\n" + preview(b.String())
	case "NotebookEdit":
		head := str(in, "notebook_path")
		if c := str(in, "cell_id"); c != "" {
			head += " (cell " + c + ")"
		}
		if m := str(in, "edit_mode"); m != "" {
			head += " [" + m + "]"
		}
		return head + "\n\n" + preview(str(in, "new_source"))
	}
	if _, ok := in[InputUnseen]; ok {
		shown := make(map[string]any, len(in))
		for k, v := range in {
			if k != InputUnseen {
				shown[k] = v
			}
		}
		in = shown
	}
	if len(in) == 0 {
		return ""
	}
	b, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", in)
	}
	if len(b) > maxJSON {
		cut := maxJSON
		for cut > 0 && !utf8.RuneStart(b[cut]) {
			cut--
		}
		return string(b[:cut]) + fmt.Sprintf("\n… (%d more bytes)", len(b)-cut)
	}
	return string(b)
}

// manyFiles lists every file of a call that touches several, then the
// changes ("edits": [{file_path, old_string?, new_string}]) or content.
func manyFiles(in map[string]any, files []string) string {
	var b strings.Builder
	b.WriteString("Files:")
	for _, f := range files {
		b.WriteString("\n  " + f)
	}
	edits, _ := in["edits"].([]any)
	var changes strings.Builder
	for _, e := range edits {
		m, _ := e.(map[string]any)
		changes.WriteString("\n\n" + str(m, "file_path") + "\n")
		if _, ok := m["old_string"]; ok {
			changes.WriteString(replacement(m))
		} else {
			changes.WriteString(str(m, "new_string"))
		}
	}
	if c := str(in, "content"); c != "" {
		changes.WriteString("\n\n" + c)
	}
	if changes.Len() > 0 {
		b.WriteString(preview(changes.String()))
	}
	return b.String()
}

func replacement(in map[string]any) string {
	return "Replace:\n" + str(in, "old_string") + "\n\nWith:\n" + str(in, "new_string")
}

// preview returns the start of s, saying how much was left out.
func preview(s string) string {
	if utf8.RuneCountInString(s) <= maxPreview {
		return s
	}
	r := []rune(s)
	return string(r[:maxPreview]) + fmt.Sprintf("\n… (%d more characters)", len(r)-maxPreview)
}
