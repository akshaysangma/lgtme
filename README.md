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

Removed code matters too. In the split view you can select lines on the old side
and ask why they went:

![Split view: select removed lines on the old side, ask, read the answer anchored to the old lines](docs/demo/split.gif)

Docs are easier to review the way they'll be read. A Markdown file can be shown
rendered, with its images, added blocks marked and removed text one click away:

![A Markdown file shown rendered: an image from the PR, changed blocks, removed text; select a paragraph and ask](docs/demo/rendered.gif)

`lgtme open` on its own opens the home page: the PRs waiting for my review, my
own, and the ones I opened before. Press `/`, paste a PR, and it opens:

![The home page: review requests, your PRs, recent ones; paste owner/repo#N and open it](docs/demo/home.gif)

I can review several PRs at once. Each PR has its own conversation with the
agent, so I can ask on one, move to another while it answers, and come back to
pick up where I left off. A follow-up builds on the earlier answer:

![Ask on one PR, open another and ask there, come back to the first: its answer is there, and a follow-up builds on it](docs/demo/concurrent.gif)

"Explain the design" gives me the shape of a change before I read it line by
line: the new and changed types, signatures and the call flow, each linked to
its lines:

![Explain the design: types, interfaces, functions and the call flow, each linked to its lines; jump to one](docs/demo/design.gif)

The model is one click (or `m`) away. Switching keeps the conversation, and
each answer says which model wrote it:

![The model menu: switch from Haiku to Sonnet; the next answer in the same conversation is from Sonnet](docs/demo/model.gif)

Tests, docs, config and generated files start hidden so the code comes first,
but nothing in them gets buried: a finding or a permission request in a hidden
file shows up in a banner, and the submit dialog tells me which hidden files I
never opened (this one runs against LGTMe's fake API):

![Hidden files: the Hidden group, a finding and a permission request in a hidden file, the submit dialog's note](docs/demo/hidden.gif)

These are real recordings of LGTMe with Claude Code and GitHub, sped up (the
hidden-files one uses the fake API the UI tests run against). There are
more screenshots in [`docs/demo/`](docs/demo/).

## What it does

- **Asks your own agent, on your machine.** LGTMe drives the coding agent you
  already pay for and are logged in to: Claude Code, OpenCode, Gemini CLI or
  OpenAI's Codex CLI (experimental), with the model you pick per PR. It's your
  agent as you use it locally: your own MCP servers, connectors and skills load
  (the PR's own agent config never does). It never proxies or resells AI usage,
  and your code only goes where your agent already sends it.
- **Works on the real checkout.** Each PR gets its own worktree at the exact head
  commit, so the agent can read callers, tests and history, not just the diff.
- **Keeps you in charge.** The agent proposes; you decide. Comments are drafts
  until you submit one review, under your name. When the agent is sure of a
  small fix, it comes as a suggested change you can edit, which the author
  applies on GitHub in one click. For a second opinion, "Ask fresh" asks the
  same agent in a new session that hasn't seen your conversation.
- **Asks before it acts.** Reading the PR is silent. Running anything (tests, a
  build, a web fetch) asks first, with the full command shown when the agent
  sends it, and "Allow once", "Allow for this PR" or "Deny". What you allow runs
  as you, so it can reach your credentials (`gh auth token`, `~/.ssh`). If your
  agent is set to a mode that doesn't ask, LGTMe respects that.
- **Shows the shape first.** "Explain the design" asks the agent for the design
  of the change: new and changed types, signatures and the call flow, each
  linked to its line. You see what the PR builds before you read how.
- **Helps you read.** Split view for old and new side by side, rendered Markdown
  with changes marked, keyboard navigation, and "viewed" progress per file.
  Tests, docs, config and generated files are hidden by default (toggle them per
  PR, or change your default), but agent instructions, skills, CI workflows and
  config or build files that run code always show. A finding or permission
  request in a hidden file is never buried, and before you allow a test run or
  submit, LGTMe tells you which hidden files you haven't opened.

## Get started

You need `git`, a GitHub login (`gh auth login`, or `GH_TOKEN`), and one agent
logged in: Claude Code (`claude`), OpenCode (`opencode auth login`), Gemini CLI
or Codex (`codex login`; experimental).

```sh
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh
lgtme doctor                       # checks git, your GitHub login and your agents
lgtme open                         # opens LGTMe's home page in your browser
```

LGTMe runs on Linux and macOS, on amd64 and arm64 (the releases ship a binary
for each of the four).

To follow release candidates instead, add `-s -- --channel rc` after `sh` (see
[Install options](#install-options)).

The home page lists the PRs waiting for your review, your own, and the ones you
opened in LGTMe before; paste any PR link (or `owner/repo#123`) to open it. Press
`/` to paste, `j`/`k` to move, Enter to open. The logo on a PR page brings you back.

Run `lgtme open` from inside your clone of the repo and the agent works there,
with your repo's `CLAUDE.md` and skills (as long as they match the default
branch). From anywhere else, it gets a clean folder of its own.

| Command | What it does |
| --- | --- |
| `lgtme open` | Opens the home page (starts LGTMe if it isn't running) |
| `lgtme open owner/repo#N` | Opens a PR for review directly. A PR URL works too |
| `lgtme serve` | Runs LGTMe in the foreground (`-port`, `-v`) |
| `lgtme doctor` | Checks git, your GitHub login and which agents are installed |
| `lgtme update` | Updates LGTMe in place (see [Updating](#updating)) |
| `lgtme version` | Prints the version |

LGTMe keeps its data (checkouts, drafts, conversations) in `~/.lgtme`, or in
`$LGTME_HOME` if you set it. Each machine keeps its own; nothing is synced anywhere.

### Choosing your agent

Claude Code is the default. To use another agent, set `LGTME_AGENT` when LGTMe
starts:

```sh
LGTME_AGENT=opencode lgtme serve   # or gemini or codex; claude is the default
```

To pick a model, click the model chip next to the agent in the PR header (or
press `m`). It lists what your agent offers: `sonnet`, `opus`, `haiku` or any
name Claude Code takes, and whatever list OpenCode, Gemini CLI or Codex report. The
choice sticks to the PR, and "Use as default" makes it the default for that
agent. Switching keeps the conversation, and each answer shows which model wrote
it. `LGTME_AGENT_MODEL` replaces the default while it's set.

To carry on in your own terminal, click the agent in the PR header and copy the
**Continue in terminal** command (Claude Code and OpenCode). It resumes the same
conversation from the agent's folder; there, your agent's own rules apply.

Whichever agent you use, it works in its own folder with the PR attached for
reading, and goes through the same approvals. It feels like your own local
session: your own MCP servers, connectors and skills load, with LGTMe's tools
added; the PR's own agent config (`CLAUDE.md`, `.mcp.json`, skills, hooks)
never does. Your MCP servers' tools ask before they run; with OpenCode and
Gemini CLI, a call whose input LGTMe can't see says so and asks every time.

- **Claude Code:** your own permission mode applies.
- **OpenCode:** it allows everything by default, so LGTMe adds rules for its
  sessions only (your config files stay untouched): anything beyond reading
  the PR and its own folder asks you first. Sessions run LGTMe's own agent,
  `lgtme`, so rules you gave `build` or another agent don't loosen LGTMe's. When you deny something, OpenCode
  ends that answer; ask again to carry on.
- **Gemini CLI:** runs in its `default` approval mode unless your own
  `~/.gemini/settings.json` picks another. I haven't tried it against the real
  CLI yet, so treat it as experimental.
- **Codex:** LGTMe talks to it through `codex app-server`, Codex's own
  protocol, so you need a Codex CLI that has it (I built against 0.172.0).
  It runs with a read-only sandbox: it can read the PR but can't change
  anything, and every command asks you first (LGTMe needs Codex 0.149.0 or
  later; older ones run their own list of "safe" commands without asking).
  Codex's sandbox can't limit what it reads: a command you allow, or one your
  own Codex rules (`~/.codex/rules`) allow, can read any file your user can. If your `~/.codex/config.toml` sets `approval_policy =
  "never"` or `sandbox_mode = "danger-full-access"`, LGTMe keeps your setting.
  When you deny something, Codex is only told it was declined, not why. It's
  wired up and tested against a fake app-server, but I haven't tried it
  against the real CLI with a logged-in account yet, so treat it as
  experimental.

`LGTME_ALWAYS_ASK=1` makes LGTMe ask before any action, whatever your agent's
mode (a command one of your own Codex rules allows still runs without asking). If a binary isn't on your `PATH`, point at it with `LGTME_AGENT_BIN`
(Claude Code), `LGTME_OPENCODE_BIN`, `LGTME_GEMINI_BIN` or `LGTME_CODEX_BIN`.

## Status

LGTMe is young: v0.1.0 is its first release, and I use it to review its own
pull requests. Things will change, and I'd love to hear what gets in your way.

OpenCode works as an agent now. Gemini CLI and OpenAI's Codex CLI are wired up
and tested against fakes, but not yet tried against the real CLIs, so treat them
as experimental.

Next, still with you doing the reviewing:
- checking a PR's claims against its code: what the description says, "fixed in
  abc123" replies, and the agent's own unchecked statements;
- the GitHub conversation inside LGTMe: existing review threads, reply and resolve;
- for authors: talk through the review comments you got with your agent, then
  approve a plan before anything is changed.

Further out, and only if you turn it on: learning your review style. See
[FEATURES.md](FEATURES.md) and [PLAN.md](PLAN.md).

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

LGTMe is an independent project. It isn't affiliated with or endorsed by GitHub,
Inc., Anthropic, OpenAI, Google or the OpenCode project, nor with the former
LGTM.com service.
