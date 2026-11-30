// Client-side state: signal-based stores fed by the PRView snapshot and the
// event stream. Objects are kept in Maps keyed by String(id); derived indexes
// give O(1) lookups from a diff line (path → "SIDE:line") to what is anchored there.
import { batch, computed, signal, untracked, type ReadonlySignal, type Signal } from "@preact/signals";
import { api, ApiError, streamEvents, type PRRef } from "./api";
import type { AgentState, Anchor, DesignReport, DiffFile, Draft, ID, Line, Message, Permission, PRInfo, PRUpdated, PRView, Proposal, Severity, Side, StreamEvent, Thread, WorkspaceState } from "./types";

export const key = (id: ID) => String(id);

// ---------------------------------------------------------------- files

export interface Row {
  line: Line;
  hunk: number;
  i: number;
  side: Side; // side used when this row starts or ends a selection
  num: number;
}

/** A run of rows rendered as one table: never crosses a hunk, at most CHUNK rows. */
export interface Chunk {
  hunk: number;
  start: number;
  end: number; // inclusive
}

/** A row of the split view: a left (old) and a right (new) line, as row
 * indices (-1 for none). A context line is both: l === r. */
export interface Pair {
  l: number;
  r: number;
  hunk: number;
}

/** A run of split rows rendered as one table (pair indices), with the row
 * indices it covers. */
export interface PairChunk {
  hunk: number;
  start: number;
  end: number; // inclusive
  lo: number; // smallest row index in it
  hi: number; // largest row index in it
}

export interface FileModel {
  f: DiffFile;
  idx: number;
  rows: Row[];
  hunkStart: number[];
  hunkEnd: number[];
  chunks: Chunk[];
  /** The split view: removed lines beside the added lines that replace them. */
  pairs: Pair[];
  pairChunks: PairChunk[];
  /** row index → index of the split row showing it. */
  pairOfRow: Int32Array;
  rowByKey: Map<string, number>; // "SIDE:line" → row index
  /** "add" or "del" when every line is added (new file) or removed. */
  only: "" | "add" | "del";
  sig: string;
  /** A short hash of sig and every line, stored when the file is marked viewed. */
  vkey: string;
}

const CHUNK = 250;

export const lineKeys = (l: Line): string[] => (l.k === "del" ? [`LEFT:${l.o}`] : l.k === "add" ? [`RIGHT:${l.n}`] : [`RIGHT:${l.n}`, `LEFT:${l.o}`]);

/** Cheap identity of a file's diff: equal signatures (at the same head) mean the same rows. */
export function fileSig(f: DiffFile): string {
  const hs = (f.hunks || []).map((h) => `${h.header}#${(h.lines || []).length}`).join("|");
  return `${f.path}<${f.prevPath || ""}<${f.status}<${f.additions}<${f.deletions}<${f.binary ? 1 : 0}${f.tooLarge ? 1 : 0}<${hs}`;
}

function fileModel(f: DiffFile, idx: number): FileModel {
  const rows: Row[] = [];
  const hunkStart: number[] = [];
  const hunkEnd: number[] = [];
  const chunks: Chunk[] = [];
  const rowByKey = new Map<string, number>();
  let adds = 0;
  let dels = 0;
  const sig = fileSig(f);
  let vh = fnv(FNV_BASIS, sig);
  (f.hunks || []).forEach((h, hi) => {
    hunkStart.push(rows.length);
    for (const line of h.lines || []) {
      const i = rows.length;
      const side: Side = line.k === "del" ? "LEFT" : "RIGHT";
      rows.push({ line, hunk: hi, i, side, num: (side === "LEFT" ? line.o : line.n) || 0 });
      vh = fnv(vh, `\n${line.k}${line.t}`);
      if (line.k === "add") adds++;
      else if (line.k === "del") dels++;
      for (const k of lineKeys(line)) if (!rowByKey.has(k)) rowByKey.set(k, i);
    }
    hunkEnd.push(rows.length - 1);
    for (let s = hunkStart[hi]; s < rows.length; s += CHUNK) chunks.push({ hunk: hi, start: s, end: Math.min(rows.length, s + CHUNK) - 1 });
  });
  const only = rows.length && adds === rows.length ? "add" : rows.length && dels === rows.length ? "del" : "";
  const { pairs, pairChunks, pairOfRow } = splitRows(rows, hunkStart.length);
  return { f, idx, rows, hunkStart, hunkEnd, chunks, pairs, pairChunks, pairOfRow, rowByKey, only, sig, vkey: hex(vh) };
}

/** Pairs each run of removed lines with the added lines that follow it (as
 * GitHub's split view does); context lines sit on both sides. */
export function splitRows(rows: Row[], nHunks: number): { pairs: Pair[]; pairChunks: PairChunk[]; pairOfRow: Int32Array } {
  const pairs: Pair[] = [];
  const pairOfRow = new Int32Array(rows.length).fill(-1);
  const pairChunks: PairChunk[] = [];
  let dels: number[] = [];
  let adds: number[] = [];
  const push = (l: number, r: number, hunk: number) => {
    if (l >= 0) pairOfRow[l] = pairs.length;
    if (r >= 0) pairOfRow[r] = pairs.length;
    pairs.push({ l, r, hunk });
  };
  const flush = (hunk: number) => {
    for (let k = 0; k < Math.max(dels.length, adds.length); k++) push(dels[k] ?? -1, adds[k] ?? -1, hunk);
    dels = [];
    adds = [];
  };
  let i = 0;
  for (let h = 0; h < nHunks; h++) {
    const first = pairs.length;
    for (; i < rows.length && rows[i].hunk === h; i++) {
      const k = rows[i].line.k;
      if (k === "del") {
        if (adds.length) flush(h); // a removal after additions starts a new run
        dels.push(i);
      } else if (k === "add") adds.push(i);
      else {
        flush(h);
        push(i, i, h);
      }
    }
    flush(h);
    for (let st = first; st < pairs.length; st += CHUNK) {
      const end = Math.min(pairs.length, st + CHUNK) - 1;
      let lo = Infinity;
      let hi = -1;
      for (let p = st; p <= end; p++) {
        for (const x of [pairs[p].l, pairs[p].r]) {
          if (x < 0) continue;
          lo = Math.min(lo, x);
          hi = Math.max(hi, x);
        }
      }
      pairChunks.push({ hunk: h, start: st, end, lo, hi });
    }
  }
  return { pairs, pairChunks, pairOfRow };
}

/** FNV-1a, 32 bits. */
const FNV_BASIS = 0x811c9dc5;
function fnv(h: number, s: string): number {
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 0x01000193);
  return h;
}
const hex = (h: number) => (h >>> 0).toString(16);

// ---------------------------------------------------------------- stores

export const prRef = signal<PRRef | null>(null);
export const pr = signal<PRInfo | null>(null);
export const files = signal<FileModel[]>([]);
export const fileIndex = computed(() => new Map(files.value.map((fm) => [fm.f.path, fm])));
export interface ThreadMeta {
  id: ID;
  kind: Thread["kind"];
  anchor: Anchor | null;
  fresh?: boolean;
}
export const threads = signal<Map<string, ThreadMeta>>(new Map());
const threadMsgs = new Map<string, Signal<Message[]>>();
const msgThread = new Map<string, string>();
export const permissions = signal<Map<string, Permission>>(new Map());
export const proposals = signal<Map<string, Proposal>>(new Map());
export const drafts = signal<Map<string, Draft>>(new Map());
export const design = signal<DesignReport | null>(null);
export const agent = signal<AgentState>({ name: "", state: "idle" });
export const workspace = signal<WorkspaceState>({ state: "preparing" });
export const connection = signal<"connecting" | "live" | "reconnecting">("connecting");
/** Why the PR couldn't be (re)loaded. Shown as a page only when nothing was loaded yet. */
export const loadError = signal<string | null>(null);
/** Set when the PR has new commits the page doesn't show yet (headSha unknown after a 409). */
export const staleHead = signal<{ headSha?: string } | null>(null);
/** Bumped when an agent answer finishes, for the tab title and screen readers. */
export const answered = signal<{ n: number; threadId: string }>({ n: 0, threadId: "" });
/** Threads that were finished when the page loaded (nothing running, waiting or
 * pending). They start collapsed; nothing collapses later on its own. */
export let collapsedAtLoad = new Set<string>();

export function messagesOf(threadId: ID): Signal<Message[]> {
  const k = key(threadId);
  let s = threadMsgs.get(k);
  if (!s) {
    s = signal<Message[]>([]);
    threadMsgs.set(k, s);
  }
  return s;
}

/** An answer is queued or being written somewhere in the PR (its one agent session is in use). */
export const answerRunning = computed(() => {
  for (const k of threads.value.keys()) if (messagesOf(k).value.some((m) => m.status === "queued" || m.status === "streaming")) return true;
  return false;
});

/** The PR's latest message and its thread: where its one conversation was last. */
export function latestMessage(): { thread: string; message: string } | null {
  // Server ids are increasing numbers; the dev server's are "m<n>".
  const order = (id: ID) => (typeof id === "number" ? id : Number(String(id).replace(/\D/g, "")) || 0);
  let best: { thread: string; message: string; n: number } | null = null;
  for (const [k, t] of threads.value) {
    if (t.fresh) continue; // answered in a separate session, not the PR's conversation
    const list = messagesOf(k).value;
    const m = list[list.length - 1];
    if (m && (!best || order(m.id) > best.n)) best = { thread: k, message: key(m.id), n: order(m.id) };
  }
  return best && { thread: best.thread, message: best.message };
}

export interface Bucket {
  threads: string[];
  drafts: string[];
}

export interface PathAnchors {
  /** "SIDE:line" of an anchor's end line, or "FILE" for file-level anchors → what is anchored there. */
  at: Map<string, Bucket>;
  /** Line ranges asked about: "SIDE:line" keys of the first and last line. */
  ranges: [string, string][];
}

/** Drafts that came from a finding shown in a thread: the thread already shows them. */
export const findingDrafts = computed(() => {
  const s = new Set<string>();
  const ts = threads.value;
  for (const p of proposals.value.values()) if (p.state === "accepted" && p.draftId !== undefined && ts.has(key(p.threadId))) s.add(key(p.draftId));
  return s;
});

const lineKey = (side: Side | undefined, line: number) => `${side || "RIGHT"}:${line}`;

/** path → what is anchored in that file. */
export const anchorIndex = computed(() => {
  const idx = new Map<string, PathAnchors>();
  const forPath = (path: string) => {
    let p = idx.get(path);
    if (!p) idx.set(path, (p = { at: new Map(), ranges: [] }));
    return p;
  };
  const at = (a: Anchor | null | undefined): Bucket | null => {
    if (!a || !a.path) return null;
    const m = forPath(a.path).at;
    const k = a.fileLevel || !a.line ? "FILE" : lineKey(a.side, a.line);
    let b = m.get(k);
    if (!b) m.set(k, (b = { threads: [], drafts: [] }));
    return b;
  };
  for (const [k, t] of threads.value) {
    if (t.kind !== "lines") continue;
    at(t.anchor)?.threads.push(k);
    const a = t.anchor;
    if (a && a.line && !a.fileLevel) forPath(a.path).ranges.push([lineKey(a.startSide || a.side, a.startLine || a.line), lineKey(a.side, a.line)]);
  }
  const hidden = findingDrafts.value;
  for (const [k, d] of drafts.value) if (!hidden.has(k)) at(d.anchor)?.drafts.push(k);
  return idx;
});

function signature(p: PathAnchors | undefined): string {
  if (!p) return "";
  let s = "";
  for (const [k, b] of p.at) s += `${k}=${b.threads.join(",")}/${b.drafts.join(",")};`;
  for (const r of p.ranges) s += `${r[0]}-${r[1]};`;
  return s;
}

const pathCache = new Map<string, ReadonlySignal<PathAnchors | undefined>>();

/**
 * What is anchored in one file. Its value changes only when that file's anchors
 * change, so an upsert elsewhere doesn't re-render every file.
 */
export function anchorsOf(path: string): ReadonlySignal<PathAnchors | undefined> {
  let s = pathCache.get(path);
  if (!s) {
    const sig = computed(() => signature(anchorIndex.value.get(path)));
    s = computed(() => {
      sig.value;
      return untracked(() => anchorIndex.value.get(path));
    });
    pathCache.set(path, s);
  }
  return s;
}

/** The latest design request's thread, if any. */
export const designThread = computed(() => {
  let last: ThreadMeta | undefined;
  for (const t of threads.value.values()) if (t.kind === "design") last = t;
  return last;
});
export const prThreads = computed(() => [...threads.value.values()].filter((t) => t.kind === "pr" || !t.anchor));
export const pendingProposals = computed(() => [...proposals.value.values()].filter((p) => p.state === "proposed"));
export const pendingPermissions = computed(() => [...permissions.value.values()].filter((p) => p.state === "pending"));

/** Drafts in file order, then by line. */
export const sortedDrafts = computed(() => {
  const fi = fileIndex.value;
  return [...drafts.value.values()].sort((x, y) => {
    const a = fi.get(x.anchor.path)?.idx ?? 1e9;
    const b = fi.get(y.anchor.path)?.idx ?? 1e9;
    return a - b || (x.anchor.line || 0) - (y.anchor.line || 0) || String(x.id).localeCompare(String(y.id));
  });
});

/** The shortest trailing part of each path that no other file in the PR shares. */
export const shortPaths = computed(() => {
  const out = new Map<string, string>();
  let left = files.value.map((fm) => fm.f.path.split("/"));
  for (let n = 1; left.length; n++) {
    const suffix = (parts: string[]) => parts.slice(-n).join("/");
    const count = new Map<string, number>();
    for (const p of left) count.set(suffix(p), (count.get(suffix(p)) || 0) + 1);
    left = left.filter((p) => {
      if (count.get(suffix(p)) === 1 || n >= p.length) {
        out.set(p.join("/"), suffix(p));
        return false;
      }
      return true;
    });
  }
  return out;
});

export const shortPath = (path: string) => shortPaths.value.get(path) || path.split("/").pop() || path;

/** Where a row lives in the diff for an anchor's end line, if it is in the diff. */
export function locate(a: Anchor | null | undefined): { fi: number; i: number } | null {
  const r = locateRange(a);
  return r && { fi: r.fi, i: r.hi };
}

/** The rows an anchor covers; i = -1 for a file-level anchor. Null when it isn't in the diff. */
export function locateRange(a: Anchor | null | undefined): { fi: number; lo: number; hi: number } | null {
  if (!a) return null;
  const fm = fileIndex.value.get(a.path);
  if (!fm) return null;
  if (a.fileLevel || !a.line) return { fi: fm.idx, lo: -1, hi: -1 };
  const hi = fm.rowByKey.get(lineKey(a.side, a.line));
  if (hi === undefined) return null;
  const lo = a.startLine ? fm.rowByKey.get(lineKey(a.startSide || a.side, a.startLine)) : hi;
  return { fi: fm.idx, lo: lo !== undefined && lo <= hi ? lo : hi, hi };
}

export function anchorLabel(a: Anchor | null | undefined, full = false): string {
  if (!a) return "Whole PR";
  const name = full ? a.path : shortPath(a.path);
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
  const was = at >= 0 ? list[at].status : undefined;
  if (at >= 0) list[at] = m;
  else list.push(m);
  s.value = list;
  if (m.role === "agent" && m.status === "done" && was && was !== "done") answered.value = { n: answered.value.n + 1, threadId: tk };
}

export function upsertThread(t: Thread, fresh = true) {
  const tk = key(t.id);
  batch(() => {
    if (fresh || !threads.value.has(tk)) setIn(threads, tk, { id: t.id, kind: t.kind, anchor: t.anchor, fresh: t.fresh });
    for (const m of t.messages || []) upsertMessage(m, fresh);
  });
}

export function upsertProposal(p: Proposal) {
  setIn(proposals, key(p.id), p);
}

// A permission request is answered once: a late event or snapshot that still
// says "pending" never brings back the buttons of a card already answered.
const answeredLater = (old: Permission | undefined, p: Permission) => old !== undefined && old.state !== "pending" && p.state === "pending";

export function upsertPermission(p: Permission) {
  if (answeredLater(permissions.value.get(key(p.id)), p)) return;
  setIn(permissions, key(p.id), p);
}

/** Shows the user's answer at once, before the server confirms it. Returns an undo for when sending it failed. */
export function answerPermission(p: Permission, decision: "allow" | "deny"): () => void {
  const k = key(p.id);
  const before = permissions.value.get(k);
  const shown: Permission = { ...p, state: decision === "deny" ? "denied" : "allowed" };
  setIn(permissions, k, shown);
  return () => {
    if (permissions.value.get(k) === shown) setIn(permissions, k, before);
  };
}

// Draft mutations. HTTP replies can arrive out of order, and after the draft was
// deleted; each draft has a request counter so only the newest reply applies,
// and deleted drafts never come back from a late reply.
const draftReq = new Map<string, number>();
const goneDrafts = new Set<string>();
const nextReq = (k: string) => {
  const n = (draftReq.get(k) || 0) + 1;
  draftReq.set(k, n);
  return n;
};

/** A draft from the event stream (authoritative, in order). */
function draftEvent(d: Draft) {
  const k = key(d.id);
  if (!goneDrafts.has(k)) setIn(drafts, k, d);
}

function dropDraft(k: string) {
  goneDrafts.add(k);
  if (drafts.value.has(k)) setIn(drafts, k, undefined);
}

export async function createDraft(anchor: Anchor, body: string, severity: Severity): Promise<Draft> {
  const ref = prRef.value;
  const info = pr.value;
  if (!ref || !info) throw new Error("The pull request isn't loaded.");
  const d = await api.createDraft(ref, anchor, body, severity, info.headSha);
  draftEvent(d);
  return d;
}

/** Adds a draft returned by accepting a proposal. */
export const acceptedDraft = draftEvent;
/** A draft the server removed (undoing an accepted proposal). */
export const forgetDraft = (id: ID) => dropDraft(key(id));

export async function patchDraft(id: ID, patch: { body?: string; severity?: Severity; suggestion?: string }, keepalive = false): Promise<void> {
  const k = key(id);
  const n = nextReq(k);
  const d = await api.patchDraft(id, patch, keepalive);
  if (draftReq.get(k) === n && !goneDrafts.has(k)) setIn(drafts, k, d);
}

export async function deleteDraft(id: ID): Promise<void> {
  const k = key(id);
  nextReq(k);
  const prev = drafts.value.get(k);
  dropDraft(k);
  try {
    await api.deleteDraft(id);
  } catch (err) {
    goneDrafts.delete(k);
    if (prev && !drafts.value.has(k)) setIn(drafts, k, prev);
    throw err;
  }
}

/** Drafts the server has posted: remove them without waiting for the stream. */
export function postedDrafts(ids: ID[]) {
  batch(() => {
    const posted = new Set(ids.map(key));
    for (const k of posted) dropDraft(k);
    for (const p of proposals.value.values()) {
      if (p.state === "accepted" && p.draftId !== undefined && posted.has(key(p.draftId))) upsertProposal({ ...p, state: "posted", draftId: undefined });
    }
  });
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
  const first = !pr.value;
  batch(() => {
    const nf = v.files || [];
    const old = files.value;
    // Keep the file models (and so the rendered diff) when nothing in the diff changed.
    const same = pr.value?.headSha === v.pr.headSha && old.length === nf.length && nf.every((f, i) => old[i].sig === fileSig(f));
    pr.value = v.pr;
    if (!same) files.value = nf.map(fileModel);
    for (const s of threadMsgs.values()) s.value = [];
    msgThread.clear();
    threads.value = new Map();
    for (const t of v.threads || []) upsertThread(t);
    proposals.value = new Map((v.proposals || []).map((p) => [key(p.id), p]));
    const snapshot = v.drafts || [];
    const ids = new Set(snapshot.map((d) => key(d.id)));
    for (const k of goneDrafts) if (!ids.has(k)) goneDrafts.delete(k);
    drafts.value = new Map(snapshot.filter((d) => !goneDrafts.has(key(d.id))).map((d) => [key(d.id), d]));
    const known = permissions.value;
    permissions.value = new Map((v.permissions || []).map((p) => [key(p.id), answeredLater(known.get(key(p.id)), p) ? known.get(key(p.id))! : p]));
    design.value = v.design || null;
    if (first) {
      const open = new Set<string>();
      for (const p of v.proposals || []) if (p.state === "proposed") open.add(key(p.threadId));
      for (const p of v.permissions || []) if (p.state === "pending") open.add(key(p.threadId));
      for (const t of v.threads || []) {
        if (t.messages.some((m) => m.status === "queued" || m.status === "streaming")) open.add(key(t.id));
      }
      collapsedAtLoad = new Set([...threads.value.keys()].filter((k) => !open.has(k)));
    }
    agent.value = v.agent || { name: "", state: "idle" };
    workspace.value = v.workspace || { state: "ready" };
    loadError.value = null;
    const st = staleHead.value;
    if (st && (!st.headSha || st.headSha === v.pr.headSha)) staleHead.value = null;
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
      upsertProposal(d);
      break;
    case "draft.upserted":
      draftEvent(d);
      break;
    case "draft.deleted":
      dropDraft(key((d as { id: ID }).id));
      break;
    case "design.upserted":
      design.value = d;
      break;
    case "agent.state":
      agent.value = d;
      break;
    case "workspace.state":
      workspace.value = d;
      break;
    case "pr.updated": {
      const u = d as PRUpdated;
      if (u.headSha && u.headSha !== pr.value?.headSha) staleHead.value = { headSha: u.headSha };
      break;
    }
  }
}

/** Empties every store, for a fresh PR page. */
export function resetStores() {
  pendingDeltas.clear();
  if (deltaFrame) cancelAnimationFrame(deltaFrame);
  deltaFrame = 0;
  threadMsgs.clear();
  msgThread.clear();
  pathCache.clear();
  draftReq.clear();
  goneDrafts.clear();
  collapsedAtLoad = new Set();
  lastSeq = 0;
  buffer = null;
  fetchGen++;
  batch(() => {
    pr.value = null;
    files.value = [];
    threads.value = new Map();
    permissions.value = new Map();
    proposals.value = new Map();
    drafts.value = new Map();
    design.value = null;
    agent.value = { name: "", state: "idle" };
    workspace.value = { state: "preparing" };
    connection.value = "connecting";
    loadError.value = null;
    staleHead.value = null;
  });
}

// ---------------------------------------------------------------- live connection

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

// Events are applied in seq order and at most once. While a PRView is being
// fetched they are buffered, then those newer than the snapshot are applied.
let lastSeq = 0;
let buffer: StreamEvent[] | null = null;
let fetchGen = 0;

function apply(e: StreamEvent) {
  if (e.seq !== undefined) {
    if (e.seq <= lastSeq) return;
    lastSeq = e.seq;
  }
  applyEvent(e);
}

function receive(e: StreamEvent) {
  if (buffer) buffer.push(e);
  else apply(e);
}

/** Fetches the PRView and applies it with the events that arrived meanwhile. */
async function refetch(ref: PRRef): Promise<void> {
  const gen = ++fetchGen;
  if (!buffer) buffer = [];
  try {
    const v = await api.pr(ref);
    if (gen !== fetchGen) return;
    loadView(v);
    lastSeq = v.seq;
  } finally {
    if (gen === fetchGen) {
      const b = buffer || [];
      buffer = null;
      for (const e of b) apply(e);
    }
  }
}

/** Re-fetches the PR (to pick up new commits, or retry after an error). */
export async function reloadView(): Promise<void> {
  const ref = prRef.value;
  if (!ref) return;
  try {
    await refetch(ref);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) return;
    loadError.value = err instanceof Error ? err.message : String(err);
  }
}

/**
 * Keeps the event stream open, reconnecting with exponential backoff. On every
 * (re)connect it re-fetches the PRView; events that arrive meanwhile are buffered
 * and applied after the snapshot.
 */
export function connect(ref: PRRef): () => void {
  let stopped = false;
  let ctrl: AbortController | null = null;
  let attempt = 0;
  (async () => {
    while (!stopped) {
      const c = (ctrl = new AbortController());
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
            buffer = buffer || [];
            refetch(ref)
              .then(() => {
                if (c.signal.aborted) return;
                connection.value = "live";
                attempt = 0;
              })
              .catch((err) => {
                if (err instanceof ApiError && err.status !== 401 && err.code !== "network") {
                  // 4xx won't fix itself; 5xx (e.g. GitHub unreachable) is shown and retried.
                  if (err.status < 500) stopped = true;
                  loadError.value = err.message;
                }
                c.abort();
              });
          },
          (e) => {
            kick();
            if (e.type !== "ping") receive(e);
          },
        );
      } catch (err) {
        if (err instanceof ApiError && (err.status === 401 || err.status === 403 || err.status === 404)) {
          stopped = true;
          if (err.status === 404) loadError.value = err.message;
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
