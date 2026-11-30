# Agents

LGTMe drives the coding agent you already pay for and are logged in to:
Claude Code, OpenCode or OpenAI's Codex CLI (experimental). It
never proxies or resells AI usage, and your code only goes where your agent
already sends it.

## Choosing your agent

The installer asks which of your installed agents LGTMe uses, then its
permission mode. Change them on the home page's Agent card, or with:

```sh
lgtme agent codex -mode on-request
```

`lgtme agent` shows the current choice, `lgtme agent -list` the installed
agents and `lgtme agent <agent> -modes` the modes it takes; `-mode settings`
goes back to the CLI's own settings. A change applies to every PR's next
question; Claude Code resumes the same conversation in the new mode. Each agent
keeps its own conversation for a PR, so switching back picks it up again.
Claude Code is used when nothing is chosen. `LGTME_AGENT` (`claude`, `opencode`
or `codex`) overrides the choice while it's set, e.g. for scripts.

To pick a model, click the model chip next to the agent in the PR header (or
press `m`). It lists what your agent offers: `sonnet`, `opus`, `haiku` or any
name Claude Code takes, and whatever list OpenCode or Codex report. The
choice sticks to the PR, and "Use as default" (or the Agent card on the home
page) makes it the default for that agent. Switching keeps the conversation, and each answer shows which model wrote
it. `LGTME_AGENT_MODEL` replaces the default while it's set.

To carry on in your own terminal, click the agent in the PR header and copy the
**Continue in terminal** command (Claude Code and OpenCode). It resumes the same
conversation from the agent's folder.

## What it can do, and what asks first

Whichever agent you use, an LGTMe session behaves like a new session you open
in your terminal. It works in its own folder with the PR attached for reading.
Your own MCP servers, connectors and skills load, with LGTMe's tools added; the
PR's own agent config (`CLAUDE.md`, `.mcp.json`, skills, hooks) never does.

Your agent's own permission mode, rules and config decide what runs and what
asks; LGTMe adds no rules of its own, and the agent sees your full environment
([SECURITY.md](../SECURITY.md) says what that means for other people's PRs).
Whenever the agent would ask you, LGTMe shows the request in the thread, with
the full command (long file contents and tool input are shortened), to allow
once or deny. The agent panel and the home
page's Agent card show the permission mode the agent reports.

- **Claude Code:** the mode you choose is passed as `--permission-mode`; with
  "your own settings", none is, so your `defaultMode` and rules apply. LGTMe
  runs `claude -p`, which starts in `default` (it asks) when no `defaultMode`
  is set, even if your interactive terminal starts in auto.
- **OpenCode:** your config and your default agent apply (OpenCode allows
  everything unless your config says otherwise). When you deny something,
  OpenCode ends that answer; ask again to carry on.
- **Codex:** LGTMe talks to it through `codex app-server`, Codex's own
  protocol, so you need a Codex CLI that has it (I built against 0.172.0).
  The approval policy you choose (`untrusted`, `on-request` or `never`) is
  passed to each thread; otherwise your `~/.codex/config.toml` sets it. The
  sandbox always comes from your config. When you
  deny something, Codex is only told it was declined, not why. It's wired up
  and tested against a fake app-server, but I haven't tried it against the
  real CLI with a logged-in account yet, so treat it as experimental.

## Environment variables

| Variable | What it does |
| --- | --- |
| `LGTME_AGENT` | `claude`, `opencode` or `codex`: overrides the chosen agent |
| `LGTME_AGENT_MODEL` | Replaces the default model while it's set |
| `LGTME_AGENT_BIN`, `LGTME_OPENCODE_BIN`, `LGTME_CODEX_BIN` | Where Claude Code, OpenCode or Codex is, if it isn't on your `PATH` |
| `LGTME_HOME` | Where LGTMe keeps its data (default `~/.lgtme`) |
| `LGTME_NO_UPDATE_CHECK=1` | Don't mention newer releases |

See [SECURITY.md](../SECURITY.md) for how LGTMe is kept safe.
