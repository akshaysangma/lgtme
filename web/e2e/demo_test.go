//go:build e2e && demo

// Demo recordings: drives a real `lgtme serve` (real agent, real GitHub) at a
// human pace and records Chrome's screencast frames with their timestamps.
// It posts a review, so point it at a sandbox PR you own:
//
//	LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#1) \
//	LGTME_DEMO_OUT=/tmp/demo go test -tags e2e,demo -run TestDemoReview -timeout 20m ./web/e2e/
//
// TestDemoSplit and TestDemoRendered only ask (nothing is posted); they expect
// a PR that modifies internal/fetch/fetch.go and docs/FETCH.md (see
// docs/demo/README.md). So do TestDemoHome, TestDemoConcurrent, TestDemoTerminal,
// TestDemoDesign and TestDemoModel, which expect the sandbox PRs named there.
// TestDemoHidden needs no LGTMe: it records against the fake API.
//
// Then encode the frames with scripts/demo-encode.sh.
package e2e

import (
	"encoding/base64"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/akshaysangma/lgtme/web/devserver"
)

const demoW, demoH = 1440, 900

// recorder saves screencast frames as JPEGs plus a concat list with each
// frame's real duration.
type recorder struct {
	h      *harness
	dir    string
	mu     sync.Mutex
	frames []frame
	x, y   float64 // pointer position
}

type frame struct {
	file string
	at   time.Time
}

func newRecorder(t *testing.T, h *harness, name string) *recorder {
	out := envOr("LGTME_DEMO_OUT", t.TempDir())
	dir := filepath.Join(out, name)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &recorder{h: h, dir: dir, x: demoW / 2, y: demoH / 2}
	chromedp.ListenTarget(h.ctx, func(ev any) {
		e, ok := ev.(*page.EventScreencastFrame)
		if !ok {
			return
		}
		go func() { _ = chromedp.Run(h.ctx, page.ScreencastFrameAck(e.SessionID)) }()
		b, err := base64.StdEncoding.DecodeString(e.Data)
		if err != nil {
			return
		}
		at := time.Now()
		if e.Metadata != nil && e.Metadata.Timestamp != nil {
			at = e.Metadata.Timestamp.Time()
		}
		r.mu.Lock()
		f := filepath.Join(dir, fmt.Sprintf("f%06d.jpg", len(r.frames)))
		r.frames = append(r.frames, frame{file: f, at: at})
		r.mu.Unlock()
		_ = os.WriteFile(f, b, 0o644)
	})
	return r
}

func (r *recorder) start() {
	r.h.run(page.StartScreencast().WithFormat(page.ScreencastFormatJpeg).WithQuality(90).
		WithMaxWidth(demoW).WithMaxHeight(demoH).WithEveryNthFrame(1))
}

// stop ends the recording and writes frames.txt (ffmpeg concat format).
func (r *recorder) stop(t *testing.T) {
	r.h.run(chromedp.Sleep(500 * time.Millisecond))
	// Chrome sends frames only when the page changes, so the last one lasts
	// until now (a still ending would otherwise last 0.1 s).
	end := time.Now()
	r.h.run(page.StopScreencast())
	time.Sleep(300 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	f, err := os.Create(filepath.Join(r.dir, "frames.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i, fr := range r.frames {
		d := math.Min(math.Max(end.Sub(fr.at).Seconds(), 0.1), 10)
		if i+1 < len(r.frames) {
			d = r.frames[i+1].at.Sub(fr.at).Seconds()
		}
		fmt.Fprintf(f, "file '%s'\nduration %.3f\n", filepath.Base(fr.file), math.Max(d, 0.001))
	}
	if n := len(r.frames); n > 0 {
		fmt.Fprintf(f, "file '%s'\n", filepath.Base(r.frames[n-1].file))
	}
	t.Logf("%d frames in %s", len(r.frames), r.dir)
}

// cursorJS draws a visible pointer that follows real mouse events (headless
// Chrome draws none). It only sets element styles, which the page's CSP allows.
const cursorJS = `(() => {
  if (window.__cur) return "";
  const svg = encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><path d="M3 2l7.5 19 2.6-7.4L20.5 11z" fill="white" stroke="#111" stroke-width="1.6" stroke-linejoin="round"/></svg>');
  const c = document.createElement("div");
  Object.assign(c.style, {position: "fixed", left: "720px", top: "450px", width: "24px", height: "24px",
    backgroundImage: 'url("data:image/svg+xml,' + svg + '")', zIndex: "2147483647", pointerEvents: "none",
    transformOrigin: "3px 2px", transition: "transform .12s", filter: "drop-shadow(0 1px 2px rgba(0,0,0,.5))"});
  document.documentElement.appendChild(c);
  window.__cur = c;
  addEventListener("mousemove", e => { c.style.left = e.clientX - 3 + "px"; c.style.top = e.clientY - 2 + "px"; }, true);
  addEventListener("mousedown", () => { c.style.transform = "scale(.8)"; }, true);
  addEventListener("mouseup", () => { c.style.transform = ""; }, true);
  return "";
})()`

func (r *recorder) pause(d time.Duration) { r.h.run(chromedp.Sleep(d)) }

// moveTo glides the pointer to (x, y), with the left button held if drag.
func (r *recorder) moveTo(x, y float64, drag bool) {
	steps := int(math.Max(8, math.Hypot(x-r.x, y-r.y)/18))
	for i := 1; i <= steps; i++ {
		p := float64(i) / float64(steps)
		p = p * p * (3 - 2*p) // ease in-out
		ev := input.DispatchMouseEvent(input.MouseMoved, r.x+(x-r.x)*p, r.y+(y-r.y)*p)
		if drag {
			ev = ev.WithButton(input.Left).WithButtons(1)
		}
		r.h.run(ev, chromedp.Sleep(12*time.Millisecond))
	}
	r.x, r.y = x, y
}

func (r *recorder) press() {
	r.h.run(input.DispatchMouseEvent(input.MousePressed, r.x, r.y).WithButton(input.Left).WithButtons(1).WithClickCount(1))
}
func (r *recorder) release() {
	r.h.run(input.DispatchMouseEvent(input.MouseReleased, r.x, r.y).WithButton(input.Left).WithClickCount(1))
}

// center scrolls sel into view (block: where) and returns its centre.
func (r *recorder) center(sel, where string) (float64, float64) {
	var p []float64
	r.h.eval(fmt.Sprintf(`(() => { const el = document.querySelector(%q); if (!el) return [-1, -1];
		el.scrollIntoView({block: %q}); const b = el.getBoundingClientRect(); return [b.left + b.width / 2, b.top + b.height / 2]; })()`, sel, where), &p)
	if len(p) != 2 || p[0] < 0 {
		r.h.shot("missing")
		r.h.t.Fatalf("no element %s", sel)
	}
	return p[0], p[1]
}

func (r *recorder) click(sel string) {
	r.h.run(chromedp.WaitVisible(sel, chromedp.ByQuery))
	x, y := r.center(sel, "nearest")
	r.pause(250 * time.Millisecond)
	r.moveTo(x, y, false)
	r.pause(150 * time.Millisecond)
	r.press()
	r.pause(80 * time.Millisecond)
	r.release()
}

// typeText types like a person: one character at a time.
func (r *recorder) typeText(s string) {
	for _, ch := range s {
		r.h.run(input.InsertText(string(ch)), chromedp.Sleep(time.Duration(28+len(string(ch))*6)*time.Millisecond))
	}
}

// rowCenter returns the centre of the new-line-number cell of `line` in `path`.
func (r *recorder) rowCell(path string, line int) (float64, float64) {
	var p []float64
	r.h.eval(fmt.Sprintf(`(() => {
		const card = [...document.querySelectorAll('.file-card')].find(c => c.dataset.path === %q);
		const tr = card && [...card.querySelectorAll('tr[data-i]')].find(tr => [...tr.querySelectorAll('td.ln')].pop()?.textContent === %q);
		if (!tr) return [-1, -1];
		const pane = document.getElementById('diff').getBoundingClientRect(), r = tr.getBoundingClientRect();
		if (r.top < pane.top + 60 || r.bottom > pane.bottom - 20) tr.scrollIntoView({block: "center", behavior: "instant"});
		const td = [...tr.querySelectorAll('td.ln')].pop(); const b = td.getBoundingClientRect();
		return [b.left + b.width / 2, b.top + b.height / 2]; })()`, path, fmt.Sprint(line)), &p)
	if len(p) != 2 || p[0] < 0 {
		r.h.t.Fatalf("line %d of %s not visible", line, path)
	}
	return p[0], p[1]
}

// waitAnswer waits for the latest answer in the line thread to finish,
// allowing permission prompts with allowOnce.
func (r *recorder) waitAnswer(t *testing.T, onPerm func()) {
	r.waitAnswerIn(t, ".ai-thread:not(.pr-level)", onPerm)
}

// waitAnswerIn waits for the latest answer in the threads matching sel.
func (r *recorder) waitAnswerIn(t *testing.T, sel string, onPerm func()) {
	deadline := time.Now().Add(8 * time.Minute)
	for time.Now().Before(deadline) {
		var state string
		r.h.eval(fmt.Sprintf(`(() => {
			if (document.querySelector('.perm button[data-act="allow"]')) return "perm";
			const a = [...document.querySelectorAll('%s .msg-a')].pop();
			return a ? ([...a.classList].find(c => c.startsWith('st-')) || "") : "";
		})()`, sel), &state)
		switch state {
		case "st-done":
			return
		case "st-error", "st-stopped":
			r.h.shot("failed")
			t.Fatalf("answer ended as %s", state)
		case "perm":
			onPerm()
		}
		// Keep the newest text in view while it streams.
		r.h.eval(fmt.Sprintf(`(() => { const a = [...document.querySelectorAll('%s .msg-a')].pop();
			if (a) { const p = document.getElementById('diff'), b = a.getBoundingClientRect(), pb = p.getBoundingClientRect();
			if (b.bottom > pb.bottom - 40) p.scrollBy({top: Math.min(b.bottom - pb.bottom + 80, 60), behavior: "smooth"}); } return ""; })()`, sel), new(string))
		r.pause(400 * time.Millisecond)
	}
	t.Fatal("no answer in time")
}

func demoHarness(t *testing.T, name string) (*harness, *recorder) {
	h, r := demoBrowser(t, name, os.Getenv("LGTME_LIVE_URL"))
	waitPR(h)
	h.eval(cursorJS, new(string))
	return h, r
}

// demoBrowser opens url (a one-time link from `lgtme open --no-browser`) in a
// demo-sized Chrome with a recorder attached.
func demoBrowser(t *testing.T, name, url string) (*harness, *recorder) {
	if url == "" {
		t.Skip("set LGTME_LIVE_URL (from `lgtme open --no-browser`)")
	}
	h, r := demoChrome(t, name)
	h.run(chromedp.Navigate(url))
	return h, r
}

// demoChrome starts a demo-sized Chrome with a recorder attached.
func demoChrome(t *testing.T, name string) (*harness, *recorder) {
	h := newBrowser(t, name, 20*time.Minute)
	h.run(emulation.SetDeviceMetricsOverride(demoW, demoH, 1, false),
		emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: envOr("LGTME_DEMO_THEME", "dark")}}))
	return h, newRecorder(t, h, name)
}

// waitPR waits for a PR page: the diff and its worktree.
func waitPR(h *harness) {
	h.waitJSFor("the diff", `document.querySelectorAll('.file-card').length > 0`, time.Minute)
	h.waitJSFor("worktree ready", `!document.getElementById('workspace-pill')`, 3*time.Minute)
}

// TestDemoReview records the core loop: select lines, ask, read the answer,
// accept the finding, submit the review.
func TestDemoReview(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "review"))
	file := envOr("LGTME_LIVE_FILE", "internal/fetch/retry.go")
	question := envOr("LGTME_LIVE_QUESTION", "Is this abstraction pulling its weight, or is it complexity we'll have to maintain for nothing?")
	var from, to int
	if _, err := fmt.Sscanf(envOr("LGTME_LIVE_LINES", "14-23"), "%d-%d", &from, &to); err != nil {
		t.Fatalf("LGTME_LIVE_LINES: %v", err)
	}
	r.start()
	r.pause(1800 * time.Millisecond)

	// Open the file from the tree, then select the lines in the gutter.
	r.click(fmt.Sprintf(`.tree-file[title=%q]`, file))
	r.pause(900 * time.Millisecond)
	h.eval(fmt.Sprintf(`(() => { const card = [...document.querySelectorAll('.file-card')].find(c => c.dataset.path === %q);
		const tr = [...card.querySelectorAll('tr[data-i]')].find(tr => [...tr.querySelectorAll('td.ln')].pop()?.textContent === %q);
		tr.scrollIntoView({block: "start"}); return ""; })()`, file, fmt.Sprint(max(from-2, 1))), new(string))
	r.pause(700 * time.Millisecond)
	x, y := r.rowCell(file, from)
	r.moveTo(x, y, false)
	r.pause(300 * time.Millisecond)
	r.press()
	_, y2 := r.rowCell(file, to)
	r.moveTo(x, y2, true)
	r.release()
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	r.pause(1200 * time.Millisecond)

	// Ask.
	r.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	r.pause(400 * time.Millisecond)
	r.typeText(question)
	r.pause(700 * time.Millisecond)
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread", `document.querySelector('.ai-thread:not(.pr-level) .msg-q')`)
	r.waitAnswer(t, func() { r.click(`.perm button[data-act="allow"]`) })
	r.pause(1200 * time.Millisecond)

	// Read the finding, then add it to the drafts.
	if h.count(".ai-thread:not(.pr-level) .finding.st-proposed") == 0 {
		t.Fatal("the agent proposed no comment")
	}
	fx, fy := r.center(`.ai-thread:not(.pr-level) .finding.st-proposed`, "center")
	r.moveTo(fx, fy, false)
	r.pause(2500 * time.Millisecond)
	// A suggested change, if the agent made one: point at it for a moment.
	if h.count(`.ai-thread:not(.pr-level) .finding.st-proposed [data-suggestion]`) > 0 {
		sx, sy := r.center(`.ai-thread:not(.pr-level) .finding.st-proposed [data-suggestion]`, "center")
		r.moveTo(sx, sy, false)
		r.pause(2500 * time.Millisecond)
	} else {
		t.Log("the finding has no suggested change")
	}
	r.click(`.ai-thread:not(.pr-level) .finding.st-proposed button[data-act="accept"]`)
	h.waitJS("accepted", `document.querySelector('.ai-thread:not(.pr-level) .finding.st-accepted')`)
	r.pause(1500 * time.Millisecond)

	// Submit as a Comment review.
	r.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	r.pause(1200 * time.Millisecond)
	r.click(`input[name="verdict"][value="COMMENT"]`)
	r.pause(300 * time.Millisecond)
	r.click(`#summary`)
	r.typeText(envOr("LGTME_DEMO_SUMMARY", "Thanks! One design note inline."))
	r.pause(900 * time.Millisecond)
	r.click(`#submit-dialog button[data-act="submit"]`)
	h.waitJSFor("submitted", `document.getElementById('review-url')`, 2*time.Minute)
	var href string
	h.eval(`document.getElementById('review-url').href`, &href)
	t.Logf("review: %s", href)
	r.pause(2200 * time.Millisecond)
	r.click(`#submit-dialog .btn.primary`)
	h.waitJS("posted", `document.querySelector('.finding.st-posted')`)
	fx, fy = r.center(`.finding.st-posted`, "center")
	r.moveTo(fx+120, fy+60, false)
	r.pause(2500 * time.Millisecond)
	r.stop(t)
	h.noConsoleErrors()
}

// TestDemoPermission records a permission prompt: the agent wants to run the
// PR's tests; the card shows the full command and "Runs code from this PR".
func TestDemoPermission(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "permission"))
	file := envOr("LGTME_LIVE_FILE", "internal/fetch/retry_test.go")
	line := 20
	r.start()
	r.pause(1200 * time.Millisecond)
	r.click(fmt.Sprintf(`.tree-file[title=%q]`, file))
	r.pause(1500 * time.Millisecond)
	x, y := r.rowCell(file, line)
	r.moveTo(x, y, false)
	r.pause(300 * time.Millisecond)
	r.press()
	r.release()
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	r.pause(600 * time.Millisecond)
	r.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	r.typeText(envOr("LGTME_LIVE_QUESTION", "Run this package's tests and tell me whether they cover the retry path."))
	r.pause(600 * time.Millisecond)
	h.key(kb.Enter, input.ModifierCtrl)
	asked := false
	r.waitAnswer(t, func() {
		if asked {
			r.click(`.perm button[data-act="allow"]`)
			return
		}
		asked = true
		r.center(`.perm`, "center")
		r.pause(800 * time.Millisecond)
		if h.count(`.perm details summary, .perm [data-act="detail"]`) > 0 {
			r.click(`.perm details summary, .perm [data-act="detail"]`)
			r.pause(1800 * time.Millisecond)
		}
		r.pause(1500 * time.Millisecond)
		r.click(`.perm button[data-act="allow"]`)
	})
	r.pause(2500 * time.Millisecond)
	r.stop(t)
	h.noConsoleErrors()
}

// TestDemoScreens takes PNG screenshots of the main screens, in dark and
// light, from the state the recordings left (threads, findings, a posted
// review). It adds one draft and opens the submit dialog without submitting.
func TestDemoScreens(t *testing.T) {
	h, _ := demoHarness(t, "screens")
	h.eval(`window.__cur && window.__cur.remove(), window.__cur = null, ""`, new(string))
	h.shots = filepath.Join(envOr("LGTME_DEMO_OUT", t.TempDir()), "screens")
	theme := func(v string) {
		h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: v}}), chromedp.Sleep(400*time.Millisecond))
	}
	top := func() {
		h.eval(`document.getElementById('diff').scrollTo({top: 0, behavior: "instant"}), ""`, new(string))
	}
	at := func(js string) { h.eval(js, new(string)); h.run(chromedp.Sleep(500 * time.Millisecond)) }
	// threadOn expands the thread anchored at label (finished threads start
	// collapsed) and scrolls it into view with the code above it.
	threadOn := func(label string) string {
		return fmt.Sprintf(`(() => {
			const mini = [...document.querySelectorAll('.mini.ai')].find(t => (t.textContent || '').includes(%[1]q));
			if (mini) mini.querySelector('.mini-open').click();
			return "";
		})()`, label)
	}
	scrollTo := func(label string) string {
		return fmt.Sprintf(`(() => { const t = [...document.querySelectorAll('.ai-thread:not(.pr-level)')].find(t => (t.textContent || '').includes(%q));
			if (t) t.scrollIntoView({block: "start", behavior: "instant"}); document.getElementById('diff').scrollBy(0, -170); return ""; })()`, label)
	}
	at(threadOn("retry.go L14"))
	at(threadOn("retry_test.go L20"))
	for _, th := range []string{"dark", "light"} {
		theme(th)
		top()
		h.run(chromedp.Sleep(400 * time.Millisecond))
		h.shot(th + "-overview")
		at(scrollTo("retry.go L14"))
		h.shot(th + "-answer")
		at(scrollTo("retry_test.go L20"))
		h.shot(th + "-permission")
	}
	theme("dark")
	// Selection and the Ask box (not sent).
	r := &recorder{h: h}
	file := "internal/fetch/backoff.go"
	h.click(fmt.Sprintf(`.tree-file[title=%q]`, file))
	h.run(chromedp.Sleep(1200 * time.Millisecond))
	x, y := r.rowCell(file, 12)
	r.x, r.y = x, y
	r.press()
	r.release()
	_, y2 := r.rowCell(file, 18)
	h.run(input.DispatchMouseEvent(input.MousePressed, x, y2).WithButton(input.Left).WithButtons(1).WithModifiers(input.ModifierShift).WithClickCount(1),
		input.DispatchMouseEvent(input.MouseReleased, x, y2).WithButton(input.Left).WithModifiers(input.ModifierShift).WithClickCount(1))
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	h.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	h.run(input.InsertText("What happens here when MaxDelay is 0?"), chromedp.Sleep(300*time.Millisecond))
	h.shot("dark-ask")
	h.key(kb.Escape)
	// One more finding into the drafts, then the drawer and the submit dialog.
	if h.count(`.finding.st-proposed button[data-act="accept"]`) > 0 {
		h.click(`.finding.st-proposed button[data-act="accept"]`)
		h.waitJS("accepted", `document.querySelector('.finding.st-accepted')`)
	}
	h.blur()
	h.key("d")
	h.waitJS("drawer", `document.querySelector('.drawer.open')`)
	h.run(chromedp.Sleep(500 * time.Millisecond))
	h.shot("dark-drafts")
	h.key(kb.Escape)
	h.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	h.click(`input[name="verdict"][value="COMMENT"]`)
	h.run(chromedp.Sleep(400 * time.Millisecond))
	h.shot("dark-submit")
	h.key(kb.Escape)
	h.noConsoleErrors()
}

// oldCell returns the centre of the old-line-number cell of `line` in the
// split view of path, scrolling it into view if needed.
func (r *recorder) oldCell(path string, line int) (float64, float64) {
	var p []float64
	r.h.eval(fmt.Sprintf(`(() => {
		const card = [...document.querySelectorAll('.file-card')].find(c => c.dataset.path === %q);
		const td = card && [...card.querySelectorAll('table.diff.split td.ln.l[data-i]')].find(td => td.textContent === %q);
		if (!td) return [-1, -1];
		const pane = document.getElementById('diff').getBoundingClientRect(), b0 = td.getBoundingClientRect();
		if (b0.top < pane.top + 60 || b0.bottom > pane.bottom - 20) td.scrollIntoView({block: "center", behavior: "instant"});
		const b = td.getBoundingClientRect(); return [b.left + b.width / 2, b.top + b.height / 2]; })()`, path, fmt.Sprint(line)), &p)
	if len(p) != 2 || p[0] < 0 {
		r.h.t.Fatalf("old line %d of %s not in the split view", line, path)
	}
	return p[0], p[1]
}

// wheel scrolls the diff with the mouse wheel, like a person reading.
func (r *recorder) wheel(dy float64, steps int) {
	for i := 0; i < steps; i++ {
		r.h.run(input.DispatchMouseEvent(input.MouseWheel, r.x, r.y).WithDeltaX(0).WithDeltaY(dy/float64(steps)), chromedp.Sleep(45*time.Millisecond))
	}
}

// wheelTo scrolls with the wheel until sel's top is about y pixels down the view.
func (r *recorder) wheelTo(sel string, y float64) {
	var top float64
	r.h.eval(fmt.Sprintf(`document.querySelector(%q).getBoundingClientRect().top`, sel), &top)
	r.wheel(top-y, 12)
}

// demoShot saves a PNG of the current state (without the drawn pointer) into
// LGTME_DEMO_OUT/screens.
func demoShot(t *testing.T, h *harness, name string) {
	h.eval(`window.__cur && (window.__cur.style.display = "none"), ""`, new(string))
	h.shots = filepath.Join(envOr("LGTME_DEMO_OUT", t.TempDir()), "screens")
	h.shot(name)
	h.eval(`window.__cur && (window.__cur.style.display = ""), ""`, new(string))
}

// TestDemoSplit records the split view: turn it on, select removed lines on
// the old side, ask about them.
func TestDemoSplit(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "split"))
	file := envOr("LGTME_LIVE_FILE", "internal/fetch/fetch.go")
	var from, to int
	if _, err := fmt.Sscanf(envOr("LGTME_LIVE_OLD_LINES", "38-40"), "%d-%d", &from, &to); err != nil {
		t.Fatal(err)
	}
	question := envOr("LGTME_LIVE_QUESTION", "The old code only accepted 200 OK. What changes for callers now? Three short bullets.")
	h.run(chromedp.Evaluate(`localStorage.setItem("lgtme.diffView", "unified"), ""`, new(string)))
	r.start()
	r.pause(1500 * time.Millisecond)

	// Open the file, then switch to the split view.
	r.click(fmt.Sprintf(`.tree-file[title=%q]`, file))
	r.pause(1200 * time.Millisecond)
	r.click(`[data-act="split"]`)
	h.waitJS("split view", `document.querySelector('table.diff.split')`)
	r.pause(1500 * time.Millisecond)

	// Drag over the removed lines on the old (left) side.
	x, y := r.oldCell(file, from)
	r.pause(600 * time.Millisecond)
	r.moveTo(x, y, false)
	r.pause(400 * time.Millisecond)
	r.press()
	_, y2 := r.oldCell(file, to)
	r.moveTo(x, y2, true)
	r.release()
	h.waitJS("selection bar", `document.querySelector('.sel-bar')`)
	r.pause(1500 * time.Millisecond)

	r.click(`.sel-bar button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	r.pause(400 * time.Millisecond)
	r.typeText(question)
	r.pause(700 * time.Millisecond)
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread", `document.querySelector('table.diff.split tr.thread-row .ai-thread .msg-q')`)
	r.waitAnswer(t, func() { r.click(`.perm button[data-act="allow"]`) })
	r.pause(3000 * time.Millisecond)
	r.stop(t)

	h.eval(`(() => { const t = [...document.querySelectorAll('table.diff.split .ai-thread')].pop();
		t.scrollIntoView({block: "start", behavior: "instant"}); document.getElementById('diff').scrollBy(0, -200); return ""; })()`, new(string))
	h.run(chromedp.Sleep(500 * time.Millisecond))
	demoShot(t, h, "dark-split")
	h.noConsoleErrors()
}

// TestDemoRendered records the rendered Markdown view: turn it on, read the
// document (image, removed text, table, checklist), ask about a changed block.
func TestDemoRendered(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "rendered"))
	doc := envOr("LGTME_LIVE_DOC", "docs/FETCH.md")
	block := envOr("LGTME_LIVE_BLOCK", "Any status outside 2xx")
	question := envOr("LGTME_LIVE_QUESTION", "Is this paragraph still true for a 204 No Content response? Answer briefly.")
	card := fmt.Sprintf(`.file-card[data-path=%q]`, doc)
	r.start()
	r.pause(1500 * time.Millisecond)

	r.click(fmt.Sprintf(`.tree-file[title=%q]`, doc))
	r.pause(1500 * time.Millisecond)
	r.click(card + ` button[data-act="rendered"]`)
	h.waitJSFor("rendered document", `(document.querySelector('`+card+` img.doc-img') || {}).complete`, 30*time.Second)
	r.pause(1800 * time.Millisecond)

	// Read down the document with the wheel; open one removed-text marker.
	r.moveTo(demoW*0.55, demoH*0.6, false)
	r.wheel(420, 14)
	r.pause(1200 * time.Millisecond)
	h.eval(`(() => { const m = [...document.querySelectorAll('`+card+` .doc-removed')].find(m => /2 lines/.test(m.textContent)); m.dataset.demo = "removed"; return ""; })()`, new(string))
	r.click(card + ` .doc-removed[data-demo="removed"] summary`)
	r.pause(2000 * time.Millisecond)
	r.wheel(380, 14)
	r.pause(1800 * time.Millisecond)

	// Select the changed paragraph and ask about it.
	h.eval(fmt.Sprintf(`(() => { const b = [...document.querySelectorAll('%s .doc-block')].find(b => b.textContent.includes(%q)); b.dataset.demo = "target"; return ""; })()`, card, block), new(string))
	r.wheelTo(card+` .doc-block[data-demo="target"]`, 260)
	r.pause(1000 * time.Millisecond)
	r.click(card + ` .doc-block[data-demo="target"] .doc-bar`)
	h.waitJS("block actions", `document.querySelector('`+card+` .doc-actions button[data-act="ask"]')`)
	r.pause(1200 * time.Millisecond)
	r.click(card + ` .doc-actions button[data-act="ask"]`)
	h.waitJS("ask box", `document.activeElement && document.activeElement.closest('.line-composer.ask')`)
	r.pause(400 * time.Millisecond)
	r.typeText(question)
	r.pause(700 * time.Millisecond)
	h.key(kb.Enter, input.ModifierCtrl)
	h.waitJS("the thread", `document.querySelector('`+card+` .doc .ai-thread .msg-q')`)
	r.waitAnswer(t, func() { r.click(`.perm button[data-act="allow"]`) })
	r.pause(3000 * time.Millisecond)
	r.stop(t)

	h.eval(`(() => { document.querySelector('`+card+` .doc').scrollIntoView({block: "start", behavior: "instant"}); document.getElementById('diff').scrollBy(0, -50); return ""; })()`, new(string))
	h.run(chromedp.Sleep(500 * time.Millisecond))
	demoShot(t, h, "dark-rendered")
	h.noConsoleErrors()
}

// prKey turns owner/repo#N into the home rows' data-pr (owner/repo/N).
func prKey(ref string) string {
	return strings.ToLower(strings.Replace(ref, "#", "/", 1))
}

// askPR asks a PR-level question, or follows up in the PR's conversation, and
// sends it. It doesn't wait for the answer.
func (r *recorder) askPR(q string) {
	r.expandPR()
	box := "#pr-ask"
	if r.h.count(".ai-thread.pr-level textarea") > 0 {
		r.h.eval(`(() => { const ta = [...document.querySelectorAll('.ai-thread.pr-level textarea')].pop(); ta.dataset.demo = "reply"; return ""; })()`, new(string))
		box = `textarea[data-demo="reply"]`
	}
	r.click(box)
	r.h.waitJS("ask box", `document.activeElement && document.activeElement.tagName === 'TEXTAREA'`)
	r.pause(300 * time.Millisecond)
	r.typeText(q)
	r.pause(600 * time.Millisecond)
	r.h.key(kb.Enter, input.ModifierCtrl)
	r.h.eval(`(() => { const ta = document.querySelector('[data-demo="reply"]'); if (ta) delete ta.dataset.demo; return ""; })()`, new(string))
}

// expandPR opens the PR's conversation if it shows collapsed (finished
// threads start that way).
func (r *recorder) expandPR() {
	if r.h.count(".pr-conv .mini-open") > 0 {
		r.click(".pr-conv .mini-open")
		r.h.waitJS("the conversation", `!document.querySelector('.pr-conv .mini-open')`)
		r.pause(800 * time.Millisecond)
	}
}

// allowOnce is the permission handler of the recordings: allow, once.
func (r *recorder) allowOnce() { r.click(`.perm button[data-act="allow"]`) }

// goHome clicks the logo and waits for the home page.
func (r *recorder) goHome() {
	r.click(`.topbar a.home-link`)
	r.h.waitJSFor("the home page", `document.getElementById('paste') && document.getElementById('home-updated')`, time.Minute)
}

// pastePR presses / on the home page, types ref and opens it.
func (r *recorder) pastePR(ref string) {
	r.h.blur()
	r.pause(500 * time.Millisecond)
	r.h.key("/")
	r.h.waitJS("paste box", `document.activeElement && document.activeElement.id === 'paste'`)
	// The key that focused the box can land in it too.
	if r.h.str(`document.getElementById('paste').value`) != "" {
		r.h.eval(`document.getElementById('paste').select(), ""`, new(string))
		r.h.key(kb.Backspace)
	}
	r.pause(500 * time.Millisecond)
	r.typeText(ref)
	r.pause(700 * time.Millisecond)
	r.h.key(kb.Enter)
	waitPR(r.h)
}

// TestDemoHome records the home page (`lgtme open` with no PR): the lists,
// then / and a pasted PR, opened. Nothing is asked or posted.
func TestDemoHome(t *testing.T) {
	h, r := demoBrowser(t, envOr("LGTME_DEMO_NAME", "home"), os.Getenv("LGTME_LIVE_URL"))
	ref := envOr("LGTME_LIVE_PR", "akshaysangma/lgtme-sandbox#3")
	h.waitJSFor("the home page", `document.getElementById('paste') && document.getElementById('home-updated')`, time.Minute)
	h.eval(cursorJS, new(string))
	r.start()
	r.pause(1800 * time.Millisecond)

	// Read down the lists, pointing at a few rows.
	rows := h.count(".hrow")
	for i := 0; i < rows && i < 4; i++ {
		h.eval(fmt.Sprintf(`(() => { document.querySelectorAll('.hrow').forEach(a => delete a.dataset.demo); document.querySelectorAll('.hrow')[%d].dataset.demo = "row"; return ""; })()`, i), new(string))
		x, y := r.center(`.hrow[data-demo="row"] .hrow-title`, "nearest")
		r.moveTo(x, y, false)
		r.pause(700 * time.Millisecond)
	}
	r.pause(600 * time.Millisecond)

	// / then owner/repo#N, Enter: the PR opens.
	r.moveTo(demoW*0.7, demoH*0.25, false)
	r.pastePR(ref)
	r.pause(2500 * time.Millisecond)
	r.moveTo(demoW*0.5, demoH*0.45, false)
	r.pause(1500 * time.Millisecond)

	// The logo leads back home, where the PR is now first in "Recent".
	r.goHome()
	h.waitJS("the PR first in recent", fmt.Sprintf(`document.querySelector('#recent .hrow')?.dataset.pr === %q`, prKey(ref)))
	x, y := r.center(`#recent .hrow .hrow-title`, "nearest")
	r.moveTo(x, y, false)
	r.pause(2500 * time.Millisecond)
	r.stop(t)
	h.noConsoleErrors()
}

// TestDemoConcurrent records several reviews at once, one conversation per
// PR: ask on one PR, open another from the home page and ask there while the
// first answer is still coming, go back to the first (its answer is there)
// and follow up on it. It only asks; nothing is posted.
func TestDemoConcurrent(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "concurrent"))
	other := envOr("LGTME_LIVE_PR", "akshaysangma/lgtme-sandbox#1")
	first := h.str(`location.hash.replace(/^#\/pr\//, '')`)
	q1 := envOr("LGTME_LIVE_QUESTION", "What could go wrong with how this parses the environment? Two short bullets.")
	q2 := envOr("LGTME_LIVE_QUESTION2", "In two sentences: what does this PR add, and is it worth it?")
	q3 := envOr("LGTME_LIVE_FOLLOWUP", "Which of those two would you fix first? One sentence.")
	pr := ".ai-thread.pr-level"
	r.start()
	r.pause(1500 * time.Millisecond)

	// Ask on the first PR, and leave while the agent works.
	r.askPR(q1)
	h.waitJSFor("the answer starting", `document.querySelector('.ai-thread.pr-level .msg-a')`, time.Minute)
	r.pause(2500 * time.Millisecond)
	r.goHome()
	r.pause(1200 * time.Millisecond)

	// Open another PR and ask there too.
	r.pastePR(other)
	r.pause(1200 * time.Millisecond)
	r.askPR(q2)
	h.waitJSFor("the second answer starting", `document.querySelector('.ai-thread.pr-level .msg-a')`, time.Minute)
	r.pause(2500 * time.Millisecond)

	// Back to the first PR: its conversation is there, answered or still coming.
	r.goHome()
	r.pause(1000 * time.Millisecond)
	r.click(fmt.Sprintf(`#recent .hrow[data-pr=%q]`, first))
	waitPR(h)
	r.pause(800 * time.Millisecond)
	r.expandPR()
	h.waitJS("the first conversation", `document.querySelector('.ai-thread.pr-level .msg-q')`)
	r.waitAnswerIn(t, pr, r.allowOnce)
	r.pause(2500 * time.Millisecond)

	// A follow-up builds on that answer, in the same conversation.
	r.askPR(q3)
	h.waitJS("the follow-up", `document.querySelectorAll('.ai-thread.pr-level .msg-q').length >= 2`)
	r.waitAnswerIn(t, pr, r.allowOnce)
	r.pause(2500 * time.Millisecond)

	// And the other PR's answer waited for us there.
	r.goHome()
	r.click(fmt.Sprintf(`#recent .hrow[data-pr=%q]`, prKey(other)))
	waitPR(h)
	r.pause(800 * time.Millisecond)
	r.expandPR()
	r.waitAnswerIn(t, pr, r.allowOnce)
	r.pause(3000 * time.Millisecond)
	r.stop(t)
	h.noConsoleErrors()
}

// TestDemoDesign records "Explain the design": the overview of types,
// signatures and the call flow, each linked to its lines; jump to one.
func TestDemoDesign(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "design"))
	r.start()
	r.pause(1500 * time.Millisecond)
	r.click(`.pr-intro button[data-act="design"]`)
	h.waitJSFor("the design panel", `document.querySelector('.design-panel')`, 30*time.Second)
	deadline := time.Now().Add(10 * time.Minute)
	for h.count(`.design-panel .di`) == 0 || h.count(`.design-panel [data-flag="design-running"]`) > 0 {
		if h.count(`.perm button[data-act="allow"]`) > 0 {
			r.allowOnce()
		}
		if h.count(`.design-panel [data-flag="design-missing"]`) > 0 {
			h.shot("missing")
			t.Fatalf("no overview: %s", h.text(".design-panel"))
		}
		if time.Now().After(deadline) {
			t.Fatal("no design overview in time")
		}
		r.pause(500 * time.Millisecond)
	}
	h.eval(`document.getElementById('diff').scrollTo({top: 0, behavior: "smooth"}), ""`, new(string))
	r.pause(2500 * time.Millisecond)

	// Read down the overview.
	r.moveTo(demoW*0.6, demoH*0.55, false)
	r.wheelTo(".design-panel .dg", 120)
	r.pause(2500 * time.Millisecond)
	if h.count(".design-panel .dflow li button") > 0 {
		r.wheelTo(".design-panel .dflow", 160)
		r.pause(2500 * time.Millisecond)
	}

	// Jump from an item to its lines.
	h.eval(`(() => { const b = [...document.querySelectorAll('.design-panel .di button[data-act="design-item"]')].find(b => b.getBoundingClientRect().top > 80) || document.querySelector('.design-panel .di button[data-act="design-item"]'); b.dataset.demo = "jump"; return ""; })()`, new(string))
	r.click(`button[data-demo="jump"]`)
	h.waitJS("jumped", `document.querySelector('#diff tr.flash, #diff td.flash')`)
	r.pause(3000 * time.Millisecond)
	r.stop(t)
	h.eval(`document.getElementById('diff').scrollTo({top: 0, behavior: "instant"}), ""`, new(string))
	h.run(chromedp.Sleep(500 * time.Millisecond))
	demoShot(t, h, "dark-design")
	h.noConsoleErrors()
}

// TestDemoTerminal records Continue in terminal: the agent panel (agent,
// folder, model, session), copy the command that resumes the conversation,
// and the thread notes it. Use a PR with a finished PR-level conversation
// (e.g. after TestDemoConcurrent). Nothing is asked or posted.
func TestDemoTerminal(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "terminal"))
	h.eval(stubClipboard, new(string)) // headless Chrome has no clipboard
	r.start()
	r.pause(1500 * time.Millisecond)
	r.expandPR()
	if h.count(".ai-thread.pr-level .msg-a.st-done") == 0 {
		t.Fatal("no finished PR-level conversation to continue")
	}
	x, y := r.center(".ai-thread.pr-level .msg-a.st-done", "center")
	r.moveTo(x, y, false)
	r.pause(1500 * time.Millisecond)

	// The agent pill opens the panel.
	r.click("#agent-pill")
	h.waitJS("agent details", `document.querySelector('#agent-menu[role="dialog"]')`)
	h.waitJS("command", `document.getElementById('resume-command')`)
	r.pause(1200 * time.Millisecond)
	for _, f := range []string{"agent", "folder", "model", "session"} {
		if h.count(`#agent-menu [data-field="`+f+`"]`) > 0 {
			x, y := r.center(`#agent-menu [data-field="`+f+`"]`, "nearest")
			r.moveTo(x, y, false)
			r.pause(700 * time.Millisecond)
		}
	}
	x, y = r.center("#resume-command", "nearest")
	r.moveTo(x, y, false)
	r.pause(2200 * time.Millisecond)
	r.click(`#agent-menu [data-act="copy-resume"]`)
	h.waitJS("copied", `window.__copied`)
	r.pause(1800 * time.Millisecond)

	// Close the panel: the thread says when the conversation moved.
	r.click(".diff-pane")
	h.waitJS("closed", `!document.getElementById('agent-menu')`)
	h.waitJS("thread note", `document.querySelector('.ai-thread [data-note="terminal"]')`)
	x, y = r.center(`.ai-thread [data-note="terminal"]`, "center")
	r.moveTo(x+60, y, false)
	r.pause(3000 * time.Millisecond)
	r.stop(t)
	t.Logf("command: %s", h.str(`window.__copied`))
	h.noConsoleErrors()
}

// TestDemoModel records the model chip: m opens the menu, pick another model,
// and the next answer, in the same conversation, says which model wrote it.
// Use a PR that already has a PR-level conversation (e.g. after
// TestDemoConcurrent).
func TestDemoModel(t *testing.T) {
	h, r := demoHarness(t, envOr("LGTME_DEMO_NAME", "model"))
	model := envOr("LGTME_LIVE_MODEL", "Sonnet")
	q := envOr("LGTME_LIVE_QUESTION", "Sum up this conversation in one sentence.")
	pr := ".ai-thread.pr-level"
	r.start()
	r.pause(1500 * time.Millisecond)
	r.expandPR()
	if h.count(pr+" .msg-a.st-done .model-used") > 0 {
		x, y := r.center(`.ai-thread.pr-level .msg-a.st-done .model-used`, "center")
		r.moveTo(x, y, false)
		r.pause(2000 * time.Millisecond)
	}

	// m opens the menu; pick the model with the pointer.
	x, y := r.center("#model-chip", "nearest")
	r.moveTo(x, y, false)
	r.pause(600 * time.Millisecond)
	h.blur()
	h.key("m")
	h.waitJS("model menu", `document.querySelector('#model-menu') && document.activeElement.id === 'model-list'`)
	r.pause(2200 * time.Millisecond)
	h.eval(fmt.Sprintf(`(() => { [...document.querySelectorAll('#model-list [role=option]')].find(o => o.querySelector('.mm-name').textContent === %q).dataset.demo = "pick"; return ""; })()`, model), new(string))
	r.click(`#model-list [data-demo="pick"]`)
	h.waitJS("chip shows the model", fmt.Sprintf(`!document.querySelector('#model-menu') && document.querySelector('#model-chip .mc-v').textContent === %q`, model))
	r.pause(1500 * time.Millisecond)

	// The next answer continues the conversation, written by the new model.
	n := h.count(pr + " .msg-a.st-done")
	r.askPR(q)
	h.waitJSFor("the answer", fmt.Sprintf(`document.querySelectorAll('.ai-thread.pr-level .msg-a.st-done').length > %d`, n), 5*time.Minute)
	r.waitAnswerIn(t, pr, r.allowOnce)
	r.pause(800 * time.Millisecond)
	x, y = r.center(`.ai-thread.pr-level .msg-a.st-done:last-of-type .model-used`, "center")
	r.moveTo(x, y, false)
	r.pause(3000 * time.Millisecond)
	r.stop(t)
	t.Logf("models: %s", h.str(`[...document.querySelectorAll('.ai-thread.pr-level .model-used')].map(e => e.textContent).join(", ")`))
	h.noConsoleErrors()
}

// TestDemoHidden records hidden files against the fake API in web/devserver
// (no LGTME_LIVE_URL): tests, docs, config and generated files sit in the
// Hidden group; an AI thread, a new finding and a permission request in a
// hidden file are surfaced in the banner; the submit dialog names the hidden
// files you haven't opened.
func TestDemoHidden(t *testing.T) {
	srv := devserver.New(os.DirFS("../dist"), devserver.Options{NoSeed: true, WithClutter: true,
		Step: 400 * time.Millisecond, Chunk: 20 * time.Millisecond, WorkspaceDelay: 200 * time.Millisecond, Ping: time.Second})
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	const pr, test = "acme/payments/482", "internal/fetch/retry_test.go"
	thread := srv.AddThread(pr, &devserver.Anchor{Path: test, Side: "RIGHT", Line: 20}, "Does this test cover a timeout?", "No: it covers a 5xx, then success. A slow upstream isn't tested.")
	h, r := demoChrome(t, envOr("LGTME_DEMO_NAME", "hidden"))
	h.srv, h.base = srv, hs.URL
	h.realFilters()
	h.open(pr)
	h.waitJS("4 code files", `document.querySelectorAll('.file-card').length === 4 && document.querySelector('[data-banner="hidden"]')`)
	h.eval(cursorJS, new(string))
	r.start()
	r.pause(1800 * time.Millisecond)

	// The filter button and the Hidden group.
	x, y := r.center(`[data-act="file-filter"]`, "nearest")
	r.moveTo(x, y, false)
	r.pause(1500 * time.Millisecond)
	r.click(`[data-act="hidden-group"]`)
	h.waitJS("expanded", `document.querySelector('#hidden-files .tree-file.hidden-file')`)
	r.pause(2200 * time.Millisecond)

	// The banner: an AI thread in a hidden file.
	x, y = r.center(`[data-banner="hidden"]`, "nearest")
	r.moveTo(x, y, false)
	r.pause(2200 * time.Millisecond)

	// A new finding in a hidden file, then a permission request: notices.
	srv.AddFinding(thread, devserver.Anchor{Path: test, Side: "RIGHT", Line: 20}, "Add a case where the upstream is slower than the client timeout.")
	h.waitJS("finding notice", `[...document.querySelectorAll('.toast')].some(t => t.textContent.includes('New AI finding'))`)
	r.pause(2500 * time.Millisecond)
	srv.AddPermission(thread, "go test ./internal/fetch/ -run Timeout")
	h.waitJS("permission notice", `[...document.querySelectorAll('.toast')].some(t => t.textContent.includes('needs your permission'))`)
	h.waitJS("banner waits", `document.querySelector('[data-banner="hidden"].waiting')`)
	r.pause(2500 * time.Millisecond)
	h.eval(`(() => { [...document.querySelectorAll('.toast')].find(t => t.textContent.includes('needs your permission')).querySelector('button.btn').dataset.demo = "show"; return ""; })()`, new(string))
	r.click(`.toast button[data-demo="show"]`)
	h.waitJS("permission shown", `document.querySelector('`+card(test)+` [data-perm]')`)
	r.pause(2500 * time.Millisecond)
	r.allowOnce()
	r.pause(2000 * time.Millisecond)

	// The submit dialog names the hidden files you haven't opened.
	r.click(`[data-act="open-submit"]`)
	h.waitJS("unopened note", `document.querySelector('#submit-dialog [data-note="unopened"]')`)
	x, y = r.center(`#submit-dialog [data-note="unopened"]`, "center")
	r.moveTo(x, y, false)
	r.pause(3500 * time.Millisecond)
	r.stop(t)
	demoShot(t, h, "dark-hidden-submit")
	h.key(kb.Escape)
	h.noConsoleErrors()
}
