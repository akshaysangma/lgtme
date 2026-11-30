//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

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
	// A removed line and the line replacing it share a row.
	if h.str(`String([...document.querySelectorAll('table.diff.split tr')].some(tr => tr.querySelector('td.code.del') && tr.querySelector('td.code.add')))`) != "true" {
		t.Error("no removed line sits beside its replacement")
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

// The rendered view of a Markdown file: the document, changed blocks marked,
// removed text where it was; selecting a changed block asks about its lines.
func TestRenderedMarkdown(t *testing.T) {
	h := quick(t, "rendered", devserver.Options{NoSeed: true, WithDoc: true}, "dark", "acme/payments/482")
	card := `.file-card[data-path="` + devserver.DocPath + `"]`
	h.click(card + ` button[data-act="rendered"]`)
	h.waitJS("rendered document", `document.querySelector('`+card+` .doc h1')`)
	if s := h.text(card + " .doc h1"); s != "Retries" {
		t.Errorf("h1 = %q", s)
	}
	for _, sel := range []string{".doc table", ".doc blockquote", ".doc li.task .tick", ".doc h2"} {
		if h.count(card+" "+sel) == 0 {
			t.Errorf("no %s", sel)
		}
	}
	h.waitJS("image from the checkout", `(document.querySelector('`+card+` img.doc-img') || {}).src?.startsWith('blob:')`)
	if h.count(card+" .doc-block.changed") == 0 || h.count(card+" .doc-block.added") == 0 {
		t.Errorf("changed %d, added %d", h.count(card+" .doc-block.changed"), h.count(card+" .doc-block.added"))
	}
	if h.count(card+" .doc-removed") == 0 {
		t.Error("no removed-text marker")
	}
	h.eval(`document.querySelector('`+card+` .doc').scrollIntoView({block: "start"}), document.getElementById('diff').scrollBy(0, -50), ""`, new(string))
	h.shot("document")
	h.eval(`document.querySelector('`+card+` .doc-block.added:last-of-type, `+card+` img.doc-img').scrollIntoView({block: "center"}), ""`, new(string))
	h.shot("document-end")

	// The unchanged heading has no change mark (it's context inside the hunk,
	// so it can still be selected).
	if cls := h.str(`document.querySelector('` + card + ` .doc-block[data-lines="1-1"]').className`); strings.Contains(cls, "added") || strings.Contains(cls, "changed") {
		t.Errorf("the unchanged heading is marked: %q", cls)
	}

	// The changed list: Ask AI about its lines; the thread shows in the document.
	h.click(card + ` .doc-block.changed .doc-bar`)
	h.click(card + ` .doc-actions button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	if lbl := h.text(card + " .line-composer .loc"); !strings.Contains(lbl, "RETRIES.md") {
		t.Errorf("composer label %q", lbl)
	}
	h.run(input.InsertText("Is the cancellation case really untested?"))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("thread in the document", `document.querySelector('`+card+` .doc .ai-thread .msg-q')`)
	if h.count(card+" .doc-actions") != 0 {
		t.Error("the block's action bar stayed open after asking")
	}
	h.shot("thread")

	// Back to the code view.
	h.click(card + ` button[data-act="rendered"]`)
	h.waitJS("code view", `!document.querySelector('`+card+` .doc') && document.querySelector('`+card+` table.diff')`)
	h.noConsoleErrors()
}

// The rendered view opened while the checkout is still being prepared says
// so, then shows the document once it is ready.
func TestRenderedWhilePreparing(t *testing.T) {
	h := quick(t, "rendered-preparing", devserver.Options{NoSeed: true, WithDoc: true}, "dark", "acme/payments/482")
	h.allow = append(h.allow, "503")
	card := `.file-card[data-path="` + devserver.DocPath + `"]`
	h.waitJS("ready", `document.querySelector('.file-card')`)
	h.srv.SetWorkspace("preparing", "")
	h.click(card + ` button[data-act="rendered"]`)
	h.waitJS("not ready", `(document.querySelector('`+card+` .file-note')?.textContent || '').includes("isn't ready yet")`)
	h.srv.SetWorkspace("ready", "")
	h.waitJS("rendered document", `document.querySelector('`+card+` .doc h1')`)
	h.noConsoleErrors()
}

// The selection bar stays under the selected lines while the rows above it
// move: here an answer streams into a thread higher up in the same file. (The
// split view places the bar with the same code.)
func TestSelBarFollowsLayout(t *testing.T) {
	h := quick(t, "selbar", devserver.Options{NoSeed: true, NoPermission: true}, "dark", "acme/payments/482")
	h.ask(0, 3, 4)
	h.waitJS("answer started", `document.querySelector('.ai-thread:not(.pr-level) .msg-a')`)
	// Select lower down in the same file while the answer streams above it.
	h.eval(`document.querySelector('#diff tr[data-f="0"][data-i="30"]').scrollIntoView({block: "center"}), ""`, new(string))
	// Park the real pointer off the diff: rows moving under it would send
	// mouseovers that extend the (synthetic) drag.
	h.run(input.DispatchMouseEvent(input.MouseMoved, 5, 5))
	h.selectRows(0, 30, 31)
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	h.waitJSFor("answer done", `document.querySelector('.ai-thread:not(.pr-level) .msg-a.st-done')`, time.Minute)
	h.run(chromedp.Sleep(200 * time.Millisecond))
	gap := h.num(`(() => { const bar = document.querySelector('.sel-bar').getBoundingClientRect();
		const last = document.querySelector('#diff tr[data-f="0"][data-i="31"]').getBoundingClientRect();
		return bar.top - last.bottom; })()`)
	if gap < 0 || gap > 10 {
		h.shot("misplaced")
		t.Errorf("the selection bar is %.0fpx below the last selected line, want about 4 (selection %q)", gap, h.text(".sel-bar .lbl"))
	}
}

// In the rendered view, "show these lines" (a thread's location, a finding,
// a draft in the drawer) scrolls to the block showing them and flashes it.
func TestRenderedJump(t *testing.T) {
	h := quick(t, "rendered-jump", devserver.Options{NoSeed: true, WithDoc: true}, "dark", "acme/payments/482")
	card := `.file-card[data-path="` + devserver.DocPath + `"]`
	h.click(card + ` button[data-act="rendered"]`)
	h.waitJS("rendered document", `document.querySelector('`+card+` .doc h1')`)
	h.click(card + ` .doc-block.changed .doc-bar`)
	lines := h.str(`document.querySelector('` + card + ` .doc-block.changed').dataset.lines`)
	h.click(card + ` .doc-actions button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(input.InsertText("Is this right?"))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("thread in the document", `document.querySelector('`+card+` .doc .ai-thread .loc.link')`)

	// Scroll the block out of view, then use the thread's location link.
	h.eval(`(() => { const b = document.querySelector('`+card+` .doc-block[data-lines="`+lines+`"]');
		document.getElementById('diff').scrollBy(0, b.getBoundingClientRect().top - document.getElementById('diff').getBoundingClientRect().top + 400); return ""; })()`, new(string))
	h.eval(`document.querySelector('`+card+` .doc .ai-thread .loc.link').click(), ""`, new(string))
	h.waitJS("the block in view and flashed", `(() => { const b = document.querySelector('`+card+` .doc-block[data-lines="`+lines+`"]');
		const r = b.getBoundingClientRect(), p = document.getElementById('diff').getBoundingClientRect();
		return b.classList.contains('flash') && r.top >= p.top && r.bottom <= p.bottom; })()`)
	h.noConsoleErrors()
}

// The bar marking a thread's lines sits beside the code, not over its first
// character (unindented and wrapped lines start at the cell's left edge).
func TestThreadRangeBar(t *testing.T) {
	for _, view := range []string{"unified", "split"} {
		t.Run(view, func(t *testing.T) {
			h := quick(t, "range-bar-"+view, devserver.Options{NoSeed: true, NoPermission: true}, "dark", "acme/payments/482")
			h.run(chromedp.Evaluate(`localStorage.setItem("lgtme.diffView", "`+view+`"), location.reload(), ""`, new(string)))
			h.waitJS("diff", `document.querySelectorAll('.file-card').length > 0`)
			if view == "unified" {
				h.ask(0, 3, 5)
			} else {
				// A removed line in a modified file (all-added files keep one column).
				h.eval(`(() => { const td = document.querySelector('table.diff.split td.ln.l.del[data-i]'); td.scrollIntoView({block: "center"});
					for (const t of ["mousedown", "mouseup"]) td.dispatchEvent(new MouseEvent(t, {bubbles: true, cancelable: true, button: 0})); return ""; })()`, new(string))
				h.blur()
				h.key("a")
				h.waitJS("ask box", `document.querySelector('.line-composer.ask')`)
				h.click(`.line-composer button[data-act="chip"]`)
			}
			h.waitJS("lines marked", `document.querySelector('#diff .in-range')`)
			if view == "split" && h.count(`table.diff.split .in-range`) == 0 {
				t.Fatal("the marked lines aren't in the split view")
			}
			var bad []string
			h.eval(`(() => {
				const out = [];
				const codes = [...document.querySelectorAll('#diff tr.in-range > td.code, #diff td.code.in-range')];
				const rows = codes.map(c => c.closest('tr'));
				for (const tr of new Set(rows)) {
					for (const code of tr.querySelectorAll('td.code')) {
						if (getComputedStyle(code).boxShadow !== 'none') out.push('code cell ' + code.dataset.i + ': ' + getComputedStyle(code).boxShadow);
						const mk = code.previousElementSibling;
						if ((tr.classList.contains('in-range') || code.classList.contains('in-range')) && getComputedStyle(mk).boxShadow === 'none') out.push('no bar beside ' + (code.dataset.i || tr.dataset.i));
					}
				}
				return codes.length ? out : ['no marked lines'];
			})()`, &bad)
			if len(bad) > 0 {
				t.Errorf("thread range bar: %v", bad)
			}
		})
	}
}
