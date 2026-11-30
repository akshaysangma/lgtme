//go:build e2e

package e2e

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// active returns the data-pr of the focused home row, or the focused element's id.
func (h *harness) active() string {
	h.t.Helper()
	var s string
	h.eval(`(() => { const a = document.activeElement; return a ? (a.dataset.pr || a.id || a.tagName) : ""; })()`, &s)
	return s
}

// typePaste replaces the paste box's text and presses Enter.
func (h *harness) typePaste(text string) {
	h.t.Helper()
	h.eval(`(() => { const i = document.getElementById('paste'); i.focus(); i.select(); return ""; })()`, new(string))
	h.run(chromedp.SendKeys(`#paste`, kb.Delete+text+kb.Enter, chromedp.ByQuery))
}

func TestHome(t *testing.T) {
	h := newHarness(t, "home")
	h.theme("dark")

	// `lgtme open` without a PR: the key is exchanged and the home page shows.
	h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey()))
	h.waitJS("home lists", `document.querySelectorAll('#requested .hrow').length === 4 && document.querySelectorAll('#recent .hrow').length === 3`)
	var hash, title string
	h.eval(`location.hash`, &hash)
	h.eval(`document.title`, &title)
	if hash != "#/" || title != "LGTMe" {
		t.Errorf("hash %q, title %q", hash, title)
	}
	if n := h.count("#mine .hrow"); n != 2 {
		t.Errorf("%d of your PRs, want 2", n)
	}
	// Status hints: your drafts, a team request, a draft PR, a merged PR, AI threads.
	for sel, want := range map[string]string{
		`#requested .hrow[data-pr="acme/payments/482"] [data-drafts]`: "2 drafts",
		`#requested .hrow[data-pr="acme/web/1290"] .hrow-tags`:        "team",
		`#requested .hrow[data-pr="acme/infra/77"] .hrow-tags`:        "draft PR",
		`#recent .hrow[data-pr="acme/payments/455"] .hrow-tags`:       "merged",
		`#requested .hrow[data-pr="acme/payments/482"] .hrow-time`:    "25m ago",
		`#requested .hrow[data-pr="acme/payments/482"] .hrow-author`:  "priya-k",
	} {
		if s := h.text(sel); !strings.Contains(s, want) {
			t.Errorf("%s = %q, want %q", sel, s, want)
		}
	}
	var order string
	h.eval(`[...document.querySelectorAll('#recent .hrow')].map(a => a.dataset.pr).join(",")`, &order)
	if order != "acme/payments/482,acme/payments/479,acme/payments/455" {
		t.Errorf("recent order %s", order)
	}
	h.shot("home-dark")

	// Keyboard: j/k and arrows move through the rows, ↑ from the first reaches the paste box.
	h.blur()
	h.key("j")
	if a := h.active(); a != "acme/payments/482" {
		t.Fatalf("j focused %q", a)
	}
	h.key("j")
	h.key("j")
	if a := h.active(); a != "acme/infra/77" {
		t.Errorf("j j j focused %q", a)
	}
	h.key("k")
	h.key("k")
	h.key(kb.ArrowUp)
	if a := h.active(); a != "paste" {
		t.Errorf("↑ from the first row focused %q", a)
	}
	h.key(kb.ArrowDown)
	if a := h.active(); a != "acme/payments/482" {
		t.Errorf("↓ from the paste box focused %q", a)
	}
	h.shot("home-keyboard")

	// Enter opens the PR; the logo leads back, to the same row.
	h.key(kb.Enter)
	h.waitJS("the PR", `location.hash === '#/pr/acme/payments/482' && document.querySelectorAll('.file-card').length === 7`)
	h.click(`.topbar a.home-link`)
	h.waitJS("home again", `location.hash === '#/' && document.querySelectorAll('#requested .hrow').length === 4`)
	h.waitJS("the row it came from", `document.activeElement && document.activeElement.dataset.pr === 'acme/payments/482'`)
	if n := h.srv.HomeFetches(); n != 1 {
		t.Errorf("GitHub asked %d times; the second visit within a minute should reuse the lists", n)
	}

	// Paste: / focuses the box; bad input and a missing PR are explained in place.
	h.key("/")
	if a := h.active(); a != "paste" {
		t.Fatalf("/ focused %q", a)
	}
	h.allow = append(h.allow, "/api/open", "/api/home/prs")
	h.typePaste("not a pr")
	h.waitJS("parse error", `document.querySelector('.paste-err')?.textContent.includes("isn't a pull request")`)
	h.typePaste("acme/payments#999")
	h.waitJS("missing PR", `document.querySelector('.paste-err')?.textContent.includes("acme/payments#999 doesn't exist")`)
	h.shot("paste-error")
	h.typePaste("https://github.com/acme/payments/pull/479/files")
	h.waitJS("the pasted PR", `location.hash === '#/pr/acme/payments/479' && document.querySelectorAll('.file-card').length === 7`)
	h.click(`.topbar a.home-link`)
	h.waitJS("479 first in recent", `document.querySelector('#recent .hrow')?.dataset.pr === 'acme/payments/479'`)

	// After a minute the lists show at once and refresh quietly.
	h.srv.AgeHome()
	h.run(chromedp.Reload())
	h.waitJS("home after reload", `document.querySelectorAll('#requested .hrow').length === 4`)
	deadline := time.Now().Add(10 * time.Second)
	for h.srv.HomeFetches() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("stale lists weren't refreshed (%d fetches)", h.srv.HomeFetches())
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.waitJS("fresh again", `document.getElementById('home-updated')?.textContent.includes('just now')`)

	// A failed refresh keeps the lists and says why.
	h.srv.SetHomeError("rate_limited")
	h.blur()
	h.key("r")
	h.waitJS("rate limit alert", `document.querySelector('[data-home-alert]')?.textContent.includes('rate limit')`)
	if n := h.count("#requested .hrow"); n != 4 {
		t.Errorf("%d rows after a failed refresh, want the 4 from before", n)
	}
	h.shot("rate-limited")

	h.theme("light")
	h.srv.SetHomeError("")
	h.key("r")
	h.waitJS("alert gone", `!document.querySelector('[data-home-alert]')`)
	h.shot("home-light")
	h.noConsoleErrors()
}

func TestHomeOffline(t *testing.T) {
	h := newHarness(t, "home-offline")
	h.theme("light")
	h.allow = append(h.allow, "/api/home/prs")
	h.srv.SetHomeError("offline")

	// Never a blank page: the GitHub lists explain, the rest works.
	h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey()))
	h.waitJS("offline message", `document.querySelector('#requested .hsec-msg.err')?.textContent.includes("Couldn't reach GitHub") && document.querySelector('#mine .hsec-msg.err')`)
	h.waitJS("recent still listed", `document.querySelectorAll('#recent .hrow').length === 3`)
	h.shot("offline-light")
	h.theme("dark")
	h.shot("offline-dark")

	h.srv.SetHomeError("")
	h.click(`#requested .hsec-msg button`)
	h.waitJS("lists after retrying", `document.querySelectorAll('#requested .hrow').length === 4 && !document.querySelector('.hsec-msg.err')`)

	// A failing PR page offers the way back.
	h.run(chromedp.Navigate(h.base + "/#/pr/acme/payments/999"))
	h.allow = append(h.allow, "/api/prs/acme/payments/999")
	h.waitJS("missing PR gate", `document.querySelector('.gate a[data-act="home"]')`)
	h.click(`.gate a[data-act="home"]`)
	h.waitJS("home", `location.hash === '#/' && document.querySelector('#paste')`)
	h.noConsoleErrors()
}

// The Agent card: the agent, its permission mode as the agent reported it
// (read-only), and the default model, which PRs that don't choose one use.
func TestHomeAgentCard(t *testing.T) {
	h := newHarness(t, "home-agent")
	h.theme("dark")
	h.srv.SetPermissionMode("acceptEdits")
	h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey()))
	h.waitJS("agent card", `document.querySelector('#agent .agent-card select#default-model')`)
	if s := h.str(`document.getElementById('agent-choice').value`); s != "claude-code" {
		t.Errorf("agent %q", s)
	}
	if s := h.text(`#agent [data-reported]`); !strings.Contains(s, "acceptEdits (accepts edits)") || !strings.Contains(s, "as Claude Code reports it") {
		t.Errorf("reported mode %q", s)
	}
	var above bool
	h.eval(`!!(document.getElementById('agent').compareDocumentPosition(document.getElementById('requested')) & Node.DOCUMENT_POSITION_FOLLOWING)`, &above)
	if !above {
		t.Error("the Agent card isn't above the PR lists")
	}
	var modes string
	h.eval(`[...document.querySelectorAll('#mode-choice option')].map(o => o.value || "(settings)").join(",") + " = " + (document.getElementById('mode-choice').value || "(settings)")`, &modes)
	if modes != "(settings),acceptEdits,auto,bypassPermissions,manual,dontAsk,plan = (settings)" {
		t.Errorf("modes %s", modes)
	}
	var labels string
	h.eval(`[...document.querySelectorAll('#mode-choice option')].map(o => o.textContent).join("|")`, &labels)
	for _, want := range []string{"bypassPermissions (allows everything)", "dontAsk (denies unless allowed)"} {
		if !strings.Contains(labels, want) {
			t.Errorf("mode labels %s lack %q", labels, want)
		}
	}
	var opts string
	h.eval(`[...document.querySelectorAll('#default-model option')].map(o => o.value || "(agent)").join(",") + " = " + (document.getElementById('default-model').value || "(agent)")`, &opts)
	if opts != "(agent),sonnet,opus,haiku = (agent)" {
		t.Errorf("options %s", opts)
	}
	h.shot("agent-card")

	h.eval(`(() => { const s = document.getElementById('default-model'); s.value = 'opus'; s.dispatchEvent(new Event('change', {bubbles: true})); return ""; })()`, new(string))
	h.waitJS("saved", `document.querySelector('#agent [data-note="agent"]')?.textContent.includes('Saved as your default model.')`)
	if reqs := h.srv.ModelRequests(); len(reqs) != 1 || reqs[0].Model == nil || *reqs[0].Model != "opus" || !reqs[0].SetDefault {
		t.Fatalf("model requests %+v", reqs)
	}
	h.run(chromedp.SendKeys(`#agent input[aria-label="Other model"]`, "claude-opus-5-5", chromedp.ByQuery))
	h.click(`#agent [data-act="default-model-other"]`)
	h.waitJS("custom default listed", `document.getElementById('default-model').value === 'claude-opus-5-5'`)

	// A PR that doesn't choose a model follows the default.
	h.open("acme/payments/482")
	if s := h.text("#model-chip .mc-v"); s != "claude-opus-5-5" {
		t.Errorf("PR model chip %q", s)
	}
	// The PR page shows the same mode, with no way to change it.
	if s := h.text("#agent-mode"); s != "accepts edits" {
		t.Errorf("mode chip %q", s)
	}
	h.openAgentMenu()
	if s := h.field("mode"); s != "acceptEdits (accepts edits)" || h.count(`#agent-menu [data-field="mode"] button, #agent-menu [data-field="mode"] select`) != 0 {
		t.Errorf("agent details mode %q", s)
	}
	h.noConsoleErrors()
}

// The home page chooses the permission mode LGTMe passes and the agent new
// questions use; LGTME_AGENT fixes the agent.
func TestHomeAgentChoice(t *testing.T) {
	h := newHarness(t, "home-agent-choice")
	h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey()))
	h.waitJS("agent card", `document.getElementById('mode-choice')`)
	h.eval(`(() => { const s = document.getElementById('mode-choice'); s.value = 'auto'; s.dispatchEvent(new Event('change', {bubbles: true})); return ""; })()`, new(string))
	h.waitJS("mode saved", `document.querySelector('#agent [data-note="agent"]')?.textContent.includes('Your next questions use this mode.')`)
	h.run(chromedp.Navigate(h.base + "/#/"))
	h.waitJS("mode kept", `document.getElementById('mode-choice')?.value === 'auto'`)

	h.eval(`(() => { const s = document.getElementById('agent-choice'); s.value = 'opencode'; s.dispatchEvent(new Event('change', {bubbles: true})); return ""; })()`, new(string))
	h.waitJS("agent saved", `document.querySelector('#agent [data-note="agent"]')?.textContent.includes('Your next questions use this agent.')`)
	if h.count(`#mode-choice`) != 0 || !strings.Contains(h.text(`#agent [data-field="mode"]`), "set in your OpenCode config") {
		t.Errorf("OpenCode has no mode LGTMe passes: %q", h.text(`#agent [data-field="mode"]`))
	}
	h.noConsoleErrors()

	srv := devserver.New(os.DirFS("../dist"), devserver.Options{AgentFixed: true, Ping: time.Second})
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	f := newBrowser(t, "home-agent-fixed", 90*time.Second)
	f.srv, f.base = srv, hs.URL
	f.run(chromedp.Navigate(f.base + "/#k=" + f.srv.NewKey()))
	f.waitJS("agent card", `document.getElementById('agent-choice')`)
	var disabled bool
	f.eval(`document.getElementById('agent-choice').disabled`, &disabled)
	if !disabled || !strings.Contains(f.text(`#agent [data-field="agent"]`), "LGTME_AGENT sets it") {
		t.Errorf("a fixed agent can still be chosen: %q", f.text(`#agent [data-field="agent"]`))
	}
	f.noConsoleErrors()
}
