package diff

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Patches are written line by line so the leading space of context lines
// and any "\r" stay visible.
func patch(lines ...string) string { return strings.Join(lines, "\n") }

var (
	multiHunk = patch(
		"@@ -1,4 +1,6 @@ package fetch",
		" package fetch",
		" ",
		`-import "net/http"`,
		"+import (",
		`+	"net/http"`,
		"+)",
		" ",
		"@@ -10,3 +12,4 @@ func Get(url string) error {",
		" 	resp, err := http.Get(url)",
		"+	defer resp.Body.Close()",
		" 	return err",
		" }",
	)
	deletionsOnly = patch(
		"@@ -1,3 +0,0 @@",
		"-line one",
		"-line two",
		"-line three",
	)
	additionsOnly = patch(
		"@@ -0,0 +1,2 @@",
		"+hello",
		"+world",
	)
	crlf = patch(
		"@@ -1,2 +1,2 @@\r",
		" keep\r",
		"-old\r",
		"+new\r",
	)
	noNewline = patch(
		"@@ -1,2 +1,2 @@",
		" first",
		"-last",
		`\ No newline at end of file`,
		"+last",
		`\ No newline at end of file`,
	)
	// Counts omitted mean 1: "-5" is "-5,1".
	missingCounts = patch(
		"@@ -5 +5 @@ func x()",
		"-a",
		"+b",
	)
)

func TestParsePatch(t *testing.T) {
	tests := []struct {
		name  string
		patch string
		want  []Hunk
	}{
		{"empty (rename without changes)", "", nil},
		{"multiple hunks", multiHunk, []Hunk{
			{Header: "@@ -1,4 +1,6 @@ package fetch", OldStart: 1, OldLines: 4, NewStart: 1, NewLines: 6, Lines: []Line{
				{Kind: Ctx, Old: 1, New: 1, Text: "package fetch"},
				{Kind: Ctx, Old: 2, New: 2, Text: ""},
				{Kind: Del, Old: 3, Text: `import "net/http"`},
				{Kind: Add, New: 3, Text: "import ("},
				{Kind: Add, New: 4, Text: `	"net/http"`},
				{Kind: Add, New: 5, Text: ")"},
				{Kind: Ctx, Old: 4, New: 6, Text: ""},
			}},
			{Header: "@@ -10,3 +12,4 @@ func Get(url string) error {", OldStart: 10, OldLines: 3, NewStart: 12, NewLines: 4, Lines: []Line{
				{Kind: Ctx, Old: 10, New: 12, Text: "	resp, err := http.Get(url)"},
				{Kind: Add, New: 13, Text: "	defer resp.Body.Close()"},
				{Kind: Ctx, Old: 11, New: 14, Text: "	return err"},
				{Kind: Ctx, Old: 12, New: 15, Text: "}"},
			}},
		}},
		{"deletions only", deletionsOnly, []Hunk{
			{Header: "@@ -1,3 +0,0 @@", OldStart: 1, OldLines: 3, Lines: []Line{
				{Kind: Del, Old: 1, Text: "line one"},
				{Kind: Del, Old: 2, Text: "line two"},
				{Kind: Del, Old: 3, Text: "line three"},
			}},
		}},
		{"additions only", additionsOnly + "\n", []Hunk{
			{Header: "@@ -0,0 +1,2 @@", NewStart: 1, NewLines: 2, Lines: []Line{
				{Kind: Add, New: 1, Text: "hello"},
				{Kind: Add, New: 2, Text: "world"},
			}},
		}},
		{"CRLF kept in text", crlf, []Hunk{
			{Header: "@@ -1,2 +1,2 @@", OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 2, Lines: []Line{
				{Kind: Ctx, Old: 1, New: 1, Text: "keep\r"},
				{Kind: Del, Old: 2, Text: "old\r"},
				{Kind: Add, New: 2, Text: "new\r"},
			}},
		}},
		{"no newline at end of file", noNewline, []Hunk{
			{Header: "@@ -1,2 +1,2 @@", OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 2, Lines: []Line{
				{Kind: Ctx, Old: 1, New: 1, Text: "first"},
				{Kind: Del, Old: 2, Text: "last", NoNewline: true},
				{Kind: Add, New: 2, Text: "last", NoNewline: true},
			}},
		}},
		{"missing counts mean 1", missingCounts, []Hunk{
			{Header: "@@ -5 +5 @@ func x()", OldStart: 5, OldLines: 1, NewStart: 5, NewLines: 1, Lines: []Line{
				{Kind: Del, Old: 5, Text: "a"},
				{Kind: Add, New: 5, Text: "b"},
			}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParsePatch(tt.patch)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParsePatch:\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestParsePatchErrors(t *testing.T) {
	for name, p := range map[string]string{
		"no header":           " a\n b",
		"binary notice":       "Binary files a/x.png and b/x.png differ",
		"truncated hunk":      "@@ -1,3 +1,3 @@\n a\n b",
		"too many lines":      "@@ -1 +1 @@\n a\n b",
		"too many additions":  "@@ -1,0 +1 @@\n+a\n+b",
		"bad line prefix":     "@@ -1,2 +1,2 @@\n a\n*b",
		"marker first":        "@@ -1 +1 @@\n\\ No newline at end of file\n a",
		"line zero":           "@@ -0,1 +1 @@\n a",
		"huge number":         "@@ -99999999999999999999 +1 @@\n a",
		"garbage after hunk":  "@@ -1 +1 @@\n a\nnot a header",
		"two trailing blanks": "@@ -1 +1 @@\n a\n\n",
	} {
		if h, err := ParsePatch(p); err == nil {
			t.Errorf("%s: ParsePatch(%q) = %+v, want an error", name, p, h)
		}
	}
}

func TestHunkJSON(t *testing.T) {
	h, err := ParsePatch(additionsOnly)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(File{Path: "a.go", Status: "added", Additions: 2, Hunks: h})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"path":"a.go","status":"added","additions":2,"deletions":0,"hunks":[{"header":"@@ -0,0 +1,2 @@","lines":[{"k":"add","n":1,"t":"hello"},{"k":"add","n":2,"t":"world"}]}]}`
	if string(b) != want {
		t.Errorf("JSON:\n got %s\nwant %s", b, want)
	}
}

func mustFile(t *testing.T, path, p string) File {
	t.Helper()
	h, err := ParsePatch(p)
	if err != nil {
		t.Fatal(err)
	}
	return File{Path: path, Status: "modified", Hunks: h}
}

func TestLineText(t *testing.T) {
	f := mustFile(t, "fetch.go", multiHunk)
	for _, tt := range []struct {
		side Side
		line int
		want string
		ok   bool
	}{
		{Right, 1, "package fetch", true},
		{Left, 1, "package fetch", true},
		{Left, 3, `import "net/http"`, true},
		{Right, 3, "import (", true},
		{Right, 13, "	defer resp.Body.Close()", true},
		{Left, 12, "}", true},
		{Right, 15, "}", true},
		{Right, 7, "", false},  // between hunks
		{Left, 13, "", false},  // past the hunk
		{Right, 0, "", false},  // no line 0
		{"UP", 1, "", false},   // not a side
		{Right, -1, "", false}, // negative
	} {
		got, ok := f.LineText(tt.side, tt.line)
		if got != tt.want || ok != tt.ok {
			t.Errorf("LineText(%s, %d) = %q, %v; want %q, %v", tt.side, tt.line, got, ok, tt.want, tt.ok)
		}
	}
}

func TestValidate(t *testing.T) {
	files := []File{
		mustFile(t, "fetch.go", multiHunk),
		mustFile(t, "gone.go", deletionsOnly),
		mustFile(t, "new.go", additionsOnly),
		mustFile(t, "win.txt", crlf),
		{Path: "moved.go", PrevPath: "old/moved.go", Status: "renamed", Hunks: []Hunk{}},
		{Path: "logo.png", Status: "added", Binary: true, Hunks: []Hunk{}},
		{Path: "big.json", Status: "modified", TooLarge: true, Additions: 9000, Hunks: []Hunk{}},
	}
	ok := []struct {
		name   string
		a      Anchor
		quoted string
	}{
		{"RIGHT added line", Anchor{Path: "fetch.go", Side: Right, Line: 3}, ""},
		{"RIGHT context line", Anchor{Path: "fetch.go", Side: Right, Line: 14}, ""},
		{"LEFT deleted line", Anchor{Path: "fetch.go", Side: Left, Line: 3}, ""},
		{"LEFT context line", Anchor{Path: "fetch.go", Side: Left, Line: 11}, ""},
		{"RIGHT range in one hunk", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 1, Side: Right, Line: 5}, ""},
		{"range without start side", Anchor{Path: "fetch.go", StartLine: 12, Side: Right, Line: 15}, ""},
		{"LEFT deleted to RIGHT added", Anchor{Path: "fetch.go", StartSide: Left, StartLine: 3, Side: Right, Line: 5}, ""},
		{"start equals end", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 4, Side: Right, Line: 4}, ""},
		{"deletions-only file", Anchor{Path: "gone.go", StartSide: Left, StartLine: 1, Side: Left, Line: 3}, ""},
		{"additions-only file", Anchor{Path: "new.go", Side: Right, Line: 2}, "world"},
		{"quoted with surrounding space", Anchor{Path: "fetch.go", Side: Right, Line: 13}, "  defer resp.Body.Close()  "},
		{"quoted CRLF line", Anchor{Path: "win.txt", Side: Right, Line: 2}, "new"},
		{"quoted multi-line uses the last line", Anchor{Path: "fetch.go", StartLine: 12, Side: Right, Line: 13}, "resp, err := http.Get(url)\ndefer resp.Body.Close()\n"},
		{"file level", Anchor{Path: "fetch.go", FileLevel: true}, ""},
		{"file level on a rename without patch", Anchor{Path: "moved.go", FileLevel: true}, ""},
		{"file level on a binary file", Anchor{Path: "logo.png", FileLevel: true}, ""},
	}
	for _, tt := range ok {
		if err := Validate(files, tt.a, tt.quoted); err != nil {
			t.Errorf("%s: Validate(%+v) = %v, want nil", tt.name, tt.a, err)
		}
	}

	bad := []struct {
		name   string
		a      Anchor
		reason string
	}{
		{"unknown file", Anchor{Path: "README.md", Side: Right, Line: 1}, "not one of the PR's files"},
		{"unknown file, file level", Anchor{Path: "README.md", FileLevel: true}, "not one of the PR's files"},
		{"between hunks", Anchor{Path: "fetch.go", Side: Right, Line: 8}, "not in the diff"},
		{"past EOF", Anchor{Path: "fetch.go", Side: Right, Line: 200}, "not in the diff"},
		{"RIGHT on a deleted line number", Anchor{Path: "gone.go", Side: Right, Line: 1}, "not in the diff"},
		{"LEFT on an added line number", Anchor{Path: "new.go", Side: Left, Line: 1}, "not in the diff"},
		{"LEFT where only RIGHT exists", Anchor{Path: "fetch.go", Side: Left, Line: 15}, "not in the diff"},
		{"range spanning two hunks", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 2, Side: Right, Line: 13}, "spans two hunks"},
		{"range start outside the diff", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 9, Side: Right, Line: 13}, "not in the diff"},
		{"range backwards", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 5, Side: Right, Line: 3}, "after it ends"},
		{"range RIGHT added before LEFT deleted", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 4, Side: Left, Line: 3}, "after it ends"},
		{"no side", Anchor{Path: "fetch.go", Line: 3}, "LEFT or RIGHT"},
		{"bad start side", Anchor{Path: "fetch.go", StartSide: "UP", StartLine: 1, Side: Right, Line: 3}, "LEFT or RIGHT"},
		{"rename without patch", Anchor{Path: "moved.go", Side: Right, Line: 1}, "has no diff"},
		{"binary", Anchor{Path: "logo.png", Side: Right, Line: 1}, "binary"},
		{"too large", Anchor{Path: "big.json", Side: Right, Line: 1}, "too large"},
	}
	for _, tt := range bad {
		err := Validate(files, tt.a, "")
		var ae *AnchorError
		if !errors.As(err, &ae) {
			t.Errorf("%s: Validate(%+v) = %v, want *AnchorError", tt.name, tt.a, err)
			continue
		}
		if !strings.Contains(ae.Reason, tt.reason) {
			t.Errorf("%s: reason %q, want it to contain %q", tt.name, ae.Reason, tt.reason)
		}
		if ae.Suggest != nil {
			t.Errorf("%s: unexpected suggestion %+v", tt.name, ae.Suggest)
		}
	}
}

func TestValidateQuotedMismatch(t *testing.T) {
	files := []File{mustFile(t, "fetch.go", multiHunk), mustFile(t, "gone.go", deletionsOnly)}
	tests := []struct {
		name    string
		a       Anchor
		quoted  string
		suggest *Anchor
	}{
		{"off by one, RIGHT", Anchor{Path: "fetch.go", Side: Right, Line: 12},
			"defer resp.Body.Close()", &Anchor{Path: "fetch.go", Side: Right, Line: 13}},
		{"quoted a deleted line from the RIGHT side", Anchor{Path: "fetch.go", Side: Right, Line: 4},
			`import "net/http"`, &Anchor{Path: "fetch.go", Side: Left, Line: 3}},
		{"context line keeps the LEFT side", Anchor{Path: "fetch.go", Side: Left, Line: 10},
			"}", &Anchor{Path: "fetch.go", Side: Left, Line: 12}},
		{"range keeps its length", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 2, Side: Right, Line: 3},
			`"net/http"`, &Anchor{Path: "fetch.go", StartSide: Right, StartLine: 3, Side: Right, Line: 4}},
		{"range collapses when the shifted start leaves the hunk", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 1, Side: Right, Line: 4},
			"defer resp.Body.Close()", &Anchor{Path: "fetch.go", Side: Right, Line: 13}},
		// Blank context lines are RIGHT 2 and 6; from RIGHT 5 the nearest is 6.
		{"nearest of several matches", Anchor{Path: "fetch.go", Side: Right, Line: 5},
			"   ", &Anchor{Path: "fetch.go", Side: Right, Line: 6}},
		{"no match anywhere", Anchor{Path: "fetch.go", Side: Right, Line: 3},
			"this text is not in the diff", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(files, tt.a, tt.quoted)
			var ae *AnchorError
			if !errors.As(err, &ae) {
				t.Fatalf("Validate = %v, want *AnchorError", err)
			}
			if !strings.Contains(ae.Reason, "not the quoted") {
				t.Errorf("reason %q", ae.Reason)
			}
			if !reflect.DeepEqual(ae.Suggest, tt.suggest) {
				t.Errorf("Suggest = %+v, want %+v", ae.Suggest, tt.suggest)
			}
			if ae.Suggest != nil {
				if err := Validate(files, *ae.Suggest, tt.quoted); err != nil {
					t.Errorf("the suggestion doesn't validate: %v", err)
				}
				if !strings.Contains(ae.Error(), "did you mean") {
					t.Errorf("Error() = %q", ae.Error())
				}
			}
		})
	}
}

func TestReanchor(t *testing.T) {
	files := []File{
		mustFile(t, "fetch.go", multiHunk),
		mustFile(t, "dup.md", patch("@@ -0,0 +1,4 @@", "+- x", "+- y", "+- x", "+- z")),
	}
	tests := []struct {
		name   string
		a      Anchor
		quoted string
		want   *Anchor // nil: not re-anchored
	}{
		{"off by one", Anchor{Path: "fetch.go", Side: Right, Line: 12},
			"defer resp.Body.Close()", &Anchor{Path: "fetch.go", Side: Right, Line: 13}},
		{"line not in the diff", Anchor{Path: "fetch.go", Side: Right, Line: 9},
			"  defer resp.Body.Close()  ", &Anchor{Path: "fetch.go", Side: Right, Line: 13}},
		{"multi-line quote uses its last line", Anchor{Path: "fetch.go", Side: Right, Line: 11},
			"resp, err := http.Get(url)\ndefer resp.Body.Close()\n", &Anchor{Path: "fetch.go", Side: Right, Line: 13}},
		{"LEFT side", Anchor{Path: "fetch.go", Side: Left, Line: 9},
			"}", &Anchor{Path: "fetch.go", Side: Left, Line: 12}},
		{"range keeps its length", Anchor{Path: "fetch.go", StartSide: Right, StartLine: 2, Side: Right, Line: 3},
			`"net/http"`, &Anchor{Path: "fetch.go", StartSide: Right, StartLine: 3, Side: Right, Line: 4}},
		{"range collapses when the shifted start isn't in the hunk", Anchor{Path: "fetch.go", StartLine: 1, Side: Right, Line: 4},
			"defer resp.Body.Close()", &Anchor{Path: "fetch.go", Side: Right, Line: 13}},
		{"too far away", Anchor{Path: "fetch.go", Side: Right, Line: 2}, "defer resp.Body.Close()", nil},
		{"only the same side", Anchor{Path: "fetch.go", Side: Right, Line: 4}, `import "net/http"`, nil},
		{"two matches nearby", Anchor{Path: "dup.md", Side: Right, Line: 4}, "- x", nil},
		{"blank quote", Anchor{Path: "fetch.go", Side: Right, Line: 5}, "  \n", nil},
		{"no quote", Anchor{Path: "fetch.go", Side: Right, Line: 12}, "", nil},
		{"file level", Anchor{Path: "fetch.go", FileLevel: true}, "}", nil},
		{"unknown file", Anchor{Path: "nope.go", Side: Right, Line: 1}, "}", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Reanchor(files, tt.a, tt.quoted)
			if tt.want == nil {
				if ok {
					t.Fatalf("re-anchored to %+v", got)
				}
				return
			}
			if !ok || !reflect.DeepEqual(got, *tt.want) {
				t.Fatalf("Reanchor = %+v, %v; want %+v", got, ok, *tt.want)
			}
			if err := Validate(files, got, tt.quoted); err != nil {
				t.Errorf("result doesn't validate: %v", err)
			}
		})
	}
}
