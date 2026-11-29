# UX research: review tools and inline AI (Nov 27, 2026)

What the best review tools and AI-in-editor tools do, and what LGTMe takes from each.
Ideas are adopted; no text or assets are copied (PLAN §0.2).

## Sources
- **GitHub "Files changed" (2026 redesign)**: resizable file tree with indicators,
  docked side panels (description and all comments next to the code), saved whitespace
  preference, split view. Engineering write-up: "The uphill climb of making diff lines
  performant" (github.blog, Apr 2026).
- **Graphite**: PR inbox with sections (Needs your review, Returned to you, Approved,
  Waiting, Drafts); keyboard shortcuts for nearly everything, `?` panel, ⌘K command bar;
  Focus Mode; review flows that update the inbox status immediately.
- **Gerrit, the "attention set"**: review is turn-based; the dashboard's top section is
  **"Your turn"**: the changes where *you* are expected to act. Rules move people
  in and out of the set automatically (reply → back to the author, and so on).
- **Google Critique** (Software Engineering at Google, ch. 19; public descriptions):
  **"diff since my last review" by default**, moved-code detection, excellent keyboard
  shortcuts, analyzer findings shown inline with "Not useful" feedback, and the
  "attention set" for whose turn it is.
- **Reviewable**: per-file **review marks** (what you've already reviewed, per revision),
  **discussion dispositions** (Discussing / Blocking / Satisfied…) instead of a single
  resolve button; threads survive pushes until resolved.
- **Zed / Cursor inline assist**: the conversation happens **at the code**, with
  per-change **Keep / Reject**. Users strongly prefer per-location accept or reject over
  "apply all" (Cursor forum feedback on removing per-change Apply).
- **Anthropic Code Review / Claude Ship**: severity-ranked inline findings, a verification step,
  correctness first, "no findings isn't a guarantee" (already adopted, PLAN §0.1).

## Principles derived for LGTMe
1. **Whose turn is it?** (Gerrit, Graphite) The dashboard (M2) leads with **"Your turn"**:
   PRs waiting on your review, *and* PRs where the author replied to you or pushed since
   your review. "Waiting on others" goes below.
2. **Show what's new to *you*** (Critique, Reviewable). When you reopen a PR you reviewed,
   default to "since your review"; mark files you've viewed at a revision; show new replies.
3. **The conversation lives at the code** (Zed, Cursor, our own mockup). Inline threads,
   per-proposal **Add / Edit / Dismiss**, never a bulk "accept all" by default.
4. **Context next to the code, not instead of it** (GitHub docked panels). The PR
   description and the Intent summary can be docked; drafts open in a drawer, not a page.
5. **Keyboard for everything, discoverable** (Graphite, Critique). `?` panel, ⌘K command
   bar, `j/k` files, `n/p` threads, arrows plus Shift for line selection, `a` ask, `c` comment, `d` drafts.
6. **Feedback on AI findings** (Critique's "Not useful"). Dismiss asks for an optional reason
   (wrong, not important, style), recorded only if Learning is on (phase 2 signal).
7. **Calm and fast** (GitHub perf work): rendering must stay under ~100 ms interaction latency on
   10,000-line PRs.

## Performance rules for the diff (from GitHub's write-up)
- One lightweight component per diff line; no per-line event handlers. **One delegated
  handler** reads `data-*` attributes (selection, hover, clicks).
- Comment, thread and menu state lives in **conditionally rendered children**, not in every line.
- **O(1) lookups** via `Map`s keyed by `path` → `side:line` (threads, drafts, proposals, selection).
- No effects inside line components; effects only at the file level.
- Fewer DOM nodes per line (no wrapper elements in the line-number cells).
- **Virtualize** only for very large PRs (≥ ~10,000 diff lines); keep native find-in-page otherwise.
- Avoid heavy selectors (`:has()`); use transforms for drag and resize.
- Load diffs progressively (first files first), fetch the rest in the background.

## Thin-slice UX checklist (helper A)
- PR header: title, author, base ← head, head SHA, agent pill ("Agent: Claude Code ·
  idle/busy"), worktree status ("preparing" → "ready").
- File tree with change counts and draft and thread indicators; click to scroll.
- Unified diff; delegated selection handler; selection bar with **Ask AI**, three quick
  questions, Comment; `Esc` clears.
- Inline thread under the selection: question, live text (appended per animation frame), tool
  steps (folded after completion), permission card (**Allow once / Deny**, with a
  one-line summary and the full command or input), proposals (**Add to drafts / Edit first / Dismiss**, with Undo),
  a reply box, a stop button while busy, and a "No findings isn't a guarantee" note when an answer
  has no proposals.
- Drafts drawer (`d`): edit body and severity, delete, jump to code.
- Submit dialog: verdict **required** (own PR → Comment only, with the reason), lists drafts
  (inline vs body), warns about unedited AI text and pending proposals; success shows the
  review URL.
- Errors are explained in plain language (head moved, GitHub error, agent login, usage limit).
- Accessibility: focus rings, ARIA labels on icon buttons, `prefers-reduced-motion`, sufficient contrast.
