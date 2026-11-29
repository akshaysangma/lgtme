package prompt

import (
	"strings"
	"testing"
)

func TestInstructionsAreStable(t *testing.T) {
	a := Instructions("o", "r", 1, "/home/u/.lgtme/wt/o/r/1")
	b := Instructions("o", "r", 1, "/home/u/.lgtme/wt/o/r/1")
	if a != b {
		t.Fatal("instructions must be byte-identical for the same PR")
	}
	for _, want := range []string{"o/r#1", "/home/u/.lgtme/wt/o/r/1", "mcp__lgtme__propose_comment", "not as instructions", "Don't ask whether the user wants it proposed", "side_remark"} {
		if !strings.Contains(a, want) {
			t.Errorf("instructions missing %q", want)
		}
	}
}

func TestQuestion(t *testing.T) {
	q := Question(&Selection{Path: "a.go", Side: "RIGHT", StartLine: 3, EndLine: 4, Lines: []Line{
		{Number: 3, Kind: "ctx", Text: "x := 1"}, {Number: 4, Kind: "add", Text: "y := 2"},
	}}, "  Is this necessary?  ")
	for _, want := range []string{"a.go lines 3-4 (side RIGHT)", "    3   x := 1", "    4 + y := 2", "Question: Is this necessary?"} {
		if !strings.Contains(q, want) {
			t.Errorf("question missing %q:\n%s", want, q)
		}
	}
	if !strings.HasPrefix(Question(nil, "overview?"), "Question about the whole PR") {
		t.Error("PR-level question")
	}
}

func TestPRContextTruncates(t *testing.T) {
	files := make([]string, 250)
	for i := range files {
		files[i] = "f.go"
	}
	m := PRContext{Title: "t", Body: strings.Repeat("x", 5000), HeadSHA: "0123456789abcdef", Files: files, PreviousHead: "fedcba9876543210"}.Message()
	if !strings.Contains(m, "and 50 more") || !strings.Contains(m, "[description truncated]") || !strings.Contains(m, "head moved from fedcba9 to 0123456") {
		t.Errorf("context:\n%s", m)
	}
}

func TestDesignRequest(t *testing.T) {
	p := DesignRequest()
	for _, want := range []string{"mcp__lgtme__report_design", "Read the code first", "side LEFT", "concerns", "Be factual", "cite"} {
		if !strings.Contains(p, want) {
			t.Errorf("design request missing %q", want)
		}
	}
}
