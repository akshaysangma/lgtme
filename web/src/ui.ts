// UI-only state (selection, open panels, toasts) and the actions shared by components.
import { batch, computed, effect, signal } from "@preact/signals";
import { api, ApiError } from "./api";
import { resetHiding, reveal } from "./hiding";
import { isViewed, prefs, setThreadCollapsed } from "./prefs";
import { anchorLabel, collapsedAtLoad, createDraft, files, key, locateRange, permissions, pr, prRef, prThreads, proposals, reloadView, staleHead, threads, upsertThread, type FileModel } from "./store";
import type { Anchor, ID, Severity } from "./types";

/** First questions, offered in the Ask box. */
export const QUICK = [
  { label: "Is this necessary?", prompt: "Is this code necessary? Is it used, and could it be removed or simplified?" },
  { label: "Overengineered?", prompt: "Is this overengineered for what the PR needs? What would the simplest correct version look like?" },
  { label: "Error cases covered?", prompt: "Are all the error cases handled correctly here?" },
];

/** Next steps offered after an answer, to turn a remark into a finding or dig further. */
export const FOLLOW_UPS = {
  lines: [
    { label: "Propose a comment for that", prompt: "Propose a review comment for the most important problem in your answer, anchored to the exact lines." },
    { label: "Show me the callers", prompt: "Show me where this code is called from and how the callers use it, with file:line references." },
  ],
  pr: [
    { label: "Propose comments for that", prompt: "Propose review comments for the problems in your answer, each anchored to the exact lines." },
    { label: "Where should I start reading?", prompt: "Which files and lines should I read first, and why? Give file:line references." },
  ],
};

export const SEVERITIES: Severity[] = ["blocker", "major", "minor", "nit"];

// ---------------------------------------------------------------- toasts

export interface Toast {
  id: number;
  text: string;
  kind: "info" | "error";
  link?: { href: string; label: string };
  action?: { label: string; run: () => void };
}
export const toasts = signal<Toast[]>([]);
let toastSeq = 0;
/** Info toasts fade after a few seconds; errors stay until dismissed. */
export function toast(text: string, kind: Toast["kind"] = "info", link?: Toast["link"], action?: Toast["action"]) {
  const id = ++toastSeq;
  toasts.value = [...toasts.value.slice(-3), { id, text, kind, link, action }];
  if (kind === "info") setTimeout(() => dismissToast(id), link || action ? 12000 : 5000);
}
export function dismissToast(id: number) {
  toasts.value = toasts.value.filter((t) => t.id !== id);
}
export function errorText(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}
export const toastError = (prefix: string) => (err: unknown) => toast(`${prefix}: ${errorText(err)}`, "error");

/** A 409 head_moved: the PR has new commits. Shows the reload banner; true if handled. */
export function headMoved(err: unknown): boolean {
  if (!(err instanceof ApiError) || err.code !== "head_moved") return false;
  if (!staleHead.value) staleHead.value = {};
  toast("Not sent: the PR has new commits. Reload to review the latest; your text is kept.", "error");
  return true;
}

// ---------------------------------------------------------------- panels

export const drawerOpen = signal(false);
export const submitOpen = signal(false);
export const helpOpen = signal(false);
export const currentFile = signal(0);
export const focusDraft = signal<string | null>(null);
/** Files you expanded or collapsed by hand this session (path → open). */
export const fileOpen = signal<Map<string, boolean>>(new Map());

/** Viewed files start collapsed; your own toggles win. */
export function fileCollapsed(fm: FileModel): boolean {
  const o = fileOpen.value.get(fm.f.path);
  return o === undefined ? isViewed(fm.f.path, fm.vkey) : !o;
}

export function setFileOpen(path: string, open: boolean) {
  const m = new Map(fileOpen.value);
  m.set(path, open);
  fileOpen.value = m;
}

/** Threads you toggled keep that state; others that were finished when the page loaded start collapsed. */
export function threadCollapsed(id: string): boolean {
  return prefs.value.threads[id] ?? collapsedAtLoad.has(id);
}

// ---------------------------------------------------------------- selection

/** A line selection inside one hunk of one file: `a` is where it started, `b` where it ends. */
export interface Sel {
  fi: number;
  a: number;
  b: number;
}
export const sel = signal<Sel | null>(null);
export const cursor = signal<{ fi: number; i: number } | null>(null);
export const dragging = signal(false);

export interface Composer {
  /** fresh: ask in a separate session without the PR's conversation. */
  mode: "ask" | "fresh" | "comment";
  fi: number;
  lo: number;
  hi: number;
  anchor: Anchor;
  label: string;
}
export const composer = signal<Composer | null>(null);
/** Unsent text of every composer, by composer key, so closing one never loses what you typed. */
export const composerTexts = new Map<string, string>();
/** Bumped when text is put into a composer from elsewhere, so a mounted one shows it. */
export const composerFill = signal<{ id: string; n: number } | null>(null);

/** Puts text into a composer (replacing what was there) and shows it, if mounted. */
export function fillComposer(id: string, text: string) {
  composerTexts.set(id, text);
  composerFill.value = { id, n: (composerFill.value?.n || 0) + 1 };
}

export const composerKey = (mode: string, a: Anchor) => `${mode}|${a.path}|${a.startSide || ""}${a.startLine || ""}|${a.side || ""}${a.line || ""}`;

export const range = (s: Sel) => ({ lo: Math.min(s.a, s.b), hi: Math.max(s.a, s.b) });

/** Moves the selection's end to row i, kept inside the hunk where it started. */
export function clampToHunk(fm: FileModel, a: number, i: number): number {
  const h = fm.rows[a].hunk;
  return Math.max(fm.hunkStart[h], Math.min(fm.hunkEnd[h], i));
}

export function anchorFor(fm: FileModel, lo: number, hi: number): Anchor | null {
  const s = fm.rows[lo];
  const e = fm.rows[hi];
  if (!s || !e) return null;
  const a: Anchor = { path: fm.f.path, side: e.side, line: e.num };
  if (lo !== hi) {
    a.startSide = s.side;
    a.startLine = s.num;
  }
  return a;
}

export const selInfo = computed(() => {
  const s = sel.value;
  if (!s) return null;
  const fm = files.value[s.fi];
  if (!fm) return null;
  const { lo, hi } = range(s);
  const anchor = anchorFor(fm, lo, hi);
  if (!anchor) return null;
  return { fi: s.fi, lo, hi, anchor, label: anchorLabel(anchor), n: hi - lo + 1 };
});

/** Closes the composer. Its text is kept for those lines unless `discard` is set. */
export function closeComposer(discard = false) {
  const c = composer.value;
  if (!c) return;
  const k = composerKey(c.mode, c.anchor);
  if (discard) composerTexts.delete(k);
  else if (composerTexts.get(k)?.trim()) toast(`Your unsent ${c.mode === "comment" ? "comment" : "question"} on ${c.label} is kept. Select those lines again to continue.`);
  composer.value = null;
}

export function clearSelection() {
  closeComposer();
  sel.value = null;
}

export function openComposer(mode: Composer["mode"]) {
  const info = selInfo.value;
  if (!info) return false;
  composer.value = { mode, fi: info.fi, lo: info.lo, hi: info.hi, anchor: info.anchor, label: info.label };
  return true;
}

// A new diff (new commits, or the PR changed under a reconnect) invalidates row indexes.
let shownFiles = files.peek();
effect(() => {
  const f = files.value;
  if (f === shownFiles) return;
  shownFiles = f;
  batch(() => {
    sel.value = null;
    cursor.value = null;
    composer.value = null;
  });
});

/** Back to a fresh page, for another PR. */
export function resetUI() {
  composerTexts.clear();
  resetHiding();
  batch(() => {
    sel.value = null;
    cursor.value = null;
    composer.value = null;
    dragging.value = false;
    drawerOpen.value = false;
    submitOpen.value = false;
    helpOpen.value = false;
    currentFile.value = 0;
    focusDraft.value = null;
    fileOpen.value = new Map();
    toasts.value = [];
  });
}

/** Loads the PR's latest head. Drafts stay (the server marks them outdated). */
export async function reloadLatest() {
  await reloadView();
  batch(() => {
    sel.value = null;
    cursor.value = null;
    composer.value = null;
  });
}

// ---------------------------------------------------------------- actions

/** Asks a question in a new thread; fresh asks it in a separate session without the PR's conversation. */
export async function askNew(anchor: Anchor | null, question: string, fresh = false): Promise<boolean> {
  const ref = prRef.value;
  const info = pr.value;
  if (!ref || !info || !question.trim()) return false;
  try {
    upsertThread(await api.createThread(ref, anchor, question.trim(), info.headSha, fresh), false);
    return true;
  } catch (err) {
    if (!headMoved(err)) toastError("Couldn't ask")(err);
    return false;
  }
}

/** Asks the agent for the PR's design overview (a new design thread). */
export async function requestDesign(): Promise<boolean> {
  const ref = prRef.value;
  const info = pr.value;
  if (!ref || !info) return false;
  try {
    upsertThread(await api.design(ref, info.headSha), false);
    return true;
  } catch (err) {
    if (!headMoved(err)) toastError("Couldn't ask for the design")(err);
    return false;
  }
}

/** Expands a thread, scrolls to it and optionally focuses its reply box. */
export async function showThread(id: ID, focus = false) {
  const k = key(id);
  setThreadCollapsed(k, false);
  reveal(threads.value.get(k)?.anchor?.path);
  await nextRender();
  const el = document.getElementById(`thread-${k}`);
  if (!el) return;
  el.scrollIntoView({ block: focus ? "nearest" : "start", behavior: scrollBehavior(el) });
  if (focus) {
    const ta = document.getElementById(`reply-${k}`) as HTMLTextAreaElement | null;
    ta?.focus();
    if (ta) ta.setSelectionRange(ta.value.length, ta.value.length);
  }
}

/** Puts a question into the PR-level conversation's box: a reply in the given
 * thread (the design thread), else in the latest PR thread, else a new question. */
export async function prefillPRQuestion(text: string, threadId?: ID) {
  const t = (threadId !== undefined && threads.value.get(key(threadId))) || prThreads.value[prThreads.value.length - 1];
  if (!t) {
    fillComposer("ask|pr", text);
    await nextRender();
    const ta = document.getElementById("pr-ask") as HTMLTextAreaElement | null;
    ta?.scrollIntoView({ block: "nearest" });
    ta?.focus();
    return;
  }
  fillComposer(`reply|${key(t.id)}`, text);
  await showThread(t.id, true);
}

export async function addComment(anchor: Anchor, body: string, severity: Severity): Promise<boolean> {
  if (!body.trim()) return false;
  try {
    await createDraft(anchor, body.trim(), severity);
    toast("Added to drafts");
    return true;
  } catch (err) {
    if (!headMoved(err)) toastError("Couldn't add the comment")(err);
    return false;
  }
}

/** Opens the comment composer on an anchor's lines, pre-filled with text. */
export function commentOn(anchor: Anchor, text: string) {
  const loc = locateRange(anchor);
  const fm = loc && files.value[loc.fi];
  if (!loc || !fm || loc.lo < 0) {
    toast("Those lines aren't in this diff.");
    return;
  }
  closeComposer();
  sel.value = { fi: loc.fi, a: loc.lo, b: loc.hi };
  cursor.value = { fi: loc.fi, i: loc.hi };
  const a = anchorFor(fm, loc.lo, loc.hi);
  if (!a) return;
  const k = composerKey("comment", a);
  const had = composerTexts.get(k)?.trim();
  composerTexts.set(k, had ? `${had}\n\n${text}` : text);
  if (fileCollapsed(fm)) setFileOpen(fm.f.path, true);
  openComposer("comment");
}

// ---------------------------------------------------------------- scrolling

/** When the view last jumped on purpose; the scroll-following file tracker waits for it to settle. */
export const nav = { at: 0 };

// ---------------------------------------------------------------- split view

const SPLIT_KEY = "lgtme.diffView";
const readSplit = () => {
  try {
    return localStorage.getItem(SPLIT_KEY) === "split";
  } catch {
    return false;
  }
};
/** The reader's choice, remembered across PRs. */
export const splitChosen = signal(readSplit());
/** Wide enough for two columns of code. */
export const wideEnough = signal(typeof innerWidth === "number" ? innerWidth >= 1100 : true);
if (typeof window !== "undefined") window.addEventListener("resize", () => (wideEnough.value = innerWidth >= 1100));
/** Split view is on (files where every line is added or removed still show one column). */
export const splitView = computed(() => splitChosen.value && wideEnough.value);

export function toggleSplit() {
  splitChosen.value = !splitChosen.value;
  try {
    localStorage.setItem(SPLIT_KEY, splitChosen.value ? "split" : "unified");
  } catch {
    // private mode: the choice lasts for this page
  }
  if (!wideEnough.value && splitChosen.value) toast("Split view needs a wider window; showing one column for now.");
}

/** The element showing row i of file fi (a row in the unified view, a cell in the split view). */
export function rowEl(fi: number, i: number): HTMLElement | null {
  return document.querySelector<HTMLElement>(`#diff tr[data-f="${fi}"][data-i="${i}"], #diff tr[data-f="${fi}"] > td.code[data-i="${i}"]`);
}
/** The block (or removed-text marker) showing row i of file fi in its rendered view. */
function docEl(fi: number, i: number): HTMLElement | null {
  const l = files.value[fi]?.rows[i]?.line;
  const doc = document.querySelector(`#file-${fi} .doc`);
  if (!l || !doc) return null;
  if (l.k === "del") return doc.querySelector<HTMLElement>(`.doc-removed[data-rows~="${i}"]`);
  for (const b of doc.querySelectorAll<HTMLElement>(".doc-block[data-lines]")) {
    const [s, e] = (b.dataset.lines || "").split("-").map(Number);
    if (l.n && l.n >= s && l.n <= e) return b;
  }
  return null;
}
const nextRender = () => new Promise((r) => setTimeout(r, 0));
const reduced = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

/** Smooth for short hops; instant for long jumps (and with reduced motion). */
export function scrollBehavior(el: Element): ScrollBehavior {
  if (reduced()) return "auto";
  const pane = document.getElementById("diff");
  const r = el.getBoundingClientRect();
  const h = pane ? pane.clientHeight : innerHeight;
  return Math.abs(r.top - (pane?.getBoundingClientRect().top || 0)) > 2 * h ? "auto" : "smooth";
}

export function flash(els: Element[]) {
  for (const el of els) el.classList.remove("flash");
  if (els[0]) void (els[0] as HTMLElement).offsetWidth;
  for (const el of els) el.classList.add("flash");
}

export function scrollToFile(fi: number) {
  const n = files.value.length;
  if (!n) return;
  fi = Math.max(0, Math.min(n - 1, fi));
  // A hidden file you go to is shown for the rest of this visit.
  if (reveal(files.value[fi].f.path)) {
    void nextRender().then(() => scrollToFile(fi));
    return;
  }
  currentFile.value = fi;
  nav.at = performance.now();
  const el = document.getElementById(`file-${fi}`);
  el?.scrollIntoView({ block: "start", behavior: scrollBehavior(el) });
}

/** Scrolls the diff to an anchor's lines and flashes them. */
export async function jumpTo(a: Anchor | null | undefined) {
  const loc = locateRange(a);
  if (!loc) {
    toast("That line isn't in this diff.");
    return;
  }
  if (reveal(a?.path)) await nextRender();
  const fm = files.value[loc.fi];
  if (fm && fileCollapsed(fm)) {
    setFileOpen(fm.f.path, true);
    await nextRender();
  }
  currentFile.value = loc.fi;
  nav.at = performance.now();
  // A Markdown file shown rendered has blocks instead of rows.
  const row = (i: number) => rowEl(loc.fi, i) || docEl(loc.fi, i);
  const el = loc.hi < 0 ? document.getElementById(`file-${loc.fi}`) : row(loc.hi);
  if (!el) return;
  if (el.matches(".doc-removed")) el.querySelector("details")?.setAttribute("open", "");
  el.scrollIntoView({ block: loc.hi < 0 ? "start" : "center", behavior: scrollBehavior(el) });
  if (loc.hi < 0) return;
  const els = new Set<Element>();
  for (let i = Math.max(loc.lo, loc.hi - 200); i <= loc.hi; i++) {
    const r = row(i);
    if (r) els.add(r);
  }
  flash([...els]);
}

/** Something waiting for your decision: a proposed finding or a permission request. */
export interface Waiting {
  /** The element to scroll to. */
  sel: string;
  thread: string;
  /** Files to show if they're hidden. */
  paths: (string | undefined)[];
}

export function proposalTarget(id: string): Waiting {
  const p = proposals.value.get(id);
  const tk = p ? key(p.threadId) : "";
  return { sel: `[data-proposal="${id}"]`, thread: tk, paths: [threads.value.get(tk)?.anchor?.path, p?.anchor.path] };
}

export function permissionTarget(id: string): Waiting {
  const p = permissions.value.get(id);
  const tk = p ? key(p.threadId) : "";
  return { sel: `[data-perm="${id}"]`, thread: tk, paths: [threads.value.get(tk)?.anchor?.path] };
}

/** Scrolls to something waiting, opening its thread (and showing its file if hidden). */
export async function showWaiting(w: Waiting) {
  if (w.thread) setThreadCollapsed(w.thread, false);
  reveal(...w.paths);
  await nextRender();
  const el = document.querySelector(w.sel);
  if (!el) return;
  el.scrollIntoView({ block: "center", behavior: scrollBehavior(el) });
  flash([el]);
}

/** Scrolls to the next thing waiting after the last one visited. */
let waitTurn = 0;
export async function nextWaiting(list: Waiting[]) {
  if (list.length) await showWaiting(list[waitTurn++ % list.length]);
}

export { key };
