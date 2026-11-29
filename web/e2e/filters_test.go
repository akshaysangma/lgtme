//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/evanw/esbuild/pkg/api"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// The kinds of files a reviewer can hide: web/src/filters.ts, bundled on its
// own and run in the browser against a table.
func TestCategorize(t *testing.T) {
	res := api.Build(api.BuildOptions{
		EntryPoints: []string{"../src/filters.ts"},
		Bundle:      true,
		Write:       false,
		Format:      api.FormatIIFE,
		GlobalName:  "F",
		Target:      api.ES2022,
	})
	if len(res.Errors) > 0 || len(res.OutputFiles) != 1 {
		t.Fatalf("bundling filters.ts: %v", res.Errors)
	}
	cases := map[string]string{
		// code is never hidden
		"internal/fetch/retry.go": "", "cmd/sync/main.go": "", "Makefile": "", "contest.go": "", "web/src/testing.ts": "",
		"protest/x.go": "", "internal/notice.go": "", "license-check.go": "", "notes.txt": "", "requirements.txt": "",
		"data/users.json": "", "package.json": "", "go.mod": "", "web/src/store.ts": "",
		// tests
		"internal/fetch/retry_test.go": "tests", "web/src/app.test.tsx": "tests", "src/foo.spec.ts": "tests",
		"tests/test_api.py": "tests", "pkg/test_util.py": "tests", "pkg/util_test.py": "tests", "test/helpers.js": "tests",
		"internal/testdata/flaky.json": "tests", "e2e/login.go": "tests", "web/e2e/gen_test.go": "tests",
		"spec/models/user_spec.rb": "tests", "src/__tests__/a.js": "tests",
		// docs
		"README.md": "docs", "web/README.md": "docs", "guide.mdx": "docs", "docs/index.rst": "docs", "docs/guide.txt": "docs",
		"docs/retry-flow.png": "docs", "CHANGELOG.md": "docs", "CHANGELOG": "docs", "LICENSE": "docs", "LICENSE-MIT": "docs", "LICENSE.txt": "docs",
		// config
		".github/workflows/ci.yml": "config", ".github/CODEOWNERS": "config", ".gitlab-ci.yml": "config", "Dockerfile": "config",
		"build/Dockerfile.dev": "config", ".editorconfig": "config", "tsconfig.json": "config", "web/tsconfig.base.json": "config",
		".eslintrc.json": "config", "renovate.json": "config", "config.toml": "config", "setup.ini": "config", "deploy/app.yaml": "config",
		// generated (wins over the others)
		"go.sum": "generated", "package-lock.json": "generated", "pnpm-lock.yaml": "generated", "yarn.lock": "generated",
		"Cargo.lock": "generated", "poetry.lock": "generated", "Gemfile.lock": "generated", "vendor/x/y.go": "generated",
		"vendor/x/y_test.go": "generated", "web/node_modules/a/b.js": "generated", "dist/app.js": "generated", "web/dist/app.js": "generated",
		"api/v1/foo.pb.go": "generated", "zz_generated.deepcopy.go": "generated", "schema.gen.ts": "generated",
		"app.min.js": "generated", "site.min.css": "generated", "src/__snapshots__/a.test.js.snap": "generated",
	}
	paths := make([]string, 0, len(cases))
	for p := range cases {
		paths = append(paths, p)
	}
	in, _ := json.Marshal(paths)
	h := newBrowser(t, "categorize", 30*time.Second)
	var got []string
	h.eval(string(res.OutputFiles[0].Contents)+fmt.Sprintf(";%s.map(p => F.categorize(p) || '')", in), &got)
	if len(got) != len(paths) {
		t.Fatalf("got %d results for %d paths", len(got), len(paths))
	}
	for i, p := range paths {
		if got[i] != cases[p] {
			t.Errorf("categorize(%q) = %q, want %q", p, got[i], cases[p])
		}
	}
}

const (
	testFile = "internal/fetch/retry_test.go"
	cardSel  = `.file-card[data-path="%s"]`
)

func card(path string) string { return fmt.Sprintf(cardSel, path) }

// filtersHarness opens the fixture PR plus a CI workflow and a changelog,
// with the app's own default: only the 4 code files of 9 show.
func filtersHarness(t *testing.T, name string, before func(*harness)) *harness {
	t.Helper()
	h := quick(t, name, devserver.Options{NoSeed: true, WithClutter: true}, "dark", "")
	h.realFilters()
	if before != nil {
		before(h)
	}
	h.open("acme/payments/482")
	h.waitJS("4 code files", `document.querySelectorAll('.file-card').length === 4`)
	return h
}

// Hiding by kind: the default, the popover, a per-PR choice that survives a
// reload, and "Make this my default" applied to another PR.
func TestHideFiles(t *testing.T) {
	h := filtersHarness(t, "filters", nil)
	if s := h.text(`[data-act="file-filter"]`); s != "9 files · 5 hidden" {
		t.Errorf("filter button %q", s)
	}
	if s := h.text(`[data-act="hidden-group"] .fname`); s != "Hidden (5)" {
		t.Errorf("hidden group %q", s)
	}
	if h.count(`#hidden-files`) != 0 {
		t.Error("the hidden group should start collapsed")
	}
	if s := h.text("#viewed-count"); strings.TrimSpace(s) != "0 of 4 viewed" {
		t.Errorf("viewed count %q", s)
	}
	for _, p := range []string{testFile, "go.sum", "docs/retry-flow.png", devserver.CIPath, "CHANGELOG.md"} {
		if h.count(card(p)) != 0 {
			t.Errorf("%s is shown", p)
		}
	}
	h.shot("default")

	// The popover: one checkbox per kind with its file count; focus moves in.
	h.click(`[data-act="file-filter"]`)
	h.waitJS("popover", `document.getElementById('file-filter')`)
	h.waitJS("focus in the popover", `document.activeElement && document.activeElement.closest('#file-filter')`)
	if s := h.str(`document.querySelector('[data-act="file-filter"]').getAttribute('aria-expanded')`); s != "true" {
		t.Errorf("aria-expanded %q", s)
	}
	var counts string
	h.eval(`[...document.querySelectorAll('#file-filter .ff-row')].map(r => r.querySelector('input').dataset.cat + "=" + r.querySelector('.ff-n').textContent + (r.querySelector('input').checked ? "x" : "")).join(",")`, &counts)
	if counts != "tests=1x,docs=2x,config=1x,generated=1x" {
		t.Errorf("popover rows %s", counts)
	}
	h.shot("popover")

	// Show tests and config in this PR.
	h.click(`#file-filter input[data-cat="tests"]`)
	h.waitJS("the test file", `document.querySelector('`+card(testFile)+`') && document.querySelectorAll('.file-card').length === 5`)
	h.click(`#file-filter input[data-cat="config"]`)
	h.waitJS("the workflow", `document.querySelector('`+card(devserver.CIPath)+`') && document.querySelectorAll('.file-card').length === 6`)
	if s := h.text(`[data-act="file-filter"]`); s != "9 files · 3 hidden" {
		t.Errorf("filter button %q", s)
	}
	h.key(kb.Escape)
	h.waitJS("popover closed, focus back", `!document.getElementById('file-filter') && document.activeElement && document.activeElement.dataset.act === 'file-filter'`)

	// The choice is this PR's: it survives a reload.
	h.run(chromedp.Reload())
	h.waitJS("after reload", `document.querySelectorAll('.file-card').length === 6 && document.querySelector('`+card(testFile)+`')`)

	// Make it the default: another PR follows it.
	h.click(`[data-act="file-filter"]`)
	h.waitJS("popover", `document.getElementById('file-filter')`)
	h.click(`#file-filter [data-act="make-default"]`)
	h.waitJS("no own setting left", `!document.querySelector('#file-filter [data-act="make-default"]')`)
	if s := h.str(`localStorage.getItem("lgtme.hideFiles")`); s != `["docs","generated"]` {
		t.Errorf("stored default %s", s)
	}
	h.key(kb.Escape)
	h.eval(`location.hash = '#/pr/acme/payments/479', ""`, new(string))
	h.waitJS("other PR with the new default", `(document.querySelector('.pr-title')?.textContent || '').includes('Idempotency') && document.querySelectorAll('.file-card').length === 6 && document.querySelector('`+card(devserver.CIPath)+`')`)

	// Hide all, then show all.
	h.click(`[data-act="file-filter"]`)
	h.click(`#file-filter [data-act="hide-all"]`)
	h.waitJS("all hidden", `document.querySelectorAll('.file-card').length === 4`)
	h.click(`#file-filter [data-act="show-all"]`)
	h.waitJS("all shown", `document.querySelectorAll('.file-card').length === 9`)
	h.noConsoleErrors()
}

// The Hidden group, j/k and h: navigation skips hidden files; clicking one
// in the tree shows it.
func TestHiddenFilesNavigation(t *testing.T) {
	h := filtersHarness(t, "filters-nav", nil)
	on := `document.querySelector('.tree-file.on .fname').textContent`
	h.blur()
	for _, want := range []string{"backoff.go", "fetch.go", "main.go"} {
		h.key("j")
		h.waitJS("j to "+want, on+` === "`+want+`"`)
	}
	h.key("k")
	h.waitJS("k back over the hidden test file", on+` === "fetch.go"`)

	// The cursor skips hidden files too.
	h.eval(`document.querySelector('#diff tr[data-f="2"][data-i="24"]').scrollIntoView({block: "center"}), ""`, new(string))
	h.gutter("mousedown", 2, 24, false)
	h.gutter("mouseup", 2, 24, false)
	h.blur()
	for i := 0; i < 3; i++ {
		h.key(kb.ArrowDown)
	}
	if f := h.str(`(document.querySelector('tr.cursor')||{dataset:{}}).dataset.f || ""`); f != "4" {
		t.Errorf("the cursor went to file %q, want 4 (cmd/sync/main.go, past the hidden test file)", f)
	}
	h.key(kb.Escape)

	// h shows everything for now, and hides it again.
	h.blur()
	h.key("h")
	h.waitJS("all shown", `document.querySelectorAll('.file-card').length === 9`)
	if s := h.text(`[data-act="file-filter"]`); s != "9 files · all shown" {
		t.Errorf("filter button %q", s)
	}
	h.key("h")
	h.waitJS("hidden again", `document.querySelectorAll('.file-card').length === 4`)

	// The hidden group: greyed, clickable; a click shows that file and goes there.
	h.click(`[data-act="hidden-group"]`)
	h.waitJS("expanded", `document.querySelector('#hidden-files .tree-file.hidden-file')`)
	h.shot("hidden-group")
	h.click(`.tree-file.hidden-file[data-path="` + testFile + `"]`)
	h.waitJS("test file shown and current", `document.querySelector('`+card(testFile)+`') && `+on+` === "retry_test.go"`)
	if s := h.text(`[data-act="hidden-group"] .fname`); s != "Hidden (4)" {
		t.Errorf("hidden group %q", s)
	}
	h.noConsoleErrors()
}

// Nothing is buried: threads and drafts in hidden files show in a banner and
// a badge, jumps to them show their file, and a new finding in a hidden file
// says so.
func TestFindingsInHiddenFiles(t *testing.T) {
	h := filtersHarness(t, "filters-findings", func(h *harness) {
		h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: testFile, Side: "RIGHT", Line: 20}, "Does this test cover a timeout?", "No: only 5xx then success.")
		h.srv.AddDraft("acme/payments/482", devserver.Anchor{Path: devserver.CIPath, Side: "RIGHT", Line: 11}, "Pin the Go version.")
	})
	h.waitJS("banner", `document.querySelector('[data-banner="hidden"]')`)
	if s := h.text(`[data-banner="hidden"]`); !strings.Contains(s, "1 AI thread and 1 draft in hidden files") || !strings.Contains(s, "retry_test.go") || !strings.Contains(s, "ci.yml") {
		t.Errorf("banner %q", s)
	}
	if s := h.text(`[data-act="hidden-group"] .hc`); s != "2" {
		t.Errorf("hidden group badge %q", s)
	}
	h.shot("banner")

	// Jumping to the draft from the drawer shows its file.
	h.blur()
	h.key("d")
	h.waitJS("drawer", `document.querySelector('.drawer.open .draft')`)
	h.eval(`document.querySelector('.drawer .draft .loc').click(), ""`, new(string))
	h.waitJS("workflow shown with its draft", `document.querySelector('`+card(devserver.CIPath)+` [data-draft]')`)
	if x := h.num(`document.scrollingElement.scrollLeft`); x != 0 {
		t.Errorf("opening the drawer scrolled the page sideways by %.0fpx", x)
	}
	h.waitJS("banner names only the test file", `!document.querySelector('[data-banner="hidden"]').textContent.includes('ci.yml')`)

	// From the top, n goes to the thread in the hidden test file, showing the file.
	h.eval(`document.getElementById('diff').scrollTo({top: 0, behavior: "instant"}), ""`, new(string))
	h.blur()
	h.key("n")
	h.waitJS("test file shown with its thread", `document.querySelector('`+card(testFile)+` [data-thread]')`)
	h.waitJS("no banner", `!document.querySelector('[data-banner="hidden"]')`)

	// A new finding in a hidden file: a notice with Show.
	changelogThread := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: "CHANGELOG.md", Side: "RIGHT", Line: 4}, "Is this entry accurate?", "It omits the POST retry.")
	h.waitJS("banner for the changelog", `(document.querySelector('[data-banner="hidden"]')?.textContent || '').includes('CHANGELOG.md')`)
	h.srv.AddFinding(changelogThread, devserver.Anchor{Path: "CHANGELOG.md", Side: "RIGHT", Line: 4}, "Mention that POSTs are retried too.")
	h.waitJS("notice", `[...document.querySelectorAll('.toast')].some(t => t.textContent.includes('New AI finding on CHANGELOG.md'))`)
	h.waitJS("banner says it waits", `document.querySelector('[data-banner="hidden"].waiting')`)
	h.shot("notice")
	h.eval(`[...document.querySelectorAll('.toast')].find(t => t.textContent.includes('New AI finding')).querySelector('button.btn').click(), ""`, new(string))
	h.waitJS("finding shown", `document.querySelector('`+card("CHANGELOG.md")+` .finding.st-proposed')`)

	// After a reload everything hides again; "1 finding waiting" shows the file.
	h.run(chromedp.Reload())
	h.waitJS("hidden again", `document.querySelectorAll('.file-card').length === 4 && document.querySelector('[data-banner="hidden"].waiting')`)
	h.click(`[data-act="findings"]`)
	h.waitJS("finding shown from the header", `document.querySelector('`+card("CHANGELOG.md")+` .finding.st-proposed')`)

	// The submit dialog lists drafts whatever is hidden.
	h.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.getElementById('submit-dialog')`)
	if s := h.text("#submit-dialog"); !strings.Contains(s, "ci.yml") {
		t.Errorf("the submit dialog doesn't list the draft in the hidden workflow: %q", s)
	}
	h.key(kb.Escape)
	h.noConsoleErrors()
}
