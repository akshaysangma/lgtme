// UI-only state (selection, open panels, toasts) and the actions shared by components.
import { computed, signal } from "@preact/signals";
import { api, ApiError } from "./api";
import { anchorLabel, files, key, locate, prRef, upsertDraft, upsertThread, type FileModel } from "./store";
import type { Anchor, ID, Severity } from "./types";

export const QUICK = [
  { label: "Is this necessary?", prompt: "Is this code necessary? Is it used, and could it be removed or simplified?" },
  { label: "Overengineered?", prompt: "Is this overengineered for what the PR needs? What would the simplest correct version look like?" },
  { label: "Error cases covered?", prompt: "Are all the error cases handled correctly here?" },
];

export const SEVERITIES: Severity[] = ["blocker", "major", "minor", "nit"];

// ---------------------------------------------------------------- toasts

export interface Toast {
  id: number;
  text: string;
  kind: "info" | "error";
}
export const toasts = signal<Toast[]>([]);
let toastSeq = 0;
export function toast(text: string, kind: Toast["kind"] = "info", ms = 5000) {
  const id = ++toastSeq;
  toasts.value = [...toasts.value.slice(-3), { id, text, kind }];
  setTimeout(() => dismissToast(id), ms);
}
export function dismissToast(id: number) {
  toasts.value = toasts.value.filter((t) => t.id !== id);
}
export function errorText(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof Error) return err.message;
  return String(err);
}
export const toastError = (prefix: string) => (err: unknown) => toast(`${prefix}: ${errorText(err)}`, "error", 8000);

// ---------------------------------------------------------------- panels

export const drawerOpen = signal(false);
export const submitOpen = signal(false);
export const helpOpen = signal(false);
export const currentFile = signal(0);
export const collapsed = signal<Set<string>>(new Set());
export const focusDraft = signal<string | null>(null);

export function toggleCollapsed(threadId: ID, value?: boolean) {
  const s = new Set(collapsed.value);
  const k = key(threadId);
  const on = value ?? !s.has(k);
  if (on) s.add(k);
  else s.delete(k);
  collapsed.value = s;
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
  mode: "ask" | "comment";
  fi: number;
  lo: number;
  hi: number;
  anchor: Anchor;
  label: string;
}
export const composer = signal<Composer | null>(null);

export const range = (s: Sel) => ({ lo: Math.min(s.a, s.b), hi: Math.max(s.a, s.b) });

/** Moves the selection's end to row i, kept inside the hunk where it started. */
export function clampToHunk(fm: FileModel, a: number, i: number): number {
  const h = fm.rows[a].hunk;
  return Math.max(fm.hunkStart[h], Math.min(fm.hunkEnd[h], i));
}

export function anchorFor(fm: FileModel, lo: number, hi: number): Anchor {
  const s = fm.rows[lo];
  const e = fm.rows[hi];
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
  return { fi: s.fi, lo, hi, anchor, label: anchorLabel(anchor), n: hi - lo + 1 };
});

export function clearSelection() {
  sel.value = null;
  composer.value = null;
}

export function openComposer(mode: Composer["mode"]) {
  const info = selInfo.value;
  if (!info) return false;
  composer.value = { mode, fi: info.fi, lo: info.lo, hi: info.hi, anchor: info.anchor, label: info.label };
  return true;
}

// ---------------------------------------------------------------- actions

export async function askNew(anchor: Anchor | null, question: string): Promise<boolean> {
  const ref = prRef.value;
  if (!ref || !question.trim()) return false;
  try {
    const t = await api.createThread(ref, anchor, question.trim());
    upsertThread(t, false);
    toggleCollapsed(t.id, false);
    return true;
  } catch (err) {
    toastError("Couldn't ask")(err);
    return false;
  }
}

export async function askSelection(question: string) {
  const info = selInfo.value;
  if (!info) return;
  const ok = await askNew(info.anchor, question);
  if (ok) clearSelection();
}

export async function addComment(anchor: Anchor, body: string, severity: Severity): Promise<boolean> {
  const ref = prRef.value;
  if (!ref || !body.trim()) return false;
  try {
    upsertDraft(await api.createDraft(ref, anchor, body.trim(), severity));
    toast("Added to drafts");
    return true;
  } catch (err) {
    toastError("Couldn't add the comment")(err);
    return false;
  }
}

/** Scrolls the diff to an anchor's end line and flashes it. */
export function jumpTo(a: Anchor | null | undefined) {
  const loc = locate(a);
  if (!loc) {
    toast("That line isn't in this diff.");
    return;
  }
  currentFile.value = loc.fi;
  const el = loc.i < 0 ? document.getElementById(`file-${loc.fi}`) : document.querySelector(`#diff tr[data-f="${loc.fi}"][data-i="${loc.i}"]`);
  if (!el) return;
  el.scrollIntoView({ block: "center", behavior: smooth() });
  el.classList.remove("flash");
  void (el as HTMLElement).offsetWidth;
  el.classList.add("flash");
}

export const smooth = (): ScrollBehavior => (matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth");
