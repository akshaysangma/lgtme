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

// Text the agent writes before and after a tool call shows as separate
// paragraphs, not run together (#65).
func TestAnswerSegments(t *testing.T) {
	h := quick(t, "segments", devserver.Options{NoPermission: true}, "dark", "acme/payments/482")
	h.ask(0, 20, 21)
	th := `.ai-thread:not(.pr-level)`
	h.waitJS("first answer", `document.querySelector('`+th+` .msg-a.st-done')`)
	h.run(chromedp.SendKeys(th+` .at-composer textarea`, "Is the body re-sent?", chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("follow-up answer", `document.querySelectorAll('`+th+` .msg-a.st-done').length === 2`)
	ps := h.str(`JSON.stringify([...[...document.querySelectorAll('` + th + ` .msg-a.st-done')][1].querySelectorAll('.md > p')].map(p => p.textContent))`)
	if !strings.HasPrefix(ps, `["Let me check how the body is built.","Yes: rebuild the body`) {
		t.Errorf("paragraphs %s", ps)
	}
	h.noConsoleErrors()
}
