# LGTMe: plan

Interactive, one-on-one PR review with your local Claude Code session.

## Goal

- See your PRs at a glance: PRs waiting on your review, PRs you wrote, and PRs
  you already reviewed, each with **CI status** and **approval status**.
- Open a PR and read the diff. Select a line or range and ask Claude
  ("is this function necessary?", "is this overengineered?", "are all error
  codes covered?").
- Claude answers from a **real local Claude Code session** that has the PR
  checked out and full access to your tools, MCP servers, skills and
  `CLAUDE.md`. Each PR has **one persistent session** that resumes every time
  you reopen that PR.
- Findings become **draft review comments** tied to file and lines. Edit them,
  then submit them all as **one GitHub review** (Comment, Approve or Request
  changes).
- Just you, one user. macOS on Apple Silicon is the main target; Linux works too.

## Research findings (Nov 2026)

### Nothing on the market does this today
| Tool | Close on | Missing |
|---|---|---|
| GitHub Copilot Chat on PRs (generally available June 2026) | Highlight lines in a PR and ask | Cloud Copilot instead of your local Claude Code; no draft comments; no persistent session per PR |
| tuicr | Terminal review with vim keys, GitHub PRs, submits reviews | You can't ask AI questions inside it |
| critty / revdiff | Line comments sent back to Claude Code | Built for reviewing your own agent's changes, not GitHub PRs |
| gh-dash + octo.nvim | Terminal PR dashboard and full GitHub reviews | No AI |
| CodeRabbit, Claude Code Review, reviewd | AI review bots | One-shot reports, not something you steer line by line |

### Running Claude Code: confirmed
- LGTMe runs the **unmodified `claude` binary** and never reads Claude
  credentials. Anthropic's terms allow signing in to Claude Code with your own
  subscription even when another program runs it (code.claude.com/docs/en/legal-and-compliance).
  Not allowed: pulling the login token out of `~/.claude` and calling the API directly.
- Usage goes to whatever `claude` is logged in with: a subscription
  (`claude auth login`) or an API key (`claude auth login --console`).
- Billing: Anthropic planned to move `-p` and Agent SDK usage to a separate
  credit on 2026-06-15 and **cancelled that on 2026-06-15**. It still counts
  against the subscription, and Anthropic promised advance notice before any
  future change. If that changes, LGTMe can switch to the "channels" mode
  (an interactive session) without other changes (see the connection layer below).
- Streaming mode, tested against Claude Code 2.1.310 on this machine:
  - `claude -p --input-format stream-json --output-format stream-json --verbose --include-partial-messages`
    runs as **one long-lived process per PR**; each question is one JSON line on its stdin.
  - `--session-id <uuid>` creates a session with an ID we choose, and
    `--resume <uuid>` continues it with the **same ID** (verified).
  - Resuming an unknown ID prints `No conversation found with session ID` and
    exits. LGTMe detects this and starts a new session.
  - Events: `system/init` → `stream_event` (live text pieces) →
    `assistant` (full message, tool calls) → `result` (end of turn: cost, errors).
    Login and API failures arrive as `result` with `is_error: true`.
  - `--permission-prompts none`: nothing can hang waiting for an approval
    prompt. Calls that would need approval are denied and reported as
    `permission_denied` events.
  - Interrupt: send `{"type":"control_request","request":{"subtype":"interrupt"}}` on stdin.

## Architecture

```
┌──────────── LGTMe (one Go binary, darwin/arm64 + linux) ────────────┐
│  HTTP server on 127.0.0.1 (random token, Host/Origin checks)        │
│   ├─ Web UI (embedded): dashboard · diff · chat · drafts · submit   │
│   └─ JSON API + streaming answers                                   │
│                                                                     │
│  github/     token from gh or env → GraphQL/REST: dashboard,        │
│              PR details, checks, reviewers, create review           │
│  workspace/  bare clone cache + one git worktree per PR             │
│              (~/Library/Caches/lgtme or ~/.cache/lgtme)               │
│  claude/     connection layer: one long-lived `claude -p`           │
│              (stream-json) per open PR, with resume, interrupt,     │
│              idle shutdown and crash recovery                       │
│  review/     prompt building, <finding> parsing, diff hunk mapping  │
│  store/      SQLite: PR → session, drafts, chat log, review-style    │
│              events, playbook versions (schema migrations)          │
└─────────────────────────────────────────────────────────────────────┘
```

Why a local web UI instead of SwiftUI or a terminal app: a GitHub-style diff
with drag-select is far easier in HTML, the whole thing can be built and
tested from Linux, it ships as one binary for Apple Silicon, and it can be
wrapped as a real macOS `.app` later (Wails or a WKWebView shell) without a
rewrite. A Chrome extension can reuse the same local API.

### Key flows

1. **Dashboard**: one GraphQL query with three searches
   (`review-requested:@me`, `author:@me`, `reviewed-by:@me -author:@me`). Each
   PR shows the CI result (each check run and status context, with links),
   the review decision, and each reviewer's latest state (approved, changes
   requested, pending). Refreshed every 60 s or on demand.
2. **Open a PR**: fetch details → `git fetch` `pull/N/head` and the base branch
   into the cached clone → create or update the PR's worktree, detached at the
   head commit → compute the merge base → render the diff from the local
   `git diff merge-base..head`. The same diff decides which lines can take a
   comment.
3. **Ask**: the selection (path, side, line range, code) plus the question →
   prompt → `Turn()` on the PR's Claude process → answer text streamed live to
   the UI, tool calls shown as "Claude is reading x.go…". The chat log is saved.
   Claude's system prompt describes the PR, the base, the diff command and the
   finding format.
4. **Findings**: Claude writes comment-worthy issues as
   `<finding path="" start="" end="" severity="">body</finding>`. LGTMe saves
   them as drafts, labeled as coming from Claude. You can also write drafts on
   any selection. Drafts can be edited, deleted and tagged by severity.
5. **Submit**: one `POST /pulls/{n}/reviews` with `commit_id = head` and every
   draft as an inline comment (including multi-line comments and LEFT/RIGHT
   sides). Drafts outside the diff, or made against an older head commit, are
   moved into the review body as `path:L12-18` notes, so GitHub never rejects
   the review with a 422. Submission is never retried automatically, so a
   review can't be posted twice.

### Robustness details
- Claude process: own process group; clean stop by closing stdin, then
  SIGTERM, then SIGKILL; restart and `--resume` if it crashes; idle processes
  stopped after 15 min; one question at a time per PR (`ErrBusy`); events
  arriving between questions are discarded; requests Claude sends to LGTMe
  always get an answer so it can't hang.
- GitHub: reads are retried with backoff; review creation is never retried;
  API errors are shown in full.
- git: the token is passed through environment variables, not command-line
  arguments, so it doesn't show up in `ps`; the clone is full rather than
  partial (lazy blob downloads would fail inside Claude's own git commands).
- Local server: binds only to 127.0.0.1, uses a random token for each launch,
  and checks Host and Origin (blocks DNS rebinding and requests from other sites).
- Permissions: Claude is read-only by default (it can read and search code,
  run read-only commands and search the web; edits are denied). Configurable.

## Where sessions start: your folder, with the PR attached (user decision, tested)

**Rule: the PR worktree is never the session's working folder. It's always
attached as an extra folder.**

The working folder (cwd) is chosen in this order:
1. The folder you launched `lgtme` from, if it's a clone of the PR's repo
   (the same as `claude` and `opencode`, which use the folder you're in).
2. The folder LGTMe **remembered** for that repo. Each launch from a clone
   records "repo → folder", and you can change it in Settings → Repositories.
3. Otherwise, a **clean LGTMe folder** per repo,
   `~/Library/Application Support/lgtme/home/<owner>/<repo>`, containing only
   LGTMe's review instructions written as `CLAUDE.md`, `AGENTS.md` and `GEMINI.md`. Every tool
   reads its own file, so the instructions work everywhere without tool-specific tricks.

The PR worktree is attached as an extra folder (Claude Code `--add-dir`, ACP
`additionalDirectories`). The AI reads the PR there and runs tests and checks there.
Author mode edits there. Your own clone is never modified by a review.

**Tested on this machine (Nov 27, 2026), with a fake "PR" folder containing a
SessionStart hook, `.mcp.json`, `opencode.json`, `.opencode/opencode.json` and an
instruction-injection `CLAUDE.md`/`AGENTS.md`:**

| Tool | PR folder as the working folder | PR folder attached as an extra folder |
|---|---|---|
| Claude Code 2.1.310 | hook ran, MCP server started | nothing ran, injection not loaded |
| OpenCode 2.4.2 (ACP) | both MCP config files ran | nothing ran, injection not loaded |

So you get your **full** setup (your user settings plus your clone's
`CLAUDE.md`/`AGENTS.md`, skills and MCP servers), and nothing from the PR
runs. This replaces the earlier `--setting-sources user` restriction. Every new
adapter must pass the same test before it ships.

Remaining risk: if your clone itself is checked out on an untrusted branch, its
config is untrusted too. LGTMe warns when the clone isn't on the default branch.

## Works with any AI coding tool (user decision)

**Update (tested):** most tools speak the **Agent Client Protocol (ACP)**, an
open JSON-RPC standard over stdio. It's native in OpenCode, Gemini CLI, Cursor,
GitHub Copilot CLI, Goose, Qwen and Kimi; Codex supports it through the
protocol's official `codex-acp` adapter. So LGTMe needs only **two adapters**:
- `agent/claude`: Claude Code's own stream-json mode (direct, verified, uses
  the subscription login). Claude over ACP would need Zed's Node-based adapter,
  so the direct route stays.
- `agent/acp`: one generic ACP client plus a small profile per tool (command,
  args, login check, display name). **OpenCode was verified over ACP on this machine:**
  `initialize`, `session/new` with `additionalDirectories`, `session/prompt`,
  streamed `agent_message_chunk`, `usage_update`, `stopReason`, usage tokens,
  in 9 s using the user's own OpenCode login and model. ACP also covers resume
  (`session/resume` / `session/load`), cancel, permission requests (allow once,
  always allow, reject), MCP servers passed per session (for LGTMe's
  `propose_comment` tool) and model selection.

The product must not be tied to Claude Code. Tomorrow it should drive
**Claude Code, Gemini CLI, OpenAI Codex CLI and OpenCode** (and others), each
through the user's own installed and logged-in CLI.

### Shape
```
review core (PRs, worktrees, threads, drafts, GitHub)
        │  uses only this interface
        ▼
agent.Harness ──┬─ claude    (claude -p, stream-json; implemented and live-tested)
                ├─ codex     (Codex CLI JSON event / app-server protocol)
                ├─ gemini    (gemini -p, stream-json output)
                └─ opencode  (opencode serve HTTP API + sessions)
```
```go
type Harness interface {
    Name() string                                 // "claude-code", "codex", …
    Detect(ctx) (Info, error)                     // installed? version? logged in? plan/billing label
    Caps() Caps                                   // what this tool supports (below)
    Start(ctx, SessionSpec) (Session, error)      // new or resume, cwd = PR worktree
}
type Session interface {
    ID() string
    Turn(ctx, Prompt, func(Event)) (Result, error)
    Interrupt() error
    AnswerPermission(reqID string, d Decision) error
    Close() error
}
```
- **Normalized events:** `TextDelta`, `ToolStart`/`ToolEnd`, `PermissionRequest`,
  `Result{usage, cost, errorKind}` (errorKind covers auth, rate limit, overloaded,
  session lost, …) and `Notice`. The UI only ever sees these, never a tool's raw output.
- **Caps** flags drive the UI and degrade it cleanly: `Resume`, `Interrupt`,
  `PermissionPrompts`, `StreamingText`, `SettingsIsolation`, `MCP`,
  `ModelSelect`. For example, no interrupt means the Stop button is hidden;
  no permission prompts means the tool runs in a read-only mode.
- **Findings, pre-review checks and suggestions use MCP**, which all four tools
  support. LGTMe ships its own small MCP server (`propose_comment`,
  `report_check`), so findings work the same everywhere without parsing each tool's output.
- **Prompts are written once** in a neutral template (selection, PR context,
  rules). Each adapter only maps it to its tool's way of adding instructions
  (append-system-prompt, AGENTS.md-style context or a first message), keeping it
  byte-stable across resumes where the tool caches prompts.
- **Safety per adapter:** every adapter must prevent repo-provided
  configuration from running code in an untrusted PR checkout (Claude:
  `--setting-sources user`; the others: their project config files, plugins,
  hooks and MCP servers). An adapter that can't prove this is only allowed on
  *trusted repos*, and the UI shows a warning. Each adapter gets the same
  "malicious checkout" test that was run for Claude Code.
- **Sessions are stored per (PR, tool).** You can switch tool per PR (e.g. ask
  Gemini for a second opinion in the same thread); each tool keeps its own
  session in the same worktree.
- **Shared adapter test suite:** recorded protocol transcripts per tool,
  version and feature detection, and live tests (`-tags live`) for each
  installed tool: stream, resume, missing session, interrupt, permission
  request and isolation.
- **Phase 1 ships the Claude Code adapter.** The interface, events, Caps, MCP
  findings and test suite are built tool-neutral from day one. The other
  adapters are added later, one at a time; each starts with a proof of concept
  that checks its tool's real protocol (only Claude Code's has been checked so far).
- **UI and naming are tool-neutral:** "Ask AI", or the configured tool's name, e.g.
  "Ask Claude" or "Ask Gemini". The top bar pill shows the active tool and its login.
- **Code layout:** `internal/claude` becomes `internal/agent` (interface, events,
  caps) plus `internal/agent/claude` (adapter). The Claude live tests become the
  first adapter conformance tests.

## Layout decision: conversations inline in the diff (user decision)
- Selecting lines and asking opens a **Claude thread right under those lines**,
  like a GitHub review thread: streamed answer, folded tool steps, proposed
  comments, permission requests, and a reply box for follow-ups.
- File questions get a thread at the top of the file. Whole-PR questions go in
  a **PR conversation** thread at the top of the diff, which also holds the
  earlier session history.
- Underneath it's still **one Claude session per PR**. Threads are just views
  anchored to code. One question runs at a time; others are queued and the UI says so.
- No side panel. Drafts open in a **drawer**. CI and reviewers stay in the header.
  A sticky status bar shows threads, proposals, drafts, files viewed and Submit.

## The session always runs in the PR's worktree (user decision)
- One worktree per PR at a **fixed path**:
  `~/Library/Application Support/lgtme/wt/<owner>/<repo>/<number>` (macOS) or
  `~/.local/share/lgtme/wt/...` (Linux). The Claude session's working folder is always that worktree.
- Claude Code stores transcripts and auto-memory **per working folder**, so a
  fixed path keeps resume and memory working.
- New commits on the PR move the worktree to the new head (a detached checkout)
  and tell the session: "head moved abc→def, changed files: …".

## Performance plan
- **Dashboard:** show the last saved data from SQLite instantly, then refresh
  from GitHub in the background. One GraphQL query; track the rate-limit
  budget; conditional requests for REST.
- **Opening a PR:** render GitHub's diff immediately. The worktree is prepared
  in the background. The Claude process starts as soon as the PR opens
  (before the first question) to hide startup time. At most 3 Claude processes
  run at once; the least recently used is stopped and resumed on demand.
- **Big diffs:** draw only visible rows; collapse generated and lock files
  (`go.sum`, `*.lock`, `*.pb.go`, `vendor/`, minified files); files over ~1,000
  changed lines load on demand.
- **Syntax colouring:** done on the server with chroma (Go), cached by file
  version; the browser does none.
- **Streaming:** update only the thread being answered, batched once per
  frame; re-render only the last markdown block.
- **Claude cost and latency:** keep `--append-system-prompt` byte-identical
  across resumes so Claude Code's prompt cache keeps working; PR or head
  changes go in as messages. Send the selection plus diff commands, not the full diff.
- **Front end build:** TypeScript bundled with esbuild's Go API inside the Go
  build (no Node needed); Preact + signals vendored; all assets embedded.
- **Storage:** SQLite in WAL mode; answers stream over server-sent events, one stream per open PR.

## UX principles
1. The code is the centre; the conversation is anchored to it.
2. AI output is always visibly AI: accent colour, dashed proposals, and a
   warning before submitting Claude-written comments you haven't edited.
3. Claims link to evidence: clickable `file:line` references; tool steps fold but stay viewable.
4. Keyboard-first: arrow-key line cursor (Shift extends), `n`/`p` threads, `a`
   ask, `c` comment, `d` drafts, ⌘K command palette.
5. Progress is always visible: sticky status bar.
6. Calm: quiet colours, one primary action per context, collapsible threads and markers.
7. Light and dark themes follow the system; visible focus rings; respects reduced motion.

## Changes after independent review (Fable 5.2, round 1)

Accepted. These replace the earlier design where they conflict.

### Security
- **A PR checkout is untrusted code.** Under `-p`, Claude Code loads the project's
  `.claude/settings.json` hooks and `.mcp.json` servers without asking for
  workspace trust (confirmed in Anthropic's headless docs).
  - *(Replaced by "Where sessions start" above: the PR worktree is attached,
    never the working folder, which keeps your full setup.)* Originally: run
    Claude with `--setting-sources user`, so only your own settings, hooks and MCP servers load.
    **Decided with the user, and tested on this machine (Claude Code 2.1.310):** a
    `SessionStart` hook and a `.mcp.json` server inside the checkout both ran
    with default settings, before any model call and without approval. With
    `--setting-sources user`, neither ran.
  - A **trusted repos** list (opt-in, per repo) loads the project's own
    `.claude/` settings, skills and MCP servers too. It never applies to PRs from forks.
  - Don't put LGTMe's secrets in Claude's environment (no `GH_TOKEN`), so Claude never gets more than your normal `gh` access.
  - Label the PR's `CLAUDE.md` as untrusted content written by the PR author.
  - For fork PRs: no web access and no project MCP servers by default.
- **The local UI is a powerful target**, because it holds the GitHub token and can steer Claude.
  - Clean up all rendered markdown (PR text, comments, Claude's answers).
  - Use a strict Content Security Policy.
  - Keep the session token in an HttpOnly, SameSite=Strict cookie.
- Reject `.` and `..` as owner or repo names. Stop Claude by signalling its **whole process group**, so its MCP servers don't keep running.

### Posting reviews: GraphQL instead of one big request
- Old plan: a single REST request with every comment. One bad line number fails the whole thing (422), and after a timeout it's unclear whether the review was posted.
- New plan:
  1. Create a pending review with `addPullRequestReview`, or reuse your existing one.
  2. Add one comment thread per draft with `addPullRequestReviewThread`, recording which ones succeed or fail.
  3. Submit with `submitPullRequestReview`.
  - After a crash or timeout, LGTMe looks for the pending review and continues where it left off, so a review is never posted twice or half posted.
- Comment line numbers are checked against **GitHub's own diff**, not the local `git diff`, because your git settings can make the two differ.
- For your own PRs, offer **Comment only**. GitHub doesn't let you approve or request changes on your own PR.

### How Claude reports findings: a tool instead of `<finding>` tags
- LGTMe gives Claude a small **LGTMe MCP tool** (via `--mcp-config`):
  `propose_comment(path, side, start_line, end_line, quoted_line, severity, body)`.
- LGTMe checks the location against the diff, using the quoted line of code to confirm it, and **returns an error to Claude** if it's wrong, so Claude can correct it.
- Findings arrive as **proposals**. You accept or dismiss each one; nothing becomes a draft on its own. Any answer can also be turned into a comment.

### Claude session handling
- Answer Claude's permission requests itself (`--permission-prompts host`) and show them in the UI (Allow once, Always allow, Deny). This gives Claude real use of all its tools, with you approving anything risky.
- One background reader numbers each question's events, so a late answer to an interrupted question can never be mistaken for the next answer. If Claude doesn't stop after an interrupt, restart it and resume the session.
- **Terminal handoff:** LGTMe stops its own Claude process before you run `claude --resume`, so two programs never write to one session.
- **Reset or compact a session** from the UI. If an old session has expired, start a new one seeded with a summary saved by LGTMe.
- When the PR gets new commits, tell Claude: *"head moved from abc to def; changed files: …"*

### Product additions to the MVP
- Show existing GitHub comment threads (read-only), and give them to Claude as context.
- **Diff since your last review:** record the commit you reviewed, offer "show changes since my review", and fetch the data for the "new commits" badge.
- An explicit **"You: pending / approved / changes requested"** chip on each dashboard row.
- Keyboard line cursor (`j`/`k` lines, `Shift` to extend, `n`/`p` hunks). Resizable side panel.
- Lines you've asked about get a marker in the margin that links to that question and answer.
- Draft comments in the diff collapse to one-line markers that expand on click, so the code stays readable.

### Moved out of the MVP
- Per-file "viewed" progress, summary drafting with Claude, model picker and cost per answer move to v1.

### Remaining technical items
- Store worktrees and state in `~/Library/Application Support/lgtme`, not Caches, which macOS can purge.
- Show GitHub's diff right away while the first clone runs in the background. Use `git clone --reference` when you already have a local clone.
- If one dashboard search fails, show the others and flag the failure instead of a blank page.
- Fix duplicate reviewers (approved earlier, then asked to review again), and check whether `latestOpinionatedReviews` includes reviews that only commented.

## Phase 2: learning your review style (requested by the user)

Phase 1 ships only step 1 (recording). Steps 2 to 5 are phase 2.

**Opt-in (user decision):** Learning (recording included), Background
pre-review and Automation are separate switches, all **off by default**.
- First run asks once about Learning.
- With Learning off, no learning events are written. The code makes this
  impossible to bypass: the recorder does nothing unless the setting is on.
- Each automation level needs its own switch, plus the measured acceptance threshold.
- "Forget everything" deletes the event tables and all playbook versions.

Goal: learn what code you question and how you review, then use that to
pre-flag new PRs, and eventually to draft or automate reviews in your style.

1. **Record (MVP).** Each action is stored as an event in local SQLite:
   - `question`: PR, path, language, side and lines, the code (hashed, plus a short excerpt), the kind of code (Claude assigns it from a fixed list: retry/backoff, error handling, new abstraction, concurrency, SQL, auth, config, tests…), question type (quick-question kind, or free text sorted into a type), and answer ID.
   - `finding`: proposed, accepted, dismissed, or edited (both versions saved).
   - `review`: what was posted, with comments, severities and verdict.
   Recording starts in the MVP so the history exists before the learning features ship.
2. **Head start (phase 2).** Import your past review comments from GitHub
   (`reviewed-by:@me`, the comment threads and the code each one is on) as
   past events.
3. **Condense (phase 2).** Run regularly, or after every N reviews: Claude reads the
   new events and **updates** `playbook.md`, a list of patterns, each with a
   trigger, what you check, evidence counts and examples. You can edit it, and
   your edits are kept. The playbook is also written out as a Claude Code skill.
4. **Background pre-review (phase 2).** The user asked for this to replace the
   earlier "pre-flags" idea.
   - Trigger: a PR enters "Needs your review", or a PR you reviewed gets new
     commits. Runs are queued one at a time, within the limits set in settings.
   - Runs as the first turn of the **PR's own Claude session**, so Claude
     remembers what it checked when you ask questions later.
   - Each playbook check is reported through the LGTMe MCP tool:
     `report_check(pattern_id, path, side, start, end, status: issue|ok|unsure, evidence, comment?)`.
     LGTMe turns `ok` without evidence (a specific line or test) into `unsure`.
     `issue` results become comment proposals.
   - The UI shows the dashboard status, margin badges (✗ ✓ ?), a pre-review
     panel, and coverage (files no check looked at).
   - When new commits arrive, only checks on the changed parts are re-run.
   - Agree/disagree on each result is recorded per pattern. That accuracy
     measure feeds the playbook and is the gate for automation levels 2 and 3.
5. **Automate (phase 2, last).** Level 2: Claude drafts the full review. Level 3:
   automatic review for PR kinds you choose, allowed only once measured
   acceptance passes a threshold you set; a small sample is still sent to you
   for spot checks.

Storage changes from `state.json` to **SQLite** (`modernc.org/sqlite`, pure Go,
so it still builds for every platform from this machine) with schema migrations.
All of this data stays on your machine.

## Scope additions after mockup review (user decisions)
- **Phase 1:** re-review loop (reply and resolve threads, "since your review",
  Claude told what changed since your last review), suggested-change blocks,
  author mode (Claude addresses comments on your own PRs: edits and pushes in
  the PR worktree, each step with your approval).
- **Phase 1 safety:** drafts on changed code are marked outdated, never lost;
  clear error when Claude fails (including the usage limit).
- **Phase 2:** full re-anchoring and banner for new commits, usage-limit
  display with reset time, "why did CI fail?".
- **Machines:** Mac (Apple Silicon) and WSL/Linux; each keeps its own state.
- **Engineering (phase 1):**
  - check the features Claude reports at startup and warn when the installed version is newer than the last tested one
  - a fake `claude` program that plays back recorded answers, and a fake GitHub server
  - fixed test cases for line mapping
  - browser click-through tests
  - a GitHub Actions macOS arm64 runner
  - a debug bundle
  - install via `go install` or a personal Homebrew formula

## Milestones

| # | Scope | Status |
|---|---|---|
| 0 | Research, protocol checks, Go toolchain, `gh` login, live Claude tests (stream, resume, missing session, interrupt) | **done** |
| 1 | Core: Claude driver, GitHub client, dashboard and PR queries | **written, compiles (linux + darwin/arm64)** |
| 2 | Workspace (clone and worktrees), store, prompts, finding parser, diff/hunk mapping | next |
| 3 | Local server + web UI: dashboard (CI/approvals), diff with selection, chat, drafts, submit | next |
| 4 | End-to-end test on the `lgtme-sandbox` repo (3 PRs: passing CI, failing CI, draft) | sandbox files written, not pushed yet |
| 5 | Polish: keyboard shortcuts, notifications, `.app` wrapper, auto-refresh, existing GitHub comment threads shown in the diff | later |
| **Phase 2** | Learning your review style: playbook, background pre-review (✗ ✓ ?), importing past reviews, automation levels | after phase 1 is in daily use |

## Needed from you
- `claude auth login` on this machine (currently `loggedIn: false`). Until
  then, everything except Claude's answers can be built and tested.

## Open questions
1. ~~Claude's permissions~~ **Decided:** Claude asks you in the UI for anything
   risky (`--permission-prompts host`). Safe reads and searches need no approval.
2. ~~Add Claude's drafts automatically?~~ **Decided:** findings arrive as
   proposals that you accept or dismiss.
3. Test repo visibility: **private** (Actions minutes come from your free quota).
