//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// stubClipboard records what the page copies in window.__copied.
const stubClipboard = `navigator.clipboard.writeText = async (t) => { window.__copied = t; }, ""`

// openAgentMenu clicks the agent pill and waits for the panel.
func (h *harness) openAgentMenu() {
	h.t.Helper()
	h.click("#agent-pill")
	h.waitJS("agent details", `document.querySelector('#agent-menu[role="dialog"]')`)
}

func (h *harness) field(name string) string {
	h.t.Helper()
	return strings.TrimSpace(h.text(`#agent-menu [data-field="` + name + `"]`))
}

// The agent pill opens the agent details; with Claude Code they offer the
// command that continues the conversation in a terminal, disabled while an
// answer streams, and copying it marks the thread.
func TestContinueInTerminal(t *testing.T) {
	h := quick(t, "terminal", devserver.Options{NoSeed: true, Step: 150 * time.Millisecond}, "dark", "acme/payments/482")
	h.waitJS("workspace ready", `!document.getElementById('workspace-pill')`)
	h.srv.SetHome("clone", "/home/dev/src/it's payments", "")
	h.waitJS("folder known", `(document.getElementById('agent-pill').title || '').includes("it's payments")`)

	// Before any question: the details, no session yet, no command.
	h.openAgentMenu()
	if v := h.str(`document.querySelector('#agent-pill').getAttribute('aria-expanded')`); v != "true" {
		t.Fatalf("aria-expanded = %q", v)
	}
	if a, f, m := h.field("agent"), h.field("folder"), h.field("model"); a != "Claude Code" || f != "/home/dev/src/it's payments · your clone" || m != "Agent default" {
		t.Fatalf("agent %q, folder %q, model %q", a, f, m)
	}
	if s := h.field("session"); !strings.Contains(s, "none yet") {
		t.Fatalf("session = %q", s)
	}
	if h.count("#resume-command") != 0 || h.count(`#agent-menu [data-note="no-session"]`) != 1 {
		t.Fatal("a command before there's a conversation")
	}
	// The panel is right-aligned under the pill, inside the window.
	if ok := h.str(`(() => { const p = document.getElementById('agent-pill').getBoundingClientRect(), m = document.getElementById('agent-menu').getBoundingClientRect(); return String(Math.abs(m.right - p.right) < 1 && m.top >= p.bottom && m.left >= 0); })()`); ok != "true" {
		t.Fatal("the panel isn't right-aligned under the pill")
	}
	h.shot("no-session")
	h.key(kb.Escape)
	h.waitJS("closed by Esc", `!document.getElementById('agent-menu')`)
	if id := h.activeID(); id != "agent-pill" {
		t.Fatalf("focus after Esc = %q", id)
	}

	// While the answer streams the button is disabled, with the reason.
	h.eval(`(() => { document.getElementById('pr-ask').focus(); return ""; })()`, new(string))
	h.waitJS("PR ask box", `document.activeElement && document.activeElement.id === 'pr-ask'`)
	h.run(input.InsertText("What does this PR change?"))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("answering", `document.getElementById('agent-pill').textContent.includes('busy')`)
	h.openAgentMenu()
	h.waitJS("command", `document.getElementById('resume-command')`)
	btn := `#agent-menu [data-act="copy-resume"]`
	if d, title := h.str(`document.querySelector('`+btn+`').getAttribute('aria-disabled')`), h.str(`document.querySelector('`+btn+`').title`); d != "true" || title != "wait for the answer to finish" {
		t.Fatalf("while busy: aria-disabled %q, title %q", d, title)
	}
	h.eval(stubClipboard, new(string))
	h.click(btn)
	if n := h.srv.TerminalCopies(); n != 0 || h.str(`String(window.__copied || "")`) != "" {
		t.Fatalf("copied while busy (%d)", n)
	}
	h.shot("busy")
	h.waitJS("answer done", `document.querySelector('.msg-a.st-done') && document.getElementById('agent-pill').textContent.includes('idle')`)

	// Done: the command copies; the thread says when the conversation moved.
	want := `cd '/home/dev/src/it'\''s payments' && claude --resume ` + devserver.SessionID +
		` --settings '{"permissions":{"additionalDirectories":["` + devserver.Worktree + `"]}}'`
	if c := h.text("#resume-command"); c != want {
		t.Fatalf("command = %s\nwant      %s", c, want)
	}
	if s := h.field("session"); s != devserver.SessionID {
		t.Fatalf("session = %q", s)
	}
	if n := h.text("#agent-menu .ad-term"); !strings.Contains(n, "In the terminal, your agent's own rules apply.") || !strings.Contains(n, "Changes in LGTMe's checkout can be lost when the PR updates; make real fixes in your own clone.") {
		t.Fatalf("notes = %q", n)
	}
	if d := h.str(`document.querySelector('` + btn + `').getAttribute('aria-disabled')`); d != "false" {
		t.Fatalf("after the answer: aria-disabled %q", d)
	}
	h.shot("command")

	// A question that started since (the server says busy): nothing is copied or marked.
	h.srv.RefuseTerminal(true)
	h.allow = append(h.allow, "409 (Conflict)")
	h.click(btn)
	h.waitJS("busy toast", `document.querySelector('.toasts').textContent.includes('wait for the answer to finish')`)
	if h.str(`String(window.__copied || "")`) != "" || h.count(`[data-note="terminal"]`) != 0 || h.srv.TerminalCopies() != 0 {
		t.Fatal("copied or marked although LGTMe refused")
	}
	h.shot("refused")
	h.srv.RefuseTerminal(false)
	h.click(btn)
	h.waitJS("copied", `window.__copied`)
	if c := h.str(`window.__copied`); c != want {
		t.Fatalf("copied %q", c)
	}
	h.waitJS("thread note", `document.querySelector('.ai-thread [data-note="terminal"]')`)
	if n := h.srv.TerminalCopies(); n != 1 {
		t.Fatalf("terminal calls = %d", n)
	}
	note := strings.TrimSpace(h.text(`.ai-thread [data-note="terminal"]`))
	if !strings.HasPrefix(note, "Continued in terminal at ") || len(strings.TrimPrefix(note, "Continued in terminal at ")) != 5 {
		t.Fatalf("note = %q", note)
	}
	// An outside click closes the panel.
	h.click(".diff-pane")
	h.waitJS("closed by an outside click", `!document.getElementById('agent-menu')`)
	h.shot("thread-note")

	// The note stays after a reload, under the answer it followed (prefs).
	h.open("acme/payments/482")
	h.click(".mini-open") // a finished thread starts collapsed
	h.waitJS("thread note after reload", `document.querySelector('.ai-thread [data-note="terminal"]')`)
	if got := strings.TrimSpace(h.text(`.ai-thread [data-note="terminal"]`)); got != note {
		t.Fatalf("after reload: %q, want %q", got, note)
	}
	if ok := h.str(`String(document.querySelector('.ai-thread [data-note="terminal"]').previousElementSibling?.classList.contains('msg-a'))`); ok != "true" {
		t.Fatal("the note isn't right after the answer")
	}
	h.noConsoleErrors()
}

// OpenCode, light theme: `opencode -s <id>` from LGTMe's clean folder.
func TestContinueInTerminalOpenCode(t *testing.T) {
	h := quick(t, "terminal-opencode", devserver.Options{NoSeed: true, Agent: "opencode"}, "light", "acme/payments/482")
	h.waitJS("workspace ready", `!document.getElementById('workspace-pill')`)
	h.askPR("What does this PR change?")
	h.openAgentMenu()
	h.waitJS("command", `document.getElementById('resume-command')`)
	want := "cd '" + devserver.CleanHome + "' && opencode -s " + devserver.OpenCodeSessionID
	if c := h.text("#resume-command"); c != want {
		t.Fatalf("command = %q, want %q", c, want)
	}
	h.shot("command")
	h.noConsoleErrors()
}

// Codex: the details, without the terminal command.
func TestAgentDetailsWithoutTerminal(t *testing.T) {
	h := quick(t, "terminal-codex", devserver.Options{NoSeed: true, Agent: "codex"}, "dark", "acme/payments/482")
	h.waitJS("workspace ready", `!document.getElementById('workspace-pill')`)
	h.askPR("What does this PR change?")
	h.openAgentMenu()
	if a, s := h.field("agent"), h.field("session"); a != "Codex" || s != devserver.SessionID {
		t.Fatalf("agent %q, session %q", a, s)
	}
	if h.count("#agent-menu .ad-term") != 0 || h.count(`#agent-menu [data-act="copy-resume"]`) != 0 || h.count(`#agent-menu [data-note="no-session"]`) != 0 {
		t.Fatal("Codex shows a terminal command")
	}
	h.shot("details")
	h.noConsoleErrors()
}
