<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/lockup-dark.svg">
    <img alt="LGTMe" src="assets/brand/lockup-light.svg" height="48">
  </picture>
</h1>

**Review pull requests with your own AI agent beside you. You still read the
code. It helps you read it faster.**

## Why I'm building this

AI agents write code faster than any of us can review it. They're trained to make
the tests pass, and nothing in that training rewards a design that will still be
easy to change in six months. So someone still has to read the code and own it,
and right now review is the slowest, least-loved part of the job.

I don't want another bot that reviews PRs for me. I want to stay the reviewer,
with a sharp pair of eyes next to me: select the lines I'm puzzling over, ask
"is this abstraction pulling its weight?", get an answer grounded in the actual
checkout, and turn the good points into review comments in my own words.

That's LGTMe: *Looks Good To Me*, said by **me**, after I've read it.

(Dex Horthy's talk [Why Software Factories Fail](https://youtu.be/Ib5GBkD555M)
puts the problem better than I can.)

## See it in action

Select the lines you're reading and ask about them. The answer streams in right
under the code; anything worth raising comes back as a proposed comment you can
accept, edit or dismiss. Nothing reaches GitHub until you submit.

![Ask about selected lines, read the answer, add the finding to your drafts, submit the review](docs/demo/review.gif)

When the agent wants to do more than read, such as run the PR's tests, it asks
first and shows you exactly what will run:

![The agent asks to run the PR's tests; the full command is shown; allow once](docs/demo/permission.gif)

These are real recordings of LGTMe with Claude Code and GitHub, sped up. There are
more screenshots in [`docs/demo/`](docs/demo/).

## What it does

- **Asks your own agent, on your machine.** LGTMe drives the coding agent you
  already pay for and are logged in to (Claude Code today). It never proxies or
  resells AI usage, and your code only goes where your agent already sends it.
- **Works on the real checkout.** Each PR gets its own worktree at the exact head
  commit, so the agent can read callers, tests and history, not just the diff.
- **Keeps you in charge.** The agent proposes; you decide. Comments are drafts
  until you submit one review, under your name.
- **Asks before it acts.** Reading the PR is silent. Running anything (tests, a
  build, a web fetch) asks first, with the full command shown and "Allow once",
  "Allow for this PR" or "Deny". If your agent is set to a mode that doesn't
  ask, LGTMe respects that.
- **Helps you read.** Split view for old and new side by side, rendered Markdown
  with changes marked, keyboard navigation, and "viewed" progress per file.

## Get started

You need `git`, a GitHub login (`gh auth login`, or `GH_TOKEN`), and Claude Code
logged in (`claude`).

Only release candidates exist so far, and the repository is still private, so
for now install with `gh` (logged in with access to the repo):

```sh
gh api -H 'Accept: application/vnd.github.raw' 'repos/akshaysangma/lgtme/contents/scripts/install.sh?ref=develop' | sh -s -- --channel rc
lgtme doctor                       # checks git and your GitHub login
lgtme open owner/repo#123          # opens the PR in your browser
```

Once v0.1.0 is out and the repository is public, this one-liner will do:

```sh
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh
```

Run `lgtme open` from inside your clone of the repo and the agent works there,
with your repo's `CLAUDE.md` and skills (as long as they match the default
branch). From anywhere else, it gets a clean folder of its own.

| Command | What it does |
| --- | --- |
| `lgtme open owner/repo#N` | Opens a PR for review (starts LGTMe if it isn't running). A PR URL works too |
| `lgtme serve` | Runs LGTMe in the foreground (`-port`, `-v`) |
| `lgtme doctor` | Checks git and your GitHub login |
| `lgtme update` | Updates LGTMe in place (see [Updating](#updating)) |
| `lgtme version` | Prints the version |

LGTMe keeps its data (checkouts, drafts, conversations) in `~/.lgtme`, or in
`$LGTME_HOME` if you set it. Each machine keeps its own; nothing is synced anywhere.

## Status

LGTMe is young: release candidates of v0.1 are out, and I use it to review its
own pull requests. Things will change, and I'd love to hear what gets in your way.

Coming next: OpenCode, Gemini CLI and OpenAI Codex as agents, a "design view" that
shows the shape of a change before its lines, and checks that a PR does what its
issue says. Further out, and only if you turn it on: learning your review style.
See [FEATURES.md](FEATURES.md) and [PLAN.md](PLAN.md).

## Install options

The installer puts `lgtme` in `~/.local/bin`, never uses `sudo`, and tells you the
line to add if that folder isn't on your `PATH`. It takes a few options, the same
whichever way you fetch it:

```sh
... | sh -s -- --channel rc          # release candidates
... | sh -s -- --version v0.1.0-rc.7 # one exact version
... | sh -s -- --dir ~/bin           # somewhere else
```

Or with Go: `go install github.com/akshaysangma/lgtme/cmd/lgtme@latest`.

The installer checks the download against the release's checksums, and verifies
the checksums' signature when OpenSSL 3 is available. Without it (macOS ships
LibreSSL; some systems have no `openssl` at all) it warns and relies on the
checksum alone. `lgtme update` always verifies signatures. If any check fails,
nothing is installed.

**By hand:** download `lgtme_<version>_<os>_<arch>.tar.gz` from
[Releases](https://github.com/akshaysangma/lgtme/releases), then:

```sh
tar -xzf lgtme_*_*.tar.gz lgtme
mv lgtme ~/.local/bin/
xattr -d com.apple.quarantine ~/.local/bin/lgtme   # macOS, first manual download only
```

The binaries aren't notarized yet, so macOS blocks a file your browser
downloaded until you remove the quarantine flag. Updates don't need this.

**Uninstall:** `rm ~/.local/bin/lgtme ~/.local/bin/lgtme.old`. To remove your
data too: `rm -rf ~/.lgtme` and the update-check cache (`~/.cache/lgtme` on
Linux, `~/Library/Caches/lgtme` on macOS).

## Updating

```sh
lgtme update                  # asks, then installs the latest release on your channel
lgtme update --check          # just tell me
lgtme update --channel rc     # follow release candidates
lgtme update --rollback       # put the previous version back
```

Every release is signed. An update checks the signature, then the checksum, then
runs the new binary once, and only then swaps it in, so a failed update changes
nothing. The previous binary is kept for `--rollback`. Once a day, after a
command, LGTMe mentions a newer release if there is one; `LGTME_NO_UPDATE_CHECK=1`
turns that off.

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers
the branches, commit style, releases and CI, and [SECURITY.md](SECURITY.md) how
LGTMe is kept safe and how to report a problem. The short version:

```sh
make check    # format, tidy, vet, tests
make lint     # staticcheck, gosec, govulncheck
```

## License

Apache 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE). Contributions are
accepted under the same licence with a [DCO](https://developercertificate.org/)
sign-off (`git commit -s`).
