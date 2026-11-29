// Which files are hidden to cut clutter (tests, docs, config, generated files),
// derived once from the diff and your settings. Hiding is view-only: the agent
// still sees the whole PR, and anything anchored in a hidden file is surfaced
// (hiddenFindings), never buried.
import { computed, signal, type ReadonlySignal } from "@preact/signals";
import { CATEGORIES, categorize, isCodeFile, type Category } from "./filters";
import { defaultHide, prefs } from "./prefs";
import { drafts, fileIndex, files, findingDrafts, key, permissions, proposals, threads } from "./store";

/** Kinds of files hidden in this PR: its own choice, else your default. */
export const hiddenCats = computed(() => new Set<Category>(prefs.value.hide ?? defaultHide.value));
/** Files you opened from the hidden group, or that a jump took you to: shown for the rest of this visit. */
export const revealed = signal<ReadonlySet<string>>(new Set());
/** `h`: show every file of this PR for now. */
export const showHidden = signal(false);

/** path → kind, for the files of this diff that aren't code. */
export const fileCats = computed(() => {
  const m = new Map<string, Category>();
  for (const fm of files.value) {
    const c = categorize(fm.f.path);
    if (c) m.set(fm.f.path, c);
  }
  return m;
});

/** How many files of each kind the diff has. */
export const catCounts = computed(() => {
  const n = Object.fromEntries(CATEGORIES.map((c) => [c, 0])) as Record<Category, number>;
  for (const c of fileCats.value.values()) n[c]++;
  return n;
});

/** Files of a hidden kind, whether or not one is shown right now. */
export const filteredPaths = computed(() => {
  const cats = hiddenCats.value;
  const s = new Set<string>();
  for (const [p, c] of fileCats.value) if (cats.has(c)) s.add(p);
  return s;
});

const NONE: ReadonlySet<string> = new Set();

/** Files not rendered in the diff. */
export const hiddenPaths = computed<ReadonlySet<string>>(() => {
  if (showHidden.value) return NONE;
  const fp = filteredPaths.value;
  const r = revealed.value;
  if (!r.size || !fp.size) return fp;
  const s = new Set(fp);
  for (const p of r) s.delete(p);
  return s;
});

const hiddenCache = new Map<string, ReadonlySignal<boolean>>();

/** Whether one file is hidden. Changes only when that file's state does, so
 * hiding or showing one file doesn't re-render the others. */
export function isHidden(path: string): ReadonlySignal<boolean> {
  let s = hiddenCache.get(path);
  if (!s) {
    s = computed(() => hiddenPaths.value.has(path));
    hiddenCache.set(path, s);
  }
  return s;
}

/** Shows hidden files for this visit. True if any was hidden (the diff will re-render). */
export function reveal(...paths: (string | undefined)[]): boolean {
  const hp = hiddenPaths.peek();
  const add = paths.filter((p): p is string => !!p && hp.has(p));
  if (!add.length) return false;
  revealed.value = new Set([...revealed.peek(), ...add]);
  return true;
}

/** The next file in direction dir that is shown (from itself if none is). */
export function stepFile(from: number, dir: 1 | -1): number {
  const fs = files.value;
  const hp = hiddenPaths.value;
  for (let i = from + dir; i >= 0 && i < fs.length; i += dir) if (!hp.has(fs[i].f.path)) return i;
  return from;
}

export interface HiddenFinding {
  path: string;
  threads: number;
  drafts: number;
  /** A proposal or permission there waits for your decision. */
  waiting: boolean;
}

/** Threads and drafts anchored in hidden files, by file in diff order. */
export const hiddenFindings = computed<HiddenFinding[]>(() => {
  const hp = hiddenPaths.value;
  if (!hp.size) return [];
  const by = new Map<string, HiddenFinding>();
  const at = (path: string | undefined) => {
    if (!path || !hp.has(path)) return null;
    let f = by.get(path);
    if (!f) by.set(path, (f = { path, threads: 0, drafts: 0, waiting: false }));
    return f;
  };
  const where = new Map<string, string>();
  for (const [k, t] of threads.value) {
    if (t.kind !== "lines" || !t.anchor) continue;
    where.set(k, t.anchor.path);
    const f = at(t.anchor.path);
    if (f) f.threads++;
  }
  // Drafts from a finding show in its thread, wherever that is.
  const inThread = findingDrafts.value;
  for (const [k, d] of drafts.value) {
    if (inThread.has(k)) continue;
    const f = at(d.anchor.path);
    if (f) f.drafts++;
  }
  for (const p of proposals.value.values()) {
    const f = p.state === "proposed" && by.get(where.get(key(p.threadId)) || "");
    if (f) f.waiting = true;
  }
  for (const p of permissions.value.values()) {
    const f = p.state === "pending" && by.get(where.get(key(p.threadId)) || "");
    if (f) f.waiting = true;
  }
  const fi = fileIndex.value;
  return [...by.values()].sort((a, b) => (fi.get(a.path)?.idx ?? 1e9) - (fi.get(b.path)?.idx ?? 1e9));
});

/** Where a thread is anchored, if that file is hidden. */
export function hiddenThreadPath(threadId: string): string | undefined {
  const p = threads.value.get(threadId)?.anchor?.path;
  return p && hiddenPaths.value.has(p) ? p : undefined;
}

/** Permission requests waiting in threads of hidden files (the header counts them). */
export const hiddenPermissions = computed(() => {
  const hp = hiddenPaths.value;
  if (!hp.size) return [];
  const ts = threads.value;
  return [...permissions.value.values()].filter((p) => {
    const path = p.state === "pending" ? ts.get(key(p.threadId))?.anchor?.path : undefined;
    return !!path && hp.has(path);
  });
});

export interface Unopened {
  paths: string[];
  /** By kind, in CATEGORIES order. */
  byCat: Record<Category, number>;
  /** Hidden test files (code and fixtures) and generated code: what builds or test runs use. */
  runs: { paths: string[]; tests: number; generated: number };
}

/** Hidden files you haven't opened: not shown in this visit and not marked
 * viewed (at this diff). The submit dialog and "runs code" permission cards
 * say so, so approving a test run or the PR never skips them silently. */
export const unopened = computed<Unopened>(() => {
  const hp = hiddenPaths.value;
  const viewed = prefs.value.viewed;
  const cats = fileCats.value;
  const out: Unopened = { paths: [], byCat: Object.fromEntries(CATEGORIES.map((c) => [c, 0])) as Record<Category, number>, runs: { paths: [], tests: 0, generated: 0 } };
  if (!hp.size) return out;
  for (const fm of files.value) {
    const p = fm.f.path;
    const c = cats.get(p);
    if (!c || !hp.has(p) || viewed[p] === fm.vkey) continue;
    out.paths.push(p);
    out.byCat[c]++;
    if (c === "tests" || (c === "generated" && isCodeFile(p))) {
      out.runs.paths.push(p);
      out.runs[c]++;
    }
  }
  return out;
});

/** Back to a fresh page, for another PR. */
export function resetHiding() {
  hiddenCache.clear();
  revealed.value = new Set();
  showHidden.value = false;
}
