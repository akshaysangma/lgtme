// Client-side state: signal-based stores fed by the PRView snapshot and the
// event stream. Objects are kept in Maps keyed by String(id); derived indexes
// give O(1) lookups from a diff line (path → "SIDE:line") to what is anchored there.
import { batch, computed, signal, type Signal } from "@preact/signals";
import { api, ApiError, streamEvents, type PRRef } from "./api";
import type { AgentState, Anchor, DiffFile, Draft, ID, Line, Message, Permission, PRInfo, PRView, Proposal, Side, StreamEvent, Thread, WorkspaceState } from "./types";

export const key = (id: ID) => String(id);

// ---------------------------------------------------------------- files

export interface Row {
  line: Line;
  hunk: number;
  i: number;
  side: Side; // side used when this row starts or ends a selection
  num: number;
}

export interface FileModel {
  f: DiffFile;
  idx: number;
  rows: Row[];
  hunkStart: number[];
  hunkEnd: number[];
  rowByKey: Map<string, number>; // "SIDE:line" → row index
}

export const lineKeys = (l: Line): string[] => (l.k === "del" ? [`LEFT:${l.o}`] : l.k === "add" ? [`RIGHT:${l.n}`] : [`RIGHT:${l.n}`, `LEFT:${l.o}`]);

function fileModel(f: DiffFile, idx: number): FileModel {
  const rows: Row[] = [];
  const hunkStart: number[] = [];
  const hunkEnd: number[] = [];
  const rowByKey = new Map<string, number>();
  (f.hunks || []).forEach((h, hi) => {
    hunkStart.push(rows.length);
    for (const line of h.lines || []) {
      const i = rows.length;
      const side: Side = line.k === "del" ? "LEFT" : "RIGHT";
      rows.push({ line, hunk: hi, i, side, num: (side === "LEFT" ? line.o : line.n) || 0 });
      for (const k of lineKeys(line)) if (!rowByKey.has(k)) rowByKey.set(k, i);
    }
    hunkEnd.push(rows.length - 1);
  });
  return { f, idx, rows, hunkStart, hunkEnd, rowByKey };
}

// ---------------------------------------------------------------- stores

export const prRef = signal<PRRef | null>(null);
export const pr = signal<PRInfo | null>(null);
export const files = signal<FileModel[]>([]);
export const fileIndex = computed(() => new Map(files.value.map((fm) => [fm.f.path, fm])));
export interface ThreadMeta {
  id: ID;
  kind: Thread["kind"];
  anchor: Anchor | null;
}
export const threads = signal<Map<string, ThreadMeta>>(new Map());
const threadMsgs = new Map<string, Signal<Message[]>>();
const msgThread = new Map<string, string>();
export const permissions = signal<Map<string, Permission>>(new Map());
export const proposals = signal<Map<string, Proposal>>(new Map());
export const drafts = signal<Map<string, Draft>>(new Map());
export const agent = signal<AgentState>({ name: "", state: "idle" });
export const workspace = signal<WorkspaceState>({ state: "preparing" });
export const connection = signal<"connecting" | "live" | "reconnecting">("connecting");
export const loadError = signal<string | null>(null);
/** Agent message a proposal arrived during (the contract has no Proposal.messageId yet). */
const proposalMsg = new Map<string, string>();

export function messagesOf(threadId: ID): Signal<Message[]> {
  const k = key(threadId);
  let s = threadMsgs.get(k);
  if (!s) {
    s = signal<Message[]>([]);
    threadMsgs.set(k, s);
  }
  return s;
}

export function proposalMessage(p: Proposal): string | undefined {
  return p.messageId !== undefined ? key(p.messageId) : proposalMsg.get(key(p.id));
}

export interface Bucket {
  threads: string[];
  drafts: string[];
  proposals: string[];
}

/** path → "SIDE:line" (the anchor's end line) → ids anchored there. */
export const anchorIndex = computed(() => {
  const idx = new Map<string, Map<string, Bucket>>();
  const at = (a: Anchor | null | undefined): Bucket | null => {
    if (!a || !a.path || a.fileLevel || !a.line) return null;
    let m = idx.get(a.path);
    if (!m) idx.set(a.path, (m = new Map()));
    const k = `${a.side || "RIGHT"}:${a.line}`;
    let b = m.get(k);
    if (!b) m.set(k, (b = { threads: [], drafts: [], proposals: [] }));
    return b;
  };
  for (const [k, t] of threads.value) if (t.kind === "lines") at(t.anchor)?.threads.push(k);
  for (const [k, d] of drafts.value) at(d.anchor)?.drafts.push(k);
  for (const [k, p] of proposals.value) at(p.anchor)?.proposals.push(k);
  return idx;
});

export const prThreads = computed(() => [...threads.value.values()].filter((t) => t.kind === "pr" || !t.anchor));
export const pendingProposals = computed(() => [...proposals.value.values()].filter((p) => p.state === "proposed"));

/** Drafts in file order, then by line. */
export const sortedDrafts = computed(() => {
  const fi = fileIndex.value;
  return [...drafts.value.values()].sort((x, y) => {
    const a = fi.get(x.anchor.path)?.idx ?? 1e9;
    const b = fi.get(y.anchor.path)?.idx ?? 1e9;
    return a - b || (x.anchor.line || 0) - (y.anchor.line || 0) || String(x.id).localeCompare(String(y.id));
  });
});

/** Where a row lives in the diff for an anchor's end line, if it is in the diff. */
export function locate(a: Anchor | null | undefined): { fi: number; i: number } | null {
  if (!a) return null;
  const fm = fileIndex.value.get(a.path);
  if (!fm) return null;
  if (a.fileLevel || !a.line) return { fi: fm.idx, i: -1 };
  const i = fm.rowByKey.get(`${a.side || "RIGHT"}:${a.line}`);
  return i === undefined ? null : { fi: fm.idx, i };
}

export function anchorLabel(a: Anchor | null | undefined, full = false): string {
  if (!a) return "Whole PR";
  const name = full ? a.path : a.path.split("/").pop() || a.path;
  if (a.fileLevel || !a.line) return `${name} · whole file`;
  const one = (side: Side | undefined, n: number) => `L${n}${side === "LEFT" ? " (old)" : ""}`;
  if (a.startLine && (a.startLine !== a.line || a.startSide !== a.side)) return `${name} ${one(a.startSide, a.startLine)}–${one(a.side, a.line)}`;
  return `${name} ${one(a.side, a.line)}`;
}

// ---------------------------------------------------------------- applying data

function setIn<T>(s: Signal<Map<string, T>>, k: string, v: T | undefined) {
  const m = new Map(s.value);
  if (v === undefined) m.delete(k);
  else m.set(k, v);
  s.value = m;
}

const pendingDeltas = new Map<string, string>();
let deltaFrame = 0;

/**
 * Applies a message. `fresh` is false for objects from HTTP responses: the event
 * stream may already have delivered a newer version, so they only fill gaps.
 */
export function upsertMessage(m: Message, fresh = true) {
  const mk = key(m.id);
  const tk = key(m.threadId);
  if (!fresh && msgThread.has(mk)) return;
  msgThread.set(mk, tk);
  // Deltas still waiting for a frame arrived before this snapshot of the message,
  // so its text already contains them.
  pendingDeltas.delete(mk);
  const s = messagesOf(tk);
  const list = s.value.slice();
  const at = list.findIndex((x) => key(x.id) === mk);
  if (at >= 0) list[at] = m;
  else list.push(m);
  s.value = list;
}

export function upsertThread(t: Thread, fresh = true) {
  const tk = key(t.id);
  batch(() => {
    if (fresh || !threads.value.has(tk)) setIn(threads, tk, { id: t.id, kind: t.kind, anchor: t.anchor });
    for (const m of t.messages || []) upsertMessage(m, fresh);
  });
}

export function upsertDraft(d: Draft) {
  setIn(drafts, key(d.id), d);
}

export function upsertProposal(p: Proposal, live: boolean) {
  const pk = key(p.id);
  if (live && p.messageId === undefined && !proposalMsg.has(pk)) {
    const list = messagesOf(p.threadId).value;
    for (let i = list.length - 1; i >= 0; i--) {
      if (list[i].role === "agent") {
        proposalMsg.set(pk, key(list[i].id));
        break;
      }
    }
  }
  setIn(proposals, pk, p);
}

export function upsertPermission(p: Permission) {
  setIn(permissions, key(p.id), p);
}

function flushDeltas() {
  deltaFrame = 0;
  if (!pendingDeltas.size) return;
  const byThread = new Map<string, Map<string, string>>();
  for (const [mk, text] of pendingDeltas) {
    const tk = msgThread.get(mk);
    if (!tk) continue;
    let m = byThread.get(tk);
    if (!m) byThread.set(tk, (m = new Map()));
    m.set(mk, text);
  }
  pendingDeltas.clear();
  batch(() => {
    for (const [tk, add] of byThread) {
      const s = messagesOf(tk);
      s.value = s.value.map((m) => {
        const t = add.get(key(m.id));
        return t ? { ...m, text: (m.text || "") + t } : m;
      });
    }
  });
}

function queueDelta(messageId: ID, text: string) {
  if (!text) return;
  const mk = key(messageId);
  pendingDeltas.set(mk, (pendingDeltas.get(mk) || "") + text);
  if (!deltaFrame) deltaFrame = requestAnimationFrame(flushDeltas);
}

export function loadView(v: PRView) {
  pendingDeltas.clear();
  batch(() => {
    pr.value = v.pr;
    files.value = (v.files || []).map(fileModel);
    for (const s of threadMsgs.values()) s.value = [];
    msgThread.clear();
    threads.value = new Map();
    for (const t of v.threads || []) upsertThread(t);
    proposals.value = new Map((v.proposals || []).map((p) => [key(p.id), p]));
    drafts.value = new Map((v.drafts || []).map((d) => [key(d.id), d]));
    permissions.value = new Map((v.permissions || []).map((p) => [key(p.id), p]));
    agent.value = v.agent || { name: "", state: "idle" };
    workspace.value = v.workspace || { state: "ready" };
    loadError.value = null;
  });
}

export function applyEvent(e: StreamEvent) {
  const d = e.data as never;
  switch (e.type) {
    case "thread.upserted":
      upsertThread(d);
      break;
    case "message.upserted":
      upsertMessage(d);
      break;
    case "message.delta": {
      const x = d as { messageId: ID; text: string };
      queueDelta(x.messageId, x.text);
      break;
    }
    case "permission.upserted":
      upsertPermission(d);
      break;
    case "proposal.upserted":
      upsertProposal(d, true);
      break;
    case "draft.upserted":
      upsertDraft(d);
      break;
    case "draft.deleted":
      setIn(drafts, key((d as { id: ID }).id), undefined);
      break;
    case "agent.state":
      agent.value = d;
      break;
    case "workspace.state":
      workspace.value = d;
      break;
  }
}

// ---------------------------------------------------------------- live connection

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/**
 * Keeps the event stream open, reconnecting with exponential backoff. On every
 * (re)connect it re-fetches the PRView; events that arrive meanwhile are buffered
 * and applied after the snapshot.
 */
export function connect(ref: PRRef, onFatal: (msg: string) => void): () => void {
  let stopped = false;
  let ctrl: AbortController | null = null;
  let attempt = 0;
  (async () => {
    while (!stopped) {
      const c = (ctrl = new AbortController());
      let buffered: StreamEvent[] | null = [];
      let watchdog = 0;
      const kick = () => {
        clearTimeout(watchdog);
        watchdog = window.setTimeout(() => c.abort(), 45_000); // three missed pings
      };
      try {
        await streamEvents(
          ref,
          c.signal,
          () => {
            kick();
            api
              .pr(ref)
              .then((v) => {
                if (c.signal.aborted) return;
                loadView(v);
                const buf = buffered || [];
                buffered = null;
                for (const e of buf) {
                  if (v.seq !== undefined ? (e.seq ?? 0) > v.seq : e.type !== "message.delta") applyEvent(e);
                }
                connection.value = "live";
                attempt = 0;
              })
              .catch((err) => {
                if (err instanceof ApiError && err.status !== 401 && err.code !== "network") {
                  // 4xx won't fix itself; 5xx (e.g. GitHub unreachable) is shown and retried.
                  if (err.status < 500) stopped = true;
                  onFatal(err.message);
                }
                c.abort();
              });
          },
          (e) => {
            kick();
            if (e.type === "ping") return;
            if (buffered) buffered.push(e);
            else applyEvent(e);
          },
        );
      } catch (err) {
        if (err instanceof ApiError && (err.status === 401 || err.status === 403 || err.status === 404)) {
          stopped = true;
          if (err.status === 404) onFatal("LGTMe doesn't know this pull request.");
        }
      }
      clearTimeout(watchdog);
      if (stopped) break;
      connection.value = "reconnecting";
      await sleep(Math.min(15_000, 500 * 2 ** attempt) * (0.75 + Math.random() * 0.5));
      attempt++;
    }
  })();
  return () => {
    stopped = true;
    ctrl?.abort();
  };
}
