# Demo recordings and screenshots

Real recordings of LGTMe (Claude Code with the haiku model, GitHub, the private
sandbox repo), made by `web/e2e/demo_test.go` and encoded with
`scripts/demo-encode.sh`. The GIFs are sped up; nothing is generated or edited.

| File | What it shows |
|---|---|
| `review.gif` | Select lines → Ask AI → streamed answer → add the finding to drafts → submit a Comment review → Posted |
| `permission.gif` | The agent asks to run the PR's tests; the full command is shown with "Runs code from this PR"; Allow once; the result |
| `01-dark-overview.png`, `04-light-overview.png` | The PR page |
| `02-dark-answer.png`, `05-light-answer.png` | An answer about a design question, with findings |
| `03-dark-permission.png`, `06-light-permission.png` | After an allowed test run |
| `07-dark-ask.png` | Asking about selected lines |
| `08-dark-drafts.png` | The drafts drawer |
| `09-dark-submit.png` | The submit dialog (own PR: Comment only; unedited AI text warning) |

To record again (it posts a review, so use a PR you own):

```sh
go test -c -tags e2e,demo -o /tmp/demo.test ./web/e2e/
LGTME_LIVE_URL=$(LGTME_NO_BROWSER=1 lgtme open you/sandbox#1) LGTME_DEMO_OUT=/tmp/demo \
  LGTME_CHROME=/path/to/chrome-headless-shell /tmp/demo.test -test.run '^TestDemoReview$'
scripts/demo-encode.sh /tmp/demo/review /tmp/demo/review 1.5 1100
```
