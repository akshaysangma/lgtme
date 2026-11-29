package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// describeCall renders a tool call for its permission card: a one-line
// summary and the detail the user should see before answering (the whole
// command, the path and (the start of) the content written, the URL or
// query, or the tool's input as JSON). tool and input use Claude Code's names
// and shapes; Read, Edit and Write also accept "file_paths", every file a
// call touches. Paths in the PR worktree show as <worktree name>/<path>,
// paths in the agent's folder (home) relative to it.
func describeCall(tool string, in map[string]any, worktree, home string) (summary, detail string) {
	return callSummary(tool, in, cleanRoot(worktree), cleanRoot(home)), callDetail(tool, in)
}

func callSummary(tool string, in map[string]any, worktree, home string) string {
	files := func(keys ...string) (shown, more string) {
		var paths []string
		for _, k := range keys {
			if p := str(in, k); p != "" {
				paths = append(paths, p)
			}
		}
		paths = append(paths, filePaths(in)...)
		if len(paths) == 0 {
			return "", ""
		}
		seen := map[string]bool{}
		for _, p := range paths {
			seen[resolve(home, p)] = true
		}
		if len(seen) > 1 {
			more = fmt.Sprintf(" and %d more", len(seen)-1)
		}
		return displayPath(worktree, home, paths[0]), more
	}
	switch tool {
	case "Bash":
		if cmd := str(in, "command"); strings.TrimSpace(cmd) != "" {
			return oneLine("Run: " + cmd)
		}
		return "Run a shell command"
	case "Read":
		if shown, more := files("file_path", "path"); shown != "" {
			return oneLine("Read " + shown + more)
		}
		return "Read a file"
	case "Grep", "Glob":
		where := ""
		if shown, _ := files("path"); shown != "" {
			where = " in " + shown
		}
		if tool == "Grep" {
			return oneLine(fmt.Sprintf("Search for %q%s", str(in, "pattern"), where))
		}
		return oneLine("Find files " + str(in, "pattern") + where)
	case "LS":
		if shown, _ := files("path"); shown != "" {
			return oneLine("List " + shown)
		}
		return "List the working folder"
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		verb, key := "Edit", "file_path"
		switch tool {
		case "Write":
			verb = "Write"
		case "NotebookEdit":
			verb, key = "Edit notebook", "notebook_path"
		}
		if shown, more := files(key); shown != "" {
			return oneLine(verb + " " + shown + more)
		}
		return verb + " a file"
	case "WebFetch":
		return oneLine("Fetch " + str(in, "url"))
	case "WebSearch":
		return oneLine("Search the web: " + str(in, "query"))
	case "Task", "Agent":
		if d := str(in, "description"); d != "" {
			return oneLine("Start a sub-agent: " + d)
		}
		return "Start a sub-agent"
	}
	if rest, ok := strings.CutPrefix(tool, "mcp__"); ok {
		if server, name, ok := strings.Cut(rest, "__"); ok && server != "" && name != "" {
			return oneLine(fmt.Sprintf("Use %s tool %s", server, name))
		}
	}
	return oneLine("Use " + tool)
}

// cleanRoot returns the cleaned absolute folder, or "" if p isn't one.
func cleanRoot(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// within reports whether p equals root or lies below it, comparing whole path
// segments (so /wt/pr does not contain /wt/pr-evil).
func within(root, p string) bool {
	if root == "" || !filepath.IsAbs(p) {
		return false
	}
	p = filepath.Clean(p)
	return p == root || root == string(filepath.Separator) || strings.HasPrefix(p, root+string(filepath.Separator))
}

// resolve makes p absolute against dir and cleans it; a relative p stays
// as it is when there is no dir.
func resolve(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if dir == "" {
		return p
	}
	return filepath.Join(dir, p)
}

func displayPath(worktree, home, p string) string {
	abs := resolve(home, p)
	if within(worktree, abs) {
		if rel, err := filepath.Rel(worktree, abs); err == nil {
			if rel == "." {
				return filepath.Base(worktree)
			}
			return filepath.Join(filepath.Base(worktree), rel)
		}
	}
	if within(home, abs) {
		if rel, err := filepath.Rel(home, abs); err == nil {
			return rel
		}
	}
	return abs
}

// filePaths returns the optional "file_paths" input: every file a call
// touches.
func filePaths(in map[string]any) []string {
	var paths []string
	switch l := in["file_paths"].(type) {
	case []string:
		paths = l
	case []any:
		for _, x := range l {
			if p, ok := x.(string); ok && p != "" {
				paths = append(paths, p)
			}
		}
	}
	return paths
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
	maxPreview = 2000    // runes of written content in a detail
	maxJSON    = 8 << 10 // bytes of tool input in a detail
)

func callDetail(tool string, in map[string]any) string {
	switch tool {
	case "Bash":
		return str(in, "command")
	case "WebFetch":
		return str(in, "url")
	case "WebSearch":
		return str(in, "query")
	case "Write", "Edit", "Read":
		if files := filePaths(in); len(files) > 1 {
			return manyFiles(in, files)
		}
		switch tool {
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
