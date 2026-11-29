//go:build devserver || e2e

package devserver

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// Fixture PR: the code from the design mockup (mockup/data.js).

const retryGo = `package fetch

import (
	"errors"
	"net/http"
	"time"
)

// BackoffStrategy decides how long to wait before the next attempt.
type BackoffStrategy interface {
	Next(attempt int) time.Duration
}

// BackoffStrategyFactory builds a BackoffStrategy from config.
type BackoffStrategyFactory interface {
	New(cfg RetryConfig) BackoffStrategy
}

type defaultBackoffFactory struct{}

func (defaultBackoffFactory) New(cfg RetryConfig) BackoffStrategy {
	return &exponentialBackoff{base: cfg.BaseDelay, max: cfg.MaxDelay}
}

// RetryConfig configures a RetryingClient.
type RetryConfig struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Factory     BackoffStrategyFactory
}

// RetryingClient wraps an http.Client and retries failed requests.
type RetryingClient struct {
	http    *http.Client
	cfg     RetryConfig
	backoff BackoffStrategy
}

// NewRetryingClient returns a client that retries according to cfg.
func NewRetryingClient(c *http.Client, cfg RetryConfig) *RetryingClient {
	if cfg.Factory == nil {
		cfg.Factory = defaultBackoffFactory{}
	}
	return &RetryingClient{http: c, cfg: cfg, backoff: cfg.Factory.New(cfg)}
}

// Do sends req, retrying on network errors and 5xx responses.
func (c *RetryingClient) Do(req *http.Request) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < c.cfg.MaxAttempts; attempt++ {
		resp, err := c.http.Do(req)
		if err == nil && resp.StatusCode < 500 {
			return resp, nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = errors.New(resp.Status)
		}
		time.Sleep(c.backoff.Next(attempt))
	}
	return nil, lastErr
}

// shouldRetry reports whether a request should be retried.
func shouldRetry(resp *http.Response, err error) bool {
	if err != nil {
		return true
	}
	return resp.StatusCode >= 500
}`

const backoffGo = `package fetch

import (
	"math/rand/v2"
	"time"
)

type exponentialBackoff struct {
	base time.Duration
	max  time.Duration
}

// Next returns base * 2^attempt with full jitter, capped at max.
func (b *exponentialBackoff) Next(attempt int) time.Duration {
	d := b.base << attempt
	if d <= 0 || d > b.max {
		d = b.max
	}
	return time.Duration(rand.Int64N(int64(d)))
}`

const retryTestGo = "package fetch\n\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n\t\"sync/atomic\"\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestRetryOn5xx(t *testing.T) {\n\tvar calls atomic.Int32\n\tsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {\n\t\tif calls.Add(1) < 3 {\n\t\t\tw.WriteHeader(http.StatusBadGateway)\n\t\t\treturn\n\t\t}\n\t\tw.Write([]byte(`{}`))\n\t}))\n\tdefer srv.Close()\n\n\tc := NewRetryingClient(srv.Client(), RetryConfig{MaxAttempts: 4, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond})\n\treq, _ := http.NewRequest(http.MethodGet, srv.URL, nil)\n\tresp, err := c.Do(req)\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tif resp.StatusCode != http.StatusOK || calls.Load() != 3 {\n\t\tt.Fatalf(\"status %d after %d calls\", resp.StatusCode, calls.Load())\n\t}\n}"

func addedFile(path, src string) File {
	lines := strings.Split(src, "\n")
	h := Hunk{Header: fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines))}
	for i, l := range lines {
		h.Lines = append(h.Lines, Line{K: "add", N: i + 1, T: l})
	}
	return File{Path: path, Status: "added", Additions: len(lines), Hunks: []Hunk{h}}
}

// modified builds a hunk from rows written as "<kind> <old> <new>|text".
func hunk(header string, rows ...string) Hunk {
	h := Hunk{Header: header}
	for _, r := range rows {
		spec, text, _ := strings.Cut(r, "|")
		var k string
		var o, n int
		fmt.Sscanf(spec, "%s %d %d", &k, &o, &n)
		h.Lines = append(h.Lines, Line{K: k, O: o, N: n, T: text})
	}
	return h
}

func count(hs []Hunk) (add, del int) {
	for _, h := range hs {
		for _, l := range h.Lines {
			switch l.K {
			case "add":
				add++
			case "del":
				del++
			}
		}
	}
	return
}

func fixtureFiles() []File {
	fetch := []Hunk{
		hunk("@@ -14,13 +14,17 @@ import (",
			"ctx 14 14|// Client fetches JSON documents.",
			"ctx 15 15|type Client struct {",
			"del 16 0|\tHTTP    *http.Client",
			"add 0 16|\tHTTP    *RetryingClient",
			"ctx 17 17|\tBaseURL string",
			"ctx 18 18|}",
			"ctx 19 19|",
			"ctx 20 20|// New returns a Client with sensible defaults.",
			"ctx 21 21|func New(baseURL string) *Client {",
			"ctx 22 22|\treturn &Client{",
			"del 23 0|\t\tHTTP:    &http.Client{Timeout: 10 * time.Second},",
			"add 0 23|\t\tHTTP: NewRetryingClient(&http.Client{Timeout: 10 * time.Second}, RetryConfig{",
			"add 0 24|\t\t\tMaxAttempts: 4,",
			"add 0 25|\t\t\tBaseDelay:   200 * time.Millisecond,",
			"add 0 26|\t\t\tMaxDelay:    5 * time.Second,",
			"add 0 27|\t\t}),",
			"ctx 24 28|\t\tBaseURL: baseURL,",
			"ctx 25 29|\t}",
			"ctx 26 30|}",
		),
		hunk("@@ -33,7 +37,7 @@ func (c *Client) GetJSON(ctx context.Context, path string, out any) error {",
			"ctx 33 37|\tif err != nil {",
			"ctx 34 38|\t\treturn err",
			"ctx 35 39|\t}",
			"del 36 0|\tresp, err := c.HTTP.Do(req)",
			"add 0 40|\tresp, err := c.HTTP.Do(req) // retried on 5xx",
			"ctx 37 41|\tif err != nil {",
			"ctx 38 42|\t\treturn err",
			"ctx 39 43|\t}",
		),
	}
	sync := []Hunk{
		hunk("@@ -18,7 +18,9 @@ func main() {",
			"ctx 18 18|\tbody, _ := json.Marshal(batch)",
			"ctx 19 19|\treq, _ := http.NewRequest(http.MethodPost, *target+\"/v1/sync\", bytes.NewReader(body))",
			"ctx 20 20|\treq.Header.Set(\"Content-Type\", \"application/json\")",
			"del 21 0|\tresp, err := http.DefaultClient.Do(req)",
			"add 0 21|\tclient := fetch.NewRetryingClient(http.DefaultClient, fetch.RetryConfig{MaxAttempts: 3,",
			"add 0 22|\t\tBaseDelay: 500 * time.Millisecond, MaxDelay: 10 * time.Second})",
			"add 0 23|\tresp, err := client.Do(req)",
			"ctx 22 24|\tif err != nil {",
			"ctx 23 25|\t\tlog.Fatal(err)",
			"ctx 24 26|\t}",
		),
	}
	fa, fd := count(fetch)
	sa, sd := count(sync)
	return []File{
		addedFile("internal/fetch/retry.go", retryGo),
		addedFile("internal/fetch/backoff.go", backoffGo),
		{Path: "internal/fetch/fetch.go", Status: "modified", Additions: fa, Deletions: fd, Hunks: fetch},
		addedFile("internal/fetch/retry_test.go", retryTestGo),
		{Path: "cmd/sync/main.go", Status: "modified", Additions: sa, Deletions: sd, Hunks: sync},
		{Path: "go.sum", Status: "modified", Additions: 2, TooLarge: true, Hunks: []Hunk{}},
		{Path: "docs/retry-flow.png", Status: "added", Binary: true, Hunks: []Hunk{}},
	}
}

// A PR template, as most repos have: the HTML comments must not show.
const prBody = "<!-- Describe your change. Link the issue it fixes. -->\n" +
	"Upstream ledger API returns sporadic 502s during deploys. This adds a `RetryingClient` with exponential backoff and wires it into `fetch.Client` and the `sync` command.\n\n" +
	"## Changes\n\n" +
	"| Where | What |\n|---|---|\n| `internal/fetch/retry.go` | the client and its backoff strategy |\n| `cmd/sync/main.go` | uses it for the ledger POST |\n\n" +
	"## Testing\n\n" +
	"- `go test ./internal/fetch/`\n  - covers 5xx then success\n  - not yet: 429, timeouts\n- Ran `sync` against staging during a deploy.\n\n" +
	"<!-- Checklist: tests, docs, changelog -->"

const mapAnswer = "Three parts:\n\n1. **`retry.go`**: a `RetryingClient` wrapping `http.Client`, plus a pluggable `BackoffStrategy` and a factory for it.\n2. **`backoff.go`**: exponential backoff with full jitter.\n3. **Wiring**: `fetch.Client` (GET only) and `cmd/sync` (a **POST** with a JSON body) now use it.\n\nWhere I'd focus:\n- Retrying the `POST` in `cmd/sync/main.go`. Is it idempotent, and is the body re-sent?\n- The single test only covers *5xx then success*.\n- One real bug in `backoff.go` (logged as a draft)."

const randBugBody = "`rand.Int64N` panics when its argument is 0, which happens if `BaseDelay` is left unset (`0 << attempt == 0`, then `d = b.max`, which may also be 0). Guard with `if d <= 0 { return 0 }` before calling it."

// The scripted answer to a first question about some lines. It includes
// markup that must stay inert (an HTML tag and a javascript: link).
const linesAnswer = "No. Four gaps, most serious first:\n\n" +
	"1. **Request body isn't re-sent.** `req` is reused on every attempt, so after the first try the body reader is drained and attempts 2+ send an *empty body* (the POST in `cmd/sync/main.go:23` hits this).\n" +
	"2. **429 isn't handled.** `429 Too Many Requests` is `< 500`, so it's returned as success and `Retry-After` is ignored.\n" +
	"3. **Response bodies leak.** On a retry the previous `resp.Body` is never closed.\n" +
	"4. **Context is ignored.** `time.Sleep` doesn't watch `req.Context()`.\n\n" +
	"A fix for the first one:\n\n```go\nif req.GetBody != nil {\n\tbody, err := req.GetBody()\n\tif err != nil {\n\t\treturn nil, err\n\t}\n\treq.Body = body\n}\n```\n\n" +
	"See [net/http Request.GetBody](https://pkg.go.dev/net/http#Request) for details. Not a link: [click me](javascript:alert(1)) and <img src=x onerror=alert(1)>.\n\n" +
	"I ran the tests: `TestRetryOn5xx` passes, but it only covers the happy path."

// followupIntro is written before the follow-up's tool call, followupAnswer after it.
const followupIntro = "Let me check how the body is built."

const followupAnswer = "Yes: rebuild the body with `req.GetBody()` before each retry, and only retry when it's non-nil. `http.NewRequest` sets `GetBody` for `bytes.Reader` bodies, so `cmd/sync` needs no change."

const prAnswer = "The PR is small and focused: one new type, its backoff helper and two call sites. The riskiest part is retrying a **POST** in `cmd/sync`."

// DocPath is the Markdown document Options.WithDoc adds to the PR.
const DocPath = "docs/RETRIES.md"

const docOld = `# Retries

The fetch client retries transient failures.

## When it retries

- 5xx responses from the upstream

## Backoff

Delays double after each attempt.

| Setting | Default |
|---|---|
| MaxAttempts | 3 |
| BaseDelay | 200ms |
`

const docNew = `# Retries

The fetch client retries transient failures.

## When it retries

- 5xx responses from the upstream
- Network errors, such as a reset connection
- [x] Covered by tests
- [ ] Context cancellation

## Backoff

Delays grow exponentially with full jitter, capped at ` + "`MaxDelay`" + `.

| Setting | Default |
|---|---|
| MaxAttempts | 4 |
| BaseDelay | 200ms |

> Requests with a body are retried only when ` + "`GetBody`" + ` is set.

![Retry flow](retry-flow.png)
`

// docFile diffs docOld and docNew into one hunk (a small LCS line diff).
func docFile() File {
	a := strings.Split(strings.TrimSuffix(docOld, "\n"), "\n")
	b := strings.Split(strings.TrimSuffix(docNew, "\n"), "\n")
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	h := Hunk{Header: fmt.Sprintf("@@ -1,%d +1,%d @@", len(a), len(b))}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			h.Lines = append(h.Lines, Line{K: "ctx", O: i + 1, N: j + 1, T: a[i]})
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || lcs[i+1][j] >= lcs[i][j+1]):
			// Removals before additions, as git prints them.
			h.Lines = append(h.Lines, Line{K: "del", O: i + 1, T: a[i]})
			i++
		default:
			h.Lines = append(h.Lines, Line{K: "add", N: j + 1, T: b[j]})
			j++
		}
	}
	ad, de := count([]Hunk{h})
	return File{Path: DocPath, Status: "modified", Additions: ad, Deletions: de, Hunks: []Hunk{h}}
}

// docImagePNG is a small diagram-like PNG for the document's image.
func docImagePNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 240, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 240; x++ {
			c := color.RGBA{0x24, 0x27, 0x30, 0xff}
			if (x/80)%2 == 0 && y > 25 && y < 65 && x%80 > 10 && x%80 < 70 {
				c = color.RGBA{0x6c, 0x6f, 0xf0, 0xff}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

const designAnswer = "Sent the design overview: a new `RetryingClient` with a pluggable backoff, wired into `fetch.Client` and `cmd/sync`. Ask me about any part of it."

// lineOf is the 1-based line of src that starts with prefix (after
// indentation), or 0.
func lineOf(src, prefix string) int {
	for i, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, "\t "), prefix) {
			return i + 1
		}
	}
	return 0
}

// fixtureDesign is the scripted design overview of the fixture PR. Lines are
// looked up in the fixture code, so they stay right if it changes.
func fixtureDesign(files []File) *DesignReport {
	item := func(kind, name, change, path string, line int, sig, note string) DesignItem {
		return DesignItem{Kind: kind, Name: name, Change: change, Path: path, Line: line, Side: "RIGHT", Signature: sig, Note: note}
	}
	const retry, backoff, fetch, sync = "internal/fetch/retry.go", "internal/fetch/backoff.go", "internal/fetch/fetch.go", "cmd/sync/main.go"
	at := func(prefix string) int { return lineOf(retryGo, prefix) }
	step := func(label, path string, line int) DesignStep {
		return DesignStep{Label: label, Path: path, Line: line, Side: "RIGHT"}
	}
	getJSON := item("function", "(*Client).GetJSON", "changed", fetch, 33, "", "Its body now goes through the retrying client.")
	getJSON.Unanchored = true // line 33 isn't in the diff
	removed := item("other", "http.DefaultClient.Do", "removed", sync, 21, "", "Replaced by a `RetryingClient` with 3 attempts.")
	removed.Side = "LEFT"
	d := &DesignReport{
		Summary: "Adds a `RetryingClient` in `internal/fetch` that wraps `*http.Client` and retries network errors and 5xx responses with exponential backoff. " +
			"`fetch.Client` now holds a `*RetryingClient` instead of an `*http.Client`, and `cmd/sync` builds one for its ledger POST. " +
			"The backoff is pluggable through a strategy interface and a factory for it.",
		Items: []DesignItem{
			item("type", "RetryingClient", "added", retry, at("type RetryingClient"), "type RetryingClient struct { http *http.Client; cfg RetryConfig; backoff BackoffStrategy }", "Wraps an `*http.Client`; built once per caller."),
			item("type", "RetryConfig", "added", retry, at("type RetryConfig"), "type RetryConfig struct { MaxAttempts int; BaseDelay, MaxDelay time.Duration; Factory BackoffStrategyFactory }", "Zero values aren't defaulted: `MaxAttempts: 0` sends no request at all."),
			item("type", "exponentialBackoff", "added", backoff, lineOf(backoffGo, "type exponentialBackoff"), "type exponentialBackoff struct { base, max time.Duration }", ""),
			item("type", "Client", "changed", fetch, 15, "HTTP *RetryingClient", "The `HTTP` field changes type from `*http.Client`, so code that sets it must change too."),
			item("interface", "BackoffStrategy", "added", retry, at("type BackoffStrategy interface"), "Next(attempt int) time.Duration", ""),
			item("interface", "BackoffStrategyFactory", "added", retry, at("type BackoffStrategyFactory interface"), "New(cfg RetryConfig) BackoffStrategy", "One implementation, `defaultBackoffFactory`."),
			item("function", "NewRetryingClient", "added", retry, at("func NewRetryingClient"), "func NewRetryingClient(c *http.Client, cfg RetryConfig) *RetryingClient", ""),
			item("function", "(*RetryingClient).Do", "added", retry, at("func (c *RetryingClient) Do"), "func (c *RetryingClient) Do(req *http.Request) (*http.Response, error)", "Same shape as `http.Client.Do`, but it isn't an `http.RoundTripper`."),
			item("function", "shouldRetry", "added", retry, at("func shouldRetry"), "func shouldRetry(resp *http.Response, err error) bool", "Not called; `Do` repeats its logic inline."),
			item("function", "New", "changed", fetch, 21, "", "Builds the `RetryingClient` with 4 attempts, 200ms to 5s."),
			getJSON,
			removed,
		},
		Flow: []DesignStep{
			step("`sync`'s `main` builds a `RetryingClient` (3 attempts)", sync, 21),
			step("`client.Do(req)` sends the ledger POST", sync, 23),
			step("`RetryingClient.Do` loops up to `MaxAttempts`, reusing `req`", retry, at("for attempt := 0")),
			step("`backoff.Next(attempt)` picks the delay", retry, at("time.Sleep(c.backoff.Next(attempt))")),
			step("`exponentialBackoff.Next`: `base << attempt` with full jitter", backoff, lineOf(backoffGo, "func (b *exponentialBackoff) Next")),
			{Label: "`ledger.Handler` receives the batch", Path: "internal/ledger/handler.go", Line: 40, Side: "RIGHT", Unanchored: true},
		},
		Concerns: []string{
			"`BackoffStrategyFactory` has one implementation and one caller; it adds a layer between `RetryConfig` and the backoff (`internal/fetch/retry.go:" + fmt.Sprint(at("type BackoffStrategyFactory interface")) + "`).",
			"`shouldRetry` (`internal/fetch/retry.go:" + fmt.Sprint(at("func shouldRetry")) + "`) isn't called; `Do` repeats its condition inline.",
			"`fetch.Client` exposes the concrete `*RetryingClient` in an exported field, so callers depend on the retry type rather than an interface (`internal/fetch/fetch.go:16`).",
		},
	}
	// Drop items for files a test removed from the diff.
	in := map[string]bool{}
	for _, f := range files {
		in[f.Path] = true
	}
	kept := d.Items[:0]
	for _, it := range d.Items {
		if in[it.Path] {
			kept = append(kept, it)
		}
	}
	d.Items = kept
	return d
}

// LintPath is the linter settings file Options.WithClutter adds to the PR.
const LintPath = ".golangci.yml"

const lintYml = `version: "2"
run:
  timeout: 5m
linters:
  enable:
    - errcheck
    - govet
    - staticcheck
    - unused
  settings:
    errcheck:
      check-type-assertions: true`

// clutterFiles are files reviewers often hide: linter settings and a changelog.
func clutterFiles() []File {
	return []File{
		addedFile(LintPath, lintYml),
		{Path: "CHANGELOG.md", Status: "modified", Additions: 2, Hunks: []Hunk{hunk("@@ -1,3 +1,5 @@",
			"ctx 1 1|# Changelog",
			"ctx 2 2|",
			"add 0 3|## Unreleased",
			"add 0 4|- The fetch client retries 5xx responses with backoff.",
			"ctx 3 5|## 1.4.0",
		)}},
	}
}
