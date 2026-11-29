# Thin slice: contracts

Goal: one end-to-end path on a real PR (`akshaysangma/lgtme-sandbox#1`):
open PR → select lines → ask the AI → streamed answer inline → the agent's
`propose_comment` becomes a proposal → accept into a draft → submit one GitHub review.
Deliberately bare: no dashboard, no syntax highlighting, no virtualization (M2–M3).

Design source of truth: `PLAN.md` (sections 0, 0.4 and 4). This file fixes the
**interfaces between packages** so they can be built in parallel.

## Process and files

- `lgtme serve` runs the server; `lgtme open [owner/repo#N | URL]` starts it if needed and
  opens the browser: on the PR, or on the home page without one. State lives under
  `~/.lgtme/` (no spaces in paths): `state/lgtme.db` (SQLite), `state/server.json` (port, pid; 0600), `state/cli.token` (0600),
  `state/bridge.token` (0600), `state/bridge.sock` (unix socket, 0600), `repos/<o>/<r>.git`,
  `wt/<o>/<r>/<n>`, `home/<o>/<r>`, `logs/`.
- Env overrides: `LGTME_HOME` (root dir, used by tests), `LGTME_PORT`, `LGTME_AGENT`
  (`claude` default, `opencode`, `gemini`, `codex`), `LGTME_AGENT_MODEL` (replaces the saved
  default model while set; see "Models"), `LGTME_AGENT_BIN` (path of `claude`),
  `LGTME_OPENCODE_BIN`, `LGTME_GEMINI_BIN`, `LGTME_CODEX_BIN`, `LGTME_NO_BROWSER=1`.

## Agents (`internal/agent`, `internal/acp`, `internal/codexapp`)

```go
type Spec struct {
    Key, ResumeID, Cwd, Worktree, Instructions, Model string
    Bridge  []string // command that starts `lgtme mcp-bridge` for this session
    // Approve asks LGTMe whether the agent may run a tool call (policy, remembered
    // "Allow for this PR" actions, then the user). tool uses LGTMe's policy vocabulary
    // (Bash, Read, Edit, Write, WebFetch, …); input follows Claude Code's shapes.
    Approve func(ctx context.Context, tool string, input map[string]any) (allow bool, message string)
}
```

- **One approval path.** `App.approve(ctx, prKey, tool, input)` (`internal/app/approve.go`) runs
  `policy.Evaluate`, then the PR's remembered "Allow for this PR" actions, then a pending
  `Permission` the UI answers. Claude Code reaches it through the bridge's `approve` tool
  (`--permission-prompt-tool`); ACP agents and Codex through `Spec.Approve`, which the app sets
  on every session. A call with no input but a description (OpenCode or Gemini CLI calling
  another MCP server's tool without arguments, or an ACP call LGTMe can't read, marked
  `policy.InputUnseen`) is `Verdict.Unseen`: its card says LGTMe can't see what it sends, and it
  is never remembered.
- **Your own MCP servers, like a local session.** Every agent loads the user's own MCP servers
  (and, for Claude Code, claude.ai connectors and skills) next to LGTMe's: Claude Code gets
  LGTMe's server through `--mcp-config` without `--strict-mcp-config`, Gemini CLI runs without
  `--allowed-mcp-server-names`, OpenCode and Codex keep their configured servers. The PR's
  own agent config never loads: the worktree is only a file-access permission
  (`--settings` `permissions.additionalDirectories`, ACP `additionalDirectories`,
  `--include-directories`), never the working folder. `TestLiveClaudeMCPServers` checks this
  against the real `claude` without a model (its stream's init event lists the servers). The agent's own "always allow" is never chosen (it would save rules in the user's
  project); LGTMe remembers instead.
- **Harness selection:** `cmd/lgtme/agents.go` has one row per agent CLI (id, name, binary and
  override variable, adapter). `lgtme serve` builds the `LGTME_AGENT` one; `lgtme doctor` lists
  every row (Claude Code, OpenCode, Gemini CLI, Codex) with path and version, and for Codex
  whether `codex login status` says it is logged in.
- **ACP client** (`internal/acp`): newline-delimited JSON-RPC over the agent's stdio; initialize
  (no client fs or terminal), `session/new` with `cwd` = `Spec.Cwd` and LGTMe's bridge in
  `mcpServers`, `additionalDirectories: [worktree]` when advertised, `session/resume` when
  advertised (else `session/load`, whose replay is dropped), `session/prompt` with
  `session/update` streaming, `session/cancel`, `session/request_permission`. The agent runs in
  its own process group; a cancelled turn that doesn't end within 5 s kills it
  (`ErrSessionDead`, then resumed). Errors: missing binary → `ErrAgentNotFound`; process exit →
  `ErrSessionDead`; `session/resume` or `session/prompt` saying the session is unknown (invalid
  params) → `ErrSessionLost`; `auth_required` and provider 401/429/529 → `auth`, `rate_limit`,
  `overloaded`. The instructions go with the first prompt of each process as an
  `audience: ["assistant"]` block (ACP has no system prompt), with LGTMe's tool names rewritten
  to the agent's (`lgtme_pr_diff` for OpenCode).
- **Tool vocabulary** (`internal/agent/acptools.go`): OpenCode sends its tool id and input
  (`shell {command, cwd}`, `read {path}`, `edit {path, oldString, newString}`, `write`,
  `patch`, `webfetch`, `websearch`, `lgtme_<tool>`, …); Gemini CLI sends only a kind, a title
  (the command, for shell), locations and diffs, plus `_meta["gemini-cli"].mcp` for MCP calls.
  Both map to `Bash`/`Read`/`Edit`/`Write`/`WebFetch`/`mcp__lgtme__<tool>`; a shell command run
  outside the agent's folder is checked as `cd <dir> && <command>`. Calls that can't be read
  (no path, or a named shell call without `rawInput.command`: its title is only a label) become
  unknown tools, which always ask; only Gemini's nameless `execute` calls use the title as the
  command. When a call touches several files (a patch; Gemini read, edit, delete and move calls
  with several locations or diffs), every path goes to the policy as `file_paths` (a LGTMe
  extension to the Read/Edit/Write inputs): each is checked (outside or `~` → a read asks, a
  write is denied), and the card says "Edit a.go and 2 more" and lists every file and change.
- **OpenCode** (`opencode acp`, verified with 2.4.2): the worktree is attached with
  `additionalDirectories` (file access only; OpenCode loads config, commands and skills from the
  cwd, not from additional directories). OpenCode allows everything by default, so
  `OPENCODE_CONFIG_CONTENT` (applied after global and project config; the user's own inline
  config is kept) adds, in order (last match wins): `*` → ask (so the user's own MCP servers'
  tools, sub-agents, skills, shell, edits, web access and anything new reach LGTMe's policy);
  `read`, `glob`, `grep` → allow, with `external_directory` → ask so paths outside the cwd and
  the worktree still ask; `question` → allow (LGTMe offers no forms, so OpenCode cancels
  questions); `todowrite` → allow (the agent's own to-do list); `execute` (Code Mode) → deny, so each tool call is separate and checked;
  `lgtme_propose_comment`, `lgtme_pr_diff`, `lgtme_pr_file` → allow, by exact name;
  `lgtme_approve` → deny. An agent's own rules (`agent.<name>.permission`) apply after the
  global ones, so the injected config also defines LGTMe's own primary agent `lgtme` (no rules
  of its own) and sets `default_agent` to it; after `session/new` or a resume, LGTMe checks the
  session's `mode` config option and switches to `lgtme` (`session/set_config_option`), refusing
  to start if it can't. Verified without a model against 2.4.2 (`opencode debug agents
  --standalone`, ACP `session/new`; `TestLiveOpenCodeAgentRules`). The user's saved approvals
  still apply. OpenCode's permission request for another server's MCP tool may carry no input:
  the card then says LGTMe can't see what the call sends, and it can only be allowed once. A rejected permission ends OpenCode's turn (`stopReason:
  cancelled`); LGTMe reports that as a finished answer with a note, not as "Stopped".
  Sub-agent (child session) updates are hidden; their permission requests are still answered.
- **Gemini CLI** (`gemini --acp`, or `--experimental-acp` on versions whose `--help` lacks
  `--acp`): no `additionalDirectories`, so the worktree is attached with
  `--include-directories` and LGTMe refuses to start when `context.loadMemoryFromIncludeDirectories`
  is on (in the user's or the working folder's settings), so the PR's `GEMINI.md` isn't loaded.
  Flags (each only if `--help` lists it): `--approval-mode
  default` unless the user's own `~/.gemini/settings.json` sets `general.defaultApprovalMode`
  (reported as the permission mode), `--skip-trust` (an untrusted folder wouldn't connect MCP
  servers), `--model`. **Live verification pending:** Gemini CLI isn't installed where this was
  built; the adapter is tested against the fake agent only (`go test -tags live -run
  TestLiveGemini ./internal/agent/` runs it when `gemini` is on PATH).
- **Models** (`agent.Models`, `ModelLister`, `ModelSetter`, `ModelError`, `ErrModelRestart`).
  What each agent offers, checked against the real CLIs (Claude Code 2.1, OpenCode 2.4.2; Gemini
  CLI from its source; Codex from its app-server JSON schema, 0.172.0):
  - *Claude Code:* the harness lists the aliases `sonnet`, `opus`, `haiku` and takes any other
    name (`Custom`). The model is fixed per process, so a switch reopens the session with
    `--resume <session> --model <m>` (`SwitchResume`); the conversation is kept (live test:
    haiku → sonnet, the second answer still knows the first). Each turn's `system/init` event
    names the model (`Result.Model`). An unknown name starts fine and fails the turn with
    `error: "model_not_found"` → `ErrorKind "model"`.
    `--resume` without `--model` keeps the model the session last used (tested: haiku stays
    haiku), so for "the agent's own default" a resume passes the configured default explicitly:
    `ANTHROPIC_MODEL`, else `model` from the user's, project's or local project settings
    (`UserModel`, also reported as `Models.Default`). When none is set, `ResumeKeepsModel` makes
    the menu say that "Agent default" keeps the conversation's last model.
  - *OpenCode:* `session/new`, `session/resume` and `session/load` return `configOptions` with a
    `select` option `{id: "model", category: "model", currentValue, options}` (also `effort` and
    `mode`, unused). `session/set_config_option {configId: "model", value}` switches the running
    session and returns the full list; an unlisted value is refused (`-32602 model not found`).
    `session/set_model` doesn't exist. The model is stored with the session (a resume keeps it).
  - *Gemini CLI:* `session/new` and `session/load` return the unstable
    `models: {availableModels: [{modelId, name, description}], currentModelId}` ("auto" by
    default); `session/set_model` (unstable) switches with any name; `session/set_config_option`
    doesn't exist. `--model` sets it per process; a version without `session/set_model` is
    restarted with the new `--model` and the session loaded (`SwitchResume`; `SwitchNew` when it
    can't load sessions either, which the menu says).
  - The ACP adapter reads either shape (`acp.SessionInfo.Model`, groups flattened), follows
    `config_option_update`, and reports the agent's own default (the current model of a new
    session). A session opened with `Spec.Model` switches right after `session/new`/resume when
    the agent isn't already on it. Agents with neither method say `SwitchNone`.
  - *Codex:* `thread/start` and `thread/resume` return the thread's `model`; `model/list`
    (paged with `cursor`/`nextCursor`) lists `{id, model, displayName, description, hidden,
    isDefault}`: hidden ones are skipped, `isDefault` is the agent's default, and names not listed
    can still be typed. `turn/start` takes `model` "for this turn and subsequent turns", so
    `SetModel` only records it and the next `turn/start` sends it, in the same thread and process
    (`SwitchLive`); it's sent once, then Codex keeps it. `codexErrorInfo: "modelNotFound"` (or
    `turn/start` refusing the params when a model was sent) is a model error; `model/rerouted`
    sets that answer's model.
  - **App:** each PR's model is resolved as: the PR's own choice (`pr_models`; `""` = the agent's
    own default) → `LGTME_AGENT_MODEL` → LGTMe's saved default for the agent (`settings`
    `model.default.<harness>`) → the agent's own default, which is named explicitly when the
    agent reported it (a resumed session may be on another model). Before each question the
    session is moved to that model: `SetModel` in place, else (`ErrModelRestart`, or a session
    without `ModelSetter`) closed and reopened with `ResumeID`. A running answer keeps its model.
    A refused model (`*ModelError`, or `ErrorKind "model"`) fails that answer with a message
    pointing at the menu, keeps the session, and shows on the chip until the next success or
    choice. The models an agent last listed are saved (`settings` `models.<harness>`), so the
    menu has them after a restart before the first question. Each answer stores its model
    (`messages.model`). Store migration 8 adds `settings`, `pr_models` and `messages.model` (7 is #27's).
- **Tests:** `internal/acp/acptest` is a scripted fake ACP agent (the test binary re-executed),
  with OpenCode and Gemini flavours: streaming, tool calls, permissions allow/deny/cancel,
  cancel, an agent ignoring cancel, crash, resume and load, error kinds, models (listed, switched,
  refused, missing `set_model` or resume; a per-session history for `[recall]`), and the app's
  full permission round trip (`internal/app/acp_test.go`) and model switches
  (`internal/app/models_test.go`). Live: `go test -tags live -run TestLive
  ./internal/agent/` (real `opencode acp`, real `lgtme mcp-bridge`); `-run
  'TestLive(Claude|OpenCode)ModelSwitch'` switches models mid-conversation with the real CLIs.

### Codex harness (`internal/agent/codex.go`, `internal/codexapp`)

`LGTME_AGENT=codex` drives the OpenAI Codex CLI through its native app-server protocol
(`codex app-server`: JSON-RPC 2.0 without the `jsonrpc` field, one message per line over
stdio). Coded against the JSON schema from `codex app-server generate-json-schema` of
Codex 0.172.0; the handshake, thread start, resume errors, login detection, MCP setup and
the sandbox were checked against that binary without a login. **Turns with a real login are
not verified yet**: run `go test -tags live -run LiveCodex -v ./internal/agent/` on a machine
where `codex login` has been done.

- **Process:** one `codex app-server` per PR session, started in the agent folder
  (`Spec.Cwd`, never the worktree), in its own process group, with the agent environment
  (no GitHub tokens; `CODEX_*`, `OPENAI_*`, `AZURE_OPENAI_*`, `AWS_*` kept). The reader never
  blocks (notifications are queued); Close sends stdin EOF, then SIGTERM, then SIGKILL; a stop
  that Codex ignores for 5 s kills it. Exit → `ErrSessionDead` (the app resumes the thread).
- **Flow:** `initialize` → `initialized` → `config/read {cwd}` (the user's approval and
  sandbox settings, as Codex resolves them) → `account/read` → `thread/start {cwd,
  approvalPolicy, sandbox, developerInstructions, model}` or `thread/resume {threadId,
  excludeTurns: true, …}` → `model/list` (every page) → `turn/start` per question (with
  `model` after a switch; see "Models"). A resume error (`no rollout found for
  thread id …`, code -32600) → `ErrSessionLost`. `turn/interrupt` stops a turn.
- **Instructions:** `Spec.Instructions` go in `developerInstructions`. Codex also loads
  `AGENTS.md` from the agent folder (the clean home's, or your trusted clone's), never from the
  PR worktree, which isn't the cwd. The clone trust check also covers `.codex/` and `.agents/`.
- **PR access:** the read-only sandbox can read the whole disk, including the worktree, and
  write nothing (checked with `command/exec` on Linux). The worktree is never made writable.
- **MCP:** LGTMe's bridge is passed with `-c mcp_servers.lgtme.command=…`, `args=[…]`,
  `enabled_tools=["propose_comment","pr_diff","pr_file","report_design"]` (the bridge's `approve` tool is
  Claude's hook and is hidden) and `default_tools_approval_mode="approve"`. Your own Codex MCP
  servers still load, as with every agent.
- **Permissions:** unless your Codex config sets `approval_policy = "never"` or
  `sandbox_mode = "danger-full-access"` (then LGTMe passes your settings through and the UI
  shows "doesn't ask"), LGTMe pins `approvalPolicy: "untrusted"` (every command asks, unless one of the user's
  own exec-policy rules in `~/.codex/rules` allows it) and `sandbox: "read-only"`, and refuses a
  Codex older than 0.149.0 (from `initialize`'s `userAgent`), whose `untrusted` still ran its
  known-safe list (`cat`, `rg`, `git show`…) silently. The read-only sandbox reads the whole disk;
  restricting readable roots needs Codex's experimental permission profiles
  (`thread/start.permissions`), which LGTMe doesn't use yet. `LGTME_ALWAYS_ASK=1` always
  pins them. Approval requests go to `Spec.Approve` (LGTMe's policy, remembered actions, then
  you): `item/commandExecution/requestApproval` → `Bash {command, cwd}` (the `bash -lc '…'`
  wrapper is unwrapped; another folder becomes `cd <dir> && …`; network prompts → `WebFetch`),
  `item/fileChange/requestApproval` → `Write`/`Edit {file_path, …}` per file,
  `item/permissions/requestApproval` → only the approved subset is granted (reads as `Read`,
  writes as `Write`, network as `WebFetch`). Answers are `accept`/`decline` (never "for the
  session": "Allow for this PR" is remembered by LGTMe). Without `Spec.Approve`, everything is
  declined. MCP elicitations are declined. Folders and files Codex reports with symlinks resolved (macOS's
  `/var` is `/private/var`) are mapped back to the agent folder's and the worktree's own
  spelling before the policy sees them.
- **Events:** `item/agentMessage/delta` → text (separate agent messages get a blank line
  between them); `commandExecution`, `mcpToolCall` (`mcp__<server>__<tool>`), `fileChange` and
  `webSearch` items → tool start/end; `error` with `willRetry` → a notice. Other threads
  (sub-agents) are hidden.
- **Errors:** no login (`account/read` → no account) → `auth` with "Run `codex login`", and the
  next question restarts Codex so it reads the new login. A failed turn's `codexErrorInfo`:
  `unauthorized` or HTTP 401 → `auth`; usage, rate and spend limits or HTTP 429 →
  `rate_limit`; `serverOverloaded`, `internalServerError` or HTTP 5xx → `overloaded`;
  `modelNotFound` → `model`. Missing binary → `ErrAgentNotFound`. Codex reports no cost.

## Package interfaces (Go)

### `internal/diff` (helper C)
```go
type Side string            // "LEFT" | "RIGHT"
type LineKind string        // "ctx" | "add" | "del"
type Line struct {
    Kind      LineKind `json:"k"`
    Old       int      `json:"o,omitempty"` // 0 for added lines
    New       int      `json:"n,omitempty"` // 0 for deleted lines
    Text      string   `json:"t"`
    NoNewline bool     `json:"nn,omitempty"`
}
type Hunk struct {
    Header                                 string `json:"header"`
    OldStart, OldLines, NewStart, NewLines int    `json:"-"`
    Lines                                  []Line `json:"lines"`
}
type File struct {
    Path      string `json:"path"`
    PrevPath  string `json:"prevPath,omitempty"`
    Status    string `json:"status"`   // added, modified, removed, renamed, …
    Additions int    `json:"additions"`
    Deletions int    `json:"deletions"`
    Binary    bool   `json:"binary,omitempty"`
    TooLarge  bool   `json:"tooLarge,omitempty"` // GitHub sent no patch
    Hunks     []Hunk `json:"hunks"`
}
// Anchor mirrors GitHub's review-thread fields. Line/Side is the END of the range.
type Anchor struct {
    Path      string `json:"path"`
    FileLevel bool   `json:"fileLevel,omitempty"`
    StartSide Side   `json:"startSide,omitempty"`
    StartLine int    `json:"startLine,omitempty"`
    Side      Side   `json:"side,omitempty"`
    Line      int    `json:"line,omitempty"`
}
func ParsePatch(patch string) ([]Hunk, error)
func (f File) LineText(side Side, line int) (string, bool)
// Validate checks: path in files; side lines exist (RIGHT = add/ctx by New, LEFT = del/ctx by Old);
// start and end in the SAME hunk; start before end; quoted (if non-empty) equals the end line's
// text ignoring leading/trailing whitespace. On a quoted mismatch it searches the file's hunks for
// the quoted text and returns *AnchorError with Suggest set. FileLevel anchors need only the path.
func Validate(files []File, a Anchor, quoted string) error
type AnchorError struct { Reason string; Suggest *Anchor }
// Reanchor places an anchor by its quote when the line number is a little off: the line on the
// same side within ReanchorWindow (10) lines of the end line whose trimmed text equals the quote's
// last non-blank line; only a unique match counts. A range keeps its length when the shifted range
// is valid, else becomes that one line. The result always passes Validate.
func Reanchor(files []File, a Anchor, quoted string) (Anchor, bool)
```

### `internal/github` additions (helper C)
- `PR` gains `NodeID string` (GraphQL `id`) and `ViewerLogin` is available via `Client.Viewer`.
- `func (c *Client) PRFiles(ctx, ref PRRef) ([]diff.File, error)`: REST `GET /repos/{o}/{r}/pulls/{n}/files`,
  `per_page=100`, all pages (max 3000 files), patches parsed with `diff.ParsePatch`.
- `func NewWithBaseURL(token, baseURL string) *Client` for tests.
- GraphQL errors become a structured `*GraphQLError{Errors []struct{Type, Message string; Path []any}}`
  and partial `data` is still decoded.

### `internal/review/submit` (helper C)
```go
type Draft struct { ID int64; Anchor diff.Anchor; Body string; CommitSHA string }
type Request struct {
    PR           github.PRRef
    PRNodeID     string
    Event        string // COMMENT | APPROVE | REQUEST_CHANGES
    Body         string
    Drafts       []Draft
    ExpectedHead string // head SHA the drafts were made against
    OwnPR        bool
    IncludeForeign bool // publish comments in the pending review not written in LGTMe
}
type ItemResult struct {
    DraftID       int64
    ThreadID      string
    Inline        bool   // false: in a review body (GitHub couldn't place it on the diff)
    AlreadyPosted bool   // found in an already-submitted review; not posted again
    Error         string // the thread was anchored on another commit than ExpectedHead
}
type Result struct { ReviewID, URL, State string; Items []ItemResult; BodyNotes int } // BodyNotes: items not inline
type Journal interface {                       // persisted by the caller, so a crash can resume
    ReviewStarted(reviewID string) error
    ItemDone(r ItemResult) error
}
var ErrHeadMoved = errors.New("the PR has new commits since these drafts were written")
var ErrOwnPRVerdict = errors.New("GitHub doesn't allow approving or requesting changes on your own PR")
type ForeignComment struct { Path string; Line int; Body string } // Body shortened; Line 0 = file-level
type ForeignPendingError struct { ReviewURL string; Count int; Comments []ForeignComment } // first 20
func Submit(ctx context.Context, gh *github.Client, req Request, j Journal) (*Result, error)
```
Behaviour (from `docs/spikes/github-review.md`). Calls for the same PR are serialised in-process.
1. Re-read the PR head; if it ≠ `ExpectedHead` → `ErrHeadMoved` (mapping comes in M5).
2. Own PR and Event ≠ COMMENT → `ErrOwnPRVerdict`.
3. **Reconcile** before writing anything. Every posted draft carries `<!-- lgtme:draft:<id> -->`
   (thread body, or its note in the review body). Read **all** of the viewer's reviews
   (`pullRequest.reviews`, every page) and threads (`pullRequest.reviewThreads`, every page):
   - A draft whose marker **and text** are in a submitted review (a submit whose response was
     lost) is not posted again: its item has `AlreadyPosted`. The text must match because
     draft IDs can be reused after a posted draft is deleted. If **every** draft is already
     posted, return that review (URL, state) without writing anything.
   - Reuse the viewer's PENDING review (`reviews(states:[PENDING])`). A thread carrying a
     requested draft's marker is kept: `updatePullRequestReviewComment` if the draft's text
     changed; deleted and re-added if its anchor or commit no longer match. Threads for drafts
     not in the request (deselected, deleted, already posted) or duplicates are deleted with
     `deletePullRequestReviewComment` (`NOT_FOUND` counts as deleted).
   - Pending comments **without** a marker (threads or replies written on github.com) →
     `*ForeignPendingError`, before any write, unless `IncludeForeign`.
   - No pending review → `addPullRequestReview{pullRequestId, commitOID}`; if that fails because
     one appeared meanwhile, read again and adopt it.
4. Each remaining draft: `addPullRequestReviewThread{pullRequestReviewId, path, line, side,
   startLine?, startSide?, subjectType LINE|FILE, body + "\n\n<!-- lgtme:draft:<id> -->"}`.
   `thread == null` (no error) → not inline: add `path:Lx–Ly` + body to the review body notes.
   Call `Journal.ItemDone` after every item (already-posted ones too).
5. If a new thread's `commit.oid` ≠ head (the head moved while posting) → `ErrHeadMoved` with the
   partial result; the review stays pending and the next call reconciles it.
6. `submitPullRequestReview{pullRequestReviewId, event, body (+ notes)}`; return URL. If it fails,
   read the review back: not PENDING any more means it went through (lost response) → success.
All writes use `Client.Mutate` (never retried); every failed or lost write is reconciled by the
next call. A body-only review (no drafts) has nothing to reconcile, so a lost submit of one can be
posted twice.

### `internal/policy` (helper B)
```go
type Decision string // "allow" | "ask" | "deny"
type Request struct {
    Tool     string         // Claude tool name: Bash, Read, Grep, Glob, LS, Edit, Write, MultiEdit,
                            // NotebookEdit, WebFetch, WebSearch, mcp__<server>__<tool>, …
    Input    map[string]any // the tool's input as sent by the agent; Read/Edit/Write also take
                            // "file_paths" (every file of a multi-file call, each checked)
    Worktree string         // absolute path of the PR worktree (read-only inspection allowed)
    Home     string         // agent working folder (reads allowed, writes ask)
}
type Verdict struct {
    Decision Decision; Reason string
    Summary  string // one line for the UI
    Detail   string // full command / path + content preview / URL / query / input JSON, for approval
    RunsCode bool   // shell command that isn't read-only: may run code from the PR
}
func Evaluate(r Request) Verdict
```
Rules: `mcp__lgtme__propose_comment|pr_diff|pr_file|report_design` allow, `mcp__lgtme__approve` deny (it's only
the permission prompt tool) · Read/Grep/Glob/LS allow when paths resolve inside Worktree or
Home, else ask · Bash: parse with `mvdan.cc/sh/v3/syntax`; **allow** only when every simple
command is on the read-only list (git `show|diff|log|blame|status|ls-files|rev-parse|merge-base|cat-file|grep`,
`cat`, `head`, `tail`, `wc`, `nl`, `grep`, `rg`, `ls`, `find` without `-exec/-execdir/-ok/-delete/-fprint*`,
`sed -n` without `w`/`e`), `cd` targets and absolute path arguments are inside Worktree/Home, git
runs in exactly the Worktree or Home root (a PR subfolder can be a bare repo), and there
are no redirections to files (`2>&1`, `>/dev/null` allowed), command/process substitution,
background jobs, subshell assignments or env-var prefixes · simple brace groups are expanded
first, so each resulting path is checked (`wc -l a/{b,c}.go`: unquoted comma lists of plain
words, not nested, no `..`, at most 64 words); other brace expansion asks · anything unparsable → ask ·
Edit/Write/MultiEdit/NotebookEdit → ask (deny if the path is outside Worktree/Home) ·
WebFetch/WebSearch/other MCP tools → ask. Paths are checked lexically; that is safe because the
workspace checks PRs out with `core.symlinks=false` (links become files holding the target), and
every git LGTMe or the agent runs gets `safe.bareRepository=explicit` (`internal/gitenv`).

## HTTP API (as built)

All under `http://127.0.0.1:<port>` (Host must be `127.0.0.1:<port>` or `localhost:<port>`;
cross-site and cross-origin requests are refused). Every `/api/*` request except
`POST /api/session`, `POST /api/cli/key` and `GET /api/health` needs header `X-LGTMe-Token`.
Bodies are JSON, at most 1 MiB, unknown fields rejected. Errors: status 4xx/5xx with
`{"error": "...", "code": "...", "details"?: {...}}`. Owner and repo are lower-cased.

| Method & path | Body → response |
|---|---|
| `POST /api/cli/key` | header `X-LGTMe-CLI-Token` (from `state/cli.token`); `{launchDir, pr}` → `{key}` (one-time, 2 min). Used by `lgtme open`; records the folder it ran in for that PR, or (`pr: ""`, the home page) for the PRs opened from the home page |
| `POST /api/session` | `{key}` (from the URL fragment `#k=…`) → `{token}` |
| `GET /api/home/prs` | → `HomeLists`: GitHub's lists for the home page. Earlier results are returned at once (`stale: true` after 60 s); `?refresh=1` asks GitHub (one search at a time; a refresh within 5 s of the last reuses it). If that fails, the earlier results come back with `error: {code, message}`; with none, the error itself: `rate_limited` (429), `offline`, `github_auth`, `github` (502) |
| `GET /api/home/recent` | → `RecentPR[]`: the 30 PRs opened most recently in LGTMe (from the store), with unsent draft and thread counts |
| `POST /api/open` | `{input}` (pasted `owner/repo#N`, `owner/repo/pull/N` or a github.com PR link, tabs and fragments allowed) → `{owner, repo, number, title}` (owner and repo lower-cased). Loads the PR as opening its page does, so a typo (`400 bad_pr`) or a missing PR (`404 not_found`) is reported before leaving the home page |
| `GET /api/prs/{o}/{r}/{n}` | → `PRView` (and records the visit for the home page's Recent list); `404 not_found` if the PR doesn't exist or isn't visible; cached data if GitHub is unreachable |
| `GET /api/prs/{o}/{r}/{n}/events` | NDJSON stream of `{seq, type, data}`; `{type:"ping"}` every 15 s. Subscribe before fetching the view |
| `POST /api/prs/{o}/{r}/{n}/threads` | `{anchor\|null, question, headSha?, fresh?}` → `Thread`; `409 head_moved` if `headSha` isn't the current head. `fresh: true` asks in a separate session (see "Fresh context" below) |
| `POST /api/prs/{o}/{r}/{n}/design` | `{headSha?}` → `Thread` (kind `design`): asks the agent for the PR's design overview with a fixed prompt (`prompt.DesignRequest`); the report arrives as `design.upserted`. A request still running is returned instead of starting another. `409 head_moved` as for threads |
| `PUT /api/prs/{o}/{r}/{n}/model` | `{model: string\|null, setDefault?}` → `AgentInfo` (`agent` below): the PR's model (`null` follows the default, `""` is the agent's own default). `setDefault` also saves it as LGTMe's default for the agent and the PR then follows it (unless `LGTME_AGENT_MODEL` is set, which replaces the default: then the PR keeps it as its own). Names: letters, digits and `. _ - : / @ + [ ]`, ≤ 200, not starting with `-` (`400 bad_model`). Every loaded PR gets `agent.state` after a default change |
| `POST /api/prs/{o}/{r}/{n}/terminal` | → `AgentInfo`: the user copied `agent.resumeCommand`. Stops the agent process if it's idle, so the next question resumes what the agent saved (terminal turns included) instead of the process's older copy; `409 busy` while an answer runs or questions wait |
| `POST /api/threads/{id}/ask` | `{question}` → the user's `Message` (the agent's reply arrives as events); `429 queue_full`; `400 fresh` on a fresh-context thread |
| `POST /api/threads/{id}/stop` | → `{}` (running answer interrupted; queued ones dropped) |
| `POST /api/permissions/{id}` | `{decision: "allow"\|"always"\|"deny"}` → `Permission` with the decided state. `always` = allow this exact action for the rest of the PR (only if `canRemember`; a Bash command is compared after trimming surrounding whitespace). It also answers the PR's other pending requests for the same action, and the agent is told before the rule is saved |
| `POST /api/proposals/{id}/accept` | `{body?, suggestion?}` → `Draft` (`suggestion: ""` drops the suggested change); `409 state` if already handled |
| `POST /api/proposals/{id}/dismiss` · `/undo` | → `Proposal` |
| `POST /api/prs/{o}/{r}/{n}/drafts` | `{anchor, body, severity, headSha?}` → `Draft`; `409 head_moved` |
| `PATCH /api/drafts/{id}` · `DELETE /api/drafts/{id}` | `{body?, severity?, suggestion?}` → `Draft` · `{}`. A suggestion only on RIGHT lines (`400 not_suggestible`); `""` removes it |
| `GET /api/prs/{o}/{r}/{n}/file?path=…&side=new\|old` | → `{text}`: a PR file's text in the PR or at the merge base (UTF-8, ≤ 1 MB), for rendering Markdown |
| `GET /api/prs/{o}/{r}/{n}/highlight?path=…` | → `{old?, new?, skip?}`: code colours of a file's diff lines. The whole file is tokenized with Chroma at the merge base and the head, then only the diff's lines are kept: `old` has the removed lines, `new` the added and context lines, each `{line: [role, length, role, length…]}` with lengths in UTF-16 units, neighbouring runs of a role merged and a trailing plain run left out. Roles: 0 plain, 1 keyword, 2 string, 3 comment, 4 number or constant, 5 type, 6 function, 7 tag or attribute. Nothing is coloured (`skip` says why) for lock files, generated and minified code, files over 1 MB or 10,000 lines and unknown languages; lines over 1,000 characters stay plain. Cached by merge base, head and path. `503 preparing` until the checkout is ready at the current head |
| `GET /api/prs/{o}/{r}/{n}/image?path=…` | → image bytes (PNG, JPEG, GIF, WebP only; no SVG), from the PR checkout; the UI fetches with its token and shows a `blob:` URL |
| `POST /api/prs/{o}/{r}/{n}/submit` | `{event, body, draftIds, includeForeign?}` → `{url, inline, bodyNotes}`. Error codes: `head_moved`, `own_pr`, `submitting` (one at a time per PR), `foreign_pending` (`details: {reviewUrl, count, comments: [{path, line, body}]}`: the user's pending review on github.com already has comments; resend with `includeForeign: true` to publish them too), `drafts`, `bad_anchor`, `empty`, `github` |

```ts
PRView = { pr: {owner, repo, number, title, url, author, baseRef, headRef, headSha, isOwn, body, viewer},
           files: diff.File[], threads: Thread[], proposals: Proposal[], drafts: Draft[],
           permissions: Permission[],            // pending, and the most recent answered ones
           design: DesignReport | null,          // the latest design overview (for this head if there is one)
           agent: {name, state: "idle"|"starting"|"busy"|"error", error?,
                   sessionId?,                   // the PR's conversation: the open session's, else the stored one the next question resumes
                   resumeCommand?,               // Claude Code, OpenCode: `cd '<agent folder>' && <resume>` (POSIX-quoted), see below
                   permissionMode?,              // the user's own agent mode once a session is open:
                                                 // "default" asks; others (acceptEdits, bypassPermissions, auto, plan…) ask less or never
                   model?: ModelState},
           workspace: {state: "preparing"|"ready"|"error", message?, worktree?, home?, homeKind?: "clone"|"clean"},
           seq }                                 // last event included; apply only events with a higher seq
diff.File = {path, prevPath?, status, additions, deletions, binary?, tooLarge?, parseError?, hunks}
Thread   = {id, kind: "pr"|"lines"|"design", anchor: Anchor|null, messages: Message[],  // design: a PR-level thread asking for the design overview
            fresh?}                              // answered in a separate one-question session
Message  = {id, threadId, role: "user"|"agent", text, status: "queued"|"streaming"|"done"|"error"|"stopped",
            tools: {id, name, summary, status: "running"|"done"|"error"}[], error?, costUsd?,
            model?}                              // agent answers: the model that wrote it (as reported, else as asked)
ModelState = {model,                             // what the next question uses; "" = the agent's own default
              source: "pr"|"env"|"default"|"agent", default, env?, agentDefault?,
              active?,                           // the model the open session reports
              available: {id, name?, description?}[], custom,   // custom: other names may be typed
              switch?: "live"|"resume"|"new"|"none", error?,    // what a switch does; why a model was refused
              resumeKeepsModel?}                 // a resume with no model keeps the last one (Claude Code)
Permission = {id /* string */, threadId, messageId, tool, summary, detail?, runsCode?, reason,
              state: "pending"|"allowed"|"denied"|"cancelled", canRemember, remembered?}
Proposal = {id, threadId, messageId?, anchor, severity, body, evidence,
            state: "proposed"|"accepted"|"dismissed"|"posted", draftId?,
            agentAnchor?,                       // the anchor the agent gave, when LGTMe placed it by quoted_line
            suggestion?,                        // the agent's replacement for the anchored RIGHT lines
            sideRemark?}                        // not part of the user's question: noticed on the way
Draft    = {id, anchor, severity, body, suggestion?, source: "agent"|"you",
            unedited, outdated}                  // unedited: the comment or its suggestion is still the agent's
DesignReport = {headSha, threadId?, createdAt, summary, outdated,   // outdated: headSha isn't the PR's head
                items: {kind: "type"|"function"|"interface"|"flow"|"config"|"other", name,
                        change: "added"|"changed"|"removed", path, line, side, signature?, note?,
                        unanchored?}[],
                flow: {label, path?, line?, side?, unanchored?}[],  // the call flow, in order; steps may be outside the PR
                concerns: string[]}                                 // design-level observations, phrased neutrally
// Items and flow steps follow one rule: anchored → links to its line; unanchored and in a file the
// PR changes → links to the file; in a file the PR doesn't change (flow only) → plain text.
```
```ts
HomeLists = { viewer, fetchedAt, stale?, error?: {code, message},
              requested: PRSummary[],   // review-requested:@me ∪ user-review-requested:@me, newest activity first
              mine: PRSummary[] }       // author:@me; every search is "is:open is:pr archived:false sort:updated-desc …", 50 each
PRSummary = {owner, repo, number, title, url, author, isDraft, updatedAt, viaTeam?}  // viaTeam: requested through a team only
RecentPR  = {owner, repo, number, title, url, author, isDraft, state: "OPEN"|"CLOSED"|"MERGED"|"", openedAt,
             drafts, threads}           // title "" for PRs from before the home page, until opened again
```
The home lists are one GraphQL request with three `search` aliases and only summary fields (no
checks or reviewers), using the token LGTMe already has. Visits are stored in `recent_prs` (store
migration 6, which also lists the PRs that already had threads or drafts).

Ids are numbers except permission ids (strings). Event types (`data` is the full object unless
noted): `thread.upserted`, `message.upserted`, `message.delta` (`{messageId, text}` to append),
`permission.upserted`, `proposal.upserted`, `draft.upserted`, `draft.deleted` (`{id}`),
`agent.state`, `workspace.state`, `design.upserted` (a `DesignReport`), `pr.updated` (`{headSha, previousHeadSha}`: a refresh saw new
commits), `ping`. HTTP replies can be older than events already received; clients should prefer the
stream. After a successful submit the server emits `draft.deleted` and `proposal.upserted` (`posted`).
Text the agent writes after a tool call starts a new paragraph: the server puts a blank line between
it and the text before (in the delta and the saved text alike), whatever the agent, so the two don't
run together. Newlines the agent already wrote there count toward it (Codex and ACP agents start such
text with a blank line themselves), so the boundary is never more than one blank line.

Findings: `mcp__lgtme__propose_comment` (`{path, side, start_line, end_line, quoted_line, severity,
body, evidence, suggestion?, side_remark?}`) validates the anchor with `diff.Validate`. When that fails and `diff.Reanchor` finds
the quoted line nearby, the proposal is placed there and keeps the agent's anchor in `agentAnchor`
(store migration 7, `proposals.agent_anchor`); the tool's reply names both lines, and the UI only
mentions it in the location's tooltip. Otherwise the agent gets the error, with a suggestion when the
quoted text is elsewhere in the file, or the file's commentable line ranges on that side.

Suggested changes (store migration 9: `proposals.suggestion`, `drafts.suggestion`,
`drafts.original_suggestion`): `suggestion` is the exact code that replaces the anchored lines. The
tool's description and the instructions ask for one only when the agent is sure of the exact, small
replacement; more than 50 lines is refused. `\r\n`, trailing newlines and a fence wrapped around the
whole suggestion are removed, unless the lines it replaces start or end with a fence line themselves
(a code block in a Markdown file). The user's edits are cleaned and capped the same way. GitHub applies suggestions only to lines of the PR's new version, so on an
anchor with a LEFT side the fix is appended to the body as plain text ("Suggested change:" and a code
block) and the agent is told. The proposal and the draft show it as a small diff (the anchored lines,
then the new ones) labelled "Suggested change"; Edit first and the drafts drawer edit it like the
comment, and emptying it posts the comment without one. A draft counts as unedited AI text while its
comment *or* its suggestion is the agent's. When posting (`internal/review/submit`), an inline comment
on RIGHT lines gets a `` ```suggestion `` block after the body (the fence is longer than any backtick
run in the code); a draft that goes into the review body gets the plain-text form, since GitHub
applies suggestions only from comments on the diff.

Side remarks (store migration 10, `proposals.side_remark`): when the agent notices something worth
raising that isn't part of the user's question, the instructions and the tool's description ask it
to propose it with `side_remark: true` and mention it in one line, instead of burying "not part of your
question, but…" in the answer. It's a finding like any other (Add to drafts / Edit first / Dismiss),
with a small neutral "side remark" label.
The instructions also ask the agent to propose every verified issue it mentions that's worth raising,
even small ones (as nit or minor) but not style points unless asked, instead of asking "want it posted?": the user adds a finding in one
click or dismisses it, with no extra agent turn.

Drafting by hand: the comment box starts at severity **nit** (agent findings keep the agent's
severity). "Draft a comment from this answer" (`refs.tsx` `draftFromAnswer`) anchors the comment to
the first `file:line` range the answer cites in the thread's file (the start dropped if it's in
another hunk), else to the thread's lines, and pre-fills only the part about it: the
top-level list item that cites it (with its nested items and code), or the paragraph, else the first
paragraph. Fenced code is never split or read as list items. The text is editable as usual.

One-line previews (`markdown.tsx` `plain`, e.g. the submit dialog's draft list) keep code spans' text
without the backticks, drop `*`/`_` only where they mark emphasis (so `MAX_CELLS` stays), and show a
fenced block as `[code]`.

Fresh context (store migration 10, `threads.fresh`): "Ask fresh" on the selection bar opens the Ask
box in fresh mode; the question goes into a new thread marked `fresh` ("fresh context" in its
header). Its job runs in the PR's queue like any other (so findings and permission requests from it
land in its thread), but `App.freshTurn` answers it in a new agent session opened with the same
`agent.Spec` as the PR's session (agent folder, worktree, instructions, model, bridge, approvals),
never resumed or stored, sent the PR context and the question, and closed after the answer. The PR's
own session, its stored id and the head it was told about are untouched. A fresh thread takes one
question: it has no reply box, and asking in it is refused (`400 fresh`).

Design view: the agent reports the overview with the MCP tool `mcp__lgtme__report_design`
(`{summary, items: [{kind, name, change, path, line, side?, signature?, note?}],
flow?: [{label, path?, line?, side?}], concerns?: [string]}`). `kind` and `change` are enums in the
tool's schema (`type|function|interface|flow|config|other`, `added|changed|removed`); any other value is
refused with the list of valid ones. Items and flow steps are anchored by one rule: `side` defaults to
RIGHT (LEFT for a removed item); a negative line, a bad side or a path outside the repository is refused;
the place is **unanchored** if there is no line, the line isn't in the diff, the file isn't one the PR
changes, or (items only) the line doesn't contain any identifier of `name` as a whole word (a trailing
`( … )` qualifier is ignored, so `main (cmd/sync)` looks for `main`).
Unanchored places are kept as the agent wrote them, never moved. An item in a file the PR doesn't change
is refused (put such code in `flow`). Refusals are listed together in one error, so the agent can fix
them in one call; the tool's reply lists every unanchored item and step with the reason, so the agent can
call again with corrected lines. Reports are stored per PR and head (store migration 5,
`design_reports`); a newer report for the same head replaces the older one, and a report for an older
head is shown as outdated.

Agent folder (`workspace.home`): the folder `lgtme open` ran in when it's a trusted clone of the PR's
repository (`homeKind: "clone"`): on the default branch, which tracks a remote whose URL is
`github.com/<owner>/<repo>`, with agent configuration (`CLAUDE.md`, `AGENTS.md`, `GEMINI.md`,
`.claude/`, `.mcp.json`, `opencode.json(c)`, `.opencode`, `.gemini`, `.codex`, `.agents`) identical to
that remote's default branch and no local changes to it. A clone on any other branch isn't used: even
with identical configuration, what that configuration runs (hooks, MCP servers, scripts and what they
load) would come from the branch. Otherwise LGTMe's clean folder (`homeKind: "clean"`), and
`workspace.message` says why the clone wasn't used; it's logged and shown in the agent pill's tooltip.

Permissions: read-only inspection inside the PR checkout and the agent's folder is allowed
silently; writes outside them are denied; anything else asks (unless the user's own agent mode
doesn't ask, or the action was allowed for this PR). `LGTME_ALWAYS_ASK=1` forces asking.

## Frontend (helper A)
- Source `web/src/*.tsx`, Preact + `@preact/signals` vendored under `web/vendor/` (from the npm
  registry tarballs, licences kept), bundled by `tools/webbuild` (esbuild Go API) into `web/dist/`
  (committed). `web/embed.go`: `package web; //go:embed dist; var Dist embed.FS` and
  `//go:generate go run ../tools/webbuild`.
- Single page with two routes: the home page `/#/` and the PR page `/#/pr/{o}/{r}/{n}` (the
  logo in its header links home). Home: a paste box (Enter opens through `POST /api/open`),
  "Review requested from you", "Your pull requests" and "Recent in LGTMe"; each row shows the repo,
  number, title, author, time and hints (draft PR, team request, merged or closed, your unsent
  drafts, AI threads). Keys: `/` paste box, `j`/`k` or arrows move between rows, Enter opens, `r`
  refreshes; coming back from a PR focuses its row. The lists are kept in memory between visits and
  refreshed quietly (when stale, on `r`, and when the tab comes back after a minute).
- PR page (visual spec: `mockup/`, inline threads round): header, file tree,
  unified diff, gutter click/shift-click/drag selection within one hunk, selection bar (Ask AI, quick
  questions, Comment), inline AI threads under the selection (question, streaming text, tool steps,
  permission card with Allow / Deny, proposals with Add to drafts / Edit first / Dismiss / Undo),
  drafts drawer, submit dialog (verdict required; own PR → Comment only; unedited warning), toasts.
- Neutral labels ("Ask AI", "AI finding"); agent name shown as plain text (PLAN §0.2).
- Model picker (`model.tsx`): a chip after the agent pill (`#model-chip`, `m` opens it) with a
  non-modal popover (`role="dialog"`): a `listbox` of "Agent default" and the agent's models (a
  filter combobox when there are more than 8; a typed-in model the list lacks is shown too),
  ↑ ↓ Home End move, Enter/Space choose, Esc and outside clicks close and focus returns to the
  chip; keys typed inside never reach the page shortcuts. Below: an Other field when `custom`, the
  switch note (warning for `new` and `none`), "the answer being written keeps its model" while
  busy, the last refusal, "Default: …" with "Use as default" and (for a PR's own choice) "Follow
  default", and a note when `LGTME_AGENT_MODEL` replaces the default. Answers show their model in
  the footer.
- Agent details (`agentinfo.tsx`): the agent pill (`#agent-pill`) is a button opening a non-modal
  panel (`#agent-menu`, `role="dialog"`) right-aligned under it like the model menu; Esc and outside
  clicks close it and focus returns to the pill. It lists the agent, its permission mode, its folder
  (your clone or LGTMe's clean folder), the session id and the model. For Claude Code and OpenCode,
  once there is a conversation, **Continue in terminal**: Copy, the command, and two notes ("In the
  terminal, your agent's own rules apply." and "Changes in LGTMe's checkout can be lost when the PR
  updates; make real fixes in your own clone."). The command is
  `cd '<agent folder>' && claude --resume <id> --settings '{"permissions":{"additionalDirectories":["<PR checkout>"]}}'`
  (never `--add-dir`, which would load the PR's skills and agent config) or
  `cd '<agent folder>' && opencode -s <id>`; Codex and Gemini CLI get the panel without it until their
  resume commands are confirmed live (#50). Copy is `aria-disabled` while an answer streams or waits
  (title "wait for the answer to finish"). Copy first calls `POST …/terminal`; only when that succeeds
  is the command copied and the thread of the PR's latest message marked "Continued in terminal at
  HH:MM" after that message (kept in the per-PR prefs). A `409 busy` copies nothing and says to wait.
  Checked against the real CLIs without a model call (Claude Code 2.1.332, OpenCode 2.4.2): `claude
  --resume` finds the session only from its folder (`~/.claude/projects/<folder key>/<id>.jsonl`;
  from another folder: "No conversation found") and keeps the same id; the flags parse; an ACP
  `session/new` id is OpenCode's own session id (`opencode session list` in that folder), which
  `opencode -s` opens. Not yet confirmed live: that LGTMe's next answer sees the terminal turns.
  The first `claude` run in a folder Claude Code doesn't trust yet (LGTMe's clean folder) asks to trust it.
- Auth: read `#k=` (and the optional `pr=`) from the URL, `POST /api/session`, keep the token in `sessionStorage`, remove the
  fragment; send `X-LGTMe-Token` on every request; the event stream uses `fetch` streaming (not
  `EventSource`), reconnecting with backoff.
- Hiding files to cut clutter (`filters.ts`, `hiding.ts`, `hidden.tsx`, the tree's filter control):
  each path gets at most one kind; everything else is code and never hidden.
  - **Never hidden**, whatever the rules say: agent instructions and settings (`CLAUDE.md`,
    `AGENTS.md`, `GEMINI.md`, `.github/copilot-instructions.md`, anything under `.claude/`,
    `.cursor/`, `.gemini/`, `.codex/`, `.agents/`, `.opencode/`, `prompts/`), skills and Copilot files
    (`SKILL.md`, `*.instructions.md`, `*.prompt.md`, `*.agent.md`, `*.chatmode.md`, and Markdown under
    `skills/`, `commands/` or `agents/` at any depth); files that run commands on their own
    (`.vscode/tasks.json`, `.vscode/launch.json`, `devcontainer.json`, `.pre-commit-config.yaml`,
    `.husky/`, `lefthook.yml`); config and build files that are code, since they run when tests or
    builds run (`*.config.{js,mjs,cjs,ts,mts,cts}`, `.*rc.js`/`.cjs`/`.ts`, `conftest.py`, `Makefile`,
    `*.mk`, `Rakefile`, `Gemfile`, `build.gradle*`, `setup.py`, `noxfile.py`, `tasks.py`, `Justfile`,
    `Taskfile.yml`, Bazel, CMake, Meson…); CI (`.github/workflows/`,
    `.gitlab-ci.yml`, `.circleci/`); `CODEOWNERS`; licences; dependency manifests (`package.json`,
    `go.mod`, `Cargo.toml`, `pyproject.toml`, `requirements*.txt`, `Gemfile`, `pom.xml`,
    `build.gradle*`); Docker, compose, `*.tf`, nginx/apache `.conf` and the non-code files under
    k8s/helm/charts/deploy/terraform/infra; API contracts (`openapi*`/`swagger*` YAML or JSON);
    translations (`.po`, `.strings`, `locales/`, `i18n/`).
  - **generated** (wins over the rest): lock files and `go.sum`; root `vendor/` and any
    `node_modules/`; `__snapshots__/`, `*.pb.go`, `*_generated.*`, `*.gen.*`, `*.min.js|css`, source
    maps; under `dist/` the build output (non-code files, JS, CSS, maps, `.d.ts`; a Go package named
    `dist` is code); non-code files in a nested `vendor/` (code there stays visible).
  - **tests**: test names (`*_test.go`, `*.test.ts`/`*.spec.ts` with a code extension only, so
    `openapi.spec.yaml` isn't one, `test_*.py`, `*_spec.rb`, `*Test.java`); everything under `test/`,
    `tests/`, `__tests__/`, `testdata/`; non-code files under `e2e/` (code there only by name); Ruby
    files under `spec/`.
  - **config** means editor, lint, format and tooling settings only (`.editorconfig`, prettier,
    eslint, `tsconfig*.json`, `.golangci.yml`, the rest of `.vscode/` and `.devcontainer/`,
    `.github/ISSUE_TEMPLATE/`, `.github/dependabot.yml`, renovate…).
    Plain YAML, TOML and INI aren't hidden.
  - **docs**: Markdown, MDX, reST, changelogs, and doc-like files (text, images) under `docs/`;
    code under `docs/` is code.
  - Hidden kinds: a default in `localStorage` (`lgtme.hideFiles`, out of the box all four) and a
    per-PR override in the per-PR prefs, from the tree header's popover (which lists what each kind
    covers and what is never hidden) or, in windows too narrow for the tree, the header's "N hidden"
    button; `h` shows everything for this visit.
  - Hidden files render nothing in the diff (one per-path computed, so toggling re-renders only the
    files that change) and sit in the tree's collapsed "Hidden (n)" group; clicking one shows it for
    the visit. j/k, the cursor and the viewed count skip them.
  - Nothing is buried: threads and drafts in hidden files show in a banner above the diff and a
    badge on the group; while a finding or permission there waits, the banner turns amber and sticks
    to the top of the diff. Jumps (refs, drafts, design-view items and steps, the header's waiting
    button, n/p) show the file they target; the header's waiting count includes permission requests
    in hidden files; a new finding or permission request in a hidden file raises a notice with Show.
    View-only: the agent and the submit dialog see every file.
  - Hidden code that runs isn't skipped silently (security review M2). "Unopened" means hidden now
    and not marked viewed at this diff (`hiding.ts` `unopened`). A permission card flagged "Runs code
    from this PR" names the unopened hidden tests (code and fixtures) and generated code files that
    run ("1 hidden test file … will run · Show"); the submit dialog has a quiet line "N hidden files
    weren't opened (tests 3, generated 2) · Show". Show reveals them for the visit. The e2e harness turns the default off (`showAllJS`) so other tests
    see the whole fixture; `filters_test.go` turns it back on and holds the table of example paths.
- Code colours (`colours.ts`): the diff renders plain text; each file card asks for its colours
  once laid out (an `IntersectionObserver` puts files on or near the screen first, two requests at a
  time, the rest in the background) once the checkout is ready. `preparing` is retried every 2 s;
  another failure once more after 3 s, then the file stays plain until the page is reloaded. A file's colours are a signal read by
  the file, passed to its tables and lines as props, so a file's lines re-render once when they land.
  Lines build `<span class="tk|ts|tc|tn|tt|tf|ta">` from the runs (no HTML from the server); a line
  whose runs don't fit its text stays plain. The header's Colours button turns them off
  (`localStorage` `lgtme.codeColours`).
- Changed parts within a line (`intraline.ts`): within a hunk, each run of removed lines and the
  added lines after it are paired in order when the counts are close (they differ by at most
  one, or a quarter of the longer run). Each pair is compared by tokens (words, whitespace, single
  other characters; longest common subsequence after the common ends); the differing tokens become
  ranges, a lone space between two of them joins them, and an indentation change alone isn't
  marked. No marks when more than half of a line's non-space text changed; a token-count bound
  checks that before the comparison runs. A file spends at most 3M comparison cells in all
  (`FILE_CELLS`; one pair at most 250k); lines after that get no marks. Computed once per file
  model when the file is open; lines get their ranges as a prop and `codeText` layers them over the
  colour runs as `ch` spans (`tk ch` when a coloured word changed).
- No inline scripts or styles (strict CSP), no `innerHTML` with untrusted text; agent markdown is
  rendered by a small safe renderer (escape first; code spans and fences, bold, lists, links with
  http/https only).
