# Release 1: Mac check (Apple Silicon)

LGTMe has only been developed and tested on Linux (WSL), and CI runs the tests on
macOS. Before v0.1.0, someone needs to use it for real on a Mac. This takes
about 20 minutes. Note anything odd (even small things) and paste the notes
into an issue or the chat.

## 1. Install

```sh
gh auth login                      # if you haven't
gh api -H 'Accept: application/vnd.github.raw' 'repos/akshaysangma/lgtme/contents/scripts/install.sh?ref=develop' | sh -s -- --channel rc
lgtme version                      # expect the latest v0.1.0-rc.N, darwin/arm64
lgtme doctor                       # git, GitHub login, and the agents you have
```

- [ ] The installer said whether it verified the signature (macOS's LibreSSL
      can't, so expect the "checksum only" warning) and put `lgtme` on your PATH,
      or told you the line to add.
- [ ] No Gatekeeper prompt (the installer doesn't set the quarantine flag).

## 2. Review a PR

```sh
cd ~/path/to/a/clone/of/lgtme-sandbox   # or any repo you have a PR in
lgtme open akshaysangma/lgtme-sandbox#1
```

- [ ] Your browser opens the PR. The worktree pill disappears within a few seconds.
- [ ] Select a few lines (click a line number, shift-click another), press
      **Ask AI**, ask something. The answer streams in under the lines.
- [ ] Try **Split** (header button or `s`), and **Rendered** on a Markdown file
      if the PR has one.
- [ ] Ask the agent to run the tests. A permission card appears with the full
      command; **Allow once** works, and so does **Allow for this PR** (it
      shouldn't ask again for the same command).
- [ ] Accept a finding (or write your own comment), open **Drafts** (`d`),
      **Submit review** as Comment. The review appears on GitHub with the
      comments on the right lines.

## 3. Life cycle

- [ ] Close the browser tab; run `lgtme open …` again: same conversation, same drafts.
- [ ] Quit LGTMe (`pkill -f "lgtme serve"`), open the PR again: it restarts and
      the agent remembers the earlier conversation.
- [ ] `lgtme update --check` reports correctly.
- [ ] Sleep the Mac with a PR open, wake it: the page reconnects by itself.

## 4. Other agents (optional)

If you have them installed and logged in:

```sh
LGTME_AGENT=opencode lgtme serve     # in one terminal; then lgtme open … in another
LGTME_AGENT=gemini   lgtme serve
LGTME_AGENT=codex    lgtme serve
go test -tags live -count=1 -run 'LiveGemini|LiveCodex' -v ./internal/agent/   # from a checkout
```

- [ ] Each one answers a question and asks before running a command.

## What to send back

`lgtme version`, `lgtme doctor` output, the boxes you couldn't tick, and
`~/.lgtme/logs/lgtme.log` if something failed.
