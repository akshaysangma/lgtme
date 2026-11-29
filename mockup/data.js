// Fake data for the LGTMe mockup. Nothing here talks to GitHub or Claude.
window.MOCK = (() => {
  const people = {
    "akshaysangma": { color: "#8957e5", init: "AS" },
    "priya-k": { color: "#1f883d", init: "PK" },
    "dmitri": { color: "#bf3989", init: "DM" },
    "lena-w": { color: "#0969da", init: "LW" },
    "tomh": { color: "#9a6700", init: "TH" },
    "renovate[bot]": { color: "#1a7f37", init: "R" },
    "sam-o": { color: "#cf222e", init: "SO" },
  };

  const checks = (spec) => spec.map(([name, state, dur]) => ({ name, state, dur }));
  const okChecks = checks([
    ["ci / build (go 1.27)", "success", "1m 12s"],
    ["ci / vet", "success", "38s"],
    ["ci / test -race", "success", "2m 03s"],
    ["ci / golangci-lint", "success", "54s"],
    ["CodeQL / analyze (go)", "success", "3m 40s"],
    ["codecov/patch", "success", ""],
    ["codecov/project", "success", ""],
    ["license/cla", "success", ""],
    ["deploy-preview", "success", "1m 51s"],
  ]);

  const dashboard = {
    review: [
      {
        id: "acme/payments#482", repo: "acme/payments", num: 482,
        title: "Add retrying HTTP client for upstream fetches",
        author: "priya-k", updated: "2h ago", add: 165, del: 4, files: 5,
        ci: "success", checks: okChecks,
        decision: "REVIEW_REQUIRED",
        reviewers: [["akshaysangma", "PENDING"], ["dmitri", "COMMENTED"]],
        lgtme: { questions: 2, drafts: 2, last: "2 days ago" },
        open: true,
      },
      {
        id: "acme/web#1290", repo: "acme/web", num: 1290,
        title: "Migrate session store from Postgres to Redis",
        author: "tomh", updated: "5h ago", add: 412, del: 230, files: 14,
        ci: "failure", checks: checks([
          ["ci / unit", "success", "3m 10s"],
          ["ci / integration (redis 7)", "failure", "6m 02s"],
          ["ci / e2e checkout", "failure", "9m 47s"],
          ["ci / lint", "success", "1m 05s"],
          ["deploy-preview", "success", "2m 20s"],
        ]),
        decision: "CHANGES_REQUESTED",
        reviewers: [["lena-w", "CHANGES_REQUESTED"], ["akshaysangma", "PENDING"]],
        lgtme: null,
      },
      {
        id: "acme/infra#77", repo: "acme/infra", num: 77,
        title: "Bump hashicorp/aws provider to 6.4",
        author: "renovate[bot]", updated: "30m ago", add: 18, del: 18, files: 3,
        ci: "pending", checks: checks([
          ["terraform / fmt", "success", "12s"],
          ["terraform / validate", "success", "41s"],
          ["terraform / plan (staging)", "pending", ""],
          ["terraform / plan (prod)", "pending", ""],
        ]),
        decision: "REVIEW_REQUIRED",
        reviewers: [["akshaysangma", "PENDING"]],
        lgtme: null,
      },
    ],
    mine: [
      {
        id: "acme/payments#479", repo: "acme/payments", num: 479,
        title: "Idempotency keys for refund requests",
        author: "akshaysangma", updated: "1d ago", add: 233, del: 41, files: 8,
        ci: "success", checks: okChecks.slice(0, 6), decision: "APPROVED", mergeable: true,
        reviewers: [["priya-k", "APPROVED"], ["dmitri", "APPROVED"]], lgtme: null,
      },
      {
        id: "akshaysangma/lgtme-sandbox#2", repo: "akshaysangma/lgtme-sandbox", num: 2,
        title: "Parse sync config from environment",
        author: "akshaysangma", updated: "3h ago", add: 64, del: 2, files: 3,
        ci: "failure", checks: checks([
          ["ci / test", "failure", "41s"],
        ]),
        decision: "REVIEW_REQUIRED", reviewers: [["sam-o", "PENDING"]], lgtme: null,
      },
      {
        id: "acme/web#1288", repo: "acme/web", num: 1288,
        title: "Fix flaky checkout e2e test", draft: true,
        author: "akshaysangma", updated: "4d ago", add: 12, del: 30, files: 2,
        ci: "success", checks: okChecks.slice(0, 4), decision: "", reviewers: [], lgtme: null,
      },
      {
        id: "acme/payments#471", repo: "acme/payments", num: 471,
        title: "Expose ledger reconciliation metrics",
        author: "akshaysangma", updated: "6h ago", add: 98, del: 7, files: 4,
        ci: "success", checks: okChecks.slice(0, 5), decision: "CHANGES_REQUESTED",
        reviewers: [["priya-k", "CHANGES_REQUESTED"], ["lena-w", "APPROVED"]], lgtme: null,
      },
    ],
    reviewed: [
      {
        id: "acme/web#1275", repo: "acme/web", num: 1275,
        title: "Rate limit the login endpoint",
        author: "lena-w", updated: "20m ago", add: 140, del: 12, files: 6, newCommits: 2,
        ci: "success", checks: okChecks.slice(0, 5), decision: "APPROVED",
        reviewers: [["akshaysangma", "APPROVED"], ["tomh", "APPROVED"]],
        lgtme: { questions: 6, drafts: 0, last: "yesterday" },
      },
      {
        id: "acme/infra#70", repo: "acme/infra", num: 70,
        title: "Add staging WAF rules",
        author: "sam-o", updated: "1d ago", add: 61, del: 3, files: 2,
        ci: "success", checks: okChecks.slice(0, 3), decision: "CHANGES_REQUESTED",
        reviewers: [["akshaysangma", "CHANGES_REQUESTED"]],
        lgtme: { questions: 3, drafts: 0, last: "3 days ago" },
      },
    ],
  };

  // ---- PR acme/payments#482 ----
  const lines = (s) => s.replace(/^\n/, "").replace(/\n$/, "").split("\n");
  const added = (src) => [{ header: null, rows: lines(src).map((s, i) => ({ t: "add", n: i + 1, s })) }];

  const retryGo = `
package fetch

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
}
`;

  const backoffGo = `
package fetch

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
}
`;

  const retryTestGo = `
package fetch

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryOn5xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte(\`{}\`))
	}))
	defer srv.Close()

	c := NewRetryingClient(srv.Client(), RetryConfig{MaxAttempts: 4, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond})
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || calls.Load() != 3 {
		t.Fatalf("status %d after %d calls", resp.StatusCode, calls.Load())
	}
}
`;

  const fetchGoHunks = [
    {
      header: "@@ -14,13 +14,17 @@ import (",
      rows: [
        { t: "ctx", o: 14, n: 14, s: "// Client fetches JSON documents." },
        { t: "ctx", o: 15, n: 15, s: "type Client struct {" },
        { t: "del", o: 16, s: "\tHTTP    *http.Client" },
        { t: "add", n: 16, s: "\tHTTP    *RetryingClient" },
        { t: "ctx", o: 17, n: 17, s: "\tBaseURL string" },
        { t: "ctx", o: 18, n: 18, s: "}" },
        { t: "ctx", o: 19, n: 19, s: "" },
        { t: "ctx", o: 20, n: 20, s: "// New returns a Client with sensible defaults." },
        { t: "ctx", o: 21, n: 21, s: "func New(baseURL string) *Client {" },
        { t: "ctx", o: 22, n: 22, s: "\treturn &Client{" },
        { t: "del", o: 23, s: "\t\tHTTP:    &http.Client{Timeout: 10 * time.Second}," },
        { t: "add", n: 23, s: "\t\tHTTP: NewRetryingClient(&http.Client{Timeout: 10 * time.Second}, RetryConfig{" },
        { t: "add", n: 24, s: "\t\t\tMaxAttempts: 4," },
        { t: "add", n: 25, s: "\t\t\tBaseDelay:   200 * time.Millisecond," },
        { t: "add", n: 26, s: "\t\t\tMaxDelay:    5 * time.Second," },
        { t: "add", n: 27, s: "\t\t})," },
        { t: "ctx", o: 24, n: 28, s: "\t\tBaseURL: baseURL," },
        { t: "ctx", o: 25, n: 29, s: "\t}" },
        { t: "ctx", o: 26, n: 30, s: "}" },
      ],
    },
    {
      header: "@@ -33,7 +37,7 @@ func (c *Client) GetJSON(ctx context.Context, path string, out any) error {",
      rows: [
        { t: "ctx", o: 33, n: 37, s: "\tif err != nil {" },
        { t: "ctx", o: 34, n: 38, s: "\t\treturn err" },
        { t: "ctx", o: 35, n: 39, s: "\t}" },
        { t: "del", o: 36, s: "\tresp, err := c.HTTP.Do(req)" },
        { t: "add", n: 40, s: "\tresp, err := c.HTTP.Do(req) // retried on 5xx" },
        { t: "ctx", o: 37, n: 41, s: "\tif err != nil {" },
        { t: "ctx", o: 38, n: 42, s: "\t\treturn err" },
        { t: "ctx", o: 39, n: 43, s: "\t}" },
      ],
    },
  ];

  const syncMainHunks = [
    {
      header: "@@ -18,7 +18,9 @@ func main() {",
      rows: [
        { t: "ctx", o: 18, n: 18, s: "\tbody, _ := json.Marshal(batch)" },
        { t: "ctx", o: 19, n: 19, s: "\treq, _ := http.NewRequest(http.MethodPost, *target+\"/v1/sync\", bytes.NewReader(body))" },
        { t: "ctx", o: 20, n: 20, s: "\treq.Header.Set(\"Content-Type\", \"application/json\")" },
        { t: "del", o: 21, s: "\tresp, err := http.DefaultClient.Do(req)" },
        { t: "add", n: 21, s: "\tclient := fetch.NewRetryingClient(http.DefaultClient, fetch.RetryConfig{MaxAttempts: 3," },
        { t: "add", n: 22, s: "\t\tBaseDelay: 500 * time.Millisecond, MaxDelay: 10 * time.Second})" },
        { t: "add", n: 23, s: "\tresp, err := client.Do(req)" },
        { t: "ctx", o: 22, n: 24, s: "\tif err != nil {" },
        { t: "ctx", o: 23, n: 25, s: "\t\tlog.Fatal(err)" },
        { t: "ctx", o: 24, n: 26, s: "\t}" },
      ],
    },
  ];

  const pr482 = {
    id: "acme/payments#482", repo: "acme/payments", num: 482,
    title: "Add retrying HTTP client for upstream fetches",
    author: "priya-k", base: "main", head: "priya/retrying-fetch", headSha: "9c41e7a",
    body: "Upstream ledger API returns sporadic 502s during deploys. This adds a `RetryingClient` with exponential backoff and wires it into `fetch.Client` and the `sync` command.",
    ci: "success", checks: okChecks, decision: "REVIEW_REQUIRED",
    reviewers: [["akshaysangma", "PENDING"], ["dmitri", "COMMENTED"]],
    session: { id: "7f3a9c2e-51b4-4d0e-9a1c-2b8d4e6f0a13", model: "Opus 5.5", mode: "read-only", resumed: true },
    files: [
      { path: "internal/fetch/retry.go", status: "added", hunks: added(retryGo) },
      { path: "internal/fetch/backoff.go", status: "added", hunks: added(backoffGo) },
      { path: "internal/fetch/fetch.go", status: "modified", hunks: fetchGoHunks },
      { path: "internal/fetch/retry_test.go", status: "added", hunks: added(retryTestGo) },
      { path: "cmd/sync/main.go", status: "modified", hunks: syncMainHunks },
      {
        path: "go.sum", status: "modified", generated: true,
        hunks: [{
          header: "@@ -12,6 +12,8 @@",
          rows: [
            { t: "ctx", o: 12, n: 12, s: "golang.org/x/net v0.42.0 h1:jzkYrhi3YQWD6MLBJcsklgQsoAcw89EcZbJw8Z614hs=" },
            { t: "add", n: 13, s: "golang.org/x/time v0.12.0 h1:ScB/8o8olJvc+CQPWrK3fPZNfh7qgwCrY0zJmoEQLSE=" },
            { t: "add", n: 14, s: "golang.org/x/time v0.12.0/go.mod h1:CDIdPxbZBQxdj6cxyCIdrNogrJKMJ7pr37NYpMcMDSg=" },
            { t: "ctx", o: 13, n: 15, s: "golang.org/x/net v0.42.0/go.mod h1:FF1RA5d3u7nAYA4z2TkclSCKh68eSXtiFwcWQpPXdt8=" },
          ],
        }],
      },
    ],
    threads: [
      {
        path: "internal/fetch/backoff.go", line: 15, side: "RIGHT",
        items: [
          { who: "dmitri", when: "1d ago", body: "`b.base << attempt` overflows for large attempts. The `d <= 0` check catches it, but a comment would help the next reader." },
          { who: "priya-k", when: "1d ago", body: "Good call, will add one." },
        ],
      },
    ],
    drafts: [
      {
        id: 1, path: "internal/fetch/backoff.go", side: "RIGHT", start: 19, end: 19, severity: "major", source: "claude",
        body: "`rand.Int64N` panics when its argument is 0, which happens if `BaseDelay` is left unset (`0 << attempt == 0`, then `d = b.max`, which may also be 0). Guard with `if d <= 0 { return 0 }` before calling it.",
        created: "Nov 25",
      },
      {
        id: 2, path: "internal/fetch/fetch.go", side: "RIGHT", start: 51, end: 51, severity: "nit", source: "you",
        body: "Consider `dec.DisallowUnknownFields()` here so upstream schema drift fails loudly instead of silently dropping fields.",
        created: "Nov 25", outsideDiff: true,
      },
    ],
    history: [
      { day: "Tue, Nov 25" },
      { role: "user", text: "Give me a quick map of this PR before I dive in.", scope: "Whole PR" },
      {
        role: "claude",
        tools: [
          ["Bash", "git diff --stat origin/main...HEAD", "5 files changed, 165 insertions(+), 4 deletions(-)"],
          ["Read", "internal/fetch/retry.go", "72 lines"],
          ["Read", "internal/fetch/backoff.go", "20 lines"],
          ["Grep", "NewRetryingClient", "2 call sites"],
        ],
        text: "Three parts:\n\n1. **`retry.go`**: a `RetryingClient` wrapping `http.Client`, plus a pluggable `BackoffStrategy` and a factory for it.\n2. **`backoff.go`**: exponential backoff with full jitter.\n3. **Wiring**: `fetch.Client` (GET only) and `cmd/sync` (a **POST** with a JSON body) now use it.\n\nWhere I'd focus:\n- Retrying the `POST` in [cmd/sync/main.go:23](#loc:cmd/sync/main.go:23). Is it idempotent, and is the body re-sent?\n- The single test only covers *5xx then success*.\n- One real bug in `backoff.go` (logged as a draft).",
        findings: [1],
        cost: "$0.21 · 38s",
      },
    ],
  };

  // Scripted answers for the guided demo. Matched by quick-prompt kind and selection overlap.
  const scripts = [
    {
      kind: "necessary", path: "internal/fetch/retry.go", from: 66, to: 72,
      tools: [
        ["Grep", "shouldRetry", "1 match: retry.go:67 (definition only)"],
        ["Read", "internal/fetch/retry.go:48-72", "25 lines"],
      ],
      text: "**Not as written: `shouldRetry` is dead code.** The definition is its only match in the repo.\n\n`Do` repeats the same check inline at [retry.go:53](#loc:internal/fetch/retry.go:53) (`err == nil && resp.StatusCode < 500`). Two copies of the retry policy will drift apart.\n\nI wouldn't delete it, though. Have `Do` **call** it. You'll need one place to grow the policy anyway (429s, see the error-handling question), and a standalone function is easy to table-test.",
      findings: [
        { path: "internal/fetch/retry.go", start: 67, end: 72, severity: "minor", body: "`shouldRetry` is never called. `Do` duplicates the same condition inline at L53. Suggest having `Do` use `shouldRetry` so the retry policy lives in one place, and add a small table test for it." },
      ],
      cost: "$0.04 · 9s",
    },
    {
      kind: "overengineered", path: "internal/fetch/retry.go", from: 9, to: 46,
      tools: [
        ["Grep", "BackoffStrategy|Factory", "6 matches, all in internal/fetch/retry.go"],
        ["Grep", "RetryConfig{", "3 matches: fetch.go:23, cmd/sync/main.go:21, retry_test.go:22"],
      ],
      text: "**Yes, the factory layer is.** Nothing outside this file implements `BackoffStrategy` or sets `RetryConfig.Factory`, and all 3 call sites use the default.\n\nThat leaves two interfaces and a struct (`BackoffStrategyFactory`, `defaultBackoffFactory`, plus the `Factory` field) to build **one** concrete type. Simpler and just as testable:\n\n```go\ntype RetryConfig struct {\n\tMaxAttempts int\n\tBaseDelay   time.Duration\n\tMaxDelay    time.Duration\n}\n```\n\nThen build `exponentialBackoff` directly in `NewRetryingClient`. If a second strategy ever shows up, a `Backoff func(attempt int) time.Duration` field is enough. `BackoffStrategy` itself is fine to keep for tests.",
      findings: [
        { path: "internal/fetch/retry.go", start: 14, end: 23, severity: "minor", body: "`BackoffStrategyFactory` / `defaultBackoffFactory` / `RetryConfig.Factory` add indirection with a single implementation and no callers overriding it. Suggest constructing `exponentialBackoff` directly in `NewRetryingClient` (or a `Backoff func(int) time.Duration` field if pluggability is needed later)." },
      ],
      cost: "$0.06 · 12s",
    },
    {
      kind: "errors", path: "internal/fetch/retry.go", from: 48, to: 64,
      tools: [
        ["Read", "internal/fetch/retry.go:48-64", "17 lines"],
        ["Grep", "\\.Do\\(", "2 callers: fetch.go:40 (GET), cmd/sync/main.go:23 (POST + body)"],
        ["Read", "cmd/sync/main.go:15-26", "12 lines"],
        ["Bash", "go test ./internal/fetch/ -run Retry -v", "ok  internal/fetch 0.41s (1 test: TestRetryOn5xx)", "perm"],
      ],
      text: "No. Four gaps, most serious first:\n\n1. **Request body isn't re-sent.** `req` is reused on every attempt. `cmd/sync` POSTs a JSON body, so after the first try the body reader is drained and attempts 2+ send an **empty body**. Rebuild it with `req.GetBody()` each attempt, or only retry idempotent methods.\n2. **429 isn't handled.** `429 Too Many Requests` is `< 500`, so it's returned as success, and `Retry-After` is ignored. That's usually the *main* reason to retry an upstream.\n3. **Response bodies leak.** On a 5xx retry the previous `resp.Body` is never drained and closed, so each retry ties up a connection.\n4. **Context is ignored.** `time.Sleep` doesn't watch `req.Context()`, so a cancelled request still waits out the full backoff.\n\nI ran the tests: the only test, `TestRetryOn5xx`, passes, but it covers the happy *5xx then 200* path and none of these.",
      findings: [
        { path: "internal/fetch/retry.go", start: 52, end: 53, severity: "blocker", body: "`req` is reused across attempts, so its body is consumed on the first try. `cmd/sync` POSTs JSON, so retries send an empty body. Recreate the body per attempt via `req.GetBody()` (and fail fast if it's nil), or restrict retries to idempotent methods." },
        { path: "internal/fetch/retry.go", start: 53, end: 55, severity: "major", body: "`429 Too Many Requests` is treated as success and `Retry-After` is ignored. Suggest retrying 429 (and honouring `Retry-After`, capped at `MaxDelay`)." },
        { path: "internal/fetch/retry.go", start: 56, end: 61, severity: "major", body: "The body of a failed response is never closed before retrying, which leaks connections under sustained 5xx. `io.Copy(io.Discard, resp.Body); resp.Body.Close()` before sleeping." },
        { path: "internal/fetch/retry.go", start: 61, end: 61, severity: "minor", body: "`time.Sleep` ignores cancellation. Use a timer and `select` on `req.Context().Done()` so cancelled requests return promptly." },
      ],
      cost: "$0.11 · 24s",
    },
  ];

  // Follow-up in the error-handling thread (any question).
  const followupFix = {
    tools: [["Read", "internal/fetch/retry.go:48-72", "25 lines"]],
    text: "Here's `Do` with all four fixed. It reuses `shouldRetry` (which now covers 429), so the policy lives in one place:\n\n```go\nfunc (c *RetryingClient) Do(req *http.Request) (*http.Response, error) {\n\tctx := req.Context()\n\tvar lastErr error\n\tfor attempt := 0; attempt < c.cfg.MaxAttempts; attempt++ {\n\t\tif attempt > 0 && req.Body != nil {\n\t\t\tif req.GetBody == nil {\n\t\t\t\treturn nil, lastErr // body can't be replayed\n\t\t\t}\n\t\t\tbody, err := req.GetBody()\n\t\t\tif err != nil {\n\t\t\t\treturn nil, err\n\t\t\t}\n\t\t\treq.Body = body\n\t\t}\n\t\tresp, err := c.http.Do(req)\n\t\tif !shouldRetry(resp, err) {\n\t\t\treturn resp, err\n\t\t}\n\t\twait := c.backoff.Next(attempt)\n\t\tif err != nil {\n\t\t\tlastErr = err\n\t\t} else {\n\t\t\tlastErr = errors.New(resp.Status)\n\t\t\twait = max(wait, retryAfter(resp, c.cfg.MaxDelay))\n\t\t\tio.Copy(io.Discard, resp.Body)\n\t\t\tresp.Body.Close()\n\t\t}\n\t\tselect {\n\t\tcase <-ctx.Done():\n\t\t\treturn nil, ctx.Err()\n\t\tcase <-time.After(wait):\n\t\t}\n\t}\n\treturn nil, lastErr\n}\n```\n\n`http.NewRequest` sets `GetBody` automatically for `bytes.Reader` bodies, so `cmd/sync` needs no change. Want me to add table tests for 429, body replay and cancellation?",
    findings: [],
    cost: "$0.05 · 11s",
  };

  const quick = [
    { kind: "necessary", label: "Is this necessary?", prompt: "Is this code necessary? Is it used, and could it be removed or simplified?" },
    { kind: "overengineered", label: "Overengineered?", prompt: "Is this overengineered for what the PR needs? What would the simplest correct version look like?" },
    { kind: "errors", label: "Error cases covered?", prompt: "Are all the error cases and status codes handled correctly here?" },
    { kind: "tests", label: "Tested?", prompt: "Do the tests in this PR actually cover this code? What's missing?" },
    { kind: "security", label: "Security risk?", prompt: "Is there any security or data-safety risk in this code?" },
    { kind: "simpler", label: "Simpler alternative?", prompt: "Is there a simpler or more idiomatic way to write this?" },
  ];

  return { people, dashboard, prs: { "acme/payments#482": pr482 }, scripts, followupFix, quick, viewer: "akshaysangma" };
})();
