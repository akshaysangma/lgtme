# Spike M1.5: agent permissions, MCP round trip, PR reads (2026-11-27)

Reproduce: `go test -tags spike -count=1 -v ./internal/spikes/agents/`
(uses the real `claude` and `opencode` CLIs with your own logins; costs about $0.02).

Setup for every test: the agent's working folder is a throwaway "home" repo; the
"PR worktree" is a separate git repo with two commits, attached the safe way
(Claude Code: `--settings '{"permissions":{"additionalDirectories":[wt]}}'`;
ACP: `additionalDirectories`). `internal/spikes/agents/testbridge` stands in for
LGTMe's MCP bridge (tools `approve`, `propose_comment`, `pr_diff`) and logs every call.

Versions: Claude Code 2.1.332 (model haiku), OpenCode 2.4.2 (its default model).

## Results

| # | Test | Result |
|---|---|---|
| 1 | Claude: permission prompt tool, allow (`--permission-prompts host --permission-prompt-tool mcp__lgtme__approve`) | ✅ Bash call routed to `approve` with `{tool_name, input:{command, description}, tool_use_id}`. Returning `{"behavior":"allow","updatedInput":<input>}` as one text block let it run |
| 2 | Claude: same, deny | ✅ `{"behavior":"deny","message":…}` blocked the command; Claude reported it as denied |
| 3 | Claude: MCP round trip (`propose_comment`, pre-allowed with `--allowedTools mcp__lgtme__propose_comment`) | ✅ Exact typed args reached the bridge; the tool's reply ("P-1") reached Claude. No approval prompt. Claude first called `ToolSearch` (MCP tools are loaded on demand) |
| 4 | Claude: read the PR from a foreign cwd | ✅ Correct answer, **but Claude chose `cd <wt> && git show …` via Bash**, which went to `approve`, not `Read` or `pr_diff` |
| 5 | OpenCode ACP: MCP round trip + shell + read attached folder, default config | ✅ functionally. ⚠ **The shell command ran with no permission request**: OpenCode's default policy is allow-all |
| 6 | OpenCode ACP: same, with LGTMe's rules injected via `OPENCODE_CONFIG_CONTENT` (`shell`, `edit`, `external_directory` → `ask`) | ✅ One `session/request_permission` (`name: shell`, `title: <command>`, `kind: execute`, `locations`), answered `allow_once` → it ran. MCP round trip and reading the attached folder still worked (the attached folder needed no extra approval) |

## Conclusions for the design

1. **Claude permissions go through LGTMe's MCP `approve` tool** (the documented route),
   not the undocumented stdio control protocol. Confirmed request and response shapes above.
2. **LGTMe's `approve` handler is a policy engine, not just a UI relay:**
   - **auto-allow read-only inspection scoped to the PR worktree**: `git show/diff/log/blame/status`, `cat`, `head`, `sed -n`, `grep`/`rg`, `ls`, `find` without `-exec`/`-delete`, including `cd <wt> && …` chains whose every subcommand is read-only;
   - **ask the user** for everything else (running tests, any write, network);
   - **deny** writes outside the PR worktree.
   Without this, the user gets an approval card for every harmless `git show` (test 4).
   Command parsing must be conservative (compound commands, subshells, redirections → ask).
3. **Steer reads to MCP tools:** instructions prefer `pr_diff`/`pr_file`/`pr_grep`, which
   need no approval and can't touch anything outside the worktree.
4. **Pre-allow LGTMe's own MCP tools** (`--allowedTools mcp__lgtme__*` for Claude;
   `<server>_<tool>` allow rules for OpenCode), so findings never prompt.
5. **OpenCode adapter must inject permission rules** with `OPENCODE_CONFIG_CONTENT`
   (verified working in V2). Minimum rules: `shell` ask, `edit` ask, `external_directory`
   ask, `lgtme_*` allow, plus the read-only auto-allow list. ⚠ Still to verify: how these
   rules combine with your clone's own `opencode.json` (last match wins; if your project
   config allows shell, it would win, which is acceptable for *your* trusted clone, but
   should be shown in the UI).
6. **Every ACP profile needs a "default permissions" check** in its conformance test:
   an agent that runs a shell command without asking, despite LGTMe's rules, is refused.
7. MCP tools on Claude are loaded on demand (`ToolSearch`), which costs one extra step per
   session. Acceptable; keep tool names and descriptions explicit so they're found.
