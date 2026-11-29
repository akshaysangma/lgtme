//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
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
		"protest/x.go": "", "internal/notice.go": "", "license-check.go": "", "notes.txt": "", "data/users.json": "",
		"web/src/store.ts": "", "internal/changes.go": "", "src/Latest.java": "",
		// never hidden: agent instructions and settings
		"CLAUDE.md": "", "web/CLAUDE.md": "", "AGENTS.md": "", "GEMINI.md": "", ".github/copilot-instructions.md": "",
		".claude/settings.json": "", ".claude/commands/review.md": "", ".cursor/rules/go.mdc": "", ".gemini/settings.json": "",
		".codex/config.toml": "", ".agents/reviewer.md": "", ".opencode/agent/review.md": "", "prompts/review.md": "",
		"internal/prompts/system.txt": "",
		// never hidden: skills, Copilot instructions, prompts, agents and chat modes, commands
		"SKILL.md": "", "skills/review/SKILL.md": "", ".claude/skills/go/skill.md": "", "docs/Skill.md": "", "tools/skills/lint/README.md": "",
		"skills/review.md": "", ".github/instructions/go.instructions.md": "", ".github/prompts/review.prompt.md": "",
		".github/agents/reviewer.agent.md": "", ".github/chatmodes/plan.chatmode.md": "", "web/src/api.instructions.md": "",
		"docs/review.prompt.md": "", "commands/deploy.md": "", "docs/commands/run.mdc": "", "agents/reviewer.md": "",
		"internal/agents/README.md": "",
		// ...but code in such folders follows the usual rules
		"internal/agents/registry.go": "", "internal/agents/registry_test.go": "tests", "web/src/commands/run.ts": "",
		"internal/skills/testdata/a.json": "tests",
		// never hidden: files that run commands on their own
		".vscode/tasks.json": "", ".vscode/launch.json": "", ".devcontainer/devcontainer.json": "", ".devcontainer.json": "",
		".pre-commit-config.yaml": "", ".husky/pre-commit": "", ".husky/commit-msg": "", "lefthook.yml": "", "lefthook.yaml": "",
		// never hidden: config and build files that are code (they run when tests or builds run)
		"eslint.config.js": "", "eslint.config.mjs": "", "vite.config.ts": "", "web/vitest.config.mts": "", "jest.config.cjs": "",
		"playwright.config.ts": "", "tests/playwright.config.ts": "", "e2e/playwright.config.cts": "", ".eslintrc.js": "", ".eslintrc.cjs": "",
		".prettierrc.js": "", ".lintstagedrc.mjs": "", "prettier.config.cjs": "", "commitlint.config.ts": "", "conftest.py": "",
		"tests/conftest.py": "", "tests/unit/conftest.py": "", "Rakefile": "", "tests/Makefile": "", "GNUmakefile": "",
		"build/rules.mk": "", "lib/build.gradle.kts": "", "packages/py/setup.py": "", "noxfile.py": "", "tasks.py": "", "Justfile": "", "justfile": "",
		"Taskfile.yml": "", "CMakeLists.txt": "", "docs/CMakeLists.txt": "", "BUILD.bazel": "", "tools/defs.bzl": "", "build.rs": "",
		"vendor/github.com/x/y/Makefile": "generated",
		// never hidden: CI
		".github/workflows/ci.yml": "", ".github/workflows/release.yaml": "", ".gitlab-ci.yml": "", ".circleci/config.yml": "",
		// never hidden: CODEOWNERS and licences
		"CODEOWNERS": "", ".github/CODEOWNERS": "", "docs/CODEOWNERS": "", "LICENSE": "", "LICENCE": "", "NOTICE": "", "COPYING": "",
		"LICENSE-MIT": "", "LICENSE.txt": "", "docs/LICENSE.md": "",
		// never hidden: dependency manifests
		"package.json": "", "web/package.json": "", "go.mod": "", "Cargo.toml": "", "pyproject.toml": "", "requirements.txt": "",
		"requirements-dev.txt": "", "docs/requirements.txt": "", "Gemfile": "", "pom.xml": "", "build.gradle": "", "app/build.gradle.kts": "",
		"web/vendor/preact/package.json": "",
		// never hidden: infrastructure and deploy
		"Dockerfile": "", "build/Dockerfile.dev": "", "web.dockerfile": "", "docker-compose.yml": "", "docker-compose.prod.yaml": "",
		"compose.yaml": "", "k8s/deployment.yaml": "", "helm/values.yaml": "", "charts/app/templates/svc.yaml": "", "deploy/prod.yaml": "",
		"terraform/main.tf": "", "infra/network.tf": "", "main.tf": "", "nginx.conf": "", "deploy/nginx/site.conf": "", "apache.conf": "",
		"tests/nginx.conf": "",
		// never hidden: API contracts
		"openapi.yaml": "", "api/openapi.spec.yaml": "", "openapi.json": "", "swagger.json": "", "api/swagger.yml": "", "spec/openapi.yaml": "",
		// never hidden: locales and strings
		"locales/en.json": "", "web/src/i18n/fr.json": "", "po/de.po": "", "ios/en.lproj/Localizable.strings": "",
		"app/src/main/res/values/strings.xml": "",
		// tests
		"internal/fetch/retry_test.go": "tests", "web/src/app.test.tsx": "tests", "src/foo.spec.ts": "tests", "src/foo.test.js": "tests",
		"tests/test_api.py": "tests", "pkg/test_util.py": "tests", "pkg/util_test.py": "tests", "test/helpers.js": "tests",
		"internal/testdata/flaky.json": "tests", "web/e2e/gen_test.go": "tests", "e2e/fixtures/user.json": "tests",
		"spec/models/user_spec.rb": "tests", "spec/spec_helper.rb": "tests", "src/__tests__/a.js": "tests",
		"src/test/java/AppTest.java": "tests", "charts/Bar.test.tsx": "tests",
		// folder rules check the file type: code under spec/, e2e/, docs/, dist/, a nested vendor/
		"e2e/login.go": "", "web/e2e/harness.ts": "", "spec/helpers.go": "", "api/spec/server.ts": "", "docs/examples/main.go": "",
		"docs/conf.py": "", "internal/dist/dist.go": "", "web/vendor/preact/index.js": "", "openapi.spec.yaml": "",
		"spec/fixtures/a.json": "",
		// docs
		"README.md": "docs", "web/README.md": "docs", "guide.mdx": "docs", "docs/index.rst": "docs", "docs/guide.txt": "docs",
		"docs/guide.md": "docs", "docs/img/flow.png": "docs", "docs/retry-flow.png": "docs", "CHANGELOG.md": "docs", "CHANGELOG": "docs",
		"HISTORY.rst": "docs", ".github/pull_request_template.md": "docs",
		// config: editor, lint, format and tooling settings only
		".editorconfig": "config", ".prettierrc": "config", ".prettierrc.json": "config", ".eslintrc.json": "config", ".eslintrc.yml": "config",
		".lintstagedrc.json": "config", "tsconfig.json": "config", "web/tsconfig.base.json": "config", ".golangci.yml": "config",
		".vscode/settings.json": "config", ".github/ISSUE_TEMPLATE/bug.yml": "config",
		".github/ISSUE_TEMPLATE/feature.md": "config", ".github/dependabot.yml": "config", "renovate.json": "config",
		".gitignore": "config", ".vscode/extensions.json": "config", ".devcontainer/README.md": "config",
		// plain YAML, TOML and INI aren't config
		"config.toml": "", "setup.ini": "", "app/settings.yaml": "", "mkdocs.yml": "", ".github/actions/setup/action.yml": "",
		// generated (wins over the others)
		"go.sum": "generated", "package-lock.json": "generated", "pnpm-lock.yaml": "generated", "yarn.lock": "generated",
		"Cargo.lock": "generated", "poetry.lock": "generated", "Gemfile.lock": "generated", "vendor/x/y.go": "generated",
		"vendor/x/y_test.go": "generated", "vendor/modules.txt": "generated", "web/node_modules/a/b.js": "generated",
		"node_modules/a/package.json": "generated", "dist/app.js": "generated", "web/dist/app.js": "generated",
		"web/dist/styles.css": "generated", "web/dist/app.js.map": "generated", "dist/index.d.ts": "generated", "dist/index.html": "generated",
		"web/vendor/VENDOR.md": "generated", "api/v1/foo.pb.go": "generated", "zz_generated.deepcopy.go": "generated",
		"schema.gen.ts": "generated", "app.min.js": "generated", "site.min.css": "generated", "src/__snapshots__/a.test.js.snap": "generated",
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
	for _, p := range []string{testFile, "go.sum", "docs/retry-flow.png", devserver.LintPath, "CHANGELOG.md"} {
		if h.count(card(p)) != 0 {
			t.Errorf("%s is shown", p)
		}
	}
	h.shot("default")

	// Too narrow for the tree: the header shows "5 hidden" and opens the same choice.
	h.run(emulation.SetDeviceMetricsOverride(880, 800, 1, false))
	h.waitJS("compact filter", `(document.querySelector('[data-act="file-filter-compact"]') || {}).offsetParent`)
	if s := h.text(`[data-act="file-filter-compact"]`); s != "5 hidden" {
		t.Errorf("compact filter %q", s)
	}
	h.click(`[data-act="file-filter-compact"]`)
	h.waitJS("compact popover", `document.querySelectorAll('#file-filter-compact input[type=checkbox]').length === 4`)
	h.shot("narrow")
	h.key(kb.Escape)
	h.waitJS("compact popover closed", `!document.getElementById('file-filter-compact')`)
	h.run(emulation.ClearDeviceMetricsOverride())
	h.waitJS("wide again", `!(document.querySelector('[data-act="file-filter-compact"]') || {}).offsetParent`)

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
	h.waitJS("the workflow", `document.querySelector('`+card(devserver.LintPath)+`') && document.querySelectorAll('.file-card').length === 6`)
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
	h.waitJS("other PR with the new default", `(document.querySelector('.pr-title')?.textContent || '').includes('Idempotency') && document.querySelectorAll('.file-card').length === 6 && document.querySelector('`+card(devserver.LintPath)+`')`)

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
	var testThread string
	h := filtersHarness(t, "filters-findings", func(h *harness) {
		testThread = h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: testFile, Side: "RIGHT", Line: 20}, "Does this test cover a timeout?", "No: only 5xx then success.")
		h.srv.AddDraft("acme/payments/482", devserver.Anchor{Path: devserver.LintPath, Side: "RIGHT", Line: 11}, "Pin the Go version.")
	})
	h.waitJS("banner", `document.querySelector('[data-banner="hidden"]')`)
	if s := h.text(`[data-banner="hidden"]`); !strings.Contains(s, "1 AI thread and 1 draft in hidden files") || !strings.Contains(s, "retry_test.go") || !strings.Contains(s, ".golangci.yml") {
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
	h.waitJS("linter settings shown with their draft", `document.querySelector('`+card(devserver.LintPath)+` [data-draft]')`)
	if x := h.num(`document.scrollingElement.scrollLeft`); x != 0 {
		t.Errorf("opening the drawer scrolled the page sideways by %.0fpx", x)
	}
	h.waitJS("banner names only the test file", `!document.querySelector('[data-banner="hidden"]').textContent.includes('.golangci.yml')`)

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
	h.waitJS("submit dialog", `document.activeElement && document.activeElement.closest('#submit-dialog')`)
	if s := h.text("#submit-dialog"); !strings.Contains(s, ".golangci.yml") {
		t.Errorf("the submit dialog doesn't list the draft in the hidden linter settings: %q", s)
	}
	h.key(kb.Escape)
	h.waitJS("dialog closed", `!document.getElementById('submit-dialog')`)

	// A permission request in a hidden file: a notice, the header counts it,
	// and the banner sticks to the top of the diff while it waits.
	h.srv.AddPermission(testThread, "go test ./internal/fetch/ -run Timeout")
	h.waitJS("permission notice", `[...document.querySelectorAll('.toast')].some(t => t.textContent.includes('needs your permission') && t.textContent.includes('retry_test.go'))`)
	h.waitJS("header counts it", `document.querySelector('[data-act="findings"]').textContent.includes('1 permission')`)
	h.waitJS("banner waits", `document.querySelector('[data-banner="hidden"].waiting')`)
	h.eval(`document.getElementById('diff').scrollTo({top: 1500, behavior: "instant"}), ""`, new(string))
	var stuck struct {
		Position string
		Gap      float64
	}
	h.eval(`(() => { const b = document.querySelector('[data-banner="hidden"]'); return {position: getComputedStyle(b).position, gap: b.getBoundingClientRect().top - document.getElementById('diff').getBoundingClientRect().top}; })()`, &stuck)
	if stuck.Position != "sticky" || stuck.Gap < -1 || stuck.Gap > 2 {
		t.Errorf("the waiting banner isn't stuck to the top of the diff: %+v", stuck)
	}
	h.shot("sticky")
	h.eval(`[...document.querySelectorAll('.toast')].find(t => t.textContent.includes('needs your permission')).querySelector('button.btn').click(), ""`, new(string))
	h.waitJS("permission shown", `document.querySelector('`+card(testFile)+` [data-perm]')`)
	h.noConsoleErrors()
}

// The design view's jumps show a hidden file too.
func TestDesignJumpRevealsHiddenFile(t *testing.T) {
	h := filtersHarness(t, "filters-design", nil)
	h.click(`.pr-intro button[data-act="design"]`)
	h.waitJS("the overview", `document.querySelector('.design-panel .di[data-design-item="TestRetryOn5xx"]')`)
	h.click(`.design-panel .di[data-design-item="TestRetryOn5xx"] button[data-act="design-item"]`)
	h.waitJS("test file shown, its declaration flashed", `(() => {
		const tr = document.querySelector('#diff tr.flash');
		return tr && tr.closest('.file-card').dataset.path === "`+testFile+`" && tr.textContent.includes("func TestRetryOn5xx");
	})()`)
	h.noConsoleErrors()
}

// Hidden code that runs isn't skipped silently: a "runs code" permission card
// names the hidden tests and generated code you haven't opened, and the submit
// dialog names every hidden file you haven't opened.
func TestHiddenFilesYouHaventOpened(t *testing.T) {
	const pbPath = "api/v1/retry.pb.go"
	h := filtersHarness(t, "filters-unopened", func(h *harness) {
		h.srv.SetFiles(append(h.srv.Files(), devserver.File{Path: pbPath, Status: "added", Additions: 1, Hunks: []devserver.Hunk{
			{Header: "@@ -0,0 +1,1 @@", Lines: []devserver.Line{{K: "add", N: 1, T: "package v1"}}},
		}}))
		thread := h.srv.AddThread("acme/payments/482", &devserver.Anchor{Path: "internal/fetch/retry.go", Side: "RIGHT", Line: 64}, "Does Do retry 5xx?", "Yes, up to MaxAttempts.")
		h.srv.AddPermission(thread, "go test ./internal/fetch/ -run Retry")
	})
	h.waitJS("permission card", `document.querySelector('.perm [data-flag="runs-code"]')`)
	h.waitJS("hidden-run note", `document.querySelector('.perm [data-note="hidden-run"]')`)
	if s := h.text(`.perm [data-note="hidden-run"]`); !strings.Contains(s, "1 hidden test file and 1 hidden generated code file aren't opened yet and will run") {
		t.Errorf("note %q", s)
	}
	h.eval(`document.querySelector('.perm').scrollIntoView({block: "center"}), ""`, new(string))
	h.shot("card")
	h.click(`.perm [data-act="show-hidden-run"]`)
	h.waitJS("both shown", `document.querySelector('`+card(testFile)+`') && document.querySelector('`+card(pbPath)+`')`)
	h.waitJS("note gone", `!document.querySelector('.perm [data-note="hidden-run"]')`)

	// The submit dialog: the rest weren't opened.
	h.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.activeElement && document.activeElement.closest('#submit-dialog')`)
	if s := h.text(`#submit-dialog [data-note="unopened"]`); !strings.Contains(s, "4 hidden files weren't opened (docs 2, config 1, generated 1)") {
		t.Errorf("submit note %q", s)
	}
	h.shot("submit")
	h.click(`#submit-dialog [data-act="show-unopened"]`)
	h.waitJS("all shown", `document.querySelectorAll('.file-card').length === 10`)
	if s := h.text(`#submit-dialog [data-note="unopened"]`); !strings.Contains(s, "4 files are now shown in the diff") {
		t.Errorf("submit note after Show %q", s)
	}
	h.key(kb.Escape)
	h.waitJS("dialog closed", `!document.getElementById('submit-dialog')`)

	// Marked viewed counts as opened: after a reload the files hide again,
	// but the viewed one isn't listed.
	h.click(card(testFile) + ` input[data-act="viewed"]`)
	h.run(chromedp.Reload())
	h.waitJS("hidden again", `document.querySelectorAll('.file-card').length === 4`)
	h.click(`[data-act="open-submit"]`)
	h.waitJS("submit dialog", `document.activeElement && document.activeElement.closest('#submit-dialog')`)
	if s := h.text(`#submit-dialog [data-note="unopened"]`); !strings.Contains(s, "5 hidden files weren't opened (docs 2, config 1, generated 2)") {
		t.Errorf("submit note after reload %q", s)
	}
	h.key(kb.Escape)
	h.noConsoleErrors()
}
