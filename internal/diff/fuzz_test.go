package diff

import "testing"

// FuzzParsePatch checks that ParsePatch never panics and that what it accepts
// is consistent: line numbers start at the header's start and increase by
// one per line, each side's line count matches the header, and every line
// can be found again with LineText.
func FuzzParsePatch(f *testing.F) {
	for _, s := range []string{
		"", multiHunk, deletionsOnly, additionsOnly, crlf, noNewline, missingCounts,
		"@@ -1,3 +1,3 @@\n a\n-b\n+c\n d\n",
		"@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+a",
		"@@ -3,0 +4,2 @@ ctx\n+x\n+y\n@@ -9,2 +11 @@\n-p\n q",
		"@@ -1,2 +1,2 @@\n\n-x\n+y",
		"@@ -0,0 +0,0 @@",
		"@@ -1,1 +1,1 @@\r\n-\r\n+\r",
		"@@ -99999999999 +1 @@\n a",
		"Binary files a/x and b/x differ",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		hunks, err := ParsePatch(p)
		if err != nil {
			return
		}
		file := File{Path: "f", Hunks: hunks}
		for hi, h := range hunks {
			if h.Lines == nil {
				t.Fatalf("hunk %d: nil Lines", hi)
			}
			nextOld, nextNew := h.OldStart, h.NewStart
			var oldCount, newCount int
			for li, l := range h.Lines {
				switch l.Kind {
				case Ctx, Del:
					if l.Old != nextOld || l.Old <= 0 {
						t.Fatalf("hunk %d line %d: old %d, want %d", hi, li, l.Old, nextOld)
					}
					nextOld++
					oldCount++
				case Add:
					if l.Old != 0 {
						t.Fatalf("hunk %d line %d: added line has old number %d", hi, li, l.Old)
					}
				default:
					t.Fatalf("hunk %d line %d: kind %q", hi, li, l.Kind)
				}
				switch l.Kind {
				case Ctx, Add:
					if l.New != nextNew || l.New <= 0 {
						t.Fatalf("hunk %d line %d: new %d, want %d", hi, li, l.New, nextNew)
					}
					nextNew++
					newCount++
				case Del:
					if l.New != 0 {
						t.Fatalf("hunk %d line %d: deleted line has new number %d", hi, li, l.New)
					}
				}
				if _, ok := file.LineText(Right, l.New); l.Kind != Del && !ok {
					t.Fatalf("hunk %d line %d: RIGHT %d not found", hi, li, l.New)
				}
				if _, ok := file.LineText(Left, l.Old); l.Kind != Add && !ok {
					t.Fatalf("hunk %d line %d: LEFT %d not found", hi, li, l.Old)
				}
			}
			if oldCount != h.OldLines || newCount != h.NewLines {
				t.Fatalf("hunk %d: %d old and %d new lines, header says %d and %d", hi, oldCount, newCount, h.OldLines, h.NewLines)
			}
		}
		// Validate must not panic on anchors around the parsed lines either.
		for _, side := range []Side{Left, Right} {
			for _, line := range []int{0, 1, 2, 5} {
				a := Anchor{Path: "f", StartSide: side, StartLine: 1, Side: side, Line: line}
				_ = Validate([]File{file}, a, "x")
				// A re-anchored comment always lands on a valid place.
				for _, h := range file.Hunks {
					for _, l := range h.Lines {
						if got, ok := Reanchor([]File{file}, a, l.Text); ok {
							if err := Validate([]File{file}, got, l.Text); err != nil {
								t.Fatalf("Reanchor(%+v, %q) = %+v, which doesn't validate: %v", a, l.Text, got, err)
							}
						}
					}
				}
			}
		}
	})
}
