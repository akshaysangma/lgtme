# Demo gallery

Real recordings of LGTMe (Claude Code, GitHub, the private sandbox repo), made
by `web/e2e/demo_test.go` and encoded with `scripts/demo-encode.sh`. The GIFs
are sped up; nothing is generated or edited. `hidden.gif` is the exception: it
runs against the fake API in `web/devserver` (the `acme/payments` fixture),
because a real agent won't reliably put a finding and a permission request in a
hidden file on cue. The UI is the real one; the agent's thread, finding and
permission request are scripted.

The [README](../../README.md) shows `review.gif`, `concurrent.gif`,
`design.gif` and `terminal.gif`. The rest are here.

## Permissions

When your agent's own settings make it ask, such as before running the PR's
tests, LGTMe shows you exactly what will run:

![The agent asks to run the PR's tests; the full command is shown; allow once](permission.gif)

## Split view

Removed code matters too. In the split view you can select lines on the old side
and ask why they went:

![Split view: select removed lines on the old side, ask, read the answer anchored to the old lines](split.gif)

## Rendered Markdown

Docs are easier to review the way they'll be read. A Markdown file can be shown
rendered, with its images, added blocks marked and removed text one click away:

![A Markdown file shown rendered: an image from the PR, changed blocks, removed text; select a paragraph and ask](rendered.gif)

## The home page

`lgtme open` on its own opens the home page: the PRs waiting for my review, my
own, and the ones I opened before. Press `/`, paste a PR, and it opens:

![The home page: review requests, your PRs, recent ones; paste owner/repo#N and open it](home.gif)

## The model picker

The model is one click (or `m`) away. Switching keeps the conversation, and
each answer says which model wrote it:

![The model menu: switch from Haiku to Sonnet; the next answer in the same conversation is from Sonnet](model.gif)

## Hidden files

Tests, docs, config and generated files start hidden so the code comes first,
but nothing in them gets buried: a finding or a permission request in a hidden
file shows up in a banner, and the submit dialog tells me which hidden files I
never opened (this one runs against LGTMe's fake API):

![Hidden files: the Hidden group, a finding and a permission request in a hidden file, the submit dialog's note](hidden.gif)

## What each clip shows

| File | Version | What it shows |
|---|---|---|
| `review.gif` | v0.2.0 | Select lines → Ask AI → streamed answer with code colours → a suggested change → add it to drafts → submit a Comment review → Posted |
| `concurrent.gif` | v0.2.0 | Ask on PR #2, leave while it answers → open PR #1 from the home page and ask there → back to #2: its answer is there → a follow-up that builds on it → #1's answer waited too |
| `design.gif` | v0.2.0 | Explain the design → the overview: summary, types, interfaces, functions, call flow, each linked to its lines → jump to one |
| `terminal.gif` | v0.2.0 | The agent panel (agent, folder, model, session) → copy the Continue in terminal command → the thread notes when the conversation moved |
| `split.gif` | v0.2.0 | Turn on the split view → drag over removed lines on the old side → Ask AI → the answer, anchored to the old lines |
| `hidden.gif` | v0.2.0 | Fake API. Tests, docs, config and generated files in the Hidden group → the banner names an AI thread in a hidden file → a new finding and a permission request there show as notices → Show → the submit dialog's "hidden files weren't opened" line |
| `permission.gif` | v0.1.0 | The agent asks to run the PR's tests; the full command is shown with "Runs code from this PR"; Allow once; the result |
| `rendered.gif` | v0.1.0 | Show a Markdown file rendered → its image, changed blocks and removed text → select a changed paragraph → Ask AI → the answer under it |
| `home.gif` | v0.1.0 | The home page (`lgtme open` with no PR): review requests, your PRs, recent ones → `/` → paste `owner/repo#N` → the PR opens → back home, it's first in Recent |
| `model.gif` | v0.1.0 | The model chip → `m` → pick Sonnet → a follow-up in the same conversation; its footer says `claude-sonnet-…` under the earlier haiku answers |

The v0.1.0 clips look the same in v0.2.0 apart from the diff's code colours.
Screenshots for pull requests live in [`pr/`](pr/).

## Recording

The recordings run against a live LGTMe. Launch keys last two minutes, so build
the test binary first and get a fresh URL for each run. Start LGTMe with the
cheap model so every answer but the model clip's uses it. If you point
`LGTME_HOME` somewhere else, keep the path short: the agent's tools reach LGTMe
over a Unix socket in `$LGTME_HOME/state/`, and socket paths longer than about
100 characters fail.

```sh
LGTME_AGENT_MODEL=haiku lgtme serve &
go test -c -tags e2e,demo -o /tmp/demo.test ./web/e2e/
run() { LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open $2) LGTME_DEMO_OUT=/tmp/demo \
  LGTME_CHROME=/path/to/chrome-headless-shell /tmp/demo.test -test.run "^$1\$"; }
```

**The review clip** posts a review, so use a PR you own. It selects
`LGTME_LIVE_LINES` of `LGTME_LIVE_FILE` and asks `LGTME_LIVE_QUESTION`. Record
it on a fresh `LGTME_HOME`: it waits for the newest answer under the lines, so
an earlier thread there gets in the way.

```sh
LGTME_LIVE_FILE=internal/fetch/backoff.go LGTME_LIVE_LINES=16-20 \
  LGTME_LIVE_QUESTION="Can this ever panic? If so, propose a fix for these lines as a suggested change." \
  run TestDemoReview you/sandbox#1
```

**The others only ask** (nothing is posted). Record them against one LGTMe, in
this order, so each finds the state the one before left: concurrent opens #2
and #1 (set `LGTME_LIVE_PR` for the second PR), terminal continues #2's
conversation, home pastes `LGTME_LIVE_PR` (default sandbox #3), design asks
about #1, and the model clip switches #2's conversation to `LGTME_LIVE_MODEL`
(default Sonnet):

```sh
LGTME_LIVE_PR=you/sandbox#1 run TestDemoConcurrent you/sandbox#2
run TestDemoTerminal you/sandbox#2
LGTME_LIVE_PR=you/sandbox#3 run TestDemoHome
run TestDemoDesign you/sandbox#1
run TestDemoModel you/sandbox#2
```

The split and rendered clips expect a PR that modifies `internal/fetch/fetch.go`
and `docs/FETCH.md` (sandbox #4; set `LGTME_LIVE_FILE`, `LGTME_LIVE_OLD_LINES`,
`LGTME_LIVE_DOC` and `LGTME_LIVE_BLOCK` for other files); the permission clip
asks to run the tests in `internal/fetch/retry_test.go` (sandbox #1):

```sh
run TestDemoSplit you/sandbox#4
run TestDemoRendered you/sandbox#4
run TestDemoPermission you/sandbox#1
```

The hidden-files clip needs no LGTMe or agent; it starts the fake API itself:

```sh
cd web/e2e && LGTME_DEMO_OUT=/tmp/demo LGTME_CHROME=/path/to/chrome-headless-shell \
  go test -tags e2e,demo -run '^TestDemoHidden$' .
```

Then encode each one: `scripts/demo-encode.sh <frames> <out> [speed] [width]
[fps] [colours]`. The README's four clips are encoded small so the page stays
around 4 MB (GitHub shows them about 880 px wide anyway); the gallery's can be
larger:

```sh
for c in review concurrent design; do scripts/demo-encode.sh /tmp/demo/$c /tmp/demo/$c 3 880 5 48; done
scripts/demo-encode.sh /tmp/demo/terminal /tmp/demo/terminal 2 880 5 48
scripts/demo-encode.sh /tmp/demo/split /tmp/demo/split 2 880 8 64
scripts/demo-encode.sh /tmp/demo/hidden /tmp/demo/hidden 1.5 960 12 128
```

`TestDemoScreens` takes PNG screenshots of the main screens, in dark and light,
into `/tmp/demo/screens/`.
