# Security

LGTMe runs on your machine, reads pull requests written by other people, and
drives an AI agent that can run commands. I take that seriously, and this page
says how.

## Reporting a problem

Please don't open a public issue for a security problem. Use GitHub's private
vulnerability reporting ("Report a vulnerability" on the Security tab) once the
repository is public; until then, contact the maintainer directly through GitHub.
I'll acknowledge reports within a few days and keep you posted while it's fixed.

## How LGTMe protects you

- **Local only.** The UI and API listen on `127.0.0.1`, check the `Host` header
  (so DNS rebinding doesn't work), refuse cross-site requests, and need a session
  token that only `lgtme open` can mint, with a one-time key in the URL.
- **PR code is untrusted.** The agent reads the PR from a separate worktree that
  is never its working folder, so the PR's own agent config (`CLAUDE.md`,
  settings, skills, `.mcp.json`) isn't loaded. Your own MCP servers,
  connectors and skills do load, as in your local session. Git runs with `safe.bareRepository=explicit`,
  and symlinks in a PR are checked out as plain files.
- **Your clone only on the default branch.** If you run `lgtme open` inside your
  clone, the agent works there only when it's on the default branch with agent
  configuration (`CLAUDE.md`, `AGENTS.md`, `.claude/`, `.mcp.json` and the like)
  identical to it and no local changes. On any other branch, even identical
  configuration would run the branch's code through what it loads (a hook's
  script, an MCP server's modules), so the agent gets a clean folder instead,
  and the agent pill says why.
- **Asks before acting.** Read-only inspection inside the PR checkout and the
  agent's folder is allowed without asking (when that folder is your clone,
  that includes its ignored files, such as `.env`); writes outside them are
  denied; anything else asks you first, showing the full command or input when
  the agent sends it. When it doesn't (some MCP calls from OpenCode and Gemini
  CLI), the card says LGTMe can't see what the call will do, and it can only be
  allowed once. A command you allow, such as running the PR's tests ("Runs code
  from this PR"), runs as you: it can use `gh auth token`, git credential
  helpers, `~/.ssh` and cloud credential files, whatever is stripped from its
  environment. GitHub tokens, the SSH agent and other credential-looking
  variables are stripped from the agent's environment. Kept on purpose: the
  agent's own model-provider credentials (for Claude Code, its Anthropic
  credentials, and the cloud credentials it needs when it's set up for Amazon
  Bedrock or Google Vertex). OpenCode allows everything by default, so LGTMe
  gives its sessions rules under which every action except reading the PR and
  using LGTMe's own tools goes through the same approvals, and runs them in
  its own OpenCode agent, so your per-agent rules can't override them.
  Codex runs with its read-only sandbox (it can read the PR but write nothing)
  and its `untrusted` approval policy, so every command, file change, network
  request and extra permission it asks for goes through the same approvals.
  LGTMe needs Codex 0.149.0 or later for this: older versions run Codex's own
  list of "safe" commands (`cat`, `rg`, `git show`…) without asking. Codex's
  read-only sandbox can read any file your user can, so a command allowed by
  one of your own Codex rules (`~/.codex/rules`), which runs without asking,
  can read outside the PR too. LGTMe answers
  each request once and never grants it "for the session"; only the
  permissions you allow are granted. If your own Codex config never asks or
  gives full access, LGTMe keeps that, as it does for Claude Code's mode. For
  Codex, the kept credentials are its OpenAI, Azure OpenAI and AWS ones, and
  a clone with changed `.codex/` or `.agents/` config isn't used as the
  agent's folder.
- **Nothing is posted without you.** Reviews are submitted only when you press
  Submit, never retried blindly, and reconciled so a lost response can't post
  twice. LGTMe itself posts nothing else; a tool of your own MCP servers that
  you allow (a GitHub server's "add comment", say) can.
- **Signed releases.** Every release's checksums are signed with the project's
  ed25519 key. `lgtme update` always verifies the signature; the installer
  verifies it when OpenSSL 3 is available and otherwise warns and checks the
  checksum alone.

## What CI checks

Every pull request and release build runs a `security` job alongside the tests:

| Check | What it catches |
| --- | --- |
| `govulncheck` | Known vulnerabilities in reachable Go code and the standard library |
| `staticcheck` | Bugs and suspicious code |
| `gosec` | Insecure patterns; fails on medium severity and up. Each `#nosec` carries a justification |
| `gitleaks` | Secrets in the full git history (pinned, checksum-verified binary) |
| `zizmor` | Insecure GitHub Actions workflows and Dependabot config |
| Go fuzzing (nightly) | Panics and broken invariants in version parsing, PR references and agent stream decoding |

All tool versions are pinned. Third-party actions are pinned to full commit SHAs,
and checkouts don't keep credentials, except in the release job, which pushes the
tag. Workflow tokens are read-only except `contents: write` in the release job and
`pull-requests: write` in the job that maintains the release PR. Dependabot opens
weekly grouped updates. Each release ships an SPDX SBOM per archive, listed in the
signed `checksums.txt`.

## Repository settings

The repository is public. GitHub secret scanning with push protection, CodeQL,
Dependabot alerts and security updates, and private vulnerability reporting are
on. A ruleset protects `main` and `develop`: no force-pushes or deletion,
changes only through pull requests, and the CI checks must pass. Workflows from
first-time contributors' forks wait for approval. The release signing key is a
secret of the `release` environment, which only `main` and `develop` can use.
