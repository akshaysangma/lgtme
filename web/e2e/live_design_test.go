//go:build e2e && live

package e2e

import (
	"os"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/prompt"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// Live design view against a real `lgtme serve` (real agent, real GitHub).
// It only reads; nothing is posted:
//
//	LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#1) \
//	go test -tags e2e,live -run TestLiveDesign -timeout 15m ./web/e2e/
func TestLiveDesign(t *testing.T) {
	url := os.Getenv("LGTME_LIVE_URL")
	if url == "" {
		t.Skip("set LGTME_LIVE_URL (from `lgtme open --no-browser`)")
	}
	h := newBrowser(t, "live-design", 12*time.Minute)
	h.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "dark"}}))
	h.run(chromedp.Navigate(url))
	h.waitJSFor("the diff", `document.querySelectorAll('.file-card').length > 0`, 60*time.Second)
	// Ask for the design unless a request or an overview is already there.
	if h.count(`.pr-intro button[data-act="design"]`) == 1 {
		h.click(`.pr-intro button[data-act="design"]`)
	}
	h.waitJSFor("the design panel", `document.querySelector('.design-panel')`, 30*time.Second)
	if h.count(`.design-panel [data-flag="design-running"]`) == 1 {
		h.shot("running")
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		if h.count(`.perm button[data-act="allow"]`) > 0 {
			h.shot("permission")
			h.click(`.perm button[data-act="allow"]`)
		}
		if h.count(`.design-panel .di`) > 0 && h.count(`.design-panel [data-flag="design-running"]`) == 0 {
			break
		}
		if h.count(`.design-panel [data-flag="design-missing"]`) > 0 {
			h.shot("missing")
			t.Fatalf("no overview: %s", h.text(".design-panel"))
		}
		if time.Now().After(deadline) {
			h.shot("timeout")
			t.Fatal("no design overview in time")
		}
		time.Sleep(time.Second)
	}
	h.eval(`document.getElementById('diff').scrollTo(0, 0), ""`, new(string))
	h.shot("panel")
	t.Logf("design panel:\n%s", h.text(".design-panel"))
	loose := h.count(`.design-panel .di .loc .muted`)
	t.Logf("%d items, %d outside the diff, %d flow steps, %d concerns", h.count(".design-panel .di"), loose, h.count(".design-panel .dflow li"), h.count(".design-panel .concerns li"))
	if h.text(`.ai-thread.pr-level .msg-q .qtext`) != prompt.DesignQuestion && h.count(`.mini.wide`) == 0 {
		t.Errorf("the design thread isn't shown")
	}

	h.click(`.design-panel .di button[data-act="design-item"]`)
	h.waitJS("jumped", `document.querySelector('#diff tr.flash, #diff td.flash')`)
	h.shot("jumped")
	h.theme("light")
	h.eval(`document.getElementById('diff').scrollTo(0, 0), ""`, new(string))
	h.shot("panel-light")
	h.noConsoleErrors()
}
