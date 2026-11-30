# LGTMe: feature list

Priority: **MVP** = release 1 (v0.1.0), the first usable version · **v1** = right after it · **Phase 2** = smarter review, still led by you · **Phase 3** = learning your review style, background pre-review and automation (all opt-in) · **Later** = nice to have.

**Phasing (Nov 29, user decision):** release 1 ships the core loop (install, open a PR, ask your own agent, propose, post one review), the reading views, the four agents and a simple home page. Re-review (GitHub threads, reply/resolve), suggested changes and author mode (discuss posted comments, then approve a plan to apply) move to phase 2 together with claim checking. Learning, background pre-review and automation move to phase 3. Status of each release-1 item: `docs/plan.md`, "Release plan".
Design and decisions: `docs/plan.md` (section 0 overrides later sections).

## 1. Accounts and setup
| Feature | Priority |
|---|---|
| Use the existing `gh` login (`gh auth token`) with no extra setup | MVP |
| Use `GH_TOKEN` / `GITHUB_TOKEN` / `LGTME_GITHUB_TOKEN` if set | MVP |
| Detect the Claude Code login (subscription or API key) and show it in the UI; LGTMe never handles Claude credentials | MVP |
| `lgtme doctor`: checks git, gh, claude, token permissions, the Claude version, and that the streaming protocol works (built: git, token, and which agent CLIs are installed, with versions) | MVP |
| Built-in GitHub sign-in (device code) without gh | v1 |
| Multiple GitHub accounts or GitHub Enterprise hosts | Later |

## 2. PR dashboard
| Feature | Priority |
|---|---|
| **Home page** (`lgtme open` without a PR, or the logo on a PR page): paste a PR link or `owner/repo#N` to open it; **Review requested from you** (yours or a team's), **Your pull requests**, **Recent in LGTMe** with your unsent drafts and AI threads; draft, team and merged hints; GitHub results cached for a minute and refreshed quietly, with a clear message when offline, rate-limited or the token is refused; an **Agent** card with the agent, the permission mode it reported and the default model to change; keyboard: `/` paste, `j`/`k` move, Enter open, `r` refresh | Done |
| Three lists: **Needs your review**, **Your PRs**, **Reviewed by you** | MVP |
| CI status per PR (passing, failing, running, none) with a hover list of each check and a link to its logs | MVP |
| Approval status: review decision plus each reviewer's latest state (approved, changes requested, commented, pending) | MVP |
| Draft, mergeable/conflict, size (+/−, file count), last updated | MVP |
| LGTMe activity per PR: number of Claude questions, unsubmitted drafts | MVP |
| Auto-refresh (60 s) plus manual refresh; "new commits since your last review" badge | MVP |
| Filter by repo, search, open any PR by URL or `owner/repo#N` | MVP |
| Desktop notification when CI fails or someone requests your review | Later |
| Re-run failed CI jobs and merge buttons | Later |

## 3. PR review screen
| Feature | Priority |
|---|---|
| PR header: title, base ← head, author, description, CI summary, reviewers | MVP |
| File tree with change counts, draft count per file, "viewed" checkbox | MVP |
| Unified diff with expandable context (syntax highlighting: **Code colours** under Reading views) | MVP |
| Side-by-side diff | v1 |
| **Select a line or range**: click the line number, shift-click or drag; works on added, removed and context lines | MVP |
| Toolbar on the selection: **Ask Claude**, **Comment**, quick-question buttons | MVP |
| Existing GitHub review threads shown in the diff | MVP |
| Reply to or resolve existing threads | MVP (re-review loop) |
| Keyboard shortcuts: `j`/`k` files, `n`/`p` hunks, `a` ask, `c` comment, `Esc` clear, `?` help | MVP |

### Reading views

| Feature | Priority |
|---|---|
| **Split view:** old and new side by side (Split button or `s`, remembered); select on either side to ask or comment on removed or added lines | Done |
| **Code colours:** syntax highlighting in the diff, always on; whole files are tokenized on the server (Chroma) so multi-line comments and strings come out right; plain text shows first and colours arrive in the background, files on screen first; a muted palette of seven roles that avoids the diff's green and red and the AI's indigo; generated, minified and very large files and very long lines stay plain | Done |
| **Changed part within a line:** a removed line and the added line that replaces it (paired in order within a hunk, when the runs of lines are about as long) mark the words that differ with a stronger tint and an underline, over the code colours, in the unified and split views; no marks when more than half of a line changed | Done |
| **Rendered Markdown:** a "Rendered" toggle for `.md` files showing the document formatted (headings, lists, task lists, tables, quotes, images from the PR), changed blocks marked, removed text where it was; select a block to ask or comment on its lines | Done |
| **Hide tests, docs, config and generated files** (default + per PR); findings in hidden files are always surfaced: hidden files sit in a collapsed "Hidden" group in the tree, `h` shows them for now, and threads, drafts and requests in them show in a banner above the diff; agent instructions and skills, files that run commands on their own (VS Code tasks, dev containers, git hooks), config and build files that are code (`*.config.js`, `conftest.py`, `Makefile`…), CI, CODEOWNERS, licences, manifests, deploy files, API contracts and translations are never hidden; the submit dialog names the hidden files you haven't opened | Done |
| Rendered Markdown side by side with its source; rendered old version | Later |

## 4. Asking Claude (the core)
| Feature | Priority |
|---|---|
| **One persistent Claude Code session per PR**: reopening the PR resumes the same conversation | MVP |
| Runs your real local agent CLI (Claude Code; OpenCode via ACP; Codex via its own `codex app-server` protocol; chosen at install, on the home page or with `lgtme agent`, and `LGTME_AGENT` overrides it; built, Codex not yet verified live) **in your clone (on the default branch with matching agent config; otherwise LGTMe says why) or a clean LGTMe folder**, with the repo's default-branch `CLAUDE.md`/`AGENTS.md`, skills and your settings; the **PR worktree is attached** for reading and running checks (never the working folder) | MVP |
| Each question carries the selection: file, side, line range, the code, and the PR context | MVP |
| Quick questions: *Is this necessary?*, *Overengineered?*, *Error cases covered?*, *Tests cover this?*, *Security risk?*, *Simpler alternative?* (editable list) | MVP |
| Questions about the whole PR or a whole file, with no selection | MVP |
| Answers stream live; Claude's tool use shown inline ("Reading retry.go", "Searching for callers") | MVP |
| Stop button (interrupts Claude cleanly) | MVP |
| Chat history saved per PR, with a divider between earlier visits | MVP |
| Claude can link to code: `file:line` in answers jumps to that place in the diff | v1 |
| Permissions: the agent runs with your own CLI permission settings and full environment, like a session in your terminal; whenever it would ask you, the request shows in the thread with the full command (long file contents and tool input are shortened), to allow once or deny. LGTMe adds no rules of its own | MVP |
| Model picker per PR: a chip in the header, the agent's own models (Claude Code's aliases or any name; the list OpenCode and Codex report), "Use as default" per agent (`LGTME_AGENT_MODEL` replaces it while set), the model of each answer shown; switching keeps the conversation (built) | MVP |
| Effort picker per PR | v1 |
| On a feature branch, give the agent a worktree of the default branch with the clone's agent config | Phase 2 |
| "Review the whole PR first" button that asks Claude for a first pass of findings | v1 |
| **Continue in terminal**: the agent pill opens the agent details (agent, permission mode, folder, session, model) with a command to copy that resumes the PR's conversation in your terminal from the agent's folder, with the PR checkout reachable (built: Claude Code and OpenCode; Codex after #50) | Phase 2 |
| Channels mode (interactive Claude session) as an alternative to streaming mode | Later |

## 5. Findings and drafts
| Feature | Priority |
|---|---|
| The agent reports comment-worthy issues as **findings** through LGTMe's MCP tool (file, lines, severity, comment text, quoted line for validation; a line number a few lines off is corrected from the quoted line) | MVP |
| Findings arrive as **proposals** you accept, edit or dismiss (with Undo); accepted ones become drafts labeled as from the agent or written by you | MVP |
| Write your own draft on any selection | MVP |
| Drafts panel: edit text, change severity (blocker/major/minor/nit), delete, jump to the code | MVP |
| Drafts shown in the diff as pending comments | MVP |
| Suggested changes (GitHub ```` ```suggestion ```` blocks) | Done |
| Drafts kept across restarts and across new pushes to the PR (marked **outdated** after a new push; they go into the review body) | MVP |

## 6. Submitting the review
| Feature | Priority |
|---|---|
| Submit all drafts at once as **one GitHub review**: Comment, Approve or Request changes, plus a summary | MVP |
| Pick which drafts to include | MVP |
| Pre-submit check: drafts on lines outside the diff or on outdated code go into the review body as `path:L12-18` notes, so GitHub never rejects the review | MVP |
| Never submits twice (no automatic retry); link to the posted review | MVP |
| "Draft summary" button: Claude writes the review summary from your drafts | v1 |
| Severity prefix in comment text (`**[major]**`) on or off | v1 |

## 6b. Added after mockup review (user decisions)
| Feature | Priority |
|---|---|
| **Intent summary** pinned at the top of each PR (what it tries to do, risky areas, where to look first) | MVP |
| Proposals need **evidence** (quoted line plus proof); duplicates merged; ordered by severity | MVP |
| **Correctness-first, quiet by default** agent instructions (no style nitpicks unless asked), configurable per repo | MVP |
| Reads the repo's **`REVIEW.md`** (default branch only) as review guidance | MVP |
| "**Were my comments addressed?**" on re-review: the agent proposes resolve or follow-up for each of your earlier threads | Phase 2 |
| "No findings isn't a guarantee" shown when the agent reports nothing | MVP |
| Author mode: each applied change shown as a diff with undo and stop | Phase 2 |
| Automation starts in **observe mode** until accuracy is proven | Phase 3 |
| Review depth (Quick/Standard/Deep) and a daily budget for background pre-review | Phase 3 |
| **Re-review loop:** reply to and resolve GitHub threads (including the author's replies to your comments), a working "since your review" diff, and Claude told what changed since your last review | Phase 2 |
| **Suggested changes:** turn Claude's fixes into GitHub ```` ```suggestion ```` blocks the author applies with one click. Shown as a small diff on the finding and the draft, editable before posting; posted as a suggestion only where GitHub can apply it (lines in the PR's new version), otherwise as plain text in the comment | Done |
| **Author mode:** on your own PR, **Discuss with AI** on each posted review comment (read-only, like a reviewer's thread); then **Make a plan** across the discussed comments; the agent applies it in the PR worktree only after you approve the plan; you review the diff and confirm the push. The plan can also be copied to apply elsewhere | Phase 2 |
| Drafts written before a new push are marked **outdated, never lost** | MVP |
| Clear message when Claude fails (including the usage limit) | MVP |
| New commits mid-review: move the worktree and tell the agent; earlier drafts marked outdated | MVP |
| New commits mid-review: banner and full re-anchoring UI for threads and drafts | Phase 2 |
| Usage-limit display with reset time and queued questions | Phase 2 |
| **Why did CI fail?** Claude reads the failing job's log on your PRs | Phase 2 |
| Runs on both Mac and WSL/Linux; **each machine keeps its own state** (no sync) | MVP |

## 6c. Understanding the design, not just the lines (phase 2 candidates)

**How this relates to LGTMe.** Dex Horthy's talk [Why Software Factories
Fail](https://youtu.be/Ib5GBkD555M) lands where LGTMe starts: humans must keep
reading the code, and review is the bottleneck. LGTMe works on the cost of
review. Your own agent helps you understand the exact lines you're reading, and
nothing gets posted unless you agree. LGTMe is not another review bot.
(See also `docs/plan.md`, "Why LGTMe exists".)

| Feature | Priority |
|---|---|
| **Design view of a PR:** ask the agent for the "program design" of the change (new types, signatures, the call flow it touches), so the reviewer sees the shape before the lines. "Explain the design" in the PR header; the Design panel groups types, interfaces, functions and config with added/changed/removed badges, shows the call flow as numbered steps and design concerns with "Ask about this"; every item jumps to its lines; marked outdated after new commits, with Refresh | Done |
| **Check against intent:** compare the PR with its linked issue or plan, and flag where the code does more, less or something different | Phase 2 |
| **Test sanity check:** with your permission, check that the new tests actually fail on the base commit. A test that passes either way proves nothing | Phase 2 |
| Turn an agent's side remark ("not part of your question…") into a finding with one click: the agent proposes it as a finding labelled "side remark" | Done |
| **Claim checking:** check the PR description's claims against the code; show existing GitHub review threads (reply, resolve) and **Verify** an author's "fixed in …"; **Double-check** the agent's own unverified statements | Phase 2 |
| "Fresh context" second opinion (ask without the PR session's history): "Ask fresh" on the selection bar asks in a new, one-question session; the answer is labelled "fresh context" | Done |

## 7. Learning your review style (phase 3)

**Everything in this section is opt-in and off by default.** There are three separate switches in Settings:

| Switch | What it turns on | Default |
|---|---|---|
| **Learning** | Recording what you ask and how you handle findings; importing past reviews; the playbook | Off (asked once on first run) |
| **Background pre-review** | Checking PRs before you open them (needs Learning, or uses the default checklist) | Off |
| **Automation** | Level 2 (Claude drafts full reviews) and Level 3 (auto-review for kinds of PR you choose), each enabled separately | Off |

Turning a switch off stops it immediately. **Forget everything** deletes all learning data and the playbook.
If Learning is turned on, phase 1 starts recording, so phase 2 has real history.

| Feature | Priority |
|---|---|
| Record each question you ask: the code selected (language, path, kind of code, size), the question type, and Claude's answer (stored locally in SQLite). **Opt-in** | Phase 3 |
| Record what happens to each finding: accepted, dismissed or **edited** (including the edit), plus what you finally post and your verdict. **Opt-in** | Phase 3 |
| Head start: import your past GitHub review comments | Phase 3 |
| **Review playbook:** Claude condenses what you do into a readable, editable markdown document listing your patterns, how often each occurred, and examples | Phase 3 |
| Save the playbook as a Claude Code skill (`~/.claude/skills/my-review-style`) so your style works in any Claude session | Phase 3 |
| **Background pre-review:** when a PR needs your review (or gets new commits), LGTMe checks it against your playbook before you open it | Phase 3 |
| Detecting review requests while LGTMe runs in the background: poll GitHub notifications (`reason=review_requested`) with `If-Modified-Since`, so unchanged polls are nearly free; macOS login item / menu bar; desktop notification "Pre-review ready: 2 issues" | Phase 3 |
| A "light" check by default (short time limit, small model, playbook checks only); a deep review only when you open the PR | Phase 3 |
| Each check gets a result: **✗ wrong** (comment proposal drafted), **✓ validated** (needs evidence: the line that handles it or the test that covers it), **? needs you** | Phase 3 |
| Dashboard status per PR: "✦ 2 issues · 7 validated · 1 needs you", or "pre-reviewing…" | Phase 3 |
| PR view: margin badges (✗ ✓ ?), a pre-review panel listing every check, and what *wasn't* checked | Phase 3 |
| **Agree / disagree** on each result; this measures accuracy and feeds the playbook | Phase 3 |
| Limits: which PRs (review-requested, skip drafts and bots), max size, max per day, cheaper model for background runs, re-check only changed parts on new commits | Phase 3 |
| Default checklist before your playbook exists (error handling, leaks, tests, security, overengineering) | Phase 3 |
| Level 2: Claude drafts the whole review in your style, and you edit and submit | Phase 3 |
| Level 3: automatic review for kinds of PR you choose, unlocked by measured acceptance (e.g. ≥90% over the last 30) | Phase 3 |
| Insights page: what you question most, by repo, language and category, and how that changes over time | Phase 3 |

## 8. Platform and quality
| Feature | Priority |
|---|---|
| One binary for macOS Apple Silicon (plus Intel and Linux); opens the UI in your browser | MVP |
| Local server on 127.0.0.1 only, with a per-launch token and Host/Origin checks | MVP |
| Claude process management: clean stop, restart and resume if it crashes, close idle sessions, one question at a time per PR | MVP |
| Reliable state: file lock plus atomic writes; event logs in `~/Library/Logs/lgtme` | MVP |
| Native `.app` wrapper (menu bar icon, Dock badge for PRs waiting on you) | Later |
| Chrome extension that adds "Ask Claude" to github.com diffs, using the same local server | Later |
