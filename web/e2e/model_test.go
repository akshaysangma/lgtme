//go:build e2e

package e2e

import (
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

func (h *harness) activeID() string {
	h.t.Helper()
	return h.str(`(document.activeElement && document.activeElement.id) || ""`)
}

func (h *harness) lastModelRequest() devserver.ModelRequest {
	h.t.Helper()
	rs := h.srv.ModelRequests()
	if len(rs) == 0 {
		h.t.Fatal("no model request was sent")
	}
	return rs[len(rs)-1]
}

func (h *harness) chip() string {
	h.t.Helper()
	return strings.TrimSpace(h.text("#model-chip .mc-v"))
}

// askPR asks a PR-level question (or follows up in the PR thread) and waits
// for the answer to finish.
func (h *harness) askPR(q string) {
	h.t.Helper()
	before := h.count(`.msg-a.st-done, .msg-a.st-error`)
	h.eval(`(() => { const ta = document.getElementById('pr-ask') || document.querySelector('.pr-conv .ai-thread textarea'); ta.focus(); return ""; })()`, new(string))
	h.waitJS("PR ask box", `document.activeElement && document.activeElement.tagName === 'TEXTAREA'`)
	h.run(input.InsertText(q))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("answer", `document.querySelectorAll('.msg-a.st-done, .msg-a.st-error').length > `+strconv.Itoa(before))
}

// The model chip and menu with Claude Code: keyboard choice, the model of
// each answer, a typed-in name, "Use as default" and a refused model.
func TestModelPicker(t *testing.T) {
	h := quick(t, "model", devserver.Options{NoSeed: true}, "dark", "acme/payments/482")
	h.waitJS("model chip", `document.querySelector('#model-chip')`)
	if c := h.chip(); c != "Agent default" {
		t.Fatalf("chip = %q", c)
	}
	if v := h.str(`document.querySelector('#model-chip').getAttribute('aria-expanded')`); v != "false" {
		t.Fatalf("aria-expanded = %q", v)
	}
	h.shot("chip")

	// m opens the menu with the list focused on the current choice.
	h.blur()
	h.key("m")
	h.waitJS("model menu with the list focused", `document.querySelector('#model-menu[role="dialog"]') && document.activeElement.id === 'model-list'`)
	opts := h.str(`[...document.querySelectorAll('#model-list [role=option] .mm-name')].map(e => e.textContent).join(",")`)
	if opts != "Agent default,Sonnet,Opus,Haiku" {
		t.Fatalf("options = %q", opts)
	}
	if sel := h.str(`document.querySelector('#model-list [aria-selected=true] .mm-name').textContent`); sel != "Agent default" {
		t.Fatalf("selected = %q", sel)
	}
	if note := h.text("#model-menu"); !strings.Contains(note, "restarts Claude Code and resumes this conversation") {
		t.Fatalf("menu lacks the switch note: %q", note)
	}
	if h.count(`#mm-other-in`) != 1 {
		t.Fatal("no Other field for Claude Code")
	}
	// Claude Code keeps a resumed conversation's model when given none: said under "Agent default".
	if n := h.text(`[data-note="sticky-default"]`); !strings.Contains(n, "keeps the model this conversation last used") {
		t.Fatalf("sticky default note = %q", n)
	}
	h.shot("menu")

	// Page shortcuts don't fire while the menu has focus.
	split := h.str(`document.querySelector('[data-act="split"]').getAttribute('aria-pressed')`)
	h.key("s")
	if got := h.str(`document.querySelector('[data-act="split"]').getAttribute('aria-pressed')`); got != split {
		t.Fatal("a page shortcut fired inside the model menu")
	}

	// ↓ ↓ ↓ Enter picks Haiku; the menu closes and focus returns to the chip.
	h.key(kb.ArrowDown)
	h.key(kb.ArrowDown)
	h.key(kb.ArrowDown)
	if a := h.str(`document.querySelector('#model-list').getAttribute('aria-activedescendant')`); a != "mm-opt-3" {
		t.Fatalf("active option = %q", a)
	}
	h.key(kb.Enter)
	h.waitJS("menu closed, focus on the chip", `!document.querySelector('#model-menu') && document.activeElement.id === 'model-chip'`)
	if r := h.lastModelRequest(); r.Model == nil || *r.Model != "haiku" || r.SetDefault {
		t.Fatalf("request = %+v", r)
	}
	h.waitJS("chip says Haiku", `document.querySelector('#model-chip .mc-v').textContent === 'Haiku'`)

	// The answer shows the model that wrote it.
	h.askPR("What does this PR change?")
	if m := h.text(".msg-a.st-done .model-used"); m != "claude-haiku-5-5" {
		t.Fatalf("answer model = %q", m)
	}
	h.shot("answer-model")

	// Esc closes the menu and returns to the chip; a click outside closes it too.
	h.click("#model-chip")
	h.waitJS("menu", `document.querySelector('#model-menu') && document.activeElement.id === 'model-list'`)
	h.key(kb.Escape)
	h.waitJS("closed by Esc", `!document.querySelector('#model-menu')`)
	if id := h.activeID(); id != "model-chip" {
		t.Fatalf("focus after Esc = %q", id)
	}
	h.click("#model-chip")
	h.waitJS("menu", `document.querySelector('#model-menu')`)
	h.click(".pr-title")
	h.waitJS("closed by an outside click", `!document.querySelector('#model-menu')`)

	// A typed-in name.
	h.click("#model-chip")
	h.waitJS("menu", `document.querySelector('#mm-other-in')`)
	h.click("#mm-other-in")
	h.run(input.InsertText("claude-sonnet-4-5"))
	h.key(kb.Enter)
	h.waitJS("chip says the typed name", `document.querySelector('#model-chip .mc-v').textContent === 'claude-sonnet-4-5'`)
	if r := h.lastModelRequest(); r.Model == nil || *r.Model != "claude-sonnet-4-5" {
		t.Fatalf("request = %+v", r)
	}

	// Use as default: saved, and the PR follows it.
	h.click("#model-chip")
	h.waitJS("menu", `document.querySelector('[data-act="model-default"]')`)
	if sel := h.str(`document.querySelector('#model-list [aria-selected=true] .mm-name').textContent`); sel != "claude-sonnet-4-5" {
		t.Fatalf("selected typed-in model = %q", sel)
	}
	h.click(`[data-act="model-default"]`)
	h.waitJS("menu closed", `!document.querySelector('#model-menu')`)
	if r := h.lastModelRequest(); !r.SetDefault || r.Model == nil || *r.Model != "claude-sonnet-4-5" {
		t.Fatalf("request = %+v", r)
	}
	h.click("#model-chip")
	h.waitJS("menu", `document.querySelector('#model-menu')`)
	if d := h.text(".mm-def"); !strings.Contains(d, "Default: claude-sonnet-4-5") {
		t.Fatalf("default = %q", d)
	}
	var off bool
	h.eval(`document.querySelector('[data-act="model-default"]').disabled`, &off)
	if !off || h.count(`[data-act="model-follow"]`) != 0 {
		t.Fatal("the PR follows the default: Use as default should be off and Follow default gone")
	}
	h.key(kb.Escape)

	// A model the agent refuses: the answer says so and the chip warns.
	h.click("#model-chip")
	h.waitJS("menu", `document.querySelector('#mm-other-in')`)
	h.click("#mm-other-in")
	h.run(input.InsertText("bogus-model"))
	h.key(kb.Enter)
	h.waitJS("menu closed", `!document.querySelector('#model-menu')`)
	h.askPR("And the tests?")
	if e := h.text(".msg-a.st-error .msg-err"); !strings.Contains(e, "couldn't use that model") {
		t.Fatalf("error = %q", e)
	}
	h.waitJS("chip warns", `document.querySelector('#model-chip.warn')`)
	h.click("#model-chip")
	h.waitJS("menu error", `document.querySelector('#model-menu .mm-note.err')`)
	if h.count(`[data-act="model-follow"]`) != 1 {
		t.Fatal("no Follow default for a PR with its own model")
	}
	h.shot("refused")
	h.click(`[data-act="model-follow"]`)
	h.waitJS("back to the default", `document.querySelector('#model-chip .mc-v').textContent === 'claude-sonnet-4-5' && !document.querySelector('#model-chip.warn')`)
	if r := h.lastModelRequest(); r.Model != nil || r.SetDefault {
		t.Fatalf("follow default request = %+v", r)
	}
	h.noConsoleErrors()
}

// OpenCode's long list is filtered as you type; LGTME_AGENT_MODEL is shown
// as replacing the default.
func TestModelPickerOpenCode(t *testing.T) {
	h := quick(t, "model-opencode", devserver.Options{NoSeed: true, Agent: "opencode", EnvModel: "anthropic/claude-sonnet-5"}, "light", "acme/payments/482")
	h.waitJS("model chip", `document.querySelector('#model-chip')`)
	if c := h.chip(); c != "anthropic/Claude Sonnet 5" {
		t.Fatalf("chip = %q", c)
	}
	h.click("#model-chip")
	h.waitJS("filter", `document.activeElement && document.activeElement.classList.contains('mm-filter')`)
	menu := h.text("#model-menu")
	for _, want := range []string{"LGTME_AGENT_MODEL=anthropic/claude-sonnet-5 is set", "(LGTME_AGENT_MODEL)", "keeps the conversation", "opencode/Seaglass Alpha Free"} {
		if !strings.Contains(menu, want) {
			t.Errorf("menu lacks %q: %s", want, menu)
		}
	}
	if h.count(`#mm-other-in`) != 0 {
		t.Error("OpenCode takes only listed models; no Other field")
	}
	h.shot("menu")
	h.run(input.InsertText("pickle"))
	h.waitJS("filtered", `document.querySelectorAll('#model-list [role=option]').length === 2`)
	h.key(kb.ArrowDown)
	h.shot("filtered")
	h.key(kb.Enter)
	h.waitJS("chip says Big Pickle", `document.querySelector('#model-chip .mc-v').textContent === 'opencode/Big Pickle'`)
	if r := h.lastModelRequest(); r.Model == nil || *r.Model != "opencode/big-pickle" {
		t.Fatalf("request = %+v", r)
	}
	h.askPR("Summarise the change")
	if m := h.text(".msg-a.st-done .model-used"); m != "opencode/big-pickle" {
		t.Fatalf("answer model = %q", m)
	}
	h.noConsoleErrors()
}

// An agent that can't keep the conversation across a switch says so.
func TestModelPickerWarnsWhenSwitchStartsOver(t *testing.T) {
	h := quick(t, "model-new", devserver.Options{NoSeed: true, ModelSwitch: "new"}, "dark", "acme/payments/482")
	h.waitJS("model chip", `document.querySelector('#model-chip')`)
	h.click("#model-chip")
	h.waitJS("warning", `document.querySelector('#model-menu .mm-note.warn')`)
	if w := h.text("#model-menu .mm-note.warn"); !strings.Contains(w, "starts a new conversation") {
		t.Fatalf("warning = %q", w)
	}
	h.shot("warn")
	h.run(chromedp.KeyEvent(kb.Escape))
	h.noConsoleErrors()
}
