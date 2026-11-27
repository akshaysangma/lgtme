# Spike: GitHub pending-review flow (GraphQL)

Date: 2026-11-27. Target: private sandbox `akshaysangma/lgtme-sandbox`, PR #1
(own PR, `feat/retrying-fetch`) and draft PR #3. Viewer: `akshaysangma`, who
is also the author of every sandbox PR.

Code: `internal/spikes/ghreview/ghreview_spike_test.go` (build tag `spike`, so
it never runs in CI). Every request (query and variables) and the **full**
response body, including the GraphQL `errors[].type` and `path` that
`github.Client` drops, is printed with `-v`.

```sh
go test -tags spike -run TestSpike1QueryPR -v ./internal/spikes/ghreview/
go test -tags spike -run TestSpike2to5PendingReviewFlow -v ./internal/spikes/ghreview/
go test -tags spike -run TestSpike6Abort -v ./internal/spikes/ghreview/
go test -tags spike -run TestSpike7SecondPendingReview -v ./internal/spikes/ghreview/
go test -tags spike -run TestSpike7bInlineThreads -v ./internal/spikes/ghreview/
go test -tags spike -run TestSpike8StaleCommit -v ./internal/spikes/ghreview/    # after pushing a commit that changes retry.go
go test -tags spike -run TestSpike8bAfterNextPush -v ./internal/spikes/ghreview/ # after one more push
go test -tags spike -run TestSpike9RESTFiles -v ./internal/spikes/ghreview/
go test -tags spike -run TestSpike10DraftPR -v ./internal/spikes/ghreview/
```

Env: `SPIKE_REPO` (default `akshaysangma/lgtme-sandbox`), `SPIKE_PR` (default
1), `SPIKE_OLD_COMMIT` (default `07a54e9…`, PR #1's original head),
`SPIKE_DRAFT_PR` (default 3). Tests delete the viewer's leftover pending
review first, **only** on the sandbox repo; elsewhere they refuse.

## TL;DR: what contradicts or sharpens the plan

1. **`addPullRequestReviewThread` fails silently.** A line outside the diff,
   past EOF, in a file not in the PR, or a range starting outside the diff
   returns HTTP 200, `{"addPullRequestReviewThread":{"thread":null}}` and **no
   `errors`**. `github.Client.Mutate` returns `err == nil`. LGTMe must treat
   `thread == null` as "could not anchor".
2. **`addPullRequestReviewThread` always anchors to the PR's *current head*,
   not to the review's `commitOID`.** A review created with an old
   `commitOID` still got threads whose `commit` and `originalCommit` were the
   new head, and `line: 59` landed on the new line 59 (a different line of
   code): wrong line, no error, not outdated. Only `addPullRequestReview(commitOID, threads: […])`
   (or REST `POST …/reviews` with `commit_id`) pins anchors to an older commit.
3. **The API accepts a range that spans two hunks** (`startLine` in hunk 1,
   `line` in hunk 2). It isn't rejected, so LGTMe has to enforce "one hunk"
   itself.
4. `addPullRequestReview` while a pending review exists **errors**
   (`User can only have one pending review per pull request`); it does not
   return the existing one. `addPullRequestReviewThread` with only
   `pullRequestId` **joins** the existing pending review, or **creates** one
   if there is none.
5. `deletePullRequestReview` removes the review immediately, but its threads
   and comments **still resolve as nodes for about 1–3 seconds**.
6. A reply without `pullRequestReviewId` is **published at once as its own
   COMMENTED review** (an extra review event and notification per reply). A
   reply with `pullRequestReviewId` stays PENDING in that review and is
   removed when the review is deleted.
7. Markers work: `<!-- lgtme:draft:<id> -->` is kept in `body` (GraphQL and
   REST) and is absent from `bodyHTML`, `bodyText` and REST `body_html`. The same
   applies to a marker in the review body.
8. Own PR: APPROVE and REQUEST_CHANGES are rejected with `UNPROCESSABLE`
   (exact messages below); the review stays PENDING and intact, and COMMENT
   then works. Draft PRs accept reviews normally.

---

## 1. PR node ID, head commit, viewer's pending review

```graphql
query($o: String!, $r: String!, $n: Int!) {
  viewer { login }
  repository(owner: $o, name: $r) { pullRequest(number: $n) {
    id number headRefOid viewerDidAuthor author { login }
    viewerLatestReview { id state }
    reviews(states: [PENDING], first: 5) { totalCount nodes {
      id state body url submittedAt viewerDidAuthor commit { oid }
      comments(first: 50) { totalCount nodes { id body bodyHTML path line startLine subjectType } } } }
  } } }
```

Result: `id: "PR_kwDOV-bPAc8AAAABSatadQ"`, `headRefOid: "07a54e9c…"` (later
`b8a1215…`, `83f07b5…`), `viewerDidAuthor: true`. With a pending review
present, `reviews(states:[PENDING])` returns it with `state: "PENDING"`,
`submittedAt: null`, `commit.oid`, a `url` (`…/pull/1#pullrequestreview-<dbId>`,
which is the same URL after submit) and every pending comment **with its raw
body**.

Also observed:
- `viewerLatestReview` **ignores the pending review** (it returned the last
  COMMENTED one, or `null` before any were submitted).
- `latestReviews` and `latestOpinionatedReviews` were **empty** on this PR
  even after seven COMMENTED reviews: GitHub leaves the PR author's own reviews
  out of both. For own PRs, the "You: …" chip has to use `viewerLatestReview`.
- Unfiltered `reviews(last: 5)` reported `totalCount: 7` (6 submitted + 1
  pending) but the pending one wasn't among the last 5 nodes. Always look it up
  with `states: [PENDING]`.
- REST `GET /pulls/1/reviews` lists the viewer's pending review too
  (`"state": "PENDING"`, no `submitted_at`).

**Visibility to others is not tested**: there is only one account. GitHub
documents pending reviews as private to their author. Confirming it needs the
planned second account.

## 2. Pending review and threads

Create (no `event`, no comments):

```json
{"in": {"pullRequestId": "PR_kwDOV-bPAc8AAAABSatadQ", "commitOID": "07a54e9cffb8ff5e60d704a15f148f172efc297f"}}
→ {"addPullRequestReview": {"pullRequestReview": {"id": "PRR_kwDOV-bPAc8AAAABax1uDg", "state": "PENDING",
   "url": "https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092058126",
   "commit": {"oid": "07a54e9cffb8ff5e60d704a15f148f172efc297f"}}}}
```

Then `addPullRequestReviewThread(input: {pullRequestReviewId, path, body,
subjectType, line, side[, startLine, startSide]})`. Each body ended in
`\n\n<!-- lgtme:draft:<run>-<id> -->`. Example input (b):

```json
{"pullRequestReviewId": "PRR_kwDOV-bPAc8AAAABax1uDg", "path": "internal/fetch/retry.go",
 "subjectType": "LINE", "startLine": 49, "startSide": "RIGHT", "line": 64, "side": "RIGHT",
 "body": "LGTMe spike … (b): multi-line RIGHT.\n\n<!-- lgtme:draft:20261127T182432-b -->"}
```

| id | anchor | result |
|----|--------|--------|
| a | `retry.go` RIGHT 9 (new file) | ✅ thread, `diffSide: RIGHT` |
| b | `retry.go` RIGHT 49 → RIGHT 64 | ✅ `startLine: 49, line: 64` |
| c | `fetch.go` LEFT 15 (deleted line) | ✅ `diffSide: LEFT` |
| d | `backoff.go` `subjectType: FILE`, no line | ✅ `subjectType: FILE` |
| e1 | `fetch.go` RIGHT 5 (outside every hunk) | ❌ `thread: null`, **no error** |
| e2 | `fetch.go` RIGHT 31 (between hunks) | ❌ `thread: null`, no error |
| e3 | `retry.go` RIGHT 200 (past EOF) | ❌ `thread: null`, no error |
| e4 | `fetch.go` RIGHT 12 → RIGHT 34 (**spans two hunks**) | ⚠ **accepted** |
| e5 | `fetch.go` RIGHT 5 → RIGHT 13 (start outside the diff) | ❌ `thread: null`, no error |
| e6 | `fetch.go` LEFT 5 (outside every hunk) | ❌ `thread: null`, no error |
| e7 | `README.md` RIGHT 1 (file not in the PR) | ❌ `thread: null`, no error |
| e8 | `README.md` FILE (file not in the PR) | ❌ `thread: null`, no error |
| f | `retry.go` RIGHT 66 → 72 with a ```` ```suggestion ```` block | ✅ |
| g | `fetch.go` LEFT 13 (unchanged context line) | ✅ |
| h | `fetch.go` LEFT 22 → RIGHT 26 (deleted → added) | ✅ `startDiffSide: LEFT, diffSide: RIGHT` |
| i | `cmd/sync/main.go` RIGHT 25, **`pullRequestId` only** | ✅ joined the existing pending review |

Exact response for every rejected anchor (e1…e8):

```json
{"data": {"addPullRequestReviewThread": {"thread": null}}}
```

Through `github.Client.Mutate` this is `err = <nil>` with that data.

Shape quirks to handle when reading threads back:
- Single-line thread: `thread.startLine == thread.line` (9/9), while
  `comment.startLine` is `null`. Treat `startLine == line` as single-line.
- FILE thread: `thread.line: 1, diffSide: RIGHT` but `comment.line: null`.
  Use `subjectType`, not `line`, to tell file-level apart.
- While pending: `viewerCanReply: true`, `viewerCanResolve: false`.
- Pending threads **do** appear in `pullRequest.reviewThreads` for the viewer
  (`totalCount` 9, comments with `pullRequestReview.state: PENDING`).
- `PullRequestReviewComment` has no field for its thread. To map a marker to a
  thread ID, read `pullRequest.reviewThreads { id comments(first: 1) { id body } }`.

Suggestion (f): `bodyHTML` renders a "Suggested change" block that deletes
lines 66–72 and adds the replacement, so it applies to the whole
`startLine..line` range.

## 3. Markers survive in the API and are hidden when rendered

Re-querying the pending review (`node(id) { ... on PullRequestReview { comments { body bodyHTML } } }`):
for all 9 comments the marker is **in `body`** and **absent from `bodyHTML`**,
e.g.

```json
"body":     "LGTMe spike 20261127T182432 (a): single line, RIGHT, new file.\n\n<!-- lgtme:draft:20261127T182432-a -->",
"bodyHTML": "<p dir=\"auto\">LGTMe spike 20261127T182432 (a): single line, RIGHT, new file.</p>\n"
```

REST:
- `GET /pulls/1/reviews/{id}/comments` **works for a pending review**
  (raw `body` has the marker; `body_html`/`body_text` don't). Its entries have
  only `position`/`original_position`: no `line`, `side`, `start_line` or
  `subject_type`.
- `GET /pulls/comments/{id}` for a **pending** comment returns **404 Not Found**.

So reconcile with GraphQL. A marker added to the **review body** behaves the
same (in `body`, not in `bodyHTML`).

Not verified: email notifications (whether an HTML comment shows in the
plain-text part), and editing on github.com, where the raw marker is visible
and a user could delete it.

## 4. Submit on your own PR

```json
{"in": {"pullRequestReviewId": "PRR_kwDOV-bPAc8AAAABax1uDg", "event": "APPROVE", "body": "spike APPROVE"}}
→ {"data": {"submitPullRequestReview": null},
   "errors": [{"type": "UNPROCESSABLE", "path": ["submitPullRequestReview"],
     "message": "Could not approve for pull request review. Can not approve your own pull request"}]}

"event": "REQUEST_CHANGES"
→ "type": "UNPROCESSABLE",
  "message": "Could not request_changes for pull request review. Can not request changes on your own pull request"
```

`github.Client.Mutate` surfaces these as
`github graphql: Could not approve for pull request review. Can not approve your own pull request`
(the `type` is dropped). After both rejections the review was still
`PENDING` with all 9 comments.

`COMMENT` with a body:

```json
{"in": {"pullRequestReviewId": "PRR_kwDOV-bPAc8AAAABax1uDg", "event": "COMMENT",
        "body": "LGTMe spike …: review body.\n\nNotes that couldn't be anchored:\n- `internal/fetch/fetch.go:L5` (outside the diff): example.\n\n<!-- lgtme:review:20261127T182432 -->"}}
→ {"state": "COMMENTED", "submittedAt": "2026-11-27T18:24:54Z",
   "url": "https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092058126"}
```

Submitting the same review again:
`UNPROCESSABLE: "Could not comment pull request review."` This is the signal
that a submit whose response was lost actually went through (confirm by
reading the review's `state`).

Draft PR #3 (`TestSpike10DraftPR`): pending review, a line thread and a
COMMENT submit all work:
<https://github.com/akshaysangma/lgtme-sandbox/pull/3#pullrequestreview-6092105416>.

## 5. Reply, resolve, unresolve (on the submitted review)

After submit, thread (a): `viewerCanReply: true`, `viewerCanResolve: true`,
`viewerCanUnresolve: false`.

- `addPullRequestReviewThreadReply({pullRequestReviewThreadId, body})` with **no**
  `pullRequestReviewId` → `state: SUBMITTED`, `replyTo` = first comment, and
  `pullRequestReview` = a **new** review `PRR_kwDOV-bPAc8AAAABax18TQ`,
  `state: COMMENTED` (`#pullrequestreview-6092061773`). Every standalone reply
  is a separate review.
- With `pullRequestReviewId` of a pending review (`TestSpike6Abort` 6.4) →
  `state: PENDING`, inside that review.
- `resolveReviewThread({threadId})` → `isResolved: true`,
  `resolvedBy.login: akshaysangma`, `viewerCanResolve: false`,
  `viewerCanUnresolve: true`.
- `unresolveReviewThread({threadId})` → `isResolved: false`, `resolvedBy: null`.
- `ResolveReviewThreadInput` now also has `resolutionReason`
  (`ADDRESSED | WONT_FIX | INVALID`; the schema says it's for **Copilot**
  threads). Passing `ADDRESSED` on a normal thread succeeds but returns
  `resolutionReason: null`. Don't rely on it.

## 6. Abort

Pending review, one thread, plus one pending **reply** to an already-submitted
thread → `deletePullRequestReview({pullRequestReviewId})` →
`{"pullRequestReview": {"id": …, "state": "PENDING"}}`.

Then `nodes(ids: [review, thread, comment, reply])`:
- poll 0 (+0.5 s): review → `NOT_FOUND "Could not resolve to a node with the global id of 'PRR_…'."`;
  thread, comment and reply **still resolve**
- poll 1 (+3 s): all four `NOT_FOUND`

`reviews(states:[PENDING])` is then `totalCount: 0`, and the submitted
thread's comment count went back to 2.

Deleting again: `NOT_FOUND "Could not resolve to a node with the global id of 'PRR_…'."`
So a repeated abort is detectable and harmless.

## 7. Calling `addPullRequestReview` while a pending review exists

```json
{"in": {"pullRequestId": "PR_kwDOV-bPAc8AAAABSatadQ", "commitOID": "07a54e9…"}}
→ {"data": {"addPullRequestReview": null},
   "errors": [{"type": "UNPROCESSABLE", "path": ["addPullRequestReview"],
     "message": "User can only have one pending review per pull request"}]}
```

Same error with `body` + `threads`. No second review is created. Not
idempotent, but safe: it can't duplicate.

`addPullRequestReviewThread({pullRequestId, …})` with **no** pending review
**creates a PENDING review implicitly** (7.6).

**7b. Inline threads are all-or-nothing.** `addPullRequestReview(threads: [valid, outside-the-diff])`
→ `UNPROCESSABLE "Line could not be resolved"` with no hint of which thread
failed; **no review is created**. `DraftPullRequestReviewThread` has **no
`subjectType`**, so file-level comments can't be passed inline.

## 8. Stale `commitOID`

Pushed `b8a1215 fix(fetch): close retried response bodies and reuse shouldRetry`
to `feat/retrying-fetch`. It changes old line 53
(`if err == nil && resp.StatusCode < 500 {` → `if !shouldRetry(resp, err) {`),
inserts `resp.Body.Close()` at 59 (old 59 → new 60) and appends lines 74–81.
Then created a pending review with the **old** `commitOID` `07a54e9`
(accepted; `review.commit.oid = 07a54e9`).

**A. `addPullRequestReviewThread` on that review** (all accepted, no error):

| id | sent | stored | anchored on (diffHunk tail) |
|----|------|--------|------------------------------|
| s1 | RIGHT 53 (old: changed line) | line 53, `commit`/`originalCommit` = **b8a1215** | `if !shouldRetry(resp, err) {` (the **new** code) |
| s2 | RIGHT 59 (old `lastErr = errors.New…`) | line 59 @ b8a1215 | `resp.Body.Close()`: **wrong line** |
| s3 | RIGHT 9 (unchanged) | line 9 @ b8a1215 | correct by coincidence |
| s4 | RIGHT 78 (exists **only** in the new commit) | line 78 @ b8a1215 | accepted although the review's commit has 72 lines |

Nothing was outdated, before or after submit. The review's `commitOID` is
ignored for threads added this way.

**B. `addPullRequestReview(commitOID: old, threads: [53, 59])`** and **C. REST
`POST /pulls/1/reviews` with `commit_id: old`, no `event`** (→ pending):
comments are pinned to **07a54e9** and anchored on the old code
(`if err == nil && resp.StatusCode < 500 {`, `lastErr = errors.New(resp.Status)`).
Right after submit they were still `line: 53/59`, `outdated: false`: GitHub
doesn't re-map at creation time.

**After one more push** (`83f07b5 docs(fetch): …`, backoff.go only;
`TestSpike8bAfterNextPush`), GitHub re-mapped everything:
- s5/s7 (old 53, changed): `line: null`, `originalLine: 53`, **`isOutdated: true`**, `commit` stays 07a54e9.
- s6/s8 (old 59): **mapped** to `line: 60`, `commit: 83f07b5`, `originalLine: 59`.
- First-run threads made on 07a54e9 before the push: (b) 49–64 → 49–65 and
  (f) 66–72 → 67–73, **not outdated**, although (b)'s range contains the
  changed line 53. GitHub appears to outdate a thread only when its anchor
  (end) line changes, not when something inside the range changes (one
  observation, not exhaustively tested).

## 9. REST `GET /pulls/1/files` patches

Each file has `sha, filename, status, additions, deletions, changes,
blob_url, raw_url, contents_url, patch`. `patch` is the hunk text only. There
is no `diff --git`/`---`/`+++` header; it starts at the first `@@`. Hunk
headers carry function context (`@@ -12,14 +12,18 @@ import (`). There is no
trailing newline, and none of these files had a `\ No newline at end of file`
line. Added files are one `@@ -0,0 +1,N @@` hunk. All five files fit in one
page (no `Link` header).

Computing commentable positions from the patch (context line → LEFT n and
RIGHT m, `-` → LEFT, `+` → RIGHT) and comparing with item 2: **every single
line and same-hunk range GraphQL accepted is in the patch, and every one it
rejected is not**. The only mismatch is e4 (a range across two hunks): the
patch rule says no, GraphQL said yes. The line numbers are the same as the
`line`/`startLine` values GraphQL takes: new-file numbers for RIGHT, old-file
numbers for LEFT.

---

## Conclusions for LGTMe's design

**Submit (plan §4.1 steps 1–4)**: confirmed with changes.
- Find-or-create: query `reviews(states:[PENDING], first:1)` first. If
  `addPullRequestReview` fails with `User can only have one pending review per
  pull request`, re-query and adopt that review (after showing it, per §0).
- After every `addPullRequestReviewThread`, check that `thread` is **non-null**.
  `null` means "can't anchor" → the review body (step 3). Also check that the
  returned `comments[0].commit.oid` is the head LGTMe validated against. If it
  isn't, the head moved mid-post.
- **Validate anchors locally before posting**, against the head's GitHub
  patches: every line in a hunk, and **start and end in the same hunk**.
  GitHub accepts cross-hunk ranges and gives no reason for rejections.
- Passing `commitOID` to `addPullRequestReview` does **not** protect anchors.
  Threads attach to **whatever the head is at the time of the call**. So
  either:
  - (a) right before posting, re-read `headRefOid`; if it differs from the
    commit the drafts were made on, map the drafts to the new head first (the
    phase-1 line mapping) or mark them outdated, and ask; or
  - (b) post line drafts inline in one `addPullRequestReview(commitOID:
    reviewed, threads: […])`. They are pinned to the reviewed commit, and
    GitHub outdates or maps them on the next push, which is what the reviewer
    meant. The cost: all-or-nothing, no per-thread error, no `subjectType`
    (file-level must be added after), and it can't be used when a pending
    review already exists.

  **Recommendation:** (a) as the main path (per-thread, resumable). Pin the
  head check to the post loop and verify `commit.oid` on each result.
- `submitPullRequestReview(pullRequestReviewId, event, body)` as planned. A
  lost submit response is detectable: resubmitting gives
  `Could not comment pull request review.`, and the review `state` is no
  longer PENDING.

**Reconcile (step 5)**: confirmed. Markers survive in `body` and are hidden
in HTML. Read `pullRequest.reviewThreads { id comments(first:1) { body pullRequestReview { id state } } }`
(pending threads are included for the viewer) and match markers to drafts.
Don't use REST for this: a single pending comment returns 404, and the list
lacks line/side. Put a marker in the review body too.

**Abort**: confirmed. `deletePullRequestReview` also removes pending replies.
Threads and comments linger as resolvable nodes for a few seconds, so don't
treat "node still exists" right after an abort as failure. A second delete
returns `NOT_FOUND`.

**Own PR**: confirmed. Only offer COMMENT. Detect it with `viewerDidAuthor`. If
APPROVE/REQUEST_CHANGES slips through, the pending review is unharmed. Errors
are `type: UNPROCESSABLE` with the messages above. Own reviews don't appear in
`latestReviews`/`latestOpinionatedReviews`.

**File-level**: confirmed for `addPullRequestReviewThread` (`subjectType:
FILE`, path only). Not available in inline `threads`. Read-back has
`thread.line == 1`, so key on `subjectType`.

**Suggestion**: confirmed. A fenced `suggestion` block on a RIGHT range
renders as a "Suggested change" replacing the whole `startLine..line` range.
The plan's "RIGHT side, one hunk" rule must be enforced by LGTMe (see e4).

**Outdated**: the plan's model holds, with nuances. GitHub re-maps threads on
push: `line` follows the code, `originalLine`/`originalCommit` keep the
original anchor, and `isOutdated` with `line: null` appears when the
**anchor line** changed. A change inside a multi-line range does not outdate
it. Comments created on an old commit aren't re-mapped until the next push.

**Reply/resolve**: confirmed names and inputs. `viewerCanReply` and
`viewerCanResolve` were true on the posted (own-PR) review. A standalone reply
creates its own COMMENTED review. For the re-review loop, send replies **in
the pending review** (`pullRequestReviewId`) so they go out with the
submit, can be aborted, and notify once.

**Client (`internal/github`)**: `Mutate`/`GraphQL` drop `errors[].type` and
`path` and discard `data` when `errors` is present. Callers need `type`
(`UNPROCESSABLE`, `NOT_FOUND`) to branch without string-matching. A `null`
payload with no error must be checked by the caller.

## Plan changes needed

1. §4.1 step 2: treat `thread: null` (no error) as an anchor failure; verify
   `commit.oid` of each new thread against the expected head.
2. §4.1: `commitOID` on `addPullRequestReview` does not pin threads added
   later. Add a head check right before posting and map or outdate drafts if
   the head moved (or use inline `threads` for line drafts; see conclusions).
   Remove "pass `commitOID`" as a safety measure from §0.
3. §4.1 / suggestions: LGTMe validates "all lines in one hunk" itself; GitHub
   accepts cross-hunk ranges.
4. §4.1 step 1: find-or-create = query PENDING first; on
   `User can only have one pending review per pull request`, re-query. Note
   that `addPullRequestReviewThread(pullRequestId)` silently creates or joins a
   pending review, so always pass `pullRequestReviewId`.
5. §4.1 reconcile: match markers via `pullRequest.reviewThreads`, not REST,
   and not `review.comments` alone (no comment→thread link).
6. §4.11 re-review loop: post replies inside a pending review
   (`pullRequestReviewId`), not standalone.
7. §4.1 reviewers: the "You" chip on own PRs needs `viewerLatestReview`
   (own reviews are absent from `latestReviews`). `viewerLatestReview` never
   returns the pending review; use `reviews(states:[PENDING])`.
8. `internal/github`: return a structured GraphQL error (`type`, `path`,
   message) and keep partial `data` (already listed in §0; now evidenced).
9. Outdated rule (§0 "Lines and history"): match GitHub. A thread is outdated
   when its **end (anchor) line** changes. Optionally flag "range changed"
   separately.
10. `resolutionReason` exists on `resolveReviewThread` but only for Copilot
    threads. Don't plan on WONT_FIX/ADDRESSED for human threads.

## Open questions

- Are pending reviews invisible to other users (and to the PR author when
  someone else reviews)? Needs the second account.
- How does github.com display a cross-hunk thread (e4), and a comment pinned
  to an old commit before the next push re-maps it?
- Does the hidden marker show in plain-text email notifications?
- If a user edits a comment on github.com and deletes the marker,
  reconciliation falls back to matching path+line+body. Is that acceptable?
- Behaviour with more than 100 threads per PR or more than 3000 files: not
  exercised here (paging).

## Sandbox artifacts left in place

PR #1 <https://github.com/akshaysangma/lgtme-sandbox/pull/1>:
- [review 6092058126](https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092058126): items 2–5 (9 threads, review body with notes and marker; thread (a) has a reply, thread (b) is resolved)
- [review 6092061773](https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092061773): the standalone reply
- [6092074300](https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092074300), [6092083195](https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092083195): old `commitOID`, threads added one by one (s1–s4, two runs)
- [6092084278](https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092084278): old `commitOID`, inline threads (s5, s6)
- [6092084925](https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-6092084925): REST `commit_id` (s7, s8)
- Two commits pushed to `feat/retrying-fetch`: `b8a1215`, `83f07b5`.

PR #3 <https://github.com/akshaysangma/lgtme-sandbox/pull/3>:
[review 6092105416](https://github.com/akshaysangma/lgtme-sandbox/pull/3#pullrequestreview-6092105416) (draft PR).

No pending reviews are left behind.
