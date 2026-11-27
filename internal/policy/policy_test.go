package policy

import (
	"strings"
	"testing"
)

func TestEvaluateTools(t *testing.T) {
	cases := []struct {
		name    string
		tool    string
		input   map[string]any
		want    Decision
		summary string // exact summary, if set
		reason  string // substring of the reason, if set
	}{
		// Reads.
		{"read worktree", "Read", map[string]any{"file_path": "/wt/a.go"}, Allow, "Read wt/a.go", "inside"},
		{"read home", "Read", map[string]any{"file_path": "/home/agent/notes.md"}, Allow, "Read notes.md", ""},
		{"read relative", "Read", map[string]any{"file_path": "notes.md"}, Allow, "Read notes.md", ""},
		{"read worktree root", "Read", map[string]any{"file_path": "/wt"}, Allow, "Read wt", ""},
		{"read outside", "Read", map[string]any{"file_path": "/etc/passwd"}, Ask, "Read /etc/passwd", "outside the allowed folders: /etc/passwd"},
		{"read dotdot", "Read", map[string]any{"file_path": "/wt/../etc/passwd"}, Ask, "Read /etc/passwd", "outside"},
		{"read relative escape", "Read", map[string]any{"file_path": "../../etc/passwd"}, Ask, "", "outside"},
		{"read sibling prefix", "Read", map[string]any{"file_path": "/wt-evil/a.go"}, Ask, "", "outside"},
		{"read tilde", "Read", map[string]any{"file_path": "~/.ssh/id_rsa"}, Ask, "Read ~/.ssh/id_rsa", "~"},
		{"read tilde user", "Read", map[string]any{"file_path": "~root/x"}, Ask, "", "~"},
		{"read tilde not first", "Read", map[string]any{"file_path": "/wt/~x"}, Allow, "", ""},
		{"read no path", "Read", map[string]any{}, Allow, "Read a file", ""},
		{"read path not string", "Read", map[string]any{"file_path": 3}, Ask, "", "isn't a string"},
		{"read nil input", "Read", nil, Allow, "", ""},

		{"grep worktree", "Grep", map[string]any{"pattern": "func main", "path": "/wt"}, Allow, `Search for "func main" in wt`, ""},
		{"grep no path", "Grep", map[string]any{"pattern": "TODO"}, Allow, `Search for "TODO"`, ""},
		{"grep absolute-looking pattern", "Grep", map[string]any{"pattern": "/etc/passwd", "path": "/wt"}, Allow, "", ""},
		{"grep outside", "Grep", map[string]any{"pattern": "root", "path": "/etc"}, Ask, "", "outside"},
		{"grep sibling", "Grep", map[string]any{"pattern": "x", "path": "/home/agent-evil"}, Ask, "", "outside"},

		{"glob worktree", "Glob", map[string]any{"pattern": "**/*.go", "path": "/wt"}, Allow, "Find files **/*.go in wt", ""},
		{"glob relative pattern", "Glob", map[string]any{"pattern": "**/*.go"}, Allow, "", ""},
		{"glob absolute pattern inside", "Glob", map[string]any{"pattern": "/wt/**/*.go"}, Allow, "", ""},
		{"glob absolute pattern outside", "Glob", map[string]any{"pattern": "/etc/*"}, Ask, "", "outside"},
		{"glob escaping pattern", "Glob", map[string]any{"pattern": "../../etc/*", "path": "/wt"}, Ask, "", "outside"},
		{"glob outside path", "Glob", map[string]any{"pattern": "*", "path": "/etc"}, Ask, "", "outside"},
		{"glob tilde pattern", "Glob", map[string]any{"pattern": "~/.ssh/*"}, Ask, "", "~"},
		{"glob pattern not string", "Glob", map[string]any{"pattern": []any{"x"}}, Ask, "", "isn't a string"},

		{"ls worktree", "LS", map[string]any{"path": "/wt/sub"}, Allow, "List wt/sub", ""},
		{"ls no path", "LS", map[string]any{}, Allow, "List the working folder", ""},
		{"ls outside", "LS", map[string]any{"path": "/"}, Ask, "List /", "outside"},

		// Writes.
		{"edit worktree", "Edit", map[string]any{"file_path": "/wt/greet.go", "old_string": "a", "new_string": "b"}, Ask, "Edit wt/greet.go", "writes need your approval"},
		{"edit home", "Edit", map[string]any{"file_path": "/home/agent/notes.md"}, Ask, "Edit notes.md", "writes need your approval"},
		{"edit relative", "Edit", map[string]any{"file_path": "notes.md"}, Ask, "Edit notes.md", "writes need your approval"},
		{"edit outside", "Edit", map[string]any{"file_path": "/etc/hosts"}, Deny, "Edit /etc/hosts", "outside the allowed folders"},
		{"edit dotdot", "Edit", map[string]any{"file_path": "/wt/../etc/hosts"}, Deny, "", "outside"},
		{"edit relative escape", "Edit", map[string]any{"file_path": "../../.bashrc"}, Deny, "", "outside"},
		{"edit sibling", "Edit", map[string]any{"file_path": "/wt-evil/a.go"}, Deny, "", "outside"},
		{"edit tilde", "Edit", map[string]any{"file_path": "~/.bashrc"}, Deny, "Edit ~/.bashrc", "outside"},
		{"edit no path", "Edit", map[string]any{}, Ask, "Edit a file", ""},
		{"edit path not string", "Edit", map[string]any{"file_path": true}, Ask, "", ""},
		{"write inside", "Write", map[string]any{"file_path": "/wt/new.go", "content": "x"}, Ask, "Write wt/new.go", "writes need your approval"},
		{"write outside", "Write", map[string]any{"file_path": "/home/other/.bashrc"}, Deny, "Write /home/other/.bashrc", "outside"},
		{"multiedit inside", "MultiEdit", map[string]any{"file_path": "/wt/a.go"}, Ask, "Edit wt/a.go", ""},
		{"multiedit outside", "MultiEdit", map[string]any{"file_path": "/usr/lib/x"}, Deny, "", "outside"},
		{"notebook inside", "NotebookEdit", map[string]any{"notebook_path": "/wt/n.ipynb"}, Ask, "Edit notebook wt/n.ipynb", ""},
		{"notebook outside", "NotebookEdit", map[string]any{"notebook_path": "/tmp/n.ipynb"}, Deny, "", "outside"},
		{"notebook wrong key", "NotebookEdit", map[string]any{"file_path": "/tmp/n.ipynb"}, Ask, "", ""},

		// MCP, network, sub-agents and unknown tools.
		{"lgtme tool", "mcp__lgtme__propose_comment", map[string]any{"body": "x"}, Allow, "Use lgtme tool propose_comment", "LGTMe"},
		{"lgtme pr_diff", "mcp__lgtme__pr_diff", nil, Allow, "", ""},
		{"other mcp", "mcp__github__create_issue", nil, Ask, "Use github tool create_issue", "other MCP"},
		{"lookalike server", "mcp__lgtme-evil__x", nil, Ask, "", "other MCP"},
		{"lgtme no tool", "mcp__lgtme__", nil, Ask, "", "unknown"},
		{"mcp malformed", "mcp__lgtme", nil, Ask, "", "unknown"},
		{"webfetch", "WebFetch", map[string]any{"url": "https://example.com/x", "prompt": "p"}, Ask, "Fetch https://example.com/x", "network"},
		{"websearch", "WebSearch", map[string]any{"query": "go 1.27"}, Ask, "Search the web: go 1.27", "network"},
		{"task", "Task", map[string]any{"description": "review tests"}, Ask, "Start a sub-agent: review tests", "sub-agents"},
		{"agent", "Agent", nil, Ask, "Start a sub-agent", "sub-agents"},
		{"unknown", "TodoWrite", nil, Ask, "Use TodoWrite", "unknown"},
		{"empty tool", "", nil, Ask, "", "unknown"},
		{"case matters", "bash", map[string]any{"command": "ls"}, Ask, "", "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Evaluate(Request{Tool: tc.tool, Input: tc.input, Worktree: testWorktree, Home: testHome})
			if v.Decision != tc.want {
				t.Fatalf("Decision = %s (%s), want %s", v.Decision, v.Reason, tc.want)
			}
			if tc.summary != "" && v.Summary != tc.summary {
				t.Errorf("Summary = %q, want %q", v.Summary, tc.summary)
			}
			if !strings.Contains(v.Reason, tc.reason) || v.Reason == "" {
				t.Errorf("Reason = %q, want it to mention %q", v.Reason, tc.reason)
			}
			if v.Summary == "" {
				t.Errorf("empty Summary")
			}
		})
	}
}

func TestReadWithoutHome(t *testing.T) {
	r := Request{Tool: "Read", Input: map[string]any{"file_path": "a.go"}, Worktree: testWorktree}
	if v := Evaluate(r); v.Decision != Ask {
		t.Fatalf("relative path with no Home: %+v", v)
	}
	r.Input = map[string]any{"file_path": "/wt/a.go"}
	if v := Evaluate(r); v.Decision != Allow {
		t.Fatalf("absolute worktree path with no Home: %+v", v)
	}
	r.Tool, r.Input = "LS", nil
	if v := Evaluate(r); v.Decision != Ask {
		t.Fatalf("LS with no path and no Home: %+v", v)
	}
	r.Tool, r.Input = "Edit", map[string]any{"file_path": "a.go"}
	if v := Evaluate(r); v.Decision != Ask {
		t.Fatalf("relative edit with no Home: %+v", v)
	}
}

func TestWorktreeInsideHome(t *testing.T) {
	r := Request{Tool: "Edit", Input: map[string]any{"file_path": "/home/agent/pr/greet.go"},
		Worktree: "/home/agent/pr/", Home: "/home/agent"}
	v := Evaluate(r)
	if v.Decision != Ask || v.Summary != "Edit pr/greet.go" {
		t.Fatalf("got %+v", v)
	}
}
