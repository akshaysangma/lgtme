// Inline AI threads: the question, streamed answer, tool steps, permission
// requests, proposals (AI findings) and the reply box.
import { useEffect, useRef, useState } from "preact/hooks";
import { api, ApiError } from "./api";
import { Icon, SevChip, Spinner, Sr } from "./bits";
import { Composer } from "./composer";
import { HiddenRunNote } from "./hidden";
import { Markdown, plain } from "./markdown";
import { clock } from "./agentinfo";
import { prefs, setThreadCollapsed } from "./prefs";
import { draftFromAnswer } from "./refs";
import { SuggestionDiff, SuggestionEditor } from "./suggestion";
import { acceptedDraft, anchorLabel, answerPermission, fileIndex, forgetDraft, key, messagesOf, permissions, proposals, shortPath, threads, upsertMessage, upsertPermission, upsertProposal, workspace } from "./store";
import type { Anchor, ID, Message, Permission, Proposal, ToolStep } from "./types";
import { commentOn, FOLLOW_UPS, jumpTo, threadCollapsed, toastError } from "./ui";

const isBusy = (msgs: Message[]) => msgs.some((m) => m.status === "queued" || m.status === "streaming");

export function ThreadView({ id }: { id: string }) {
  const t = threads.value.get(id);
  const msgs = messagesOf(id).value;
  const allPerms = permissions.value;
  const allProps = proposals.value;
  if (!t) return null;

  const agentMsgs = msgs.filter((m) => m.role === "agent");
  const lastAgent = agentMsgs.length ? key(agentMsgs[agentMsgs.length - 1].id) : undefined;
  const agentKeys = new Set(agentMsgs.map((m) => key(m.id)));
  // Findings and permission requests show under the answer they belong to.
  const byMsg = <T extends { messageId?: ID }>(list: T[]) => {
    const out = new Map<string, T[]>();
    for (const x of list) {
      const mk = x.messageId !== undefined && agentKeys.has(key(x.messageId)) ? key(x.messageId) : lastAgent;
      if (mk) out.set(mk, [...(out.get(mk) || []), x]);
    }
    return out;
  };
  const mine = <T extends { threadId: ID }>(m: Map<string, T>) => [...m.values()].filter((x) => key(x.threadId) === id);
  const props = mine(allProps);
  const perms = mine(allPerms);
  const propsByMsg = byMsg(props);
  const permsByMsg = byMsg(perms);
  const busy = isBusy(msgs);
  const waiting = perms.some((p) => p.state === "pending");
  const pend = props.filter((p) => p.state === "proposed").length;
  const isPR = t.kind === "pr" || !t.anchor;
  const collapsed = threadCollapsed(id);
  const toggle = (v: boolean) => setThreadCollapsed(id, v);
  const freshTag = t.fresh && (
    <span class="fresh-tag" title="Answered in a new session that didn't see this PR's conversation">
      fresh context
    </span>
  );
  const where = isPR ? (
    <span class="loc">{t.kind === "design" ? "Design of this PR" : "About this PR"}</span>
  ) : (
    <button class="loc link" data-act="where" onClick={(e) => (e.stopPropagation(), jumpTo(t.anchor))} title="Show these lines">
      {anchorLabel(t.anchor)}
    </button>
  );

  if (collapsed) {
    const q = msgs.filter((m) => m.role === "user").pop();
    const a = agentMsgs[agentMsgs.length - 1];
    return (
      <div class={`mini ai ${isPR ? "wide" : ""}`} id={`thread-${id}`} data-thread={id}>
        <Icon name="ai" />
        {where}
        {freshTag}
        <button class="mini-open" onClick={() => toggle(false)} aria-expanded="false" aria-label={`Expand the thread${q ? `: ${q.text}` : ""}`}>
          <span class="t">
            {q ? q.text : "No questions yet"}
            {a && a.text ? <span class="muted"> · {plain(a.text).slice(0, 140)}</span> : null}
          </span>
          {busy && <Spinner />}
          {pend > 0 && (
            <span class="prop-tag">
              {pend} finding{pend === 1 ? "" : "s"}
            </span>
          )}
          <Icon name="chev" />
        </button>
      </div>
    );
  }

  const lastDone = [...agentMsgs].reverse().find((m) => m.status === "done");
  const term = prefs.value.terminal;
  const termAfter = term && term.thread === id ? (msgs.some((m) => key(m.id) === term.after) ? term.after : key(msgs[msgs.length - 1]?.id ?? "")) : null;
  const termNote = term && (
    <div class="term-note" data-note="terminal" key="terminal">
      <Icon name="term" /> Continued in terminal at {clock(term.at)}
    </div>
  );
  return (
    <div class={`ai-thread ${isPR ? "pr-level" : ""} ${waiting ? "waiting" : ""}`} id={`thread-${id}`} data-thread={id}>
      <div class="at-h">
        <Icon name="ai" />
        {where}
        {freshTag}
        {busy && (
          <span class="badge busy">
            <Spinner /> {waiting ? "waiting for you" : "answering"}
          </span>
        )}
        <span class="spacer" />
        <button class="btn ghost sm" onClick={() => toggle(true)} aria-label="Collapse thread">
          Collapse
        </button>
      </div>
      <div class="at-msgs">
        {msgs.length === 0 && <div class="muted">Waiting for the question to arrive…</div>}
        {msgs.map((m) => [
          m.role === "user" ? (
            <UserMsg key={key(m.id)} m={m} />
          ) : (
            <AgentMsg
              key={key(m.id)}
              m={m}
              perms={permsByMsg.get(key(m.id)) || []}
              props={propsByMsg.get(key(m.id)) || []}
              last={m === lastDone}
              anchor={isPR ? null : t.anchor}
              findingsNote={t.kind !== "design"}
            />
          ),
          key(m.id) === termAfter && termNote,
        ])}
      </div>
      {t.fresh ? (
        <FreshFoot threadId={t.id} busy={busy} />
      ) : (
        <ThreadComposer threadId={t.id} busy={busy} chips={!busy && lastDone && lastDone === agentMsgs[agentMsgs.length - 1] ? FOLLOW_UPS[isPR ? "pr" : "lines"] : undefined} />
      )}
    </div>
  );
}

function UserMsg({ m }: { m: Message }) {
  return (
    <div class="msg-q" data-msg={key(m.id)}>
      <span class="who">You</span>
      <div class="qtext">{m.text}</div>
      {m.status === "queued" && <span class="queued">queued</span>}
    </div>
  );
}

function AgentMsg({ m, perms, props, last, anchor, findingsNote }: { m: Message; perms: Permission[]; props: Proposal[]; last: boolean; anchor: Anchor | null; findingsNote: boolean }) {
  const streaming = m.status === "streaming";
  const done = m.status === "done";
  return (
    <div class={`msg-a st-${m.status}`} data-msg={key(m.id)}>
      {m.status === "queued" && (
        <div class="muted">
          <Spinner /> Queued: the agent will answer when it's free.
        </div>
      )}
      <ToolSteps tools={m.tools || []} live={streaming || m.status === "queued"} />
      {perms.map((p) => (
        <PermissionCard key={key(p.id)} p={p} />
      ))}
      {m.text ? <Markdown text={m.text} class={streaming ? "caret" : undefined} /> : streaming && !perms.some((p) => p.state === "pending") ? <div class="md caret thinking">Thinking</div> : null}
      {m.status === "error" && (
        <div class="msg-err" role="alert">
          <Icon name="warn" /> {m.error || "The agent stopped with an error."}
        </div>
      )}
      {m.status === "stopped" && <div class="muted">Stopped.</div>}
      {props.map((p) => (
        <ProposalCard key={key(p.id)} p={p} />
      ))}
      {done && (
        <div class="at-foot">
          {last && findingsNote && props.length === 0 && <span class="no-findings">No findings doesn't mean the code is correct.</span>}
          {last && anchor && m.text && (
            <button
              class="link"
              data-act="draft-from-answer"
              onClick={() => {
                const d = draftFromAnswer(anchor, m.text);
                commentOn(d.anchor, d.text);
              }}
              title="Open a comment on the lines this answer cites, pre-filled with the part about them"
            >
              Draft a comment from this answer
            </button>
          )}
          <span class="spacer" />
          {m.model && (
            <span class="model-used" title="The model that wrote this answer">
              {m.model}
            </span>
          )}
          {m.costUsd !== undefined && m.costUsd > 0 && <span class="cost">${m.costUsd.toFixed(2)}</span>}
        </div>
      )}
    </div>
  );
}

/** Absolute paths inside the PR's worktree or the agent's folder, made relative. */
function relative(s: string): string {
  const w = workspace.value;
  for (const root of [w.worktree, w.home]) {
    if (!root) continue;
    s = s.split(root + "/").join("").split(root).join(".");
  }
  return s.replace(/\/\S*?\/\.lgtme\/wt\/[^/\s]+\/[^/\s]+\/\d+\//g, "");
}

/** "Read retry.go", "Ran go test ./…": what a tool step did, in words. */
export function describeTool(t: ToolStep): { verb: string; what: string } {
  const s = relative(t.summary || "");
  const file = (p: string) => (fileIndex.value.has(p) ? shortPath(p) : p);
  switch (t.name) {
    case "Read":
      return { verb: "Read", what: file(s) };
    case "pr_file":
      return { verb: "Read", what: file(s.replace(/^PR file /, "")) };
    case "pr_diff":
      return { verb: "Read", what: s.replace(/^PR diff of /, "the diff of ").replace(/^PR diff$/, "the PR diff") };
    case "Grep":
      return { verb: "Searched for", what: s };
    case "Glob":
      return { verb: "Looked for", what: s };
    case "LS":
      return { verb: "Listed", what: s };
    case "Bash":
      return { verb: "Ran", what: s };
    case "WebFetch":
      return { verb: "Fetched", what: s };
    case "WebSearch":
      return { verb: "Searched the web for", what: s };
    case "Edit":
    case "MultiEdit":
      return { verb: "Edited", what: s };
    case "Write":
      return { verb: "Wrote", what: s };
    case "report_design":
      return { verb: "Sent the design overview", what: "" };
    case "propose_comment":
      return { verb: "Proposed a comment", what: s.replace(/^Proposed a comment on /, "on ") };
  }
  return { verb: t.name, what: s };
}

function ToolSteps({ tools, live }: { tools: ToolStep[]; live: boolean }) {
  const [open, setOpen] = useState(false);
  if (!tools.length) return null;
  const running = tools.some((t) => t.status === "running");
  const folded = !live && !running && !open;
  return (
    <div class="tools">
      {folded ? (
        <button class="more" onClick={() => setOpen(true)} aria-expanded="false">
          +{tools.length} step{tools.length === 1 ? "" : "s"}
        </button>
      ) : (
        <>
          {tools.map((t) => {
            const d = describeTool(t);
            return (
              <div class={`tool ${t.status}`} key={key(t.id)} title={t.status === "error" ? "This step didn't work; the agent carried on without it." : undefined}>
                <span class="ti">{t.status === "running" ? <Spinner /> : t.status === "done" ? <Icon name="check" label="done" /> : <Icon name="x" label="didn't work" />}</span>
                <b>{d.verb}</b>
                <span class="ts">{d.what}</span>
              </div>
            );
          })}
          {!live && !running && (
            <button class="more" onClick={() => setOpen(false)} aria-expanded="true">
              Hide steps
            </button>
          )}
        </>
      )}
    </div>
  );
}

function wants(tool: string): string {
  switch (tool) {
    case "Bash":
      return "run a command";
    case "Read":
    case "Grep":
    case "Glob":
    case "LS":
      return "read outside the PR";
    case "Edit":
    case "MultiEdit":
    case "Write":
    case "NotebookEdit":
      return "change a file";
    case "WebFetch":
      return "fetch a web page";
    case "WebSearch":
      return "search the web";
  }
  return `use ${tool}`;
}

function PermissionCard({ p }: { p: Permission }) {
  const [busy, setBusy] = useState(false);
  // The card shows the answer (and drops its buttons) as soon as it's given.
  const decide = async (d: "allow" | "always" | "deny") => {
    if (busy) return;
    setBusy(true);
    const undo = answerPermission(p, d);
    try {
      upsertPermission(await api.decide(p.id, d));
    } catch (err) {
      // Already answered or expired: the event stream has the outcome.
      if (!(err instanceof ApiError && err.status === 404)) undo();
      toastError("Couldn't send your answer")(err);
    } finally {
      setBusy(false);
    }
  };
  const detail = p.detail && p.detail.trim() !== p.summary.trim() ? p.detail : "";
  if (p.state !== "pending") {
    const outcome = { allowed: p.remembered ? "allowed for this PR" : "allowed once", denied: "denied", cancelled: "cancelled" }[p.state];
    return (
      <div class={`perm done ${p.state}`} data-perm={key(p.id)}>
        <Icon name={p.state === "allowed" ? "check" : "x"} /> <b>{p.tool}</b>{" "}
        <span class="mono ts" title={p.detail || p.summary}>
          {p.summary}
        </span>{" "}
        · {outcome}
      </div>
    );
  }
  return (
    <div class="perm" data-perm={key(p.id)} role="group" aria-label="Permission request">
      <div class="ph">
        <Icon name="warn" />
        <span>
          The agent wants to {wants(p.tool)} <span class="mono tool-name">({p.tool})</span>
        </span>
        {p.runsCode && (
          <span class="runs-code" data-flag="runs-code">
            Runs code from this PR
          </span>
        )}
      </div>
      {p.summary && <pre class="perm-sum">{p.summary}</pre>}
      {p.unseen && (
        <div class="perm-unseen" data-flag="unseen">
          LGTMe can't see what this call will send or do: the agent didn't share its input. Allow it only if you trust what the agent is doing; it will ask again next time.
        </div>
      )}
      {detail && (
        <details class="perm-detail">
          <summary>Show everything it will {p.tool === "Bash" ? "run" : "do"}</summary>
          <pre>{detail}</pre>
        </details>
      )}
      {p.reason && <div class="pd">{p.reason}</div>}
      {p.runsCode && <HiddenRunNote />}
      <div class="pa">
        <button class="btn sm primary" data-act="allow" disabled={busy} onClick={() => decide("allow")}>
          Allow once
        </button>
        {p.canRemember && !p.unseen && (
          <button class="btn sm" data-act="always" disabled={busy} onClick={() => decide("always")} title="Allow this exact action again without asking, for the rest of this PR">
            Allow for this PR
          </button>
        )}
        <button class="btn sm danger" data-act="deny" disabled={busy} onClick={() => decide("deny")}>
          Deny
        </button>
      </div>
    </div>
  );
}

function ProposalCard({ p }: { p: Proposal }) {
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState(p.body);
  const [sugg, setSugg] = useState(p.suggestion || "");
  const [busy, setBusy] = useState(false);
  const editRef = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    if (editing) editRef.current?.focus();
  }, [editing]);
  const id = key(p.id);
  const run = async (f: () => Promise<void>, what: string) => {
    setBusy(true);
    try {
      await f();
    } catch (err) {
      toastError(what)(err);
    } finally {
      setBusy(false);
    }
  };
  const accept = (edits?: { body: string; suggestion?: string }) =>
    run(async () => {
      const d = await api.accept(p.id, edits);
      acceptedDraft(d);
      // The proposal.upserted event may already have arrived; only fill the gap.
      const cur = proposals.value.get(id);
      if (cur && cur.state === "proposed") upsertProposal({ ...cur, state: "accepted", draftId: d.id });
      setEditing(false);
    }, "Couldn't add it to drafts");
  const dismiss = () => run(async () => upsertProposal(await api.dismiss(p.id)), "Couldn't dismiss it");
  const undo = () =>
    run(async () => {
      const draftId = p.draftId;
      upsertProposal(await api.undo(p.id));
      if (p.state === "accepted" && draftId !== undefined) forgetDraft(draftId);
    }, "Couldn't undo");

  let right = null;
  if (p.state === "accepted")
    right = (
      <>
        <span class="ok">
          <Icon name="check" /> In drafts
        </span>
        <button class="link" data-act="undo" disabled={busy} onClick={undo}>
          Undo
        </button>
      </>
    );
  else if (p.state === "posted")
    right = (
      <span class="ok">
        <Icon name="check" /> Posted
      </span>
    );
  else if (p.state === "dismissed")
    right = (
      <>
        <span class="muted">Dismissed</span>
        <button class="link" data-act="undo" disabled={busy} onClick={undo}>
          Undo
        </button>
      </>
    );

  return (
    <div class={`finding st-${p.state}`} data-proposal={id}>
      <div class="fh">
        <SevChip s={p.severity} />
        <span class="ftag">Finding</span>
        {p.sideRemark && (
          <span class="side-tag" title="Not part of your question: the agent noticed it on the way">
            side remark
          </span>
        )}
        <button
          class="loc link"
          onClick={() => jumpTo(p.anchor)}
          title={p.agentAnchor ? `Show in the diff (placed on the line the AI quoted; it said line ${p.agentAnchor.line})` : "Show in the diff"}
        >
          {anchorLabel(p.anchor)}
        </button>
        <span class="spacer" />
        {right}
      </div>
      {editing ? (
        <>
          <textarea value={text} aria-label="Edit the finding before adding it" onInput={(e) => setText((e.target as HTMLTextAreaElement).value)} ref={editRef} />
          {p.suggestion && <SuggestionEditor anchor={p.anchor} value={sugg} onInput={setSugg} />}
          <div class="acts">
            <button class="btn sm primary" data-act="save" disabled={busy || !text.trim()} onClick={() => accept({ body: text, suggestion: p.suggestion ? sugg : undefined })}>
              Add to drafts
            </button>
            <button
              class="btn sm"
              onClick={() => {
                setEditing(false);
                setText(p.body);
                setSugg(p.suggestion || "");
              }}
            >
              Cancel
            </button>
          </div>
        </>
      ) : (
        <>
          {p.state !== "dismissed" && <Markdown text={p.body} />}
          {p.suggestion && p.state !== "dismissed" && <SuggestionDiff anchor={p.anchor} code={p.suggestion} />}
          {p.evidence && p.state !== "dismissed" && (
            <details class="evidence">
              <summary>Evidence</summary>
              <Markdown text={p.evidence} />
            </details>
          )}
          {p.state === "proposed" && (
            <div class="acts">
              <button class="btn sm primary" data-act="accept" disabled={busy} onClick={() => accept()}>
                <Icon name="check" /> Add to drafts
              </button>
              <button class="btn sm" data-act="edit" disabled={busy} onClick={() => setEditing(true)}>
                Edit first
              </button>
              <button class="btn sm" data-act="dismiss" disabled={busy} onClick={dismiss}>
                Dismiss
              </button>
            </div>
          )}
        </>
      )}
    </div>
  );
}

/** A fresh-context thread takes one question: no reply box, a stop button while it runs. */
function FreshFoot({ threadId, busy }: { threadId: ID; busy: boolean }) {
  const stop = () => api.stop(threadId).catch(toastError("Couldn't stop the agent"));
  return (
    <div class="at-composer fresh-foot muted">
      <span>One question in a new session. To follow up, ask AI on these lines: that uses this PR's conversation.</span>
      {busy && (
        <button class="btn sm" data-act="stop" onClick={stop} title="Stop the agent">
          <Sr>Stop</Sr>
          <span aria-hidden="true">■ Stop</span>
        </button>
      )}
    </div>
  );
}

function ThreadComposer({ threadId, busy, chips }: { threadId: ID; busy: boolean; chips?: { label: string; prompt: string }[] }) {
  const stop = async () => {
    try {
      await api.stop(threadId);
    } catch (err) {
      toastError("Couldn't stop the agent")(err);
    }
  };
  const send = async (v: string) => {
    try {
      upsertMessage(await api.ask(threadId, v), false);
      return true;
    } catch (err) {
      toastError("Couldn't send")(err);
      return false;
    }
  };
  return (
    <Composer
      id={`reply|${key(threadId)}`}
      inputId={`reply-${key(threadId)}`}
      compact
      class="at-composer"
      label="Reply to the AI"
      placeholder={busy ? "Reply (queued until the agent is free)…" : "Reply…"}
      sendLabel="Send"
      chips={chips}
      extra={
        busy && (
          <button class="btn sm" data-act="stop" onClick={stop} title="Stop the agent">
            <Sr>Stop</Sr>
            <span aria-hidden="true">■ Stop</span>
          </button>
        )
      }
      onSend={send}
    />
  );
}
