// Inline AI threads: the question, streamed answer, tool steps, permission
// requests, proposals (AI findings) and the reply box.
import { useEffect, useRef, useState } from "preact/hooks";
import { api } from "./api";
import { Icon, SevChip, Spinner } from "./bits";
import { Markdown, plain } from "./markdown";
import { anchorLabel, drafts, key, messagesOf, permissions, proposalMessage, proposals, prThreads, threads, upsertDraft, upsertMessage, upsertPermission, upsertProposal } from "./store";
import type { ID, Message, Permission, Proposal, ToolStep } from "./types";
import { askNew, collapsed, jumpTo, QUICK, toastError, toggleCollapsed } from "./ui";

const isBusy = (msgs: Message[]) => msgs.some((m) => m.status === "queued" || m.status === "streaming");
const modKey = () => (navigator.platform.startsWith("Mac") ? "⌘" : "Ctrl");

export function ThreadView({ id }: { id: string }) {
  const t = threads.value.get(id);
  const msgs = messagesOf(id).value;
  const isCollapsed = collapsed.value.has(id);
  const allPerms = permissions.value;
  const allProps = proposals.value;
  if (!t) return null;

  const agentMsgs = msgs.filter((m) => m.role === "agent");
  const lastAgent = agentMsgs.length ? key(agentMsgs[agentMsgs.length - 1].id) : undefined;
  const agentKeys = new Set(agentMsgs.map((m) => key(m.id)));
  const propsByMsg = new Map<string, Proposal[]>();
  for (const p of allProps.values()) {
    if (key(p.threadId) !== id) continue;
    let mk = proposalMessage(p);
    if (!mk || !agentKeys.has(mk)) mk = lastAgent;
    if (!mk) continue;
    const list = propsByMsg.get(mk) || [];
    list.push(p);
    propsByMsg.set(mk, list);
  }
  const permsByMsg = new Map<string, Permission[]>();
  for (const p of allPerms.values()) {
    if (key(p.threadId) !== id) continue;
    let mk = key(p.messageId);
    if (!agentKeys.has(mk) && lastAgent) mk = lastAgent;
    const list = permsByMsg.get(mk) || [];
    list.push(p);
    permsByMsg.set(mk, list);
  }
  const busy = isBusy(msgs);
  const waiting = [...allPerms.values()].some((p) => key(p.threadId) === id && p.state === "pending");
  const isPR = t.kind === "pr" || !t.anchor;
  const label = isPR ? "Whole PR" : anchorLabel(t.anchor);

  if (isCollapsed) {
    const q = msgs.filter((m) => m.role === "user").pop();
    const a = agentMsgs[agentMsgs.length - 1];
    const props = [...allProps.values()].filter((p) => key(p.threadId) === id);
    const pend = props.filter((p) => p.state === "proposed").length;
    return (
      <button class={`mini ai ${isPR ? "wide" : ""}`} id={`thread-${id}`} data-thread={id} onClick={() => toggleCollapsed(id, false)} aria-expanded="false">
        <Icon name="ai" />
        <b>{isPR ? "PR conversation" : "AI thread"}</b>
        <span class="t">
          {q ? `You: ${q.text}` : "No questions yet"}
          {a && a.text ? ` · ${plain(a.text).slice(0, 140)}` : ""}
        </span>
        {busy && <Spinner />}
        {pend > 0 && <span class="prop-tag">{pend} finding{pend === 1 ? "" : "s"}</span>}
        <span class="chev">▸</span>
      </button>
    );
  }

  return (
    <div class={`ai-thread ${isPR ? "pr-level" : ""} ${waiting ? "waiting" : ""}`} id={`thread-${id}`} data-thread={id}>
      <div class="at-h">
        <Icon name="ai" />
        <b>{isPR ? "PR conversation" : "AI thread"}</b>
        <span class="loc">{label}</span>
        {busy && (
          <span class="badge busy">
            <Spinner /> {waiting ? "waiting for you" : "answering"}
          </span>
        )}
        <span class="spacer" />
        <button class="btn ghost sm" onClick={() => toggleCollapsed(id, true)} aria-label="Collapse thread">
          Collapse
        </button>
      </div>
      <div class="at-msgs">
        {msgs.length === 0 && <div class="muted">Waiting for the question to arrive…</div>}
        {msgs.map((m) =>
          m.role === "user" ? (
            <UserMsg key={key(m.id)} m={m} />
          ) : (
            <AgentMsg key={key(m.id)} m={m} perms={permsByMsg.get(key(m.id)) || []} props={propsByMsg.get(key(m.id)) || []} />
          ),
        )}
      </div>
      <ThreadComposer threadId={t.id} busy={busy} lines={!isPR} />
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

function AgentMsg({ m, perms, props }: { m: Message; perms: Permission[]; props: Proposal[] }) {
  const streaming = m.status === "streaming";
  const done = m.status === "done";
  return (
    <div class={`msg-a st-${m.status}`} data-msg={key(m.id)}>
      <span class="who ai-who" aria-label="AI">
        <Icon name="ai" />
      </span>
      <div class="ab">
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
            {props.length === 0 && <span class="no-findings">No findings doesn't mean the code is correct.</span>}
            <span class="spacer" />
            {m.costUsd !== undefined && m.costUsd > 0 && <span class="cost">${m.costUsd.toFixed(2)}</span>}
          </div>
        )}
      </div>
    </div>
  );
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
          {tools.map((t) => (
            <div class={`tool ${t.status}`} key={key(t.id)}>
              <span class="ti">{t.status === "running" ? <Spinner /> : t.status === "done" ? <Icon name="check" label="done" /> : <Icon name="x" label="failed" />}</span>
              <b>{t.name}</b>
              <span class="ts">{t.summary}</span>
            </div>
          ))}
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

function PermissionCard({ p }: { p: Permission }) {
  const [busy, setBusy] = useState(false);
  const decide = async (d: "allow" | "deny") => {
    setBusy(true);
    try {
      upsertPermission(await api.decide(p.id, d));
    } catch (err) {
      toastError("Couldn't send your answer")(err);
    } finally {
      setBusy(false);
    }
  };
  if (p.state !== "pending") {
    return (
      <div class={`perm done ${p.state}`} data-perm={key(p.id)}>
        <Icon name={p.state === "allowed" ? "check" : "x"} /> <b>{p.tool}</b> <span class="mono ts">{p.summary}</span> · {p.state === "allowed" ? "allowed once" : "denied"}
      </div>
    );
  }
  return (
    <div class="perm" data-perm={key(p.id)} role="group" aria-label="Permission request">
      <div class="ph">
        <Icon name="warn" /> The agent wants to use <b>{p.tool}</b>
      </div>
      {p.summary && <pre>{p.summary}</pre>}
      {p.reason && <div class="pd">{p.reason}</div>}
      <div class="pa">
        <button class="btn sm primary" data-act="allow" disabled={busy} onClick={() => decide("allow")}>
          Allow once
        </button>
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
  const accept = (body?: string) =>
    run(async () => {
      const d = await api.accept(p.id, body);
      upsertDraft(d);
      // The proposal.upserted event may already have arrived; only fill the gap.
      const cur = proposals.value.get(id);
      if (cur && cur.state === "proposed") upsertProposal({ ...cur, state: "accepted", draftId: d.id }, false);
      setEditing(false);
    }, "Couldn't add it to drafts");
  const dismiss = () => run(async () => upsertProposal(await api.dismiss(p.id), false), "Couldn't dismiss it");
  const undo = () =>
    run(async () => {
      const draftId = p.draftId;
      upsertProposal(await api.undo(p.id), false);
      if (p.state === "accepted" && draftId !== undefined && drafts.value.has(key(draftId))) {
        const m = new Map(drafts.value);
        m.delete(key(draftId));
        drafts.value = m;
      }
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
        <span class="ftag">AI finding</span>
        <button class="loc link" onClick={() => jumpTo(p.anchor)} title="Show in the diff">
          {anchorLabel(p.anchor)}
        </button>
        <span class="spacer" />
        {right}
      </div>
      {editing ? (
        <>
          <textarea
            value={text}
            aria-label="Edit the finding before adding it"
            onInput={(e) => setText((e.target as HTMLTextAreaElement).value)}
            ref={editRef}
          />
          <div class="acts">
            <button class="btn sm primary" data-act="save" disabled={busy || !text.trim()} onClick={() => accept(text)}>
              Add to drafts
            </button>
            <button
              class="btn sm"
              onClick={() => {
                setEditing(false);
                setText(p.body);
              }}
            >
              Cancel
            </button>
          </div>
        </>
      ) : (
        <>
          {p.state !== "dismissed" && <Markdown text={p.body} />}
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

function ThreadComposer({ threadId, busy, lines }: { threadId: ID; busy: boolean; lines: boolean }) {
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const send = async (q?: string) => {
    const v = (q ?? text).trim();
    if (!v || sending) return;
    setSending(true);
    try {
      upsertMessage(await api.ask(threadId, v), false);
      if (q === undefined) setText("");
    } catch (err) {
      toastError("Couldn't send")(err);
    } finally {
      setSending(false);
    }
  };
  const stop = async () => {
    try {
      await api.stop(threadId);
    } catch (err) {
      toastError("Couldn't stop the agent")(err);
    }
  };
  return (
    <div class="at-composer">
      <div class="row">
        <textarea
          rows={1}
          value={text}
          aria-label="Reply to the AI"
          placeholder={busy ? "Reply (queued until the agent is free)…" : "Reply…"}
          onInput={(e) => setText((e.target as HTMLTextAreaElement).value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              send();
            }
          }}
        />
        {busy && (
          <button class="btn sm" data-act="stop" onClick={stop} title="Stop the agent">
            ■ Stop
          </button>
        )}
        <button class="btn sm accent" data-act="reply" disabled={!text.trim() || sending} onClick={() => send()} title={`Send (${modKey()}+Enter)`}>
          Send
        </button>
      </div>
      {lines && !busy && (
        <div class="quick">
          {QUICK.map((q) => (
            <button key={q.label} class="chip-btn" onClick={() => send(q.prompt)} disabled={sending}>
              {q.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** PR-level threads and the "Ask about this PR" box at the top of the diff. */
export function PRConversation() {
  const list = prThreads.value;
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const ta = useRef<HTMLTextAreaElement>(null);
  useEffect(() => {
    const f = () => ta.current?.focus();
    window.addEventListener("lgtme:ask-pr", f);
    return () => window.removeEventListener("lgtme:ask-pr", f);
  }, []);
  const send = async () => {
    if (!text.trim() || sending) return;
    setSending(true);
    if (await askNew(null, text)) setText("");
    setSending(false);
  };
  return (
    <div class="pr-conv">
      {list.map((t) => (
        <ThreadView key={key(t.id)} id={key(t.id)} />
      ))}
      <div class="pr-ask">
        <Icon name="ai" />
        <textarea
          ref={ta}
          id="pr-ask"
          rows={1}
          value={text}
          aria-label="Ask about this PR"
          placeholder="Ask AI about this PR…"
          onInput={(e) => setText((e.target as HTMLTextAreaElement).value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              send();
            }
          }}
        />
        <button class="btn sm accent" disabled={!text.trim() || sending} onClick={send}>
          Ask AI
        </button>
      </div>
    </div>
  );
}
