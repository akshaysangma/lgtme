//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// The design view: ask for the PR's design, read the grouped declarations,
// jump from an item or a flow step to its lines, ask about a concern, and see
// the overview marked outdated after new commits.
func TestDesignView(t *testing.T) {
	h := quick(t, "design", devserver.Options{NoSeed: true, Step: 400 * time.Millisecond}, "dark", "acme/payments/482")
	h.click(`.pr-intro button[data-act="design"]`)
	h.waitJS("design request running", `document.querySelector('.design-panel [data-flag="design-running"]')`)
	h.waitJS("design thread", `[...document.querySelectorAll('.ai-thread.pr-level .loc')].some(l => l.textContent === "Design of this PR")`)
	h.shot("running")
	h.waitJS("the overview", `document.querySelectorAll('.design-panel .di').length >= 10 && !document.querySelector('.design-panel [data-flag="design-running"]')`)
	if h.count(`.pr-intro button[data-act="design"]`) != 0 {
		t.Error("the Explain button stays after the overview arrived")
	}
	groups := h.str(`[...document.querySelectorAll('.design-panel .dg h4')].map(x => x.firstChild.textContent.trim()).join(",")`)
	if groups != "Types,Interfaces,Functions,Other,Call flow,Design concerns" {
		t.Errorf("groups = %q", groups)
	}
	for _, c := range []string{"added", "changed", "removed"} {
		if h.count(".design-panel .chg-"+c) == 0 {
			t.Errorf("no %s badge", c)
		}
	}
	if !strings.Contains(h.text(".dp-summary"), "RetryingClient") || h.count(".dp-summary code") == 0 {
		t.Errorf("summary = %q", h.text(".dp-summary"))
	}
	if h.count(`.design-panel [data-flag="outdated"]`) != 0 {
		t.Error("a fresh overview is marked outdated")
	}
	h.eval(`document.getElementById('diff').scrollTo(0, 0), ""`, new(string))
	h.shot("panel")

	// Click an item: the diff scrolls to its declaration and flashes it.
	line := h.str(`(() => { const a = [...document.querySelectorAll('.design-panel .di')].find(d => d.dataset.designItem === "RetryingClient"); return a.querySelector('.loc').textContent; })()`)
	h.click(`.design-panel .di[data-design-item="RetryingClient"] button[data-act="design-item"]`)
	h.waitJS("jumped to RetryingClient", `(() => {
		const tr = document.querySelector('#diff tr.flash');
		return tr && tr.closest('.file-card').dataset.path === "internal/fetch/retry.go" && tr.textContent.includes("type RetryingClient struct");
	})()`)
	if !strings.HasPrefix(line, "retry.go L") {
		t.Errorf("item location %q", line)
	}
	h.shot("jumped")

	// An item whose line is outside the diff links to its file.
	if s := h.text(`.design-panel .di[data-design-item="(*Client).GetJSON"] .loc`); !strings.Contains(s, "outside the diff") {
		t.Errorf("unanchored item location %q", s)
	}
	// A removed declaration jumps to the old line.
	h.unflash()
	h.click(`.design-panel .di[data-design-item="http.DefaultClient.Do in sync"] button[data-act="design-item"]`)
	h.waitJS("jumped to the removed line", `(() => {
		const tr = document.querySelector('#diff tr.flash');
		return tr && tr.closest('.file-card').dataset.path === "cmd/sync/main.go" && tr.textContent.includes("http.DefaultClient.Do(req)");
	})()`)

	// The flow: numbered steps; one in a file outside the PR is plain text.
	if n := h.count(".design-panel .dflow li"); n != 6 {
		t.Errorf("%d flow steps, want 6", n)
	}
	if h.count(`.design-panel .dflow li[data-step="5"] button`) != 0 || !strings.Contains(h.text(`.design-panel .dflow li[data-step="5"] .loc`), "internal/ledger/handler.go:40") {
		t.Error("a step outside the PR should be plain text")
	}
	h.unflash()
	h.click(`.design-panel .dflow li[data-step="3"] button[data-act="design-loc"]`)
	h.waitJS("jumped to the backoff call", `(() => {
		const tr = document.querySelector('#diff tr.flash');
		return tr && tr.textContent.includes("time.Sleep(c.backoff.Next(attempt))");
	})()`)

	// Ask about a concern: the design thread's reply box gets the question.
	h.click(`.design-panel li[data-concern="1"] button[data-act="ask-concern"]`)
	h.waitJS("prefilled reply", `(() => {
		const ta = document.activeElement;
		return ta && ta.id.startsWith('reply-') && ta.value.includes("shouldRetry") && ta.closest('.ai-thread.pr-level');
	})()`)
	h.shot("ask-concern")

	// Collapse and expand; the state is remembered.
	h.click(`.design-panel .dp-chev`)
	h.waitJS("collapsed", `!document.querySelector('.design-panel .dp-body') && document.querySelector('.design-panel .dp-sum')`)
	h.click(`.design-panel .dp-chev`)
	h.waitJS("expanded", `document.querySelector('.design-panel .dp-body')`)

	// New commits: after reloading, the overview is outdated; Refresh asks again.
	h.srv.SetHead("1111111aaaaaaabbbbbbbcccccccdddddddeeeee")
	h.click(`button[data-act="reload-latest"]`)
	h.waitJS("outdated", `document.querySelector('.design-panel [data-flag="outdated"]') && document.querySelector('.design-panel button[data-act="design-refresh"].accent')`)
	h.eval(`document.getElementById('diff').scrollTo(0, 0), ""`, new(string))
	h.shot("outdated")
	h.click(`.design-panel button[data-act="design-refresh"]`)
	h.waitJS("refreshed", `!document.querySelector('.design-panel [data-flag="outdated"]') && !document.querySelector('.design-panel [data-flag="design-running"]') && document.querySelectorAll('.design-panel .di').length >= 10`)
	if n := h.count(`.ai-thread.pr-level, .mini.wide`); n != 2 {
		t.Errorf("want two design threads after refreshing, got %d", n)
	}

	h.theme("light")
	h.eval(`document.getElementById('diff').scrollTo(0, 0), ""`, new(string))
	h.shot("panel-light")
	h.noConsoleErrors()
}

// unflash clears earlier jump highlights, so the next check sees only the new one.
func (h *harness) unflash() {
	h.t.Helper()
	h.eval(`document.querySelectorAll('.flash').forEach(e => e.classList.remove('flash')), ""`, new(string))
}
