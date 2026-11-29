# Demo recordings and screenshots

Real recordings of LGTMe (Claude Code, GitHub, the private sandbox repo), made
by `web/e2e/demo_test.go` and encoded with `scripts/demo-encode.sh`. The GIFs
are sped up; nothing is generated or edited. `review.gif` and `permission.gif`
use the haiku model on sandbox PR #1; `split.gif` and `rendered.gif` use sonnet
on sandbox PR #4, which changes `internal/fetch/fetch.go` and `docs/FETCH.md`
(with a diagram). `concurrent.gif` (PRs #2 and #1), `home.gif`, `design.gif`
(PR #1) and `model.gif` (PR #2, haiku, then sonnet) were recorded one after
another against the same LGTMe, so the later clips show the conversations the
earlier ones left. `hidden.gif` is the exception: it runs against the fake API
in `web/devserver` (the `acme/payments` fixture), because a real agent won't
reliably put a finding and a permission request in a hidden file on cue. The
UI is the real one; the agent's thread, finding and permission request are
scripted.

| File | What it shows |
|---|---|
| `review.gif` | Select lines → Ask AI → streamed answer → add the finding to drafts → submit a Comment review → Posted |
| `permission.gif` | The agent asks to run the PR's tests; the full command is shown with "Runs code from this PR"; Allow once; the result |
| `split.gif` | Turn on the split view → drag over removed lines on the old side → Ask AI → the answer, anchored "L38 (old)–L40 (old)" |
| `rendered.gif` | Show a Markdown file rendered → its image, changed blocks and removed text → select a changed paragraph → Ask AI → the answer under it |
| `home.gif` | The home page (`lgtme open` with no PR): review requests, your PRs, recent ones → `/` → paste `owner/repo#N` → the PR opens → back home, it's first in Recent |
| `concurrent.gif` | Ask on PR #2, leave while it answers → open PR #1 from the home page and ask there → back to #2: its answer is there → a follow-up that builds on it → #1's answer waited too |
| `design.gif` | Explain the design → the overview: summary, types, interfaces, functions, call flow, each linked to its lines → jump to one |
| `model.gif` | The model chip → `m` → pick Sonnet → a follow-up in the same conversation; its footer says `claude-sonnet-…` under the earlier haiku answers |
| `hidden.gif` | Fake API. Tests, docs, config and generated files in the Hidden group → the banner names an AI thread in a hidden file → a new finding and a permission request there show as notices → Show → the submit dialog's "hidden files weren't opened" line |
| `01-dark-overview.png`, `04-light-overview.png` | The PR page |
| `02-dark-answer.png`, `05-light-answer.png` | An answer about a design question, with findings |
| `03-dark-permission.png`, `06-light-permission.png` | After an allowed test run |
| `07-dark-ask.png` | Asking about selected lines |
| `08-dark-drafts.png` | The drafts drawer |
| `09-dark-submit.png` | The submit dialog (own PR: Comment only; unedited AI text warning) |
| `10-dark-split.png` | The split view with a thread about removed lines |
| `11-dark-rendered.png` | A Markdown file rendered: added blocks, an image from the PR, removed text opened |
| `12-dark-design.png` | The design overview |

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

The home, concurrent, design and model clips only ask (nothing is posted).
Record them against one LGTMe, in this order, so each finds the state the one
before left: concurrent opens #2 and #1 (set `LGTME_LIVE_PR` for the second PR),
home pastes `LGTME_LIVE_PR` (default sandbox #3), design asks about #1, and the
model clip switches #2's conversation to `LGTME_LIVE_MODEL` (default Sonnet).
Start LGTMe with the cheap model so every answer but the model clip's uses it:

```sh
LGTME_AGENT_MODEL=haiku lgtme serve &
go test -c -tags e2e,demo -o /tmp/demo.test ./web/e2e/
run() { LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open $2) LGTME_DEMO_OUT=/tmp/demo \
  LGTME_CHROME=/path/to/chrome-headless-shell /tmp/demo.test -test.run "^$1\$"; }
LGTME_LIVE_PR=you/sandbox#1 run TestDemoConcurrent you/sandbox#2
LGTME_LIVE_PR=you/sandbox#3 run TestDemoHome
run TestDemoDesign you/sandbox#1
run TestDemoModel you/sandbox#2
scripts/demo-encode.sh /tmp/demo/concurrent /tmp/demo/concurrent 2 960 12 128
scripts/demo-encode.sh /tmp/demo/home /tmp/demo/home 1.5 960 12 128
scripts/demo-encode.sh /tmp/demo/design /tmp/demo/design 2.5 960 12 128
scripts/demo-encode.sh /tmp/demo/model /tmp/demo/model 1.5 960 12 128
```

If you point `LGTME_HOME` somewhere else, keep the path short: the agent's
tools reach LGTMe over a Unix socket in `$LGTME_HOME/state/`, and socket paths
longer than about 100 characters fail.

The hidden-files clip needs no LGTMe or agent; it starts the fake API itself:

```sh
cd web/e2e && LGTME_DEMO_OUT=/tmp/demo LGTME_CHROME=/path/to/chrome-headless-shell \
  go test -tags e2e,demo -run '^TestDemoHidden$' .
cd ../.. && scripts/demo-encode.sh /tmp/demo/hidden /tmp/demo/hidden 1.5 960 12 128
```

Screenshots of the end state land in `/tmp/demo/screens/`.
