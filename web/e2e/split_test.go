//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// Split view: old and new side by side. Selecting on the old side asks about
// removed lines; threads show in both views.
func TestSplitView(t *testing.T) {
	h := quick(t, "split", devserver.Options{NoSeed: true}, "dark", "acme/payments/482")
	h.run(chromedp.Evaluate(`localStorage.removeItem("lgtme.diffView"), ""`, new(string)))
	h.blur()
	h.key("s")
	h.waitJS("split tables", `document.querySelector('table.diff.split')`)
	if h.str(`document.querySelector('[data-act="split"]').getAttribute('aria-pressed')`) != "true" {
		t.Error("the Split button isn't pressed")
	}
	// New files keep one column; a modified file is split.
	if h.count(`.only-add table.diff.split`) != 0 {
		t.Error("an all-added file was split")
	}
	file := h.str(`(() => { const c = document.querySelector('table.diff.split').closest('.file-card'); return c.dataset.path; })()`)

	// Click a removed line's number on the left; its cells are selected.
	var ok bool
	h.eval(`(() => {
		const td = document.querySelector('table.diff.split td.ln.del[data-i]');
		if (!td) return false;
		td.scrollIntoView({block: "center"});
		for (const t of ["mousedown", "mouseup"]) td.dispatchEvent(new MouseEvent(t, {bubbles: true, cancelable: true, button: 0}));
		return true;
	})()`, &ok)
	if !ok {
		t.Fatal("no removed line in the split view")
	}
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	if h.count(`table.diff.split td.code.del.sel`) != 1 {
		t.Errorf("selected cells: %d", h.count(`table.diff.split td.code.sel`))
	}
	if lbl := h.text(".sel-bar .lbl"); !strings.Contains(lbl, "old") && !strings.Contains(lbl, "L") {
		t.Errorf("selection label %q", lbl)
	}
	h.shot("selected")

	// Ask: the thread opens under that row, spanning both halves.
	h.key("a")
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(input.InsertText("Why was this removed?"))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("thread in the split view", `document.querySelector('table.diff.split tr.thread-row .ai-thread .msg-q')`)
	h.waitJS("answer started", `document.querySelector('table.diff.split .ai-thread .msg-a')`)
	h.shot("thread")

	// Back to one column: the thread is still there; the choice is remembered.
	h.blur()
	h.key("s")
	h.waitJS("unified again", `!document.querySelector('table.diff.split')`)
	if h.count(`.file-card[data-path="`+file+`"] tr.thread-row .ai-thread`) == 0 {
		t.Error("the thread disappeared in the unified view")
	}
	if v := h.str(`localStorage.getItem("lgtme.diffView") || ""`); v != "unified" {
		t.Errorf("stored view %q", v)
	}
	h.noConsoleErrors()
}
