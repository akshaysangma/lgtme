// Package diff parses GitHub's per-file patches and validates review-comment
// anchors against them.
package diff

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Side string // "LEFT" | "RIGHT"

const (
	Left  Side = "LEFT"
	Right Side = "RIGHT"
)

type LineKind string // "ctx" | "add" | "del"

const (
	Ctx LineKind = "ctx"
	Add LineKind = "add"
	Del LineKind = "del"
)

type Line struct {
	Kind      LineKind `json:"k"`
	Old       int      `json:"o,omitempty"` // 0 for added lines
	New       int      `json:"n,omitempty"` // 0 for deleted lines
	Text      string   `json:"t"`
	NoNewline bool     `json:"nn,omitempty"`
}

type Hunk struct {
	Header                                 string `json:"header"`
	OldStart, OldLines, NewStart, NewLines int    `json:"-"`
	Lines                                  []Line `json:"lines"`
}

type File struct {
	Path      string `json:"path"`
	PrevPath  string `json:"prevPath,omitempty"`
	Status    string `json:"status"` // added, modified, removed, renamed, …
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	TooLarge  bool   `json:"tooLarge,omitempty"` // GitHub sent no patch, or it couldn't be parsed
	// ParseError is set when GitHub's patch couldn't be parsed.
	ParseError string `json:"parseError,omitempty"`
	Hunks      []Hunk `json:"hunks"`
}

// Anchor mirrors GitHub's review-thread fields. Line/Side is the END of the range.
type Anchor struct {
	Path      string `json:"path"`
	FileLevel bool   `json:"fileLevel,omitempty"`
	StartSide Side   `json:"startSide,omitempty"`
	StartLine int    `json:"startLine,omitempty"`
	Side      Side   `json:"side,omitempty"`
	Line      int    `json:"line,omitempty"`
}

// maxLine bounds header numbers so line arithmetic can't overflow.
const maxLine = 1 << 30

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// ParsePatch parses the `patch` of one file as returned by GitHub's REST API:
// hunks only, without `diff --git`/`---`/`+++` headers. Line text keeps any
// trailing "\r". An empty patch has no hunks.
func ParsePatch(patch string) ([]Hunk, error) {
	if patch == "" {
		return nil, nil
	}
	lines := strings.Split(patch, "\n")
	// A trailing newline leaves one empty element that isn't a line.
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var hunks []Hunk
	i := 0
	for i < len(lines) {
		h, err := parseHeader(lines[i])
		if err != nil {
			return nil, fmt.Errorf("patch line %d: %w", i+1, err)
		}
		i++
		oldN, newN := h.OldStart, h.NewStart
		remOld, remNew := h.OldLines, h.NewLines
		for ; i < len(lines); i++ {
			l := lines[i]
			if strings.HasPrefix(l, `\`) {
				if len(h.Lines) == 0 {
					return nil, fmt.Errorf("patch line %d: %q before any line of the hunk", i+1, l)
				}
				h.Lines[len(h.Lines)-1].NoNewline = true
				continue
			}
			if remOld == 0 && remNew == 0 {
				break
			}
			kind, text := Ctx, ""
			if l != "" { // an empty line is a context line whose leading space was stripped
				text = l[1:]
				switch l[0] {
				case ' ':
				case '-':
					kind = Del
				case '+':
					kind = Add
				default:
					return nil, fmt.Errorf("patch line %d: unexpected line %q in hunk %q", i+1, l, h.Header)
				}
			}
			ln := Line{Kind: kind, Text: text}
			if kind != Add {
				if remOld == 0 {
					return nil, fmt.Errorf("patch line %d: hunk %q has more old lines than its header says", i+1, h.Header)
				}
				ln.Old = oldN
				oldN++
				remOld--
			}
			if kind != Del {
				if remNew == 0 {
					return nil, fmt.Errorf("patch line %d: hunk %q has more new lines than its header says", i+1, h.Header)
				}
				ln.New = newN
				newN++
				remNew--
			}
			h.Lines = append(h.Lines, ln)
		}
		if remOld != 0 || remNew != 0 {
			return nil, fmt.Errorf("hunk %q is truncated: %d old and %d new lines missing", h.Header, remOld, remNew)
		}
		hunks = append(hunks, h)
	}
	return hunks, nil
}

func parseHeader(l string) (Hunk, error) {
	m := hunkHeader.FindStringSubmatch(l)
	if m == nil {
		return Hunk{}, fmt.Errorf("expected a hunk header, got %q", l)
	}
	num := func(s string, def int) (int, error) {
		if s == "" {
			return def, nil
		}
		n, err := strconv.Atoi(s)
		if err != nil || n > maxLine {
			return 0, fmt.Errorf("hunk header %q: number %q out of range", l, s)
		}
		return n, nil
	}
	h := Hunk{Header: strings.TrimSuffix(l, "\r"), Lines: []Line{}}
	var err error
	if h.OldStart, err = num(m[1], 0); err != nil {
		return Hunk{}, err
	}
	if h.OldLines, err = num(m[2], 1); err != nil {
		return Hunk{}, err
	}
	if h.NewStart, err = num(m[3], 0); err != nil {
		return Hunk{}, err
	}
	if h.NewLines, err = num(m[4], 1); err != nil {
		return Hunk{}, err
	}
	if (h.OldLines > 0 && h.OldStart == 0) || (h.NewLines > 0 && h.NewStart == 0) {
		return Hunk{}, fmt.Errorf("hunk header %q: line numbers start at 1", l)
	}
	return h, nil
}

// has reports whether l is visible on side: RIGHT shows added and context
// lines by new number, LEFT shows deleted and context lines by old number.
func (l Line) has(side Side, line int) bool {
	switch side {
	case Right:
		return l.Kind != Del && l.New == line
	case Left:
		return l.Kind != Add && l.Old == line
	}
	return false
}

// find returns the hunk and position of a line on one side, or -1, -1.
func (f File) find(side Side, line int) (hunk, pos int) {
	if line <= 0 {
		return -1, -1
	}
	for hi, h := range f.Hunks {
		for li, l := range h.Lines {
			if l.has(side, line) {
				return hi, li
			}
		}
	}
	return -1, -1
}

// LineText returns the text of a line in the diff (without the +/-/space
// prefix), or false when the line isn't part of any hunk on that side.
func (f File) LineText(side Side, line int) (string, bool) {
	h, i := f.find(side, line)
	if h < 0 {
		return "", false
	}
	return f.Hunks[h].Lines[i].Text, true
}

// AnchorError explains why an anchor can't be placed on the diff. Suggest,
// when set, is an anchor whose end line matches the quoted text.
type AnchorError struct {
	Reason  string
	Suggest *Anchor
}

func (e *AnchorError) Error() string {
	msg := "invalid anchor: " + e.Reason
	if s := e.Suggest; s != nil {
		msg += fmt.Sprintf(" (did you mean %s line %d?)", s.Side, s.Line)
	}
	return msg
}

// Validate checks: path in files; side lines exist (RIGHT = add/ctx by New, LEFT = del/ctx by Old);
// start and end in the SAME hunk; start before end; quoted (if non-empty) equals the end line's
// text ignoring leading/trailing whitespace. On a quoted mismatch it searches the file's hunks for
// the quoted text and returns *AnchorError with Suggest set. FileLevel anchors need only the path.
//
// A multi-line quote is compared by its last non-blank line, the one the end
// of the anchor points at.
func Validate(files []File, a Anchor, quoted string) error {
	var f *File
	for i := range files {
		if files[i].Path == a.Path {
			f = &files[i]
			break
		}
	}
	if f == nil {
		return &AnchorError{Reason: fmt.Sprintf("%q is not one of the PR's files", a.Path)}
	}
	if a.FileLevel {
		return nil
	}
	if a.Side != Left && a.Side != Right {
		return &AnchorError{Reason: fmt.Sprintf("side %q must be LEFT or RIGHT", a.Side)}
	}
	if len(f.Hunks) == 0 {
		why := "it has no diff"
		switch {
		case f.Binary:
			why = "it is a binary file"
		case f.TooLarge:
			why = "GitHub didn't send its diff (too large)"
		}
		return &AnchorError{Reason: fmt.Sprintf("can't comment on lines of %s: %s; use a file-level comment", a.Path, why)}
	}
	endHunk, endPos := f.find(a.Side, a.Line)
	if endHunk < 0 {
		return &AnchorError{Reason: fmt.Sprintf("%s line %d of %s is not in the diff", a.Side, a.Line, a.Path)}
	}
	if a.StartLine != 0 {
		startSide := a.StartSide
		if startSide == "" {
			startSide = a.Side
		}
		if startSide != Left && startSide != Right {
			return &AnchorError{Reason: fmt.Sprintf("start side %q must be LEFT or RIGHT", a.StartSide)}
		}
		startHunk, startPos := f.find(startSide, a.StartLine)
		switch {
		case startHunk < 0:
			return &AnchorError{Reason: fmt.Sprintf("%s line %d of %s is not in the diff", startSide, a.StartLine, a.Path)}
		case startHunk != endHunk:
			return &AnchorError{Reason: fmt.Sprintf("the range %s %d – %s %d spans two hunks; a comment must stay within one", startSide, a.StartLine, a.Side, a.Line)}
		case startPos > endPos:
			return &AnchorError{Reason: fmt.Sprintf("the range starts (%s %d) after it ends (%s %d)", startSide, a.StartLine, a.Side, a.Line)}
		}
	}
	if quoted == "" {
		return nil
	}
	want := lastNonBlank(quoted)
	got := f.Hunks[endHunk].Lines[endPos].Text
	if strings.TrimSpace(got) == want {
		return nil
	}
	return &AnchorError{
		Reason:  fmt.Sprintf("%s line %d of %s is %q, not the quoted %q", a.Side, a.Line, a.Path, strings.TrimSpace(got), want),
		Suggest: suggest(f, a, want),
	}
}

func lastNonBlank(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return strings.TrimSpace(s)
}

// suggest finds the line whose text is want, nearest to the anchor's end on
// the same side. A range keeps its length when its shifted start is still
// in the same hunk on the same side; otherwise the suggestion is one line.
func suggest(f *File, a Anchor, want string) *Anchor {
	var best *Anchor
	bestHunk, bestPos, bestDist := -1, -1, 0
	for hi, h := range f.Hunks {
		for li, l := range h.Lines {
			if strings.TrimSpace(l.Text) != want {
				continue
			}
			side, n := a.Side, 0
			switch {
			case l.Kind == Add:
				side, n = Right, l.New
			case l.Kind == Del:
				side, n = Left, l.Old
			case side == Left:
				n = l.Old
			default:
				n = l.New
			}
			dist := n - a.Line
			if dist < 0 {
				dist = -dist
			}
			if side != a.Side {
				dist += maxLine
			}
			if best == nil || dist < bestDist {
				best = &Anchor{Path: a.Path, Side: side, Line: n}
				bestHunk, bestPos, bestDist = hi, li, dist
			}
		}
	}
	if best == nil {
		return nil
	}
	startSide := a.StartSide
	if startSide == "" {
		startSide = a.Side
	}
	if span := a.Line - a.StartLine; a.StartLine != 0 && span > 0 && startSide == a.Side && best.Side == a.Side {
		if h, p := f.find(best.Side, best.Line-span); h == bestHunk && p <= bestPos {
			best.StartLine, best.StartSide = best.Line-span, best.Side
		}
	}
	return best
}

// ReanchorWindow is how far (in lines) Reanchor looks from the given end line.
const ReanchorWindow = 10

// Reanchor places an anchor by its quoted text when its line number is a
// little off: it looks for the line on the same side, within ReanchorWindow
// lines of the anchor's end line, whose text equals the quote's last
// non-blank line ignoring leading and trailing whitespace. Only a unique
// match counts. A range keeps its length when the shifted range is still
// valid; otherwise the result is that one line. ok is false when there is
// no quote or no unique match; the result always passes Validate.
func Reanchor(files []File, a Anchor, quoted string) (Anchor, bool) {
	var f *File
	for i := range files {
		if files[i].Path == a.Path {
			f = &files[i]
			break
		}
	}
	want := lastNonBlank(quoted)
	if f == nil || a.FileLevel || want == "" || (a.Side != Left && a.Side != Right) {
		return Anchor{}, false
	}
	found := 0
	match := 0
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			n := l.New
			if a.Side == Left {
				n = l.Old
			}
			if !l.has(a.Side, n) || n < a.Line-ReanchorWindow || n > a.Line+ReanchorWindow {
				continue
			}
			if strings.TrimSpace(l.Text) == want {
				found++
				match = n
			}
		}
	}
	if found != 1 {
		return Anchor{}, false
	}
	one := Anchor{Path: a.Path, Side: a.Side, Line: match}
	if a.StartLine != 0 && a.StartLine != a.Line {
		r := one
		r.StartSide, r.StartLine = a.StartSide, a.StartLine
		if a.StartSide == "" || a.StartSide == a.Side {
			r.StartSide, r.StartLine = a.Side, a.StartLine+match-a.Line
		}
		if r.StartLine > 0 && r.StartLine != r.Line && Validate(files, r, quoted) == nil {
			return r, true
		}
	}
	if Validate(files, one, quoted) != nil {
		return Anchor{}, false
	}
	return one, true
}
