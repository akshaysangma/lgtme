# Agents

LGTMe drives the coding agent you already pay for and are logged in to:
Claude Code, OpenCode, Gemini CLI or OpenAI's Codex CLI (experimental). It
never proxies or resells AI usage, and your code only goes where your agent
already sends it.

## Choosing your agent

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

## What it can do, and what asks first

Whichever agent you use, it works in its own folder with the PR attached for
reading, and goes through the same approvals. It feels like your own local
session: your own MCP servers, connectors and skills load, with LGTMe's tools
added; the PR's own agent config (`CLAUDE.md`, `.mcp.json`, skills, hooks)
never does. Your MCP servers' tools ask before they run; with OpenCode and
Gemini CLI, a call whose input LGTMe can't see says so and asks every time.

Reading the PR is silent. Running anything (tests, a build, a web fetch) asks
first, with the full command shown when the agent sends it, and "Allow once",
"Allow for this PR" or "Deny". What you allow runs as you, so it can reach your
credentials (`gh auth token`, `~/.ssh`). If your agent is set to a mode that
doesn't ask, LGTMe respects that.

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

## Environment variables

| Variable | What it does |
| --- | --- |
| `LGTME_AGENT` | `claude` (default), `opencode`, `gemini` or `codex` |
| `LGTME_AGENT_MODEL` | Replaces the default model while it's set |
| `LGTME_ALWAYS_ASK=1` | Ask before any action, whatever your agent's mode (a command one of your own Codex rules allows still runs without asking) |
| `LGTME_AGENT_BIN`, `LGTME_OPENCODE_BIN`, `LGTME_GEMINI_BIN`, `LGTME_CODEX_BIN` | Where Claude Code, OpenCode, Gemini CLI or Codex is, if it isn't on your `PATH` |
| `LGTME_HOME` | Where LGTMe keeps its data (default `~/.lgtme`) |
| `LGTME_NO_UPDATE_CHECK=1` | Don't mention newer releases |

See [SECURITY.md](../SECURITY.md) for how LGTMe is kept safe.
