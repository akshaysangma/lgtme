//go:build e2e

package e2e

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// codeTexts is every code cell's text, to check colours never change it.
const codeTexts = `[...document.querySelectorAll('#diff td.code')].map(td => td.textContent).join('\n')`

// sameRoleNeighbours counts colour spans directly followed by a span of the same role (they should be merged).
const sameRoleNeighbours = `[...document.querySelectorAll('#diff td.code > span[class]')].filter(s => { const n = s.nextSibling; return n && n.nodeType === 1 && n.className === s.className; }).length`

// Code colours: the diff shows plain text first, colours arrive in the
// background (the file on screen first), the text is unchanged, and the
// setting turns them off and on.
func TestCodeColours(t *testing.T) {
	opt := devserver.Options{NoSeed: true, Step: 60 * time.Millisecond, Chunk: 3 * time.Millisecond, Ping: time.Second, WorkspaceDelay: time.Hour}
	srv := devserver.New(os.DirFS("../dist"), opt)
	h := withServer(t, "colours", srv)
	h.theme("dark")
	h.open("acme/payments/482")

	// While the checkout is being prepared the diff is plain.
	plain := h.str(codeTexts)
	if n := h.count(`#diff td.code span.tk`); n != 0 {
		t.Fatalf("%d coloured spans before the checkout is ready", n)
	}
	// The file you're looking at comes first.
	last := `.file-card[data-path="cmd/sync/main.go"]`
	h.eval(`document.querySelector('`+last+`').scrollIntoView({block: "start"}), ""`, new(string))
	time.Sleep(200 * time.Millisecond)
	srv.SetWorkspace("ready", "")
	h.waitJS("colours", `document.querySelector('`+last+` td.code span.tk')`)
	h.waitJS("every file coloured", `document.querySelector('.file-card[data-path="internal/fetch/retry.go"] td.code span.tk')`)
	// (Files near the screen count as on it, so the one above may come first.)
	if reqs := srv.Highlights(); len(reqs) < 2 || reqs[0] != "cmd/sync/main.go" && reqs[1] != "cmd/sync/main.go" {
		t.Errorf("colour requests %v: the file on screen should come first", reqs)
	}
	if got := h.str(codeTexts); got != plain {
		t.Error("colouring changed the text of the diff")
	}
	if n := h.count(`#diff td.code span.tc`); n == 0 {
		t.Error("no comments coloured")
	}
	if n := h.num(sameRoleNeighbours); n != 0 {
		t.Errorf("%v neighbouring spans of the same role", n)
	}
	// Removed lines are coloured from the old file.
	if n := h.count(`#diff tr.del td.code span`); n == 0 {
		t.Error("removed lines aren't coloured")
	}
	h.shot("colours")

	// Split view: both sides.
	h.blur()
	h.key("s")
	h.waitJS("split", `document.querySelector('table.diff.split td.code.del span') && document.querySelector('table.diff.split td.code.add span')`)
	h.shot("split")
	h.key("s")

	// The setting: off is plain, remembered; on again colours.
	h.click(`[data-act="colours"]`)
	h.waitJS("plain", `!document.querySelector('#diff td.code span:not(.ch)')`)
	if v := h.str(`document.querySelector('[data-act="colours"]').getAttribute('aria-pressed')`); v != "false" {
		t.Errorf("aria-pressed %q", v)
	}
	h.open("acme/payments/482")
	time.Sleep(500 * time.Millisecond)
	if n := h.count(`#diff td.code span:not(.ch)`); n != 0 {
		t.Errorf("colours came back after a reload with the setting off (%d spans)", n)
	}
	h.click(`[data-act="colours"]`)
	h.waitJS("coloured again", `document.querySelector('#diff td.code span.tk')`)
	h.noConsoleErrors()
}

// A failed colour request is tried once more after a pause, then the file
// stays plain: a passing error doesn't leave files plain, and a lasting one
// doesn't hammer the server.
func TestCodeColoursRetry(t *testing.T) {
	codeFiles := []string{"internal/fetch/retry.go", "internal/fetch/backoff.go", "internal/fetch/fetch.go", "internal/fetch/retry_test.go", "cmd/sync/main.go"}
	perPath := func(srv *devserver.Server) map[string]int {
		n := map[string]int{}
		for _, p := range srv.Highlights() {
			n[p]++
		}
		return n
	}
	// Every first request fails: each file is asked again and coloured.
	h := quick(t, "colours-retry", devserver.Options{NoSeed: true}, "dark", "")
	h.srv.FailHighlights(len(codeFiles))
	h.open("acme/payments/482")
	for _, p := range codeFiles {
		h.waitJS("colours of "+p+" after a retry", `document.querySelector('.file-card[data-path="`+p+`"] td.code span.tk, .file-card[data-path="`+p+`"] td.code span.tf')`)
	}
	for _, p := range codeFiles {
		if n := perPath(h.srv)[p]; n != 2 {
			t.Errorf("%s asked %d times, want 2", p, n)
		}
	}
	h.allow = append(h.allow, "500")

	// Every request fails: two tries each, then plain.
	h2 := quick(t, "colours-fail", devserver.Options{NoSeed: true}, "dark", "")
	h2.allow = append(h2.allow, "500")
	h2.srv.FailHighlights(1000)
	h2.open("acme/payments/482")
	time.Sleep(5 * time.Second)
	for _, p := range codeFiles {
		if n := perPath(h2.srv)[p]; n != 2 {
			t.Errorf("failing: %s asked %d times, want 2", p, n)
		}
	}
	if n := h2.count(`#diff td.code span.tk`); n != 0 {
		t.Errorf("%d coloured spans though every request failed", n)
	}
	h.noConsoleErrors()
	h2.noConsoleErrors()
}

// Screenshots of a Go and a TypeScript change in both themes, for checking
// the palette (LGTME_E2E_SHOTS keeps them).
func TestCodeColourSamples(t *testing.T) {
	h := quick(t, "colour-samples", devserver.Options{NoSeed: true, Files: devserver.ColourSamples()}, "dark", "")
	h.run(chromedp.EmulateViewport(1180, 900))
	for _, theme := range []string{"dark", "light"} {
		h.theme(theme)
		h.open("acme/payments/482")
		for _, f := range devserver.ColourSamples() {
			card := `.file-card[data-path="` + f.Path + `"]`
			h.waitJS("colours of "+f.Path, `document.querySelector('`+card+` tr.del td.code span') && document.querySelector('`+card+` tr.add td.code span.tk')`)
			name := strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path)) + filepath.Ext(f.Path)[1:]
			h.elementShot(fmt.Sprintf("%s-%s", theme, name), card)
		}
	}
	h.noConsoleErrors()
}

// elementShot saves a screenshot of one element.
func (h *harness) elementShot(name, sel string) {
	h.t.Helper()
	h.shotNo++
	h.eval(fmt.Sprintf(`document.querySelector(%q).scrollIntoView({block: "start"}), ""`, sel), new(string))
	var buf []byte
	h.run(chromedp.Sleep(150*time.Millisecond), chromedp.Screenshot(sel, &buf, chromedp.ByQuery))
	if err := os.MkdirAll(h.shots, 0o755); err != nil {
		h.t.Fatal(err)
	}
	p := filepath.Join(h.shots, fmt.Sprintf("%02d-%s.png", h.shotNo, name))
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.t.Logf("screenshot %s", p)
}

// withServer starts a browser against a fake server the test set up itself.
func withServer(t *testing.T, name string, srv *devserver.Server) *harness {
	t.Helper()
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	h := newBrowser(t, name, 2*time.Minute)
	h.srv, h.base = srv, hs.URL
	return h
}
