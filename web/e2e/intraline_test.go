//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// changed lists the marked parts of the rows matching sel, row by row ("|" between rows).
func (h *harness) changed(sel string) string {
	h.t.Helper()
	return h.str(fmt.Sprintf(`[...document.querySelectorAll(%q)].map(td => [...td.querySelectorAll('.ch')].map(s => s.textContent).join('')).join('|')`, sel))
}

// The changed part within a line: paired removed and added lines mark the
// words that differ, over the code colours, in the unified and split views;
// lines that mostly changed, and runs of lines of very different lengths,
// aren't marked.
func TestChangedParts(t *testing.T) {
	h := quick(t, "intraline", devserver.Options{NoSeed: true, Files: devserver.ColourSamples()}, "dark", "acme/payments/482")
	goCard := `.file-card[data-path="internal/fetch/retry.go"]`
	tsCard := `.file-card[data-path="web/src/drafts.ts"]`
	h.waitJS("colours", `document.querySelector('`+goCard+` tr.add td.code span.tk')`)

	// One word added: only the new line is marked.
	if got := h.changed(tsCard + ` tr td.code`); !strings.Contains(got, ", Severity") {
		t.Errorf("TS marks %q, want \", Severity\" on the import", got)
	}
	if n := h.count(tsCard + ` tr.del .ch`); n != 0 {
		t.Errorf("%d marks on removed TS lines (a pure insertion)", n)
	}
	// Two removed lines against four added ones aren't paired.
	if got := h.changed(tsCard + ` tr.add td.code`); strings.Contains(got, "severity") {
		t.Errorf("saveDraft's lines were paired: %q", got)
	}
	// Changed words carry their code colour too.
	if got := h.text(goCard + ` tr.del span.tn.ch`); got != "30" {
		t.Errorf("removed number marked %q, want 30", got)
	}
	if got := h.text(goCard + ` tr.add span.tn.ch`); got != "2" {
		t.Errorf("added number marked %q, want 2", got)
	}
	if !strings.Contains(h.changed(goCard+` tr.add td.code`), "Minute") || !strings.Contains(h.changed(goCard+` tr.del td.code`), "Second") {
		t.Errorf("Second → Minute not marked: %q / %q", h.changed(goCard+` tr.del td.code`), h.changed(goCard+` tr.add td.code`))
	}
	// A line that mostly changed isn't marked (MaxAttempts gained a long comment).
	if got := h.changed(goCard + ` tr.add td.code`); strings.Contains(got, "including") {
		t.Errorf("a mostly new line was marked: %q", got)
	}
	// The mark reads without colour: it's underlined.
	if deco := h.str(`getComputedStyle(document.querySelector('` + goCard + ` tr.add .ch')).textDecorationLine`); deco != "underline" {
		t.Errorf("text-decoration-line %q", deco)
	}
	unified := h.changed(goCard+` tr.del td.code`) + "/" + h.changed(goCard+` tr.add td.code`)
	h.elementShot("unified-dark", goCard)

	// Split view: the same marks on each side.
	h.blur()
	h.key("s")
	h.waitJS("split", `document.querySelector('`+goCard+` table.diff.split td.code.add .ch')`)
	if split := h.changed(goCard+` td.code.del`) + "/" + h.changed(goCard+` td.code.add`); strings.ReplaceAll(split, "|", "") != strings.ReplaceAll(unified, "|", "") {
		t.Errorf("split marks %q, unified %q", split, unified)
	}
	h.elementShot("split-dark", goCard)
	h.theme("light")
	h.elementShot("split-light", goCard)
	h.key("s")
	h.waitJS("unified", `!document.querySelector('table.diff.split')`)
	h.elementShot("unified-light", goCard)
	h.elementShot("unified-light-ts", tsCard)

	// With code colours off the marks stay.
	h.click(`[data-act="colours"]`)
	h.waitJS("plain", `!document.querySelector('#diff td.code span.tk')`)
	if got := h.text(goCard + ` tr.add .ch`); got == "" {
		t.Error("no marks with code colours off")
	}
	h.run(chromedp.Evaluate(`localStorage.removeItem("lgtme.codeColours"), ""`, new(string)))
	h.noConsoleErrors()
}

// A big replaced block: every pair would be compared at length, so a file's
// comparisons stop at a budget (intraline.ts FILE_CELLS) and the rest of the
// block gets no marks, without holding up the page.
func TestChangedPartsBudget(t *testing.T) {
	const pairs = 1000
	var mid []string
	for i := range 60 {
		mid = append(mid, fmt.Sprintf("v%d", i))
	}
	h := devserver.Hunk{Header: fmt.Sprintf("@@ -1,%d +1,%d @@", pairs, pairs)}
	// Each pair differs in its first and last argument, so neither common
	// ends nor the cut-off spare the comparison.
	for i := range pairs {
		h.Lines = append(h.Lines, devserver.Line{K: "del", O: i + 1, T: fmt.Sprintf("\tcall(a%d, %s, z%d)", i, strings.Join(mid, ", "), i)})
	}
	for i := range pairs {
		h.Lines = append(h.Lines, devserver.Line{K: "add", N: i + 1, T: fmt.Sprintf("\tcall(b%d, %s, y%d)", i, strings.Join(mid, ", "), i)})
	}
	f := devserver.File{Path: "gen/calls.go", Status: "modified", Additions: pairs, Deletions: pairs, Hunks: []devserver.Hunk{h}}
	hs := quick(t, "intraline-budget", devserver.Options{NoSeed: true, Files: []devserver.File{f}}, "dark", "acme/payments/482")
	card := `.file-card[data-path="gen/calls.go"]`
	hs.waitJS("first pair marked", `document.querySelector('`+card+` tr.del td.code .ch')`)
	marked := int(hs.num(`[...document.querySelectorAll('` + card + ` tr.del td.code')].filter(td => td.querySelector('.ch')).length`))
	if marked == 0 || marked >= pairs/2 {
		t.Errorf("%d of %d removed lines marked: want the first ones only, up to the budget", marked, pairs)
	}
	if got := hs.str(`[...document.querySelector('` + card + ` tr.del td.code').querySelectorAll('.ch')].map(s => s.textContent).join(' ')`); got != "a0 z0" {
		t.Errorf("the first removed line's marks: %q, want \"a0 z0\"", got)
	}
	if n := hs.num(`(() => { const rows = document.querySelectorAll('` + card + ` tr.add td.code'); return rows[rows.length - 1].querySelectorAll('.ch').length; })()`); n != 0 {
		t.Errorf("the last pair has %v marks, beyond the budget", n)
	}
	t.Logf("%d of %d pairs marked", marked, pairs)
	hs.noConsoleErrors()
}
