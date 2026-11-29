<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/lockup-dark.svg">
    <img alt="LGTMe" src="assets/brand/lockup-light.svg" height="48">
  </picture>
</h1>

**Review pull requests with your own AI agent beside you. You still read the
code. It helps you read it faster.**

[![Latest release](https://img.shields.io/github/v/release/akshaysangma/lgtme)](https://github.com/akshaysangma/lgtme/releases/latest)
[![Build](https://img.shields.io/github/actions/workflow/status/akshaysangma/lgtme/release.yml?branch=develop&label=build)](https://github.com/akshaysangma/lgtme/actions/workflows/release.yml)
[![License](https://img.shields.io/github/license/akshaysangma/lgtme)](LICENSE)

![Select lines and ask; the answer streams in under the code with a suggested change; add it to your drafts and submit the review](docs/demo/review.gif)

Select the lines you're reading and ask about them. The answer streams in right
under the code; anything worth raising comes back as a proposed comment, or a
suggested change, that you can accept, edit or dismiss. Nothing reaches GitHub
until you submit.

Why not check out the PR and open your agent in a terminal? Here every question
is tied to the lines you selected, answers become draft comments and suggested
changes the author applies in one click, everything goes out as one review, and
the PR's own agent config (`CLAUDE.md`, `.mcp.json`, hooks) never loads.

```sh
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh
lgtme doctor
lgtme open
```

`lgtme doctor` checks git, your GitHub login and your agents; `lgtme open`
opens LGTMe's home page in your browser.

You need `git`, a GitHub login (`gh auth login`, or `GH_TOKEN`), and one agent
logged in: Claude Code (`claude`), OpenCode (`opencode auth login`) or Codex
(`codex login`; experimental). LGTMe runs on Linux and macOS, on amd64
and arm64. Other ways to install, updating and uninstalling:
[docs/install.md](docs/install.md).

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

## What it does

- **Asks your own agent, on your machine:** Claude Code, OpenCode or Codex,
  with your own MCP servers, connectors and skills (the PR's own
  agent config never loads), and the model you pick per PR. It never proxies
  or resells AI usage.
- **Works on the real checkout:** each PR gets its own worktree at the head
  commit, so the agent reads callers, tests and history, not just the diff.
- **Keeps you in charge:** comments are drafts until you submit one review,
  under your name. Small fixes come as suggested changes the author applies in
  one click. "Ask fresh" gets a second opinion from a new session.
- **Runs like your own terminal session:** in the permission mode you choose
  (or your agent's own settings); whenever it would ask you, LGTMe shows the
  request with the full command, to allow once or deny.
- **Shows the shape first:** "Explain the design" lists the new and changed
  types, signatures and the call flow, each linked to its lines.
- **Helps you read:** code colours, split view, rendered Markdown, keyboard
  navigation, "viewed" progress, and tests, docs and generated files hidden
  until you want them (code that runs is never hidden).
- **Several reviews at once:** each PR keeps its own conversation, and you can
  carry one on in your own terminal.

## See it in action

I can review several PRs at once. Each PR has its own conversation with the
agent, so I can ask on one, move to another while it answers, and come back to
pick up where I left off:

![Ask on one PR, open another and ask there, come back to the first: its answer is there, and a follow-up builds on it](docs/demo/concurrent.gif)

"Explain the design" gives me the shape of a change before I read it line by
line:

![Explain the design: types, interfaces, functions and the call flow, each linked to its lines; jump to one](docs/demo/design.gif)

When I'd rather carry on in my own terminal, the agent panel has the command
that resumes the same conversation:

![The agent panel: agent, folder, model and session; copy the Continue in terminal command; the thread notes it](docs/demo/terminal.gif)

These are real recordings of LGTMe with Claude Code and GitHub, sped up. More
(permissions, split view, rendered Markdown, the home page, the model picker,
hidden files) are in the [demo gallery](docs/demo/README.md).

## Using it

The home page lists the PRs waiting for your review, your own, and the ones you
opened in LGTMe before; paste any PR link (or `owner/repo#123`) to open it. Press
`/` to paste, `j`/`k` to move, Enter to open. The logo on a PR page brings you back.
Its Agent card is where you choose the agent, its permission mode and the
default model.

Run `lgtme open` from inside your clone of the repo and the agent works there,
with your repo's `CLAUDE.md` and skills (as long as they match the default
branch). From anywhere else, it gets a clean folder of its own.

| Command | What it does |
| --- | --- |
| `lgtme open` | Opens the home page (starts LGTMe if it isn't running) |
| `lgtme open owner/repo#N` | Opens a PR for review directly. A PR URL works too |
| `lgtme serve` | Runs LGTMe in the foreground (`-port`, `-v`) |
| `lgtme doctor` | Checks git, your GitHub login and which agents are installed |
| `lgtme agent` | Shows the agent and its permission mode; `lgtme agent <name> -mode <mode>` chooses them |
| `lgtme update` | Updates LGTMe in place (see [Updating](docs/install.md#updating)) |
| `lgtme version` | Prints the version |

The installer asks which installed agent to use and its permission mode; change
them on the home page or with `lgtme agent`. The model chip in the PR header (or
`m`) switches the model and keeps the conversation.

### Permission levels

Each agent's CLI decides what it may do without asking. You set its level once,
for every PR:

| Agent | Set it with | Or leave it to |
| --- | --- | --- |
| Claude Code | a mode its `--help` lists (`auto`, `manual`, `plan`, …) | `permissions.defaultMode` in `~/.claude/settings.json` |
| Codex | an approval policy (`untrusted`, `on-request`, `never`) | `approval_policy` and `sandbox_mode` in `~/.codex/config.toml` |
| OpenCode | nothing: it has no mode LGTMe can pass | the permission rules in your OpenCode config |

Choose at install, on the home page's Agent card, or with
`lgtme agent claude -mode auto`; `lgtme agent claude -modes` lists the modes.
LGTMe runs Claude Code as `claude -p`, which starts in `default` (it asks) when
your settings have no `defaultMode`, even if your terminal starts in auto.
More in [docs/agents.md](docs/agents.md); what your settings mean for other
people's PRs: [SECURITY.md](SECURITY.md).

LGTMe keeps its data (checkouts, drafts, conversations) in `~/.lgtme`, or in
`$LGTME_HOME` if you set it. Each machine keeps its own; nothing is synced anywhere.
There's no telemetry: LGTMe itself only talks to GitHub, and your agent talks to
its own provider, as it does in your terminal.

## Status

LGTMe is young: v0.2.0 is its second release, and I use it to review its own
pull requests. Things will change, and I'd love to hear what gets in your way.

OpenCode works as an agent now. OpenAI's Codex CLI is wired up and tested
against fakes, but not yet tried against the real CLI, so treat it as
experimental. Gemini CLI is no longer supported: it's being replaced by
Antigravity CLI.

Next, still with you doing the reviewing:
- checking a PR's claims against its code: what the description says, "fixed in
  abc123" replies, and the agent's own unchecked statements;
- the GitHub conversation inside LGTMe: existing review threads, reply and resolve;
- for authors: talk through the review comments you got with your agent, then
  approve a plan before anything is changed.

Further out, and only if you turn it on: learning your review style. See
[docs/features.md](docs/features.md) and [docs/plan.md](docs/plan.md).

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers
the branches, commit style, releases and CI, and [SECURITY.md](SECURITY.md) how
LGTMe is kept safe and how to report a problem. The short version: `make check`
(format, tidy, vet, tests) and `make lint` (staticcheck, gosec, govulncheck).

## License

Apache 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE). Contributions are
accepted under the same licence with a [DCO](https://developercertificate.org/)
sign-off (`git commit -s`).

LGTMe is an independent project. It isn't affiliated with or endorsed by GitHub,
Inc., Anthropic, OpenAI, Google or the OpenCode project, nor with the former
LGTM.com service.
