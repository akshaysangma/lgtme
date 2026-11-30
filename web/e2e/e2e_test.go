//go:build e2e

// Browser end-to-end tests for the web UI against the fake API in
// web/devserver. They drive a headless Chrome with chromedp:
//
//	LGTME_CHROME=/path/to/chrome-headless-shell go test -tags e2e ./web/e2e/
//
// Optional: LGTME_CHROME_LIBS (extra LD_LIBRARY_PATH for Chrome) and
// LGTME_E2E_SHOTS (directory for screenshots; a temp dir by default).
// The tests use the committed web/dist, so run `go generate ./web/...` first.
package e2e

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

func chrome(t *testing.T) string {
	if p := os.Getenv("LGTME_CHROME"); p != "" {
		return p
	}
	for _, n := range []string{"chrome-headless-shell", "chromium", "google-chrome", "chrome"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	t.Skip("no Chrome found; set LGTME_CHROME")
	return ""
}

type harness struct {
	t      *testing.T
	ctx    context.Context
	srv    *devserver.Server
	base   string
	shots  string
	mu     sync.Mutex
	errs   []string
	allow  []string // console messages containing one of these are expected
	shotNo int
	// showAll is the script that turns off hiding tests, docs, config and
	// generated files by default, so tests see every file of the fixture.
	showAll page.ScriptIdentifier
}

func newHarness(t *testing.T, name string) *harness {
	t.Helper()
	srv := devserver.New(os.DirFS("../dist"), devserver.Options{
		Step: 120 * time.Millisecond, Chunk: 6 * time.Millisecond,
		WorkspaceDelay: 300 * time.Millisecond, Ping: time.Second,
	})
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	h := newBrowser(t, name, 90*time.Second)
	h.srv, h.base = srv, hs.URL
	return h
}

// newBrowser starts a headless Chrome with console-error capture.
func newBrowser(t *testing.T, name string, timeout time.Duration) *harness {
	t.Helper()
	shots := os.Getenv("LGTME_E2E_SHOTS")
	if shots == "" {
		shots = t.TempDir()
	}
	if err := os.MkdirAll(shots, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chrome(t)),
		chromedp.NoSandbox,
		chromedp.WindowSize(1440, 960),
	)
	if libs := os.Getenv("LGTME_CHROME_LIBS"); libs != "" {
		opts = append(opts, chromedp.Env("LD_LIBRARY_PATH="+libs))
	}
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	t.Cleanup(cancel)
	// The pinned cdproto predates some events newer Chrome sends; ignore those.
	ctx, cancel := chromedp.NewContext(actx, chromedp.WithErrorf(func(format string, args ...any) {
		if msg := fmt.Sprintf(format, args...); !strings.Contains(msg, "could not unmarshal event") {
			t.Logf("chromedp: %s", msg)
		}
	}))
	t.Cleanup(cancel)
	ctx, cancel = context.WithTimeout(ctx, timeout)
	t.Cleanup(cancel)

	h := &harness{t: t, ctx: ctx, shots: filepath.Join(shots, name)}
	chromedp.ListenTarget(ctx, func(ev any) {
		var msg string
		switch e := ev.(type) {
		case *runtime.EventExceptionThrown:
			msg = "exception: " + e.ExceptionDetails.Error()
		case *runtime.EventConsoleAPICalled:
			if e.Type == "error" || e.Type == "warning" {
				var parts []string
				for _, a := range e.Args {
					parts = append(parts, string(a.Value)+a.Description)
				}
				msg = string(e.Type) + ": " + strings.Join(parts, " ")
			}
		case *cdplog.EventEntryAdded:
			if e.Entry.Level == cdplog.LevelError || e.Entry.Level == cdplog.LevelWarning {
				msg = fmt.Sprintf("log %s (%s): %s %s", e.Entry.Level, e.Entry.Source, e.Entry.Text, e.Entry.URL)
			}
		}
		if msg != "" {
			h.mu.Lock()
			h.errs = append(h.errs, msg)
			h.mu.Unlock()
		}
	})
	h.run(cdplog.Enable())
	h.run(chromedp.ActionFunc(func(ctx context.Context) error {
		id, err := page.AddScriptToEvaluateOnNewDocument(showAllJS).Do(ctx)
		h.showAll = id
		return err
	}))
	return h
}

// showAllJS sets the default for hidden kinds of files to none, unless a test set one.
const showAllJS = `try { if (location.protocol.startsWith("http") && localStorage.getItem("lgtme.hideFiles") === null) localStorage.setItem("lgtme.hideFiles", "[]"); } catch {}`

// realFilters keeps the app's own default (tests, docs, config and generated
// files hidden) for pages loaded from now on.
func (h *harness) realFilters() {
	h.t.Helper()
	h.run(page.RemoveScriptToEvaluateOnNewDocument(h.showAll))
}

func (h *harness) run(actions ...chromedp.Action) {
	h.t.Helper()
	if err := chromedp.Run(h.ctx, actions...); err != nil {
		h.t.Fatalf("chromedp: %v", err)
	}
}

func (h *harness) eval(js string, out any) {
	h.t.Helper()
	h.run(chromedp.Evaluate(js, out))
}

// waitJS polls a JavaScript expression until it is truthy.
func (h *harness) waitJS(what, js string) {
	h.t.Helper()
	h.waitJSFor(what, js, 20*time.Second)
}

func (h *harness) waitJSFor(what, js string, d time.Duration) {
	h.t.Helper()
	deadline := time.Now().Add(d)
	for {
		var ok bool
		if err := chromedp.Run(h.ctx, chromedp.Evaluate("!!("+js+")", &ok)); err != nil {
			h.t.Fatalf("waiting for %s: %v", what, err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			h.shot("timeout")
			h.t.Fatalf("timed out waiting for %s (%s)", what, js)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// click scrolls the element to the middle of the view (clear of sticky bars) and clicks it.
func (h *harness) click(sel string) {
	h.t.Helper()
	h.run(chromedp.WaitVisible(sel, chromedp.ByQuery))
	h.eval(fmt.Sprintf(`document.querySelector(%q).scrollIntoView({block: "center"}), ""`, sel), new(string))
	h.run(chromedp.Click(sel, chromedp.ByQuery, chromedp.NodeVisible))
}

func (h *harness) shot(name string) {
	h.t.Helper()
	h.shotNo++
	if err := os.MkdirAll(h.shots, 0o755); err != nil {
		h.t.Fatal(err)
	}
	var buf []byte
	if err := chromedp.Run(h.ctx, chromedp.Sleep(150*time.Millisecond), chromedp.CaptureScreenshot(&buf)); err != nil {
		h.t.Fatalf("screenshot: %v", err)
	}
	p := filepath.Join(h.shots, fmt.Sprintf("%02d-%s.png", h.shotNo, name))
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.t.Logf("screenshot %s", p)
}

func (h *harness) noConsoleErrors() {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	var bad []string
outer:
	for _, e := range h.errs {
		for _, a := range h.allow {
			if strings.Contains(e, a) {
				continue outer
			}
		}
		bad = append(bad, e)
	}
	if len(bad) > 0 {
		h.t.Errorf("%d console errors:\n%s", len(bad), strings.Join(bad, "\n"))
	}
}

func (h *harness) count(sel string) int {
	h.t.Helper()
	var n int
	h.eval(fmt.Sprintf(`document.querySelectorAll(%q).length`, sel), &n)
	return n
}

func (h *harness) text(sel string) string {
	h.t.Helper()
	var s string
	h.eval(fmt.Sprintf(`(document.querySelector(%q)||{}).textContent||""`, sel), &s)
	return s
}

// gutter dispatches a mouse event on the old-line gutter cell of row i in file f.
func (h *harness) gutter(typ string, f, i int, shift bool) {
	h.t.Helper()
	var ok bool
	h.eval(fmt.Sprintf(`(() => {
		const td = document.querySelector('#diff tr[data-f="%d"][data-i="%d"] td.ln');
		if (!td) return false;
		td.dispatchEvent(new MouseEvent(%q, {bubbles: true, cancelable: true, button: 0, shiftKey: %t}));
		return true;
	})()`, f, i, typ, shift), &ok)
	if !ok {
		h.t.Fatalf("no gutter cell for file %d row %d", f, i)
	}
}

func (h *harness) blur() {
	h.t.Helper()
	var s string
	h.eval(`document.activeElement && document.activeElement.blur(), ""`, &s)
}

// key presses k as a keyboard does: the character goes with the keydown, to
// what had focus then. chromedp.KeyEvent sends it as an event of its own,
// which lands in whatever the key just focused: a shortcut opening a text
// box sometimes typed itself into it.
func (h *harness) key(k string, mods ...input.Modifier) {
	h.t.Helper()
	var m input.Modifier
	for _, x := range mods {
		m |= x
	}
	h.run(chromedp.ActionFunc(func(ctx context.Context) error {
		for _, r := range k {
			evs := kb.Encode(r)
			if len(evs) == 3 && evs[1].Type == input.KeyChar {
				evs[0].Text, evs[0].UnmodifiedText = evs[1].Text, evs[1].UnmodifiedText
				evs = []*input.DispatchKeyEventParams{evs[0], evs[2]}
			}
			for _, ev := range evs {
				ev.Modifiers |= m
				if err := ev.Do(ctx); err != nil {
					return err
				}
			}
		}
		return nil
	}))
}

func TestReviewFlow(t *testing.T) {
	h := newHarness(t, "review")
	h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "dark"}}))
	key := h.srv.NewKey()

	// 1. Auth exchange: the key is swapped for a token and removed from the URL.
	h.run(chromedp.Navigate(h.base + "/#k=" + key + "&pr=acme/payments/482"))
	h.waitJS("the diff", `document.querySelectorAll('.file-card').length === 7`)
	var hash, token string
	h.eval(`location.hash`, &hash)
	h.eval(`sessionStorage.getItem("lgtme.token") || ""`, &token)
	if hash != "#/pr/acme/payments/482" || token == "" {
		t.Fatalf("after auth: hash %q, token %q", hash, token)
	}
	h.waitJS("workspace ready", `!document.getElementById('workspace-pill')`)
	if s := h.text("#agent-pill"); s != "Agent: Claude Code · idle" {
		t.Errorf("agent pill = %q", s)
	}
	if n := h.count(".file-note"); n != 2 {
		t.Errorf("want notes for the too-large and binary files, got %d", n)
	}
	h.shot("pr")

	// 2. Select lines: drag, then click and shift-click, then extend with the keyboard.
	h.gutter("mousedown", 0, 20, false)
	for i := 21; i <= 23; i++ {
		h.gutter("mouseover", 0, i, false)
	}
	h.gutter("mouseup", 0, 23, false)
	if n := h.count("#diff tr.sel"); n != 4 {
		t.Fatalf("drag selected %d rows, want 4", n)
	}
	h.gutter("mousedown", 0, 48, false)
	h.gutter("mouseup", 0, 48, false)
	h.gutter("mousedown", 0, 58, true)
	h.gutter("mouseup", 0, 58, true)
	if n := h.count("#diff tr.sel"); n != 11 {
		t.Fatalf("shift-click selected %d rows, want 11", n)
	}
	h.key(kb.ArrowDown, input.ModifierShift)
	h.key(kb.ArrowDown, input.ModifierShift)
	if n := h.count("#diff tr.sel"); n != 13 {
		t.Fatalf("shift+down selected %d rows, want 13", n)
	}
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	if s := h.text(".sel-bar .lbl"); !strings.Contains(s, "retry.go L49–L61") {
		t.Errorf("selection label %q", s)
	}
	h.eval(`document.querySelector('#diff tr[data-f="0"][data-i="50"]').scrollIntoView({block: "center"}), ""`, new(string))
	h.shot("selection")

	// 3. Ask AI.
	h.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box focused", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(chromedp.SendKeys(`.line-composer.ask textarea`, "Are the error cases handled?", chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread", `document.querySelector('.ai-thread:not(.pr-level) .msg-q')`)
	if h.count("#diff tr.sel") != 0 {
		t.Error("selection should clear after asking")
	}

	// 4. Stream: tool steps, then a permission request that blocks the answer.
	h.waitJS("permission card", `document.querySelector('.perm button[data-act="allow"]')`)
	if n := h.count(".ai-thread:not(.pr-level) .tool"); n < 3 {
		t.Errorf("want 3 tool steps, got %d", n)
	}
	if h.count(".ai-thread.waiting") != 1 {
		t.Error("thread should show it is waiting for the user")
	}
	h.run(chromedp.ScrollIntoView(`.perm`, chromedp.ByQuery))
	h.shot("permission")

	// 5. Allow the permission; the answer streams and two proposals arrive.
	h.click(`.perm button[data-act="allow"]`)
	h.waitJS("answer done", `document.querySelectorAll('.ai-thread:not(.pr-level) .finding').length === 2 && document.querySelector('.ai-thread:not(.pr-level) .msg-a.st-done')`)
	if s := h.text(".ai-thread:not(.pr-level) .tools .more"); s != "+4 steps" {
		t.Errorf("tool steps should fold to +4 steps, got %q", s)
	}
	if s := h.text(".perm.done"); !strings.Contains(s, "allowed once") {
		t.Errorf("permission outcome %q", s)
	}
	// The markdown renderer keeps HTML and javascript: links inert.
	var safe string
	h.eval(`(() => {
		const md = document.querySelector('.ai-thread:not(.pr-level) .msg-a .md');
		if (md.querySelector('img, script')) return "html element rendered";
		if (md.querySelector('a[href^="javascript"]')) return "javascript link rendered";
		if (!md.querySelector('a[href^="https://pkg.go.dev"]')) return "https link missing";
		if (!md.querySelector('pre code') || !md.querySelector('ol li strong') || !md.querySelector('em')) return "markdown missing";
		if (!md.textContent.includes('<img src=x onerror=alert(1)>')) return "raw html text missing";
		return "ok";
	})()`, &safe)
	if safe != "ok" {
		t.Errorf("markdown: %s", safe)
	}
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .finding`, chromedp.ByQuery))
	h.shot("answer")

	// 6. Accept the first proposal; dismiss and undo the second.
	h.click(`.ai-thread:not(.pr-level) .finding button[data-act="accept"]`)
	h.waitJS("accepted", `document.querySelector('.finding.st-accepted') && [...document.querySelectorAll('.finding.st-accepted')].some(f => f.closest('.ai-thread:not(.pr-level)'))`)
	h.click(`.ai-thread:not(.pr-level) .finding.st-proposed button[data-act="dismiss"]`)
	h.waitJS("dismissed", `document.querySelector('.ai-thread:not(.pr-level) .finding.st-dismissed')`)
	h.click(`.ai-thread:not(.pr-level) .finding.st-dismissed button[data-act="undo"]`)
	h.waitJS("undone", `document.querySelector('.ai-thread:not(.pr-level) .finding.st-proposed')`)
	if s := h.text(`[data-act="drafts"] .count`); s != "3" {
		t.Errorf("drafts count %q, want 3", s)
	}

	// A follow-up with no proposals shows the "no findings" note.
	h.run(chromedp.SendKeys(`.ai-thread:not(.pr-level) .at-composer textarea`, "Is the body re-sent?", chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("follow-up answer", `document.querySelectorAll('.ai-thread:not(.pr-level) .msg-a.st-done').length === 2`)
	if n := h.count(".ai-thread:not(.pr-level) .no-findings"); n != 1 {
		t.Errorf("want one no-findings note, got %d", n)
	}
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .at-composer`, chromedp.ByQuery))
	h.shot("followup")

	// Comment on a selection with the keyboard: a draft of your own.
	h.gutter("mousedown", 0, 65, false)
	h.gutter("mouseup", 0, 65, false)
	h.gutter("mousedown", 0, 66, true)
	h.gutter("mouseup", 0, 66, true)
	h.blur()
	h.key("c")
	h.waitJS("comment box", `document.activeElement && document.activeElement.closest('.line-composer.comment')`)
	h.run(chromedp.SendKeys(`.line-composer.comment textarea`, "Nice and small.", chromedp.ByQuery))
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("own draft", `document.querySelector('[data-act="drafts"] .count').textContent === "4" && !document.querySelector('.line-composer')`)

	// j/k move between files.
	h.blur()
	h.key("j")
	h.waitJS("next file", `document.querySelector('.tree-file.on .fname').textContent === "backoff.go"`)
	h.key("k")
	h.waitJS("previous file", `document.querySelector('.tree-file.on .fname').textContent === "retry.go"`)

	// 7. Edit the accepted draft in the drawer.
	h.blur()
	h.key("d")
	h.waitJS("drawer", `document.querySelector('.drawer.open')`)
	var draftID string
	h.eval(`(() => {
		const d = [...document.querySelectorAll('.draft')].find(x => x.querySelector('.loc').textContent.startsWith('retry.go') && x.querySelector('.unedited'));
		return d ? d.dataset.draftItem : "";
	})()`, &draftID)
	if draftID == "" {
		t.Fatal("accepted draft not in the drawer")
	}
	ta := fmt.Sprintf(`.draft[data-draft-item="%s"] textarea`, draftID)
	h.click(ta)
	h.eval(fmt.Sprintf(`(() => { const t = document.querySelector(%q); t.setSelectionRange(t.value.length, t.value.length); return ""; })()`, ta), new(string))
	h.run(chromedp.SendKeys(ta, " Please add a test for it.", chromedp.ByQuery))
	h.blur()
	h.waitJS("draft saved", fmt.Sprintf(`!document.querySelector('.draft[data-draft-item="%s"] .unedited')`, draftID))
	var id int64
	fmt.Sscan(draftID, &id)
	if body, unedited, ok := h.srv.DraftBody(id); !ok || unedited || !strings.HasSuffix(body, "Please add a test for it.") {
		t.Errorf("server draft: %q unedited=%v ok=%v", body, unedited, ok)
	}
	h.shot("drawer")

	// 8. Submit as Comment.
	h.click(`.drawer-f .btn.primary`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	var disabled bool
	h.eval(`document.querySelector('#submit-dialog button[data-act="submit"]').disabled`, &disabled)
	if !disabled {
		t.Error("submit must be disabled until a verdict is chosen")
	}
	if h.count(`[data-warn="unedited"]`) != 1 || h.count(`[data-warn="pending"]`) != 1 {
		t.Error("want warnings for unedited AI text and the pending proposal")
	}
	h.shot("submit")
	h.click(`input[name="verdict"][value="COMMENT"]`)
	h.run(chromedp.SendKeys(`#summary`, "Thanks! A few notes inline.", chromedp.ByQuery))
	h.click(`#submit-dialog button[data-act="submit"]`)
	h.waitJS("submitted", `document.getElementById('review-url')`)
	var href string
	h.eval(`document.getElementById('review-url').href`, &href)
	if !strings.HasPrefix(href, "https://github.com/acme/payments/pull/482#pullrequestreview-") {
		t.Errorf("review URL %q", href)
	}
	h.shot("submitted")
	subs := h.srv.Submits()
	if len(subs) != 1 || subs[0].Event != "COMMENT" || len(subs[0].DraftIDs) != 4 || subs[0].Body != "Thanks! A few notes inline." {
		t.Errorf("server got %+v", subs)
	}
	h.click(`#submit-dialog .btn.primary`)
	h.waitJS("posted", `document.querySelector('.finding.st-posted') && document.querySelector('[data-act="drafts"] .count').textContent === "0"`)
	if h.count(".finding.st-posted button[data-act=undo]") != 0 {
		t.Error("posted findings must not offer Undo")
	}
	h.run(chromedp.ScrollIntoView(`.ai-thread:not(.pr-level) .finding.st-posted`, chromedp.ByQuery))
	h.shot("posted")

	h.noConsoleErrors()
}

func TestOwnPRLightThemeAndErrors(t *testing.T) {
	h := newHarness(t, "own-light")
	h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "light"}}))

	// Without a token: the friendly sign-in screen.
	h.run(chromedp.Navigate(h.base + "/#/pr/acme/payments/479"))
	h.waitJS("no-token screen", `document.querySelector('.gate pre.cmd')`)
	h.shot("no-token")

	// A used key: a plain-language error (the 401 is expected).
	key := h.srv.NewKey()
	h.run(chromedp.Navigate(h.base + "/#k=" + key + "&pr=acme/payments/479"))
	h.waitJS("diff", `document.querySelectorAll('.file-card').length === 7`)
	h.shot("own-pr")
	h.run(chromedp.Evaluate(`sessionStorage.clear()`, nil))
	h.allow = append(h.allow, "/api/session", "/submit")
	h.run(chromedp.Navigate(h.base + "/#k=" + key + "&pr=acme/payments/479"))
	h.waitJS("expired screen", `document.querySelector('.gate h1')?.textContent.includes('expired')`)

	// Own PR: only Comment, preselected; a head_moved error is explained.
	h.run(chromedp.Navigate(h.base + "/#k=" + h.srv.NewKey() + "&pr=acme/payments/479"))
	h.waitJS("diff", `document.querySelectorAll('.file-card').length === 7`)
	h.click(`[data-act="open-submit"]`)
	h.waitJS("dialog", `document.getElementById('submit-dialog')`)
	var state string
	h.eval(`[...document.querySelectorAll('input[name=verdict]')].map(r => r.value + ":" + (r.checked ? "on" : "") + (r.disabled ? "x" : "")).join(",")`, &state)
	if state != "COMMENT:on,APPROVE:x,REQUEST_CHANGES:x" {
		t.Errorf("verdicts on own PR: %s", state)
	}
	h.run(chromedp.SendKeys(`#summary`, "simulate:head_moved", chromedp.ByQuery))
	h.click(`#submit-dialog button[data-act="submit"]`)
	h.waitJS("error", `document.querySelector('#submit-dialog .alert.danger')`)
	if s := h.text("#submit-dialog .alert.danger"); !strings.Contains(s, "New commits were pushed") {
		t.Errorf("head_moved message %q", s)
	}
	h.shot("head-moved")
	// Moved while posting: a pending review was left on GitHub, so the
	// dialog says so instead of "nothing was posted".
	h.run(chromedp.SetValue(`#summary`, "", chromedp.ByQuery))
	h.run(chromedp.SendKeys(`#summary`, "simulate:moved_while_posting", chromedp.ByQuery))
	h.click(`#submit-dialog button[data-act="submit"]`)
	h.waitJS("pending note", `(document.querySelector('#submit-dialog .alert.danger')?.textContent || '').includes('left pending on GitHub')`)
	h.key(kb.Escape)
	h.waitJS("dialog closed", `!document.getElementById('submit-dialog')`)

	// Light theme with a thread.
	h.gutter("mousedown", 0, 63, false)
	h.gutter("mouseup", 0, 63, false)
	h.gutter("mousedown", 0, 68, true)
	h.gutter("mouseup", 0, 68, true)
	h.blur()
	h.key("a")
	h.click(`.line-composer button[data-act="chip"]`)
	h.waitJS("permission", `document.querySelector('.perm button[data-act="deny"]')`)
	h.click(`.perm button[data-act="deny"]`)
	h.waitJS("answer done", `document.querySelectorAll('.ai-thread:not(.pr-level) .finding').length === 2`)
	// Edit a finding before adding it.
	h.click(`.ai-thread:not(.pr-level) .finding button[data-act="edit"]`)
	h.waitJS("editor", `document.activeElement && document.activeElement.closest('.finding')`)
	h.run(chromedp.SendKeys(`.ai-thread:not(.pr-level) .finding textarea`, " (edited)", chromedp.ByQuery))
	h.click(`.ai-thread:not(.pr-level) .finding button[data-act="save"]`)
	h.waitJS("accepted", `document.querySelector('.ai-thread:not(.pr-level) .finding.st-accepted')`)
	h.eval(`document.querySelector('.ai-thread:not(.pr-level)').scrollIntoView({block: "start"}), ""`, new(string))
	h.shot("light-thread")
	h.key("?")
	h.waitJS("help", `document.querySelector('.kbd-grid')`)
	h.shot("help")
	h.key(kb.Escape)

	// Reconnect: when the stream drops, the UI reconnects, re-fetches the PR
	// and keeps applying events.
	before := h.srv.Views()
	h.srv.DropStreams()
	deadline := time.Now().Add(10 * time.Second)
	for h.srv.Views() == before {
		if time.Now().After(deadline) {
			t.Fatal("the UI did not reconnect")
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.waitJS("live again", `!document.querySelector('.pill.warn')`)
	h.srv.SetWorkspace("error", "git fetch failed")
	h.srv.SetAgentError("The agent CLI is not logged in. Run `claude` once to log in.")
	// The banners arrive with the events: wait for them (?.), don't read a missing one.
	h.waitJS("errors shown", `document.querySelector('[data-banner="workspace"]')?.textContent.includes('git fetch failed') && document.querySelector('[data-banner="agent"]')`)
	h.shot("errors")

	h.noConsoleErrors()
}
