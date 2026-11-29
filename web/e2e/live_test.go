//go:build e2e && live

// Live browser test against a real `lgtme serve` (real agent, real GitHub).
// It posts a review, so point it at a sandbox PR you own:
//
//	LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#1) \
//	LGTME_LIVE_FILE=internal/fetch/retry.go LGTME_LIVE_LINES=14-23 \
//	go test -tags e2e,live -run TestLive -timeout 15m ./web/e2e/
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

	// Wait for the answer, allowing any permission the agent asks for.
	shotStreaming := false
	deadline := time.Now().Add(8 * time.Minute)
	for {
		var state string
		h.eval(`(() => {
			const a = [...document.querySelectorAll('.ai-thread:not(.pr-level) .msg-a')].pop();
			if (document.querySelector('.perm button[data-act="allow"]')) return "perm";
			if (!a) return "none";
			return [...a.classList].find(c => c.startsWith('st-')) || "none";
		})()`, &state)
		switch state {
		case "st-done":
		case "st-error", "st-stopped":
			h.shot("answer-failed")
			t.Fatalf("answer ended as %s: %s", state, h.text(".ai-thread:not(.pr-level) .msg-a"))
		case "perm":
			h.run(chromedp.ScrollIntoView(`.perm`, chromedp.ByQuery))
			h.shot("permission")
			h.click(`.perm button[data-act="allow"]`)
			continue
		default:
			if !shotStreaming && len(h.text(".ai-thread:not(.pr-level) .msg-a")) > 200 {
				shotStreaming = true
				h.shot("streaming")
			}
			if time.Now().After(deadline) {
				h.shot("timeout")
				t.Fatal("no answer in time")
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}
		break
	}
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

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
