//go:build e2e

package e2e

import (
	"fmt"
	"testing"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// One-line previews (the submit dialog) keep code and identifiers: backticks
// and emphasis markers go, MAX_CELLS stays, a code block shows as [code].
func TestPlainPreview(t *testing.T) {
	h := quick(t, "plain-preview", devserver.Options{}, "dark", "")
	at := devserver.Anchor{Path: retryPath, Side: "RIGHT", Line: 22}
	ids := []int64{
		h.srv.AddDraft("acme/payments/482", at, "Rename `MAX_CELLS` to snake_case_name; use **bold** and _em_, but 2*3*4 stays."),
		h.srv.AddDraft("acme/payments/482", at, "Try this:\n\n```go\nx := 1\n```\n\nThen `y()`."),
		h.srv.AddDraft("acme/payments/482", at, "## Heading\n> quoted [link](https://example.com) and ``a`b``"),
	}
	want := []string{
		"Rename MAX_CELLS to snake_case_name; use bold and em, but 2*3*4 stays.",
		"Try this: [code] Then y().",
		"Heading quoted link and a`b",
	}
	h.open("acme/payments/482")
	h.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	for i, id := range ids {
		if s := h.str(fmt.Sprintf(`document.querySelector('#submit-dialog input[data-draft="%d"]').closest('.inc').querySelector('.txt').textContent`, id)); s != want[i] {
			t.Errorf("preview %d = %q, want %q", i, s, want[i])
		}
	}
	h.noConsoleErrors()
}
