//go:build e2e

// Findings with more than a comment: suggested changes.
package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

const (
	retryPath  = "internal/fetch/retry.go"
	retryLine  = 22 // `return &exponentialBackoff{base: cfg.BaseDelay, max: cfg.MaxDelay}`
	jitterSugg = "\treturn &exponentialBackoff{base: cfg.BaseDelay, max: cfg.MaxDelay, jitter: true}"
)

// setValue types v into a text field as the user would (one input event).
func (h *harness) setValue(sel, v string) {
	h.t.Helper()
	h.eval(fmt.Sprintf(`(() => { const t = document.querySelector(%q); t.focus(); t.value = %q; t.dispatchEvent(new Event("input", {bubbles: true})); return ""; })()`, sel, v), new(string))
}

// A finding with a suggested change shows it as a small diff; the change can
// be edited before and after it's added to drafts, and an untouched one
// counts as unedited AI text.
func TestSuggestedChange(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		t.Run(theme, func(t *testing.T) {
			h := quick(t, "suggestion-"+theme, devserver.Options{}, theme, "")
			a := devserver.Anchor{Path: retryPath, Side: "RIGHT", Line: retryLine}
			th := h.srv.AddThread("acme/payments/482", &a, "Does this keep the jitter?", "No: `jitter` is never set.")
			h.open("acme/payments/482")
			h.srv.AddSuggestion(th, a, "Keep the jitter.", jitterSugg)
			h.click(`[data-thread="` + th + `"] .mini-open`)
			f := `.finding.st-proposed`
			h.waitJS("finding with a suggestion", `document.querySelector('`+f+` [data-suggestion]')`)
			if s := h.text(f + ` .sugg-h`); s != "Suggested change" {
				t.Errorf("label %q", s)
			}
			if s := h.text(f + ` .sl.del`); !strings.Contains(s, "return &exponentialBackoff{base: cfg.BaseDelay, max: cfg.MaxDelay}") {
				t.Errorf("anchored line %q", s)
			}
			if s := h.text(f + ` .sl.add`); !strings.Contains(s, "jitter: true}") {
				t.Errorf("suggested line %q", s)
			}
			h.eval(`document.querySelector('`+f+`').scrollIntoView({block: "center"}), ""`, new(string))
			h.shot("proposal")

			// Edit first: the comment changes, the suggestion stays the agent's.
			h.click(f + ` [data-act="edit"]`)
			sel := f + ` textarea[data-field="suggestion"]`
			h.waitJS("suggestion editor", `document.querySelector('`+sel+`')`)
			if v := h.str(`document.querySelector('` + sel + `').value`); v != jitterSugg {
				t.Errorf("editor holds %q", v)
			}
			h.setValue(f+` textarea:not([data-field])`, "Keep the jitter, or the retries line up.")
			h.shot("editing")
			h.click(f + ` [data-act="save"]`)
			h.waitJS("in drafts", `document.querySelector('.finding.st-accepted')`)
			h.click(`[data-act="open-submit"]`)
			h.waitJS("submit dialog", `document.activeElement && document.activeElement.closest('#submit-dialog')`)
			row := `[...document.querySelectorAll('#submit-dialog .inc')].find(r => r.textContent.includes('retries line up'))`
			h.waitJS("unedited suggestion counts", row+`?.querySelector('.unedited')`)
			h.key(kb.Escape)
			h.waitJS("dialog closed", `!document.getElementById('submit-dialog')`)

			// In the drawer, editing the suggestion saves it and clears "unedited".
			h.blur()
			h.key("d")
			item := `[...document.querySelectorAll('.drawer .draft')].find(d => d.querySelector('textarea').value.includes('retries line up'))`
			h.waitJS("draft with its suggestion", item+`?.querySelector('[data-suggestion]')`)
			id := h.str(item + `.dataset.draftItem`)
			ds := `.draft[data-draft-item="` + id + `"] textarea[data-field="suggestion"]`
			edited := "\treturn &exponentialBackoff{base: cfg.BaseDelay, max: cfg.MaxDelay, jitter: cfg.Jitter}"
			h.setValue(ds, edited)
			h.blur()
			var n int64
			fmt.Sscan(id, &n)
			h.waitJS("saved", fmt.Sprintf(`document.querySelector('.draft[data-draft-item="%s"] .sl.add').textContent.includes('cfg.Jitter')`, id))
			for i := 0; i < 100 && h.srv.DraftSuggestion(n) != edited; i++ {
				h.run(chromedp.Sleep(50 * time.Millisecond))
			}
			if got := h.srv.DraftSuggestion(n); got != edited {
				t.Errorf("server suggestion %q", got)
			}
			if _, unedited, _ := h.srv.DraftBody(n); unedited {
				t.Error("an edited suggestion is still counted as unedited")
			}
			h.shot("drawer")
			h.noConsoleErrors()
		})
	}
}
