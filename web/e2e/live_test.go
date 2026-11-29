//go:build e2e && live

// Live browser test against a real `lgtme serve` (real agent, real GitHub).
// It posts a review, so point it at a sandbox PR you own:
//
//	LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#1) \
//	LGTME_LIVE_FILE=internal/fetch/retry.go LGTME_LIVE_LINES=14-23 \
//	go test -tags e2e,live -run TestLiveReview -timeout 15m ./web/e2e/
package e2e

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func TestLiveReview(t *testing.T) {
	url := os.Getenv("LGTME_LIVE_URL")
	if url == "" {
		t.Skip("set LGTME_LIVE_URL (from `lgtme open --no-browser`)")
	}
	file := envOr("LGTME_LIVE_FILE", "internal/fetch/retry.go")
	var from, to int
	if _, err := fmt.Sscanf(envOr("LGTME_LIVE_LINES", "14-23"), "%d-%d", &from, &to); err != nil {
		t.Fatal(err)
	}
	question := envOr("LGTME_LIVE_QUESTION", "Is this abstraction pulling its weight, or is it complexity we'll have to maintain for nothing? If it should change, propose a review comment.")

	h := newBrowser(t, "live", 12*time.Minute)
	h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "dark"}}))
	h.run(chromedp.Navigate(url))
	h.waitJSFor("the diff", `document.querySelectorAll('.file-card').length > 0`, 60*time.Second)
	// The worktree pill only shows while preparing or on error.
	h.waitJSFor("worktree ready", `!document.getElementById('workspace-pill')`, 3*time.Minute)
	h.shot("pr")

	// Find the file and the diff rows showing new lines from..to.
	var fi, rowFrom, rowTo int
	h.eval(fmt.Sprintf(`(() => {
		const card = [...document.querySelectorAll('.file-card')].find(c => c.dataset.path === %q);
		if (!card) return [-1, -1, -1];
		const f = +card.id.slice(5);
		// The new-line number is the last number cell (all-added files have only that one).
		const row = n => { const tr = [...card.querySelectorAll('tr[data-i]')].find(tr => [...tr.querySelectorAll('td.ln')].pop()?.textContent === String(n)); return tr ? +tr.dataset.i : -1; };
		return [f, row(%d), row(%d)];
	})()`, file, from, to), &[]*int{&fi, &rowFrom, &rowTo})
	if fi < 0 || rowFrom < 0 || rowTo < 0 {
		t.Fatalf("lines %d-%d of %s not in the diff (file %d, rows %d-%d)", from, to, file, fi, rowFrom, rowTo)
	}
	h.eval(fmt.Sprintf(`document.querySelector('#diff tr[data-f="%d"][data-i="%d"]').scrollIntoView({block: "center"}), ""`, fi, rowFrom), new(string))
	h.gutter("mousedown", fi, rowFrom, false)
	h.gutter("mouseup", fi, rowFrom, false)
	h.gutter("mousedown", fi, rowTo, true)
	h.gutter("mouseup", fi, rowTo, true)
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	h.shot("selection")

	h.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, question, chromedp.ByQuery))
	h.shot("question")
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread", `document.querySelector('.ai-thread:not(.pr-level) .msg-q')`)

	liveAnswer(t, h)
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .msg-a.st-done`, chromedp.ByQuery))
	h.shot("answer")
	findings := h.count(".ai-thread:not(.pr-level) .finding")
	t.Logf("answer: %d findings\n%s", findings, h.text(".ai-thread:not(.pr-level) .msg-a"))
	if findings == 0 {
		t.Fatal("the agent proposed no comment; nothing to submit")
	}

	// Accept the first finding and submit it as a Comment review.
	h.click(`.ai-thread:not(.pr-level) .finding.st-proposed button[data-act="accept"]`)
	h.waitJS("accepted", `document.querySelector('.ai-thread:not(.pr-level) .finding.st-accepted')`)
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .finding.st-accepted`, chromedp.ByQuery))
	h.shot("accepted")
	h.blur()
	h.key("d")
	h.waitJS("drawer", `document.querySelector('.drawer.open')`)
	h.shot("drawer")
	h.click(`.drawer-f .btn.primary`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	h.click(`input[name="verdict"][value="COMMENT"]`)
	h.run(chromedp.SendKeys(`#summary`, "[LGTMe e2e] Live browser test of the thin slice.", chromedp.ByQuery))
	h.shot("submit")
	h.click(`#submit-dialog button[data-act="submit"]`)
	h.waitJSFor("submitted", `document.getElementById('review-url')`, 2*time.Minute)
	var href string
	h.eval(`document.getElementById('review-url').href`, &href)
	t.Logf("review: %s", href)
	if !strings.Contains(href, "#pullrequestreview-") {
		t.Errorf("review URL %q", href)
	}
	h.shot("submitted")
	h.click(`#submit-dialog .btn.primary`)
	h.waitJS("posted", `document.querySelector('.finding.st-posted')`)
	h.shot("posted")
	h.noConsoleErrors()
}

// liveAnswer waits for the newest line-thread answer to finish, allowing any
// permission the agent asks for.
func liveAnswer(t *testing.T, h *harness) {
	t.Helper()
	const last = `[...document.querySelectorAll('.ai-thread:not(.pr-level) .msg-a')].pop()`
	shotStreaming := false
	deadline := time.Now().Add(8 * time.Minute)
	for {
		var state string
		h.eval(`(() => {
			const a = `+last+`;
			if (document.querySelector('.perm button[data-act="allow"]')) return "perm";
			if (!a) return "none";
			return [...a.classList].find(c => c.startsWith('st-')) || "none";
		})()`, &state)
		var text string
		h.eval(`(`+last+` || {}).textContent || ""`, &text)
		switch state {
		case "st-done":
			return
		case "st-error", "st-stopped":
			h.shot("answer-failed")
			t.Fatalf("answer ended as %s: %s", state, text)
		case "perm":
			h.run(chromedp.ScrollIntoView(`.perm`, chromedp.ByQuery))
			h.shot("permission")
			h.click(`.perm button[data-act="allow"]`)
		default:
			if !shotStreaming && len(text) > 200 {
				shotStreaming = true
				h.shot("streaming")
			}
			if time.Now().After(deadline) {
				h.shot("timeout")
				t.Fatal("no answer in time")
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}

// liveOpen opens LGTME_LIVE_URL in a dark headless Chrome and waits for the
// diff and the PR checkout.
func liveOpen(t *testing.T, name string) *harness {
	t.Helper()
	url := os.Getenv("LGTME_LIVE_URL")
	if url == "" {
		t.Skip("set LGTME_LIVE_URL (from `lgtme open --no-browser`)")
	}
	h := newBrowser(t, name, 12*time.Minute)
	h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "dark"}}))
	h.run(chromedp.Navigate(url))
	h.waitJSFor("the diff", `document.querySelectorAll('.file-card').length > 0`, 60*time.Second)
	h.waitJSFor("worktree ready", `!document.getElementById('workspace-pill')`, 3*time.Minute)
	return h
}

// TestLiveSplit asks about removed lines in the split view:
//
//	LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#4) \
//	LGTME_LIVE_FILE=internal/fetch/fetch.go LGTME_LIVE_OLD_LINES=38-40 \
//	go test -tags e2e,live -run TestLiveSplit -timeout 15m ./web/e2e/
func TestLiveSplit(t *testing.T) {
	h := liveOpen(t, "live-split")
	file := envOr("LGTME_LIVE_FILE", "internal/fetch/fetch.go")
	var from, to int
	if _, err := fmt.Sscanf(envOr("LGTME_LIVE_OLD_LINES", "38-40"), "%d-%d", &from, &to); err != nil {
		t.Fatal(err)
	}
	question := envOr("LGTME_LIVE_QUESTION", "The old code only accepted 200 OK. What changes for callers now that this check is gone? Answer briefly.")
	h.run(chromedp.Evaluate(`localStorage.removeItem("lgtme.diffView"), ""`, new(string)))
	h.click(`[data-act="split"]`)
	card := fmt.Sprintf(`.file-card[data-path=%q]`, file)
	h.waitJS("split view", `document.querySelector('`+card+` table.diff.split')`)
	h.shot("split")

	// Click the first removed line's number on the left, shift-click the last.
	oldCell := func(n int) string {
		return fmt.Sprintf(`[...document.querySelectorAll('%s table.diff.split td.ln.l.del[data-i]')].find(td => td.textContent === "%d")`, card, n)
	}
	for _, c := range []struct {
		n     int
		shift bool
	}{{from, false}, {to, true}} {
		var ok bool
		h.eval(fmt.Sprintf(`(() => { const td = %s; if (!td) return false; td.scrollIntoView({block: "center"});
			for (const t of ["mousedown", "mouseup"]) td.dispatchEvent(new MouseEvent(t, {bubbles: true, cancelable: true, button: 0, shiftKey: %t}));
			return true; })()`, oldCell(c.n), c.shift), &ok)
		if !ok {
			t.Fatalf("old line %d of %s isn't a removed line in the split view", c.n, file)
		}
	}
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	if n := h.count(card + ` table.diff.split td.code.l.del.sel`); n != to-from+1 {
		t.Errorf("selected %d old cells, want %d", n, to-from+1)
	}
	if n := h.count(card + ` table.diff.split td.code.r.sel`); n != 0 {
		t.Errorf("%d new-side cells selected", n)
	}
	want := fmt.Sprintf("L%d (old)–L%d (old)", from, to)
	if lbl := h.text(".sel-bar .lbl"); !strings.Contains(lbl, want) {
		t.Errorf("selection label %q, want %q", lbl, want)
	}
	h.shot("selection")

	h.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, question, chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread in the split view", `document.querySelector('`+card+` table.diff.split tr.thread-row .ai-thread .msg-q')`)
	liveAnswer(t, h)
	var loc string
	h.eval(`(() => { const a = [...document.querySelectorAll('.ai-thread:not(.pr-level) .msg-a')].pop(); return a.closest('.ai-thread').querySelector('.loc').textContent; })()`, &loc)
	if !strings.Contains(loc, want) {
		t.Errorf("thread anchored at %q, want %q", loc, want)
	}
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .msg-a.st-done`, chromedp.ByQuery))
	h.shot("answer")
	t.Logf("answer at %s:\n%s", loc, h.text(".ai-thread:not(.pr-level) .msg-a.st-done"))
	h.noConsoleErrors()
}

// TestLiveRendered shows a Markdown file rendered (with an image from the
// checkout) and asks about a changed block. With LGTME_LIVE_SUBMIT=1 it also
// posts the agent's finding (if any) as a Comment review.
//
//	LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#4) \
//	LGTME_LIVE_DOC=docs/FETCH.md LGTME_LIVE_BLOCK="Any status outside 2xx" \
//	go test -tags e2e,live -run TestLiveRendered -timeout 15m ./web/e2e/
func TestLiveRendered(t *testing.T) {
	h := liveOpen(t, "live-rendered")
	doc := envOr("LGTME_LIVE_DOC", "docs/FETCH.md")
	block := envOr("LGTME_LIVE_BLOCK", "Any status outside 2xx")
	question := envOr("LGTME_LIVE_QUESTION", "Does this paragraph match what GetJSON actually does now? If not, propose a review comment.")
	card := fmt.Sprintf(`.file-card[data-path=%q]`, doc)
	h.click(card + ` button[data-act="rendered"]`)
	h.waitJSFor("rendered document", `document.querySelector('`+card+` .doc h1')`, 30*time.Second)
	h.waitJSFor("image from the checkout", `(document.querySelector('`+card+` img.doc-img') || {}).src?.startsWith('blob:')`, 30*time.Second)
	var natural int
	h.eval(`document.querySelector('`+card+` img.doc-img').naturalWidth`, &natural)
	if natural == 0 {
		t.Error("the image didn't decode")
	}
	for _, sel := range []string{".doc-block.changed", ".doc-block.added", ".doc-removed", ".doc table", ".doc blockquote", ".doc li.task"} {
		if h.count(card+" "+sel) == 0 {
			t.Errorf("no %s", sel)
		}
	}
	h.eval(`document.querySelector('`+card+` .doc').scrollIntoView({block: "start"}), document.getElementById('diff').scrollBy(0, -50), ""`, new(string))
	h.shot("document")

	target := fmt.Sprintf(`[...document.querySelectorAll('%s .doc-block')].find(b => b.textContent.includes(%q))`, card, block)
	var cls string
	h.eval(`(`+target+` || {}).className || ""`, &cls)
	if !strings.Contains(cls, "changed") && !strings.Contains(cls, "added") {
		t.Fatalf("block %q isn't marked as changed (class %q)", block, cls)
	}
	h.eval(`(() => { const b = `+target+`; b.scrollIntoView({block: "center"}); b.querySelector('.doc-bar').click(); return ""; })()`, new(string))
	h.waitJS("block actions", `document.querySelector('`+card+` .doc-actions button[data-act="ask"]')`)
	h.shot("block")
	h.click(card + ` .doc-actions button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	if lbl := h.text(card + " .line-composer .loc"); !strings.Contains(lbl, "FETCH.md") || strings.Contains(lbl, "(old)") {
		t.Errorf("composer label %q", lbl)
	}
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, question, chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread in the document", `document.querySelector('`+card+` .doc .ai-thread .msg-q')`)
	liveAnswer(t, h)
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .msg-a.st-done`, chromedp.ByQuery))
	h.shot("answer")
	t.Logf("answer:\n%s", h.text(".ai-thread:not(.pr-level) .msg-a.st-done"))

	if os.Getenv("LGTME_LIVE_SUBMIT") == "1" && h.count(card+` .doc .finding.st-proposed button[data-act="accept"]`) > 0 {
		h.click(card + ` .doc .finding.st-proposed button[data-act="accept"]`)
		h.waitJS("accepted", `document.querySelector('`+card+` .doc .finding.st-accepted')`)
		h.click(`[data-act="open-submit"]`)
		h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
		h.click(`input[name="verdict"][value="COMMENT"]`)
		h.run(chromedp.SendKeys(`#summary`, "[LGTMe e2e] Live test of the rendered Markdown view.", chromedp.ByQuery))
		h.click(`#submit-dialog button[data-act="submit"]`)
		h.waitJSFor("submitted", `document.getElementById('review-url')`, 2*time.Minute)
		var href string
		h.eval(`document.getElementById('review-url').href`, &href)
		t.Logf("review: %s", href)
		h.click(`#submit-dialog .btn.primary`)
		h.waitJS("posted", `document.querySelector('`+card+` .doc .finding.st-posted')`)
		h.shot("posted")
	}
	h.noConsoleErrors()
}
