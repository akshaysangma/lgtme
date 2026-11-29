package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/akshaysangma/lgtme/internal/acp"
	"github.com/akshaysangma/lgtme/internal/policy"
)

// policyCall translates an ACP tool call into LGTMe's policy vocabulary
// (Claude Code's tool names and input shapes), so policy.Evaluate and "Allow
// for this PR" work the same for every agent. home is the agent's working
// folder: a shell command that runs elsewhere is shown (and checked) as
// `cd <dir> && <command>`. When a call touches several files, all of them
// go into the input as "file_paths": the policy checks each, and the
// permission card lists them.
//
// OpenCode sends its tool's id (Name) and input (RawInput). Gemini CLI sends
// neither, only a Kind, a Title (the command, for shell calls), Locations and
// diffs; MCP calls carry _meta["gemini-cli"].mcp. When a call can't be
// understood well enough to check it, it's returned as an unknown tool, which
// the policy always asks about.
func policyCall(tc acp.ToolCall, home string) (string, map[string]any) {
	in := tc.RawInput
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := in[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	var locs []string
	for _, l := range tc.Locations {
		if l.Path != "" {
			locs = append(locs, l.Path)
		}
	}
	loc := ""
	if len(locs) > 0 {
		loc = locs[0]
	}
	withAll := func(in map[string]any, paths []string) map[string]any {
		if len(paths) > 1 {
			in["file_paths"] = paths
		}
		return in
	}
	path := func(keys ...string) string {
		if p := str(keys...); p != "" {
			return p
		}
		return loc
	}
	if server, tool, ok := geminiMCP(tc.Meta); ok {
		return "mcp__" + server + "__" + tool, orEmpty(in)
	}
	bash := func(cmd string) (string, map[string]any) {
		if cmd == "" {
			return unknownCall(tc)
		}
		if dir := str("cwd", "workdir", "dir_path", "directory"); dir != "" && filepath.Clean(dir) != filepath.Clean(home) {
			cmd = "cd " + shellQuote(dir) + " && " + cmd
		}
		return "Bash", map[string]any{"command": cmd}
	}
	reads := func(tool string, input map[string]any, p string) (string, map[string]any) {
		if p == "" && tool != "Glob" && tool != "Grep" {
			// Without a path the policy would assume the working folder.
			return unknownCall(tc)
		}
		if p != "" {
			if tool == "Read" {
				input["file_path"] = p
			} else {
				input["path"] = p
			}
		}
		return tool, input
	}

	switch name := strings.ToLower(tc.Name); name {
	case "shell", "bash", "run_shell_command":
		// The title of a named call is a label, not necessarily the command
		// that runs: without the command, the user decides.
		return bash(str("command"))
	case "read", "read_file", "read_many_files":
		return reads("Read", map[string]any{}, path("path", "filePath", "file_path", "absolute_path"))
	case "list", "ls", "list_directory":
		return reads("LS", map[string]any{}, path("path", "dir_path"))
	case "glob":
		return reads("Glob", map[string]any{"pattern": str("pattern")}, str("path", "dir_path"))
	case "grep", "search_file_content", "grep_search":
		return reads("Grep", map[string]any{"pattern": str("pattern")}, str("path", "dir_path"))
	case "edit", "replace":
		return "Edit", map[string]any{"file_path": path("path", "filePath", "file_path"), "old_string": str("oldString", "old_string"), "new_string": str("newString", "new_string")}
	case "write", "write_file":
		return "Write", map[string]any{"file_path": path("path", "filePath", "file_path"), "content": str("content")}
	case "patch", "apply_patch":
		// A patch can touch several files: all are checked, and the whole
		// patch is shown.
		return "Write", withAll(map[string]any{"file_path": loc, "content": str("patchText", "patch")}, locs)
	case "webfetch", "web_fetch":
		return "WebFetch", map[string]any{"url": str("url", "prompt")}
	case "websearch", "web_search", "google_web_search":
		return "WebSearch", map[string]any{"query": str("query")}
	case "subagent", "task":
		return "Task", map[string]any{"description": str("description"), "prompt": str("prompt")}
	case "":
	default:
		if rest, ok := strings.CutPrefix(name, "lgtme_"); ok {
			return "mcp__lgtme__" + rest, orEmpty(in)
		}
		return tc.Name, orEmpty(in)
	}

	// No tool id (Gemini CLI): go by the kind.
	switch tc.Kind {
	case "execute":
		return bash(tc.Title)
	case "read":
		return reads("Read", withAll(map[string]any{}, locs), loc)
	case "search":
		return reads("Grep", map[string]any{"pattern": tc.Title}, loc)
	case "edit", "delete", "move":
		// Every diff and location counts.
		paths := append([]string(nil), locs...)
		seen := map[string]bool{}
		for _, p := range paths {
			seen[p] = true
		}
		var diffs []acp.ToolCallContent
		for _, c := range tc.Content {
			if c.Type != "diff" {
				continue
			}
			if c.Path == "" {
				c.Path = loc
			}
			diffs = append(diffs, c)
			if c.Path != "" && !seen[c.Path] {
				seen[c.Path] = true
				paths = append(paths, c.Path)
			}
		}
		if len(paths) > 1 {
			var edits []any
			for _, c := range diffs {
				e := map[string]any{"file_path": c.Path, "new_string": c.NewText}
				if c.OldText != nil {
					e["old_string"] = *c.OldText
				}
				edits = append(edits, e)
			}
			in := map[string]any{"file_path": paths[0], "file_paths": paths}
			if len(edits) > 0 {
				in["edits"] = edits
			}
			return "Edit", in
		}
		p := ""
		if len(paths) == 1 {
			p = paths[0]
		}
		if len(diffs) > 0 {
			c := diffs[0]
			if c.OldText == nil {
				return "Write", map[string]any{"file_path": p, "content": c.NewText}
			}
			return "Edit", map[string]any{"file_path": p, "old_string": *c.OldText, "new_string": c.NewText}
		}
		return "Edit", map[string]any{"file_path": p}
	case "fetch":
		return "WebFetch", map[string]any{"url": tc.Title}
	}
	return unknownCall(tc)
}

// unknownCall describes a call LGTMe can't check: the policy asks the user,
// who sees everything the agent said about it.
func unknownCall(tc acp.ToolCall) (string, map[string]any) {
	name := tc.Name
	if name == "" {
		name = tc.Title
	}
	if name == "" {
		name = "a tool (" + tc.Kind + ")"
	}
	in := map[string]any{"title": tc.Title, "kind": tc.Kind}
	if len(tc.RawInput) > 0 {
		in["input"] = tc.RawInput
	} else {
		// The rest is only how the agent describes the call.
		in[policy.InputUnseen] = true
	}
	var paths []string
	for _, l := range tc.Locations {
		paths = append(paths, l.Path)
	}
	if len(paths) > 0 {
		in["locations"] = paths
	}
	var text []string
	for _, c := range tc.Content {
		if c.Content != nil && c.Content.Text != "" {
			text = append(text, c.Content.Text)
		}
	}
	if len(text) > 0 {
		in["details"] = strings.Join(text, "\n")
	}
	return name, in
}

// geminiMCP reads Gemini CLI's _meta["gemini-cli"].mcp {server_name, tool_name}.
func geminiMCP(meta map[string]json.RawMessage) (server, tool string, ok bool) {
	raw, found := meta["gemini-cli"]
	if !found {
		return "", "", false
	}
	var m struct {
		MCP *struct {
			Server string `json:"server_name"`
			Tool   string `json:"tool_name"`
		} `json:"mcp"`
	}
	if json.Unmarshal(raw, &m) != nil || m.MCP == nil || m.MCP.Server == "" || m.MCP.Tool == "" {
		return "", "", false
	}
	return m.MCP.Server, m.MCP.Tool, true
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+=,:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// displayCall names a tool call for the UI: the policy name (so LGTMe's
// own tools show as pr_diff, propose_comment…) and a one-line summary.
func displayCall(tc acp.ToolCall, home string) (string, string) {
	if tc.Name == "" && tc.Kind == "other" || tc.Name == "" && tc.Kind == "" {
		return tc.Title, ""
	}
	tool, in := policyCall(tc, home)
	b, _ := json.Marshal(in)
	sum := ToolSummary(tool, b)
	if sum == "" && tc.Title != "" && tc.Title != tc.Name && tc.Title != tool {
		sum = tc.Title
	}
	return tool, sum
}
