//go:build e2e

// Findings with more than a comment (suggested changes, side remarks) and
// fresh-context second opinions.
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

// A side remark is a finding like any other (Add / Edit / Dismiss), with a small label.
func TestSideRemark(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		t.Run(theme, func(t *testing.T) {
			h := quick(t, "side-remark-"+theme, devserver.Options{}, theme, "")
			a := devserver.Anchor{Path: retryPath, Side: "RIGHT", Line: retryLine}
			th := h.srv.AddThread("acme/payments/482", &a, "Does this keep the jitter?", "No: `jitter` is never set. Not part of your question, but `max` isn't checked either; I proposed it as a finding.")
			h.open("acme/payments/482")
			h.srv.AddSideRemark(th, a, "`max` can be smaller than `base`; nothing checks it.")
			h.click(`[data-thread="` + th + `"] .mini-open`)
			f := `.finding.st-proposed`
			h.waitJS("side remark", `document.querySelector('`+f+` .side-tag')`)
			if s := h.text(f + ` .side-tag`); s != "side remark" {
				t.Errorf("label %q", s)
			}
			for _, act := range []string{"accept", "edit", "dismiss"} {
				if h.count(f+` [data-act="`+act+`"]`) != 1 {
					t.Errorf("no %s button on a side remark", act)
				}
			}
			h.eval(`document.querySelector('`+f+`').scrollIntoView({block: "center"}), ""`, new(string))
			h.shot("side-remark")
			// One click and it's a draft: no other question to the agent (#61).
			h.click(f + ` [data-act="accept"]`)
			h.waitJS("in drafts", `document.querySelector('.finding.st-accepted .side-tag')`)
			h.blur()
			h.key("d")
			h.waitJS("the draft", `[...document.querySelectorAll('.drawer.open .draft textarea')].some(t => t.value.includes('nothing checks it'))`)
			h.noConsoleErrors()
		})
	}
}

// "Ask fresh" on the selection bar asks in a separate session: the answer's
// thread is labelled "fresh context" and takes no follow-ups.
func TestAskFresh(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		t.Run(theme, func(t *testing.T) {
			h := quick(t, "fresh-"+theme, devserver.Options{NoPermission: true}, theme, "acme/payments/482")
			h.selectRows(0, 20, 21)
			h.waitJS("selection bar", `document.querySelector('.sel-bar [data-act="ask-fresh"]')`)
			h.shot("selbar")
			h.click(`.sel-bar [data-act="ask-fresh"]`)
			h.waitJS("fresh composer", `document.querySelector('.line-composer.ask')`)
			if s := h.text(`.line-composer .cb-h`); !strings.Contains(s, "Ask fresh") || !strings.Contains(s, "doesn't see this PR's conversation") {
				t.Errorf("composer head %q", s)
			}
			h.setValue(`.line-composer textarea`, "Is the factory needed?")
			h.shot("composer")
			h.click(`.line-composer [data-act="send"]`)
			th := `[...document.querySelectorAll('.ai-thread')].find(t => t.querySelector('.fresh-tag'))`
			h.waitJS("fresh thread answered", th+`?.querySelector('.msg-a.st-done')`)
			if s := h.str(th + `.querySelector('.fresh-tag').textContent`); s != "fresh context" {
				t.Errorf("label %q", s)
			}
			if h.num(th+`.querySelectorAll('textarea').length`) != 0 {
				t.Error("a fresh thread has a reply box")
			}
			if s := h.str(th + `.querySelector('.fresh-foot').textContent`); !strings.Contains(s, "One question in a new session") {
				t.Errorf("foot %q", s)
			}
			h.eval(th+`.scrollIntoView({block: "center"}), ""`, new(string))
			h.shot("answer")
			h.noConsoleErrors()
		})
	}
}

// "Draft a comment from this answer" goes on the first lines the answer cites
// in the thread's file, with only the part about them; with no citation, on
// the thread's lines with the first paragraph. Your own comments start as nits.
func TestDraftFromAnswer(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		t.Run(theme, func(t *testing.T) {
			h := quick(t, "draft-from-answer-"+theme, devserver.Options{}, theme, "")
			rng := devserver.Anchor{Path: retryPath, StartSide: "RIGHT", StartLine: 19, Side: "RIGHT", Line: 22}
			cites := h.srv.AddThread("acme/payments/482", &rng, "Is the factory needed?",
				"Mostly fine; the POST in `cmd/sync/main.go:23` is a separate question.\n\nTwo things:\n1. The factory has one implementation (`internal/fetch/retry.go:21-22`); inline it.\n   It also hides the config.\n2. Nothing else stands out.")
			plain := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: "internal/fetch/backoff.go", StartSide: "RIGHT", StartLine: 3, Side: "RIGHT", Line: 5}, "Why?",
				"First paragraph only.\n\nA second paragraph that isn't drafted.")
			// Nested lists and code in an item: the top-level item is the unit.
			nested := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: retryPath, Side: "RIGHT", Line: 27}, "Config?",
				"Notes:\n- The config:\n  - `internal/fetch/retry.go:30` sets it late.\n  - Another sub-point.\n- Something else.")
			parent := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: retryPath, Side: "RIGHT", Line: 28}, "Factory?",
				"- Inline the factory (`internal/fetch/retry.go:21`):\n  - it has one use\n  - it hides the config\n- Other.")
			code := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: retryPath, Side: "RIGHT", Line: 29}, "Fix?",
				"1. Replace it (`internal/fetch/retry.go:22`):\n   ```diff\n   - old\n   + new\n   1. not an item\n   ```\n2. Next.")
			h.open("acme/payments/482")

			cancel := func() {
				t.Helper()
				h.eval(`[...document.querySelectorAll('.line-composer button')].find(b => b.textContent.trim() === 'Cancel').click(), ""`, new(string))
				h.waitJS("closed", `!document.querySelector('.line-composer')`)
			}
			draft := func(th, wantLoc, wantText string) {
				t.Helper()
				h.click(`[data-thread="` + th + `"] .mini-open`)
				h.click(`[data-thread="` + th + `"] [data-act="draft-from-answer"]`)
				h.waitJS("comment box", `document.querySelector('.line-composer.comment textarea')`)
				if s := h.text(`.line-composer .cb-h .loc`); s != wantLoc {
					t.Errorf("anchored on %q, want %q", s, wantLoc)
				}
				if v := h.str(`document.querySelector('.line-composer textarea').value`); v != wantText {
					t.Errorf("pre-filled %q, want %q", v, wantText)
				}
				if v := h.str(`document.querySelector('.line-composer select').value`); v != "nit" {
					t.Errorf("severity %q, want nit", v)
				}
			}
			draft(cites, "retry.go L21–L22", "The factory has one implementation (`internal/fetch/retry.go:21-22`); inline it.\nIt also hides the config.")
			h.shot("cited")
			cancel()
			draft(plain, "backoff.go L3–L5", "First paragraph only.")
			cancel()
			draft(nested, "retry.go L30", "The config:\n- `internal/fetch/retry.go:30` sets it late.\n- Another sub-point.")
			cancel()
			draft(parent, "retry.go L21", "Inline the factory (`internal/fetch/retry.go:21`):\n- it has one use\n- it hides the config")
			cancel()
			draft(code, "retry.go L22", "Replace it (`internal/fetch/retry.go:22`):\n```diff\n- old\n+ new\n1. not an item\n```")
			h.noConsoleErrors()
		})
	}
}
