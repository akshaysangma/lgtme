//go:build e2e

// Regression tests for the web review fixes: layout, reconnects, focus,
// selection, drafts and the contract additions (new commits, permission
// details, foreign pending comments).
package e2e

import (
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// quick starts the fake API with fast timings and opens a PR in the given theme.
func quick(t *testing.T, name string, opt devserver.Options, theme, pr string) *harness {
	t.Helper()
	if opt.Step == 0 {
		opt.Step = 60 * time.Millisecond
	}
	opt.Chunk, opt.WorkspaceDelay, opt.Ping = 3*time.Millisecond, 50*time.Millisecond, time.Second
	srv := devserver.New(os.DirFS("../dist"), opt)
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	h := newBrowser(t, name, 2*time.Minute)
	h.srv, h.base = srv, hs.URL
	h.theme(theme)
	if pr != "" {
		h.open(pr)
	}
	return h
}

func (h *harness) theme(theme string) {
	h.t.Helper()
	h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: theme}}))
}

// open signs in with a fresh one-time key and waits for the diff.
func (h *harness) open(pr string) {
	h.t.Helper()
	h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey() + "&pr=" + pr))
	h.waitJS("diff", `document.querySelectorAll('.file-card').length > 0`)
}

func (h *harness) num(js string) float64 {
	h.t.Helper()
	var v float64
	h.eval(js, &v)
	return v
}

func (h *harness) str(js string) string {
	h.t.Helper()
	var s string
	h.eval(js, &s)
	return s
}

// selectRows selects rows a..b of file f with a gutter drag.
func (h *harness) selectRows(f, a, b int) {
	h.t.Helper()
	h.gutter("mousedown", f, a, false)
	if b != a {
		h.gutter("mouseover", f, b, false)
	}
	h.gutter("mouseup", f, b, false)
}

// ask selects rows and asks the first suggested question from the Ask box.
func (h *harness) ask(f, a, b int) {
	h.t.Helper()
	h.selectRows(f, a, b)
	h.blur()
	h.key("a")
	h.waitJS("ask box", `document.querySelector('.line-composer.ask')`)
	h.click(`.line-composer button[data-act="chip"]`)
}

// A1, A12, A13: narrow windows keep the diff readable and the selection bar inside it.
func TestNarrowLayout(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		h := quick(t, "narrow-"+theme, devserver.Options{}, theme, "acme/payments/482")
		h.eval(`document.querySelector('.pr-title .tt').textContent = 'SD-162826 | Pin lint, build and test commands in .dev-pipeline.json so the pipeline runs the same checks as CI on every push', ""`, new(string))
		for _, w := range []int64{1280, 1100, 1000, 880} {
			h.run(emulation.SetDeviceMetricsOverride(w, 800, 1, false))
			h.key(kb.Escape)
			h.selectRows(0, 20, 23)
			h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
			h.eval(`document.querySelector('#diff tr[data-f="0"][data-i="18"]').scrollIntoView({block: "center"}), ""`, new(string))
			var r struct{ BarRight, PaneRight, PaneW, ScrollW, ClientW float64 }
			h.eval(`(() => { const b = document.querySelector('.sel-bar').getBoundingClientRect(), p = document.getElementById('diff'); const pr = p.getBoundingClientRect();
				return {barRight: b.right, paneRight: pr.right, paneW: pr.width, scrollW: p.scrollWidth, clientW: p.clientWidth}; })()`, &r)
			if r.BarRight > r.PaneRight || r.ScrollW > r.ClientW+1 {
				t.Errorf("%s %dpx: selection bar ends at %.0f (pane %.0f); pane scrolls sideways %.0f > %.0f", theme, w, r.BarRight, r.PaneRight, r.ScrollW, r.ClientW)
			}
			if r.PaneW < float64(w)*0.6 {
				t.Errorf("%s %dpx: the diff is only %.0fpx wide", theme, w, r.PaneW)
			}
			var clash string
			h.eval(`(() => { const shown = [...document.querySelector('.topbar').querySelectorAll(':scope > *, :scope > .model-wrap > button')]
					.filter(e => e.getBoundingClientRect().width > 0 && !e.classList.contains('model-wrap'));
				for (let i = 1; i < shown.length; i++) {
					const a = shown[i - 1].getBoundingClientRect(), b = shown[i].getBoundingClientRect();
					if (a.right > b.left + 0.5) return (shown[i - 1].id || shown[i - 1].className) + ' runs under ' + (shown[i].id || shown[i].className);
				}
				return ''; })()`, &clash)
			if clash != "" {
				t.Errorf("%s %dpx: header: %s", theme, w, clash)
			}
			var cut bool
			h.eval(`(() => { const t = document.querySelector('.pr-title .tt'); return t.scrollWidth > t.clientWidth && getComputedStyle(t).textOverflow === 'ellipsis'; })()`, &cut)
			if !cut {
				t.Errorf("%s %dpx: the long title isn't cut off with an ellipsis", theme, w)
			}
			if w == 880 || w == 1280 {
				h.shot(fmt.Sprintf("w%d", w))
			}
		}
		h.run(emulation.ClearDeviceMetricsOverride())
		h.noConsoleErrors()
	}
}

// A2: a failed re-fetch on reconnect keeps the page (and what you typed) and says so.
func TestRefetchFailureKeepsPage(t *testing.T) {
	h := quick(t, "refetch", devserver.Options{}, "dark", "acme/payments/482")
	h.allow = append(h.allow, "502")
	h.selectRows(0, 20, 20)
	h.blur()
	h.key("a")
	h.waitJS("composer", `document.querySelector('.line-composer.ask textarea')`)
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, "A long question I spent a minute writing", chromedp.ByQuery))
	h.srv.FailViews(1)
	h.srv.DropStreams()
	h.waitJS("refresh banner", `document.querySelector('[data-banner="refresh"]')`)
	if h.count(".gate") != 0 || h.count(".file-card") == 0 {
		t.Fatal("a failed refresh replaced the page")
	}
	h.shot("banner")
	h.waitJSFor("recovered", `!document.querySelector('[data-banner="refresh"]')`, 30*time.Second)
	if v := h.str(`(document.querySelector('.line-composer.ask textarea')||{value:'<gone>'}).value`); v != "A long question I spent a minute writing" {
		t.Errorf("the question was lost: %q", v)
	}
	h.noConsoleErrors()
}

// A3, A11: Esc can't close the dialog mid-submit; posted drafts go away even if events stall.
func TestSubmitIsNotInterrupted(t *testing.T) {
	h := quick(t, "submit-esc", devserver.Options{SubmitDelay: 1200 * time.Millisecond}, "dark", "acme/payments/482")
	h.click(`button[data-act="open-submit"]`)
	h.waitJS("dialog", `document.getElementById('submit-dialog')`)
	h.click(`.verdict input[value="COMMENT"]`)
	h.srv.HoldEvents()
	h.click(`button[data-act="submit"]`)
	h.waitJS("sending", `document.querySelector('button[data-act="submit"] .spin')`)
	h.key(kb.Escape)
	if h.count("#submit-dialog") != 1 {
		t.Fatal("Esc closed the dialog while submitting")
	}
	h.waitJS("result", `document.getElementById('review-url')`)
	if n := h.text(`[data-act="drafts"] .count`); n != "0" {
		t.Errorf("drafts after submitting (events held): %s", n)
	}
	h.srv.ReleaseEvents()
	h.key(kb.Escape)
	h.waitJS("closed", `!document.getElementById('submit-dialog')`)
	h.waitJS("focus back on the Submit button", `document.activeElement && (document.activeElement.getAttribute('data-act') || document.activeElement.id) === 'open-submit'`)
	h.noConsoleErrors()
}

// A4, A6, A14: the tree follows scrolling, keys start where you're reading, PageDown works at once.
func TestFollowsTheReader(t *testing.T) {
	h := quick(t, "follow", devserver.Options{Files: genFiles(12, 100, false), NoSeed: true}, "dark", "acme/payments/482")
	h.key(kb.PageDown)
	h.waitJS("PageDown scrolled", `document.getElementById('diff').scrollTop > 0`)
	h.eval(`document.getElementById('file-8').scrollIntoView({block: 'start'}), ""`, new(string))
	h.waitJS("tree follows", `document.querySelector('.tree-file.on .fname').textContent === 'file_008.go'`)
	h.key("j")
	h.waitJS("j goes on from there", `document.querySelector('.tree-file.on .fname').textContent === 'file_009.go'`)
	// Let j's smooth scroll finish before scrolling elsewhere.
	h.waitJS("j's scroll settled", `(() => { const d = document.getElementById('file-9').getBoundingClientRect().top - document.getElementById('diff').getBoundingClientRect().top; return d >= 0 && d < 80; })()`)
	h.eval(`document.getElementById('file-8').scrollIntoView({block: 'start'}), ""`, new(string))
	h.waitJS("tree follows back", `document.querySelector('.tree-file.on .fname').textContent === 'file_008.go'`)
	h.key(kb.ArrowDown)
	if f := h.str(`(document.querySelector('tr.cursor')||{dataset:{}}).dataset.f || ""`); f != "8" {
		t.Errorf("the cursor started in file %q, want the visible file 8", f)
	}
	for i := 0; i < 45; i++ {
		h.key(kb.ArrowDown)
	}
	var r struct{ Bottom, PaneBottom float64 }
	h.eval(`(() => ({bottom: document.querySelector('tr.cursor').getBoundingClientRect().bottom, paneBottom: document.getElementById('diff').getBoundingClientRect().bottom}))()`, &r)
	if r.Bottom > r.PaneBottom {
		t.Errorf("the cursor row (bottom %.0f) is below the pane (%.0f)", r.Bottom, r.PaneBottom)
	}
	h.shot("cursor")
	h.noConsoleErrors()
}

// A5: a new diff under a selection, and switching PRs, start clean.
func TestDiffChangesAndPRSwitch(t *testing.T) {
	h := quick(t, "files-change", devserver.Options{}, "dark", "acme/payments/482")
	h.selectRows(0, 60, 65)
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	short := h.srv.Files()
	f0 := short[0]
	hk := f0.Hunks[0]
	hk.Lines = hk.Lines[:10]
	f0.Hunks = []devserver.Hunk{hk}
	short[0] = f0
	h.srv.SetFiles(short)
	h.srv.DropStreams()
	h.waitJS("re-fetched", `document.querySelectorAll('#diff tr[data-f="0"][data-i]').length === 10`)
	if h.count(".sel-bar") != 0 || h.count("#diff tr.sel") != 0 {
		t.Error("the selection survived a new diff")
	}

	h.selectRows(1, 2, 4)
	h.blur()
	h.key("d")
	h.waitJS("drawer", `document.querySelector('.drawer.open')`)
	h.eval(`location.hash = '#/pr/acme/payments/479', ""`, new(string))
	h.waitJS("other PR", `(document.querySelector('.pr-title')?.textContent || '').includes('Idempotency')`)
	if h.count(".sel-bar") != 0 || h.count(".drawer.open") != 0 {
		t.Error("selection or drawer carried over to another PR")
	}
	h.shot("switched")
	h.noConsoleErrors()
}

// A8: closing the Ask box keeps the question for those lines.
func TestComposerKeepsText(t *testing.T) {
	h := quick(t, "composer", devserver.Options{}, "dark", "acme/payments/482")
	h.selectRows(0, 20, 20)
	h.blur()
	h.key("a")
	h.waitJS("composer", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, "keep me", chromedp.ByQuery))
	h.key(kb.Escape)
	h.waitJS("closed with a note", `!document.querySelector('.line-composer') && document.querySelector('.toast')`)
	h.selectRows(0, 30, 30)
	h.selectRows(0, 20, 20)
	h.blur()
	h.key("a")
	h.waitJS("composer again", `document.querySelector('.line-composer.ask textarea')`)
	if v := h.str(`document.querySelector('.line-composer.ask textarea').value`); v != "keep me" {
		t.Errorf("composer text %q", v)
	}
	h.noConsoleErrors()
}

// A9, A10: an emptied draft isn't silently dropped; a late reply can't bring back a deleted draft.
func TestDraftEdits(t *testing.T) {
	h := quick(t, "drafts", devserver.Options{PatchDelay: 700 * time.Millisecond}, "dark", "acme/payments/482")
	h.blur()
	h.key("d")
	h.waitJS("drawer", `document.querySelector('.drawer.open .draft')`)
	ta := `.draft[data-draft-item="2"] textarea`
	h.click(ta)
	h.eval(fmt.Sprintf(`(() => { const t = document.querySelector(%q); t.select(); return ""; })()`, ta), new(string))
	h.key(kb.Delete)
	h.blur()
	h.waitJS("empty note", `document.querySelector('[data-note="empty"]')`)
	if v := h.str(fmt.Sprintf(`document.querySelector(%q).value`, ta)); !strings.HasPrefix(v, "Consider") {
		t.Errorf("the saved text wasn't restored: %q", v)
	}
	if body, _, _ := h.srv.DraftBody(2); !strings.HasPrefix(body, "Consider") {
		t.Errorf("server body %q", body)
	}
	h.shot("empty-note")

	// Edit, then delete while the save's reply is still on its way.
	h.click(ta)
	h.run(chromedp.SendKeys(ta, " More.", chromedp.ByQuery))
	h.blur()
	h.click(`.draft[data-draft-item="2"] button[data-act="delete"]`)
	h.waitJS("deleted", `!document.querySelector('.draft[data-draft-item="2"]')`)
	h.run(chromedp.Sleep(1200 * time.Millisecond))
	if h.count(`.draft[data-draft-item="2"]`) != 0 {
		t.Error("a late save reply brought the deleted draft back")
	}
	h.noConsoleErrors()
}

// A15: file-level threads show under the file header.
func TestFileLevelThread(t *testing.T) {
	h := quick(t, "file-level", devserver.Options{}, "dark", "")
	h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: "internal/fetch/fetch.go", FileLevel: true}, "What does this file do now?", "It wraps every GET in the retrying client.")
	h.open("acme/payments/482")
	h.waitJS("file-level thread", `document.querySelector('#file-2 .file-level [data-thread]')`)
	h.noConsoleErrors()
}

// Contract: pr.updated shows a reload banner; work on the old head is refused; Reload catches up.
func TestNewCommits(t *testing.T) {
	h := quick(t, "new-commits", devserver.Options{}, "dark", "acme/payments/482")
	h.allow = append(h.allow, "409")
	h.srv.SetHead("abcdef0123456789abcdef0123456789abcdef01")
	h.waitJS("banner", `document.querySelector('[data-banner="stale"]')`)
	h.selectRows(0, 20, 20)
	h.blur()
	h.key("a")
	h.waitJS("composer", `document.querySelector('.line-composer.ask textarea')`)
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, "Still valid?", chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("refused", `document.querySelector('.toast.error') && document.querySelector('.toast.error').textContent.includes('new commits')`)
	if h.count(".ai-thread:not(.pr-level)") != 0 {
		t.Error("a question on the old head was accepted")
	}
	h.shot("stale")
	// So is a review: its verdict would land on code the reviewer hasn't seen.
	h.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	h.click(`#submit-dialog input[name=verdict][value="COMMENT"]`)
	h.click(`#submit-dialog button[data-act="submit"]`)
	h.waitJS("review refused", `(document.querySelector('#submit-dialog .alert.danger')?.textContent || '').includes('New commits were pushed')`)
	if n := len(h.srv.Submits()); n != 0 {
		t.Errorf("%d reviews posted on the old head", n)
	}
	h.key(kb.Escape)
	h.waitJS("dialog closed", `!document.getElementById('submit-dialog')`)
	h.click(`[data-act="reload-latest"]`)
	h.waitJS("reloaded", `!document.querySelector('[data-banner="stale"]') && document.querySelector('.pr-intro').textContent.includes('abcdef0')`)
	if n := h.text(`[data-act="drafts"] .count`); n != "2" {
		t.Errorf("drafts after reload: %s", n)
	}
	h.noConsoleErrors()
}

// Contract: permission details, Allow once and Deny only, and cancelled requests.
func TestPermissionCard(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		h := quick(t, "permission-"+theme, devserver.Options{}, theme, "acme/payments/482")
		h.ask(0, 48, 52)
		h.waitJS("permission", `document.querySelector('.perm button[data-act="allow"]')`)
		if h.count(`.perm button`) != 2 || h.count(`.perm button[data-act="deny"]`) != 1 {
			t.Error("the card should offer only Allow once and Deny")
		}
		if h.str(`document.querySelector('.perm-detail').open ? "open" : "closed"`) != "closed" {
			t.Error("the full command should start folded")
		}
		h.click(`.perm-detail summary`)
		if s := h.text(".perm-detail pre"); !strings.Contains(s, devserver.Worktree) || !strings.Contains(s, "-timeout 120s") {
			t.Errorf("full command %q", s)
		}
		var title string
		h.eval(`document.title`, &title)
		if !strings.HasPrefix(title, "(!) Needs your permission") {
			t.Errorf("tab title while waiting: %q", title)
		}
		h.run(chromedp.ScrollIntoView(`.perm`, chromedp.ByQuery))
		h.shot("permission")
		h.click(`.perm button[data-act="allow"]`)
		h.waitJS("allowed once", `document.querySelector('.perm.done') && document.querySelector('.perm.done').textContent.includes('allowed once')`)
		h.waitJS("answer", `document.querySelector('.ai-thread:not(.pr-level) .msg-a.st-done')`)
		h.waitJS("tool steps folded", `document.querySelector('.ai-thread:not(.pr-level) .tools .more')`)
		h.click(`.ai-thread:not(.pr-level) .tools .more`)
		if s := h.text(".ai-thread:not(.pr-level) .tools"); strings.Contains(s, devserver.Worktree) || !strings.Contains(s, "Read") {
			t.Errorf("tool steps should be in words with relative paths: %q", s)
		}
		h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .tools`, chromedp.ByQuery))
		h.shot("steps")

		// Stop while a permission is pending: the card says cancelled, not denied.
		h.ask(0, 64, 66)
		h.waitJS("second permission", `document.querySelector('.perm:not(.done)')`)
		h.click(`.ai-thread.waiting button[data-act="stop"]`)
		h.waitJS("cancelled", `document.querySelector('.perm.done.cancelled')`)
		if s := h.text(".perm.done.cancelled"); !strings.Contains(s, "cancelled") {
			t.Errorf("cancelled card %q", s)
		}
		h.noConsoleErrors()
	}
}

// An answered permission card shows only its outcome: its buttons leave the
// DOM at once, even while the server is slow to confirm the answer.
func TestPermissionAnswerDropsButtons(t *testing.T) {
	h := quick(t, "permission-answered", devserver.Options{DecideDelay: 1500 * time.Millisecond}, "dark", "acme/payments/482")
	h.ask(0, 48, 52)
	h.waitJS("permission", `document.querySelector('.perm button[data-act="allow"]')`)
	h.click(`.perm button[data-act="allow"]`)
	var left int
	h.eval(`document.querySelectorAll('.perm button').length`, &left)
	if left != 0 {
		t.Fatalf("%d buttons left on the answered card right after the click", left)
	}
	if s := h.text(".perm.done"); !strings.Contains(s, "allowed once") {
		t.Errorf("outcome %q", s)
	}
	h.waitJS("answer", `document.querySelector('.ai-thread:not(.pr-level) .msg-a.st-done')`)
	if n := h.count(`.perm button`); n != 0 {
		t.Errorf("%d buttons on answered cards after the answer", n)
	}
	h.noConsoleErrors()
}

// The agent pill says where the agent works and, for the clean folder, why
// your clone wasn't used.
func TestAgentFolderNote(t *testing.T) {
	h := quick(t, "agent-folder", devserver.Options{}, "dark", "acme/payments/482")
	why := `your clone at /src/payments is on "fix-retry", not "main", so its agent configuration isn't trusted`
	h.srv.SetHome("clean", "/home/me/.lgtme/home/acme/payments", why)
	h.waitJS("clean folder note", `(document.getElementById('agent-pill').title || '').includes('is on "fix-retry", not "main"')`)
	if s := h.str(`document.getElementById('agent-pill').title`); !strings.HasPrefix(s, "Works in LGTMe's clean folder, because your clone") {
		t.Errorf("title %q", s)
	}
	h.srv.SetHome("clone", "/src/payments", "")
	h.waitJS("clone note", `document.getElementById('agent-pill').title === 'Works in your clone: /src/payments'`)
	h.noConsoleErrors()
}

// Contract: comments written on github.com in the pending review; a submit already running.
func TestSubmitConflicts(t *testing.T) {
	h := quick(t, "submit-conflicts", devserver.Options{}, "dark", "acme/payments/482")
	h.allow = append(h.allow, "409")
	h.click(`button[data-act="open-submit"]`)
	h.waitJS("dialog", `document.getElementById('submit-dialog')`)
	h.click(`.verdict input[value="COMMENT"]`)
	h.run(chromedp.SendKeys(`#summary`, "simulate:submitting", chromedp.ByQuery))
	h.click(`button[data-act="submit"]`)
	h.waitJS("already submitting", `document.querySelector('[data-warn="submitting"]')`)
	var disabled bool
	h.eval(`document.querySelector('button[data-act="submit"]').disabled`, &disabled)
	if !disabled || len(h.srv.Submits()) != 0 {
		t.Error("an in-progress submit must not be sent again")
	}
	h.key(kb.Escape)
	h.waitJS("closed", `!document.getElementById('submit-dialog')`)

	h.srv.SetForeign([]devserver.ForeignComment{
		{Path: "internal/fetch/retry.go", Line: 12, Body: "Typo in this comment, written on github.com."},
		{Path: "cmd/sync/main.go", Line: 0, Body: "Whole-file note."},
	})
	h.click(`button[data-act="open-submit"]`)
	h.waitJS("dialog", `document.getElementById('submit-dialog')`)
	h.click(`.verdict input[value="COMMENT"]`)
	h.click(`button[data-act="submit"]`)
	h.waitJS("foreign comments", `document.querySelector('[data-warn="foreign"] .foreign-list li')`)
	if s := h.text(`[data-warn="foreign"]`); !strings.Contains(s, "retry.go:12") || !strings.Contains(s, "Whole-file note.") {
		t.Errorf("foreign comments %q", s)
	}
	h.shot("foreign")
	h.click(`button[data-act="include-foreign"]`)
	h.waitJS("submitted", `document.getElementById('review-url')`)
	if subs := h.srv.Submits(); len(subs) != 1 || !subs[0].IncludeForeign {
		t.Errorf("server got %+v", subs)
	}
	h.noConsoleErrors()
}

// Contract: a PR that doesn't exist explains itself; the gate shows the real command.
func TestMissingPRAndGates(t *testing.T) {
	for _, theme := range []string{"dark", "light"} {
		h := quick(t, "gates-"+theme, devserver.Options{}, theme, "")
		h.allow = append(h.allow, "404", "401")
		h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey() + "&pr=acme/payments/999"))
		h.waitJS("gate", `document.querySelector('.gate h1')`)
		if s := h.text(".gate-card"); !strings.Contains(s, "acme/payments#999 doesn't exist") || !strings.Contains(s, "lgtme open acme/payments#999") {
			t.Errorf("missing-PR gate: %q", s)
		}
		h.shot("missing")
		h.run(chromedp.Evaluate(`sessionStorage.clear()`, nil))
		h.run(chromedp.Navigate(h.base + "/#/pr/acme/payments/482"))
		h.run(chromedp.Reload())
		h.waitJS("no-token gate", `document.querySelector('.gate pre.cmd')`)
		if s := h.text(".gate pre.cmd"); s != "lgtme open acme/payments#482" {
			t.Errorf("gate command %q", s)
		}
		h.shot("no-token")
		h.noConsoleErrors()
	}
}

// Keyboard and focus: Help takes focus and keeps it; Esc gives it back; d moves focus into the drawer.
func TestFocus(t *testing.T) {
	h := quick(t, "focus", devserver.Options{}, "dark", "acme/payments/482")
	h.blur()
	h.key("?")
	h.waitJS("help focused", `document.activeElement && document.activeElement.closest('#help')`)
	for i := 0; i < 5; i++ {
		h.key(kb.Tab)
	}
	if h.count("#help") != 1 || h.str(`document.activeElement.closest('#help') ? "in" : "out"`) != "in" {
		t.Error("Tab left the help dialog")
	}
	h.key(kb.Escape)
	h.waitJS("help closed", `!document.getElementById('help')`)
	h.waitJS("focus back on the diff after Help", `document.activeElement && document.activeElement.id === 'diff'`)
	h.key("d")
	h.waitJS("drawer focused", `document.activeElement && document.activeElement.closest('#drawer')`)
	h.key(kb.Escape)
	h.waitJS("drawer closed", `!document.querySelector('.drawer.open')`)
	h.waitJS("focus back on the diff after the drawer", `document.activeElement && document.activeElement.id === 'diff'`)
	// 1, 2 and 3 no longer start a (paid) agent turn on a single key press.
	h.selectRows(0, 20, 20)
	h.blur()
	h.key("1")
	h.run(chromedp.Sleep(300 * time.Millisecond))
	if h.count(".ai-thread:not(.pr-level), .mini.ai:not(.wide)") != 0 {
		t.Error("pressing 1 asked the AI")
	}
	h.noConsoleErrors()
}

// Enter sends a question or a comment; Shift+Enter and an input method's Enter don't.
func TestEnterSends(t *testing.T) {
	h := quick(t, "enter-sends", devserver.Options{}, "dark", "acme/payments/482")
	h.selectRows(0, 20, 20)
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	h.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	ta := `.line-composer.ask textarea`
	h.run(chromedp.SendKeys(ta, "First line", chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierShift)
	h.run(chromedp.SendKeys(ta, "second line", chromedp.ByQuery))
	if v := h.str(`document.querySelector('.line-composer.ask textarea').value`); v != "First line\nsecond line" {
		t.Fatalf("after Shift+Enter: %q", v)
	}
	for name, init := range map[string]string{
		"composing":   `new KeyboardEvent('keydown', {key: 'Enter', isComposing: true, bubbles: true, cancelable: true})`,
		"keyCode 229": `(() => { const e = new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}); Object.defineProperty(e, 'keyCode', {get: () => 229}); return e; })()`,
	} {
		h.eval(`document.querySelector('.line-composer.ask textarea').dispatchEvent(`+init+`), ""`, new(string))
		h.run(chromedp.Sleep(500 * time.Millisecond))
		if h.count(".line-composer.ask") != 1 || h.count(".ai-thread:not(.pr-level)") != 0 {
			t.Fatalf("an input method's Enter (%s) sent the question", name)
		}
	}
	h.key(kb.Enter)
	h.waitJS("the thread", `document.querySelector('.ai-thread:not(.pr-level) .msg-q') && !document.querySelector('.line-composer.ask')`)
	if q := h.text(".ai-thread:not(.pr-level) .msg-q"); !strings.Contains(q, "First line") || !strings.Contains(q, "second line") {
		t.Errorf("question = %q", q)
	}

	h.gutter("mousedown", 0, 65, false)
	h.gutter("mouseup", 0, 65, false)
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	h.click(`.sel-bar button[data-act="comment"]`)
	h.waitJS("comment box", `document.activeElement && document.activeElement.closest('.line-composer.comment')`)
	h.run(chromedp.SendKeys(`.line-composer.comment textarea`, "Nice and small.", chromedp.ByQuery))
	before := h.str(`document.querySelector('[data-act="drafts"] .count').textContent`)
	h.key(kb.Enter)
	h.waitJS("own draft", `!document.querySelector('.line-composer.comment') && document.querySelector('[data-act="drafts"] .count').textContent !== `+fmt.Sprintf("%q", before))
	h.noConsoleErrors()
}

// A file marked viewed stays viewed across a push that leaves its diff alone,
// and is unmarked by one that changes a line's text, even with the same hunk
// sizes.
func TestViewedFollowsTheDiff(t *testing.T) {
	h := quick(t, "viewed-diff", devserver.Options{}, "dark", "acme/payments/482")
	fs := h.srv.Files()
	box := card(fs[0].Path) + ` input[data-act="viewed"]`
	h.click(box)
	h.waitJS("viewed", fmt.Sprintf(`document.querySelector(%q).checked`, box))
	viewedAfter := func(sha string) bool {
		h.t.Helper()
		h.srv.SetHead(sha)
		h.run(chromedp.Reload())
		h.waitJS("diff", fmt.Sprintf(`document.querySelector(%q)`, box))
		var on bool
		h.eval(fmt.Sprintf(`document.querySelector(%q).checked`, box), &on)
		return on
	}
	if !viewedAfter("1111111111111111111111111111111111111111") {
		t.Fatal("a push that left the file alone unmarked it")
	}
	f0 := fs[0]
	hk := f0.Hunks[0]
	hk.Lines = slices.Clone(hk.Lines)
	i := slices.IndexFunc(hk.Lines, func(l devserver.Line) bool { return l.K == "add" })
	hk.Lines[i].T += " // changed"
	f0.Hunks = append([]devserver.Hunk{hk}, f0.Hunks[1:]...)
	fs[0] = f0
	h.srv.SetFiles(fs)
	if viewedAfter("2222222222222222222222222222222222222222") {
		t.Error("a changed line kept the file viewed")
	}
	h.noConsoleErrors()
}

// An HTML comment is hidden only when it is closed and outside code: a
// `<!--` in a code span, or a comment in a fenced block, stays. The same
// goes for the collapsed thread's one-line preview.
func TestMarkdownComments(t *testing.T) {
	h := quick(t, "md-comments", devserver.Options{}, "dark", "")
	id := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: "internal/fetch/fetch.go", FileLevel: true}, "Comments?",
		"HTML comments start with `<!--` and end with `-->`.\n\n```html\n<!-- header -->\n<p>x</p>\n```\n\nVisible<!-- hidden --> text.\n\n<!--\nExample:\n```sh\nmake test\n```\n-->\nEnd. Press the ` key.\n\n<!-- Describe your change -->\n\nRun `go test`.")
	h.open("acme/payments/482")
	th := `[data-thread="` + id + `"]`
	h.waitJS("thread", fmt.Sprintf(`document.querySelector(%q)`, th+" .mini-open"))
	if got := h.text(th + " .mini-open .muted"); got != " · HTML comments start with <!-- and end with -->. [code] Visible text. End. Press the ` key. Run go test." {
		t.Errorf("preview %q", got)
	}
	h.click(th + " .mini-open")
	h.waitJS("answer", fmt.Sprintf(`document.querySelector(%q)`, th+" .md pre"))
	var got string
	h.eval(fmt.Sprintf(`[...document.querySelectorAll(%q)].pop().textContent`, th+" .md"), &got)
	for _, want := range []string{"start with <!-- and end with -->.", "<!-- header -->", "Visible text."} {
		if !strings.Contains(got, want) {
			t.Errorf("answer lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "hidden") || strings.Contains(got, "make test") || strings.Contains(got, "Describe your change") || !strings.Contains(got, "Run go test.") {
		t.Errorf("a closed comment shows: %q", got)
	}
	h.noConsoleErrors()
}

// A question asked while the agent answers another waits behind it, with
// the queued note the real server's placeholder answer shows.
func TestQueuedQuestion(t *testing.T) {
	h := quick(t, "queued", devserver.Options{}, "dark", "acme/payments/482")
	ask := func(row int) {
		h.t.Helper()
		h.selectRows(0, row, row)
		h.blur()
		h.key("a")
		h.waitJS("composer", `document.querySelector('.line-composer.ask textarea')`)
		h.run(chromedp.SendKeys(`.line-composer.ask textarea`, "Why?", chromedp.ByQuery))
		h.key(kb.Enter)
		h.waitJS("sent", `!document.querySelector('.line-composer.ask textarea')`)
	}
	ask(20)
	h.waitJS("first answering", `document.querySelector('.msg-a.st-streaming')`)
	ask(30)
	h.waitJS("second queued", `[...document.querySelectorAll('.msg-a.st-queued')].some(e => e.textContent.includes("Queued: the agent will answer when it's free."))`)
	h.noConsoleErrors()
}
