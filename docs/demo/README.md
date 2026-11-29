# Demo recordings and screenshots

Real recordings of LGTMe (Claude Code, GitHub, the private sandbox repo), made
by `web/e2e/demo_test.go` and encoded with `scripts/demo-encode.sh`. The GIFs
are sped up; nothing is generated or edited. `review.gif` and `permission.gif`
use the haiku model on sandbox PR #1; `split.gif` and `rendered.gif` use sonnet
on sandbox PR #4, which changes `internal/fetch/fetch.go` and `docs/FETCH.md`
(with a diagram).

| File | What it shows |
|---|---|
| `review.gif` | Select lines → Ask AI → streamed answer → add the finding to drafts → submit a Comment review → Posted |
| `permission.gif` | The agent asks to run the PR's tests; the full command is shown with "Runs code from this PR"; Allow once; the result |
| `split.gif` | Turn on the split view → drag over removed lines on the old side → Ask AI → the answer, anchored "L38 (old)–L40 (old)" |
| `rendered.gif` | Show a Markdown file rendered → its image, changed blocks and removed text → select a changed paragraph → Ask AI → the answer under it |
| `01-dark-overview.png`, `04-light-overview.png` | The PR page |
| `02-dark-answer.png`, `05-light-answer.png` | An answer about a design question, with findings |
| `03-dark-permission.png`, `06-light-permission.png` | After an allowed test run |
| `07-dark-ask.png` | Asking about selected lines |
| `08-dark-drafts.png` | The drafts drawer |
| `09-dark-submit.png` | The submit dialog (own PR: Comment only; unedited AI text warning) |
| `10-dark-split.png` | The split view with a thread about removed lines |
| `11-dark-rendered.png` | A Markdown file rendered: added blocks, an image from the PR, removed text opened |

To record again (it posts a review, so use a PR you own):

```sh
go test -c -tags e2e,demo -o /tmp/demo.test ./web/e2e/
LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#1) LGTME_DEMO_OUT=/tmp/demo \
  LGTME_CHROME=/path/to/chrome-headless-shell /tmp/demo.test -test.run '^TestDemoReview$'
scripts/demo-encode.sh /tmp/demo/review /tmp/demo/review 1.5 1100
```

The split and rendered clips only ask, so any PR with a modified code file and
Markdown file works (set `LGTME_LIVE_FILE`, `LGTME_LIVE_OLD_LINES`,
`LGTME_LIVE_DOC` and `LGTME_LIVE_BLOCK` for other files). Launch keys last two
minutes, so build the test binary first and get a fresh URL for each run:

```sh
go test -c -tags e2e,demo -o /tmp/demo.test ./web/e2e/
LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#4) LGTME_DEMO_OUT=/tmp/demo \
  LGTME_CHROME=/path/to/chrome-headless-shell /tmp/demo.test -test.run '^TestDemoSplit$'
LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#4) LGTME_DEMO_OUT=/tmp/demo \
  LGTME_CHROME=/path/to/chrome-headless-shell /tmp/demo.test -test.run '^TestDemoRendered$'
# README size (under 3 MB): 1.5x speed, 960 px wide, 12 fps, 128 colours
scripts/demo-encode.sh /tmp/demo/split /tmp/demo/split 1.5 960 12 128
scripts/demo-encode.sh /tmp/demo/rendered /tmp/demo/rendered 1.5 960 12 128
```

Screenshots of the end state land in `/tmp/demo/screens/`.
