package policy

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// FuzzEvaluate checks that Evaluate never panics, that a Bash command
// redirecting output anywhere but /dev/null is never allowed, and that file
// tools never allow writes or reads outside the allowed folders.
func FuzzEvaluate(f *testing.F) {
	for _, c := range bashAllowCases {
		f.Add(c, "/wt/a.go")
	}
	for _, tc := range bashAskCases {
		f.Add(tc.cmd, "/etc/passwd")
	}
	for _, s := range []string{
		"cat /wt/a >/dev/null 2>&1", "cat /wt/a >\"/dev/null\"", "cat /wt/a > /dev/nul\\\nl",
		"ls 2>&1 >x", "ls >/dev/null>x", "ls '>' x", "ls \">\" x", "ls \\> x", "ls #>x",
		"ls a#>x", "cat <<<'>x'", "ls >&2", "ls 1>&2", "ls &>>/dev/null", "ls >>/dev/null",
	} {
		f.Add(s, "../x")
	}
	f.Fuzz(func(t *testing.T, cmd, path string) {
		v := Evaluate(bashReq(cmd))
		if v.Decision == Deny {
			t.Fatalf("Bash %q denied; Bash only allows or asks", cmd)
		}
		if v.Decision == Allow {
			if bad := astOutputRedirect(cmd); bad != "" {
				t.Fatalf("allowed %q, which redirects output to %q", cmd, bad)
			}
			if !strings.Contains(cmd, "<<") && unsafeGreater(cmd) {
				t.Fatalf("allowed %q, which has a > not going to /dev/null", cmd)
			}
		}

		for _, tool := range []string{"Edit", "Write", "MultiEdit"} {
			v := Evaluate(Request{Tool: tool, Input: map[string]any{"file_path": path}, Worktree: testWorktree, Home: testHome})
			if v.Decision == Allow {
				t.Fatalf("%s %q allowed", tool, path)
			}
			if strings.HasPrefix(path, "/") {
				in := within(testWorktree, path) || within(testHome, path)
				if in != (v.Decision == Ask) {
					t.Fatalf("%s %q: %s, inside=%v", tool, path, v.Decision, in)
				}
			}
		}
		for _, tool := range []string{"Read", "LS", "Grep"} {
			key := "path"
			if tool == "Read" {
				key = "file_path"
			}
			v := Evaluate(Request{Tool: tool, Input: map[string]any{key: path}, Worktree: testWorktree, Home: testHome})
			if v.Decision == Deny {
				t.Fatalf("%s %q denied", tool, path)
			}
			if v.Decision == Allow && strings.HasPrefix(path, "/") && !within(testWorktree, path) && !within(testHome, path) {
				t.Fatalf("%s %q allowed outside the folders", tool, path)
			}
		}
		for _, tool := range []string{"WebFetch", "mcp__other__x", path} {
			v := Evaluate(Request{Tool: tool, Input: map[string]any{"url": path}})
			readTool := tool == "Read" || tool == "Grep" || tool == "Glob" || tool == "LS"
			if v.Decision == Allow && !readTool && !strings.HasPrefix(tool, "mcp__lgtme__") {
				t.Fatalf("tool %q allowed", tool)
			}
		}
	})
}

// astOutputRedirect returns the target of the first output redirection in cmd
// that isn't /dev/null or 2>&1, or "".
func astOutputRedirect(cmd string) string {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
	if err != nil {
		return ""
	}
	bad := ""
	syntax.Walk(file, func(n syntax.Node) bool {
		r, ok := n.(*syntax.Redirect)
		if !ok || bad != "" {
			return bad == ""
		}
		target := rawWord(r.Word)
		switch r.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.AppClob, syntax.RdrAll,
			syntax.RdrAllClob, syntax.AppAll, syntax.AppAllClob, syntax.RdrInOut:
			if target != "/dev/null" {
				bad = target + " "
			}
		case syntax.DplOut:
			if r.N == nil || r.N.Value != "2" || target != "1" {
				bad = "&" + target + " "
			}
		}
		return true
	})
	return bad
}

// rawWord flattens quotes and backslashes; anything else becomes "?".
func rawWord(w *syntax.Word) string {
	if w == nil {
		return "?"
	}
	var b strings.Builder
	for _, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			b.WriteString(strings.ReplaceAll(p.Value, `\`, ""))
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				if l, ok := q.(*syntax.Lit); ok {
					b.WriteString(strings.ReplaceAll(l.Value, `\`, ""))
				} else {
					b.WriteString("?")
				}
			}
		default:
			b.WriteString("?")
		}
	}
	return b.String()
}

// unsafeGreater is a parser-independent check: it reports whether cmd has an
// unquoted > that isn't part of 2>&1 or a redirection to /dev/null.
func unsafeGreater(cmd string) bool {
	sq, dq := false, false
	wordStart := true
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case sq:
			if c == '\'' {
				sq = false
			}
			continue
		case c == '\\':
			i++
			wordStart = false
			continue
		case dq:
			if c == '"' {
				dq = false
			}
			continue
		case c == '\'':
			sq = true
		case c == '"':
			dq = true
		case c == '#' && wordStart:
			for i < len(cmd) && cmd[i] != '\n' {
				i++
			}
		case c == '>':
			next, ok := greaterOK(cmd, i)
			if !ok {
				return true
			}
			i = next - 1
		}
		wordStart = strings.IndexByte(" \t\n;|&()<>", c) >= 0
	}
	return false
}

// greaterOK checks the redirection whose > is at i and returns the index after it.
func greaterOK(cmd string, i int) (int, bool) {
	j := i + 1
	if j < len(cmd) && cmd[j] == '&' {
		target, end := readWord(cmd, j+1)
		return end, target == "1" && i > 0 && cmd[i-1] == '2'
	}
	if j < len(cmd) && (cmd[j] == '>' || cmd[j] == '|') {
		j++
	}
	for j < len(cmd) && (cmd[j] == ' ' || cmd[j] == '\t') {
		j++
	}
	target, end := readWord(cmd, j)
	return end, target == "/dev/null"
}

// readWord reads a shell word starting at i, removing quotes and backslashes.
func readWord(cmd string, i int) (string, int) {
	var b strings.Builder
	for i < len(cmd) {
		c := cmd[i]
		switch {
		case c == '\\' && i+1 < len(cmd):
			if cmd[i+1] != '\n' {
				b.WriteByte(cmd[i+1])
			}
			i += 2
		case c == '\'':
			end := strings.IndexByte(cmd[i+1:], '\'')
			if end < 0 {
				return "?", len(cmd)
			}
			b.WriteString(cmd[i+1 : i+1+end])
			i += end + 2
		case c == '"':
			end := strings.IndexByte(cmd[i+1:], '"')
			if end < 0 {
				return "?", len(cmd)
			}
			b.WriteString(cmd[i+1 : i+1+end])
			i += end + 2
		case strings.IndexByte(" \t\n;|&()<>", c) >= 0:
			return b.String(), i
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), i
}
