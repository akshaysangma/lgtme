// Per-PR view state kept in localStorage, so reopening a PR looks the way you
// left it: which threads you collapsed or expanded, which files you marked
// viewed, which kinds of files you hide, and when you last continued the
// conversation in a terminal. Also the kinds of files hidden by default,
// remembered across PRs.
import { signal } from "@preact/signals";
import type { PRRef } from "./api";
import { CATEGORIES, parseCategories, type Category } from "./filters";

interface Prefs {
  /** thread id → collapsed. Threads you never toggled follow the default. */
  threads: Record<string, boolean>;
  /** path → a hash of the file's diff when you marked it viewed; a changed diff unmarks it. */
  viewed: Record<string, string>;
  /** Kinds of files hidden in this PR; unset follows your default. */
  hide?: Category[];
  /** When you last copied the command to continue in a terminal: shown in that thread, after that message. */
  terminal?: TerminalMark;
}

export interface TerminalMark {
  thread: string;
  after: string;
  at: number;
}

const empty = (): Prefs => ({ threads: {}, viewed: {} });
export const prefs = signal<Prefs>(empty());
let storeKey = "";

export function loadPrefs(ref: PRRef) {
  storeKey = `lgtme.view.${ref.owner}/${ref.repo}#${ref.number}`;
  let p = empty();
  try {
    const raw = localStorage.getItem(storeKey);
    if (raw) {
      const j = JSON.parse(raw);
      if (j && typeof j === "object") {
        p = { threads: j.threads || {}, viewed: j.viewed || {} };
        const hide = parseCategories(j.hide);
        if (hide) p.hide = hide;
        const t = j.terminal;
        if (t && typeof t.thread === "string" && typeof t.after === "string" && typeof t.at === "number") p.terminal = { thread: t.thread, after: t.after, at: t.at };
      }
    }
  } catch {
    /* storage disabled or corrupt: start fresh */
  }
  prefs.value = p;
  defaultHide.value = readDefaultHide(); // another tab may have changed it
}

function save(p: Prefs) {
  prefs.value = p;
  try {
    localStorage.setItem(storeKey, JSON.stringify(p));
  } catch {
    /* storage full or disabled: the state lives for this page only */
  }
}

export function setThreadCollapsed(id: string, collapsed: boolean) {
  const p = prefs.value;
  save({ ...p, threads: { ...p.threads, [id]: collapsed } });
}

// The design panel's state is kept with the threads' under a key no thread id can have.
const DESIGN = "design-panel";
export const designCollapsed = () => prefs.value.threads[DESIGN] ?? false;
export const setDesignCollapsed = (collapsed: boolean) => setThreadCollapsed(DESIGN, collapsed);

export const isViewed = (path: string, sig: string) => prefs.value.viewed[path] === sig;

export function setViewed(path: string, sig: string | null) {
  const p = prefs.value;
  const viewed = { ...p.viewed };
  if (sig) viewed[path] = sig;
  else delete viewed[path];
  save({ ...p, viewed });
}

export function setTerminalMark(m: TerminalMark) {
  save({ ...prefs.value, terminal: m });
}

/** Hides these kinds of files in this PR (null: follow the default again). */
export function setPRHide(hide: Category[] | null) {
  const p = { ...prefs.value };
  if (hide) p.hide = CATEGORIES.filter((c) => hide.includes(c));
  else delete p.hide;
  save(p);
}

// ---------------------------------------------------------------- default for every PR

const HIDE_KEY = "lgtme.hideFiles";

function readDefaultHide(): Category[] {
  try {
    const raw = localStorage.getItem(HIDE_KEY);
    const v = raw ? parseCategories(JSON.parse(raw)) : null;
    if (v) return v;
  } catch {
    /* storage disabled or corrupt: the built-in default */
  }
  return [...CATEGORIES];
}

/** Kinds of files hidden in PRs you haven't set otherwise. Out of the box: all of them. */
export const defaultHide = signal<Category[]>(readDefaultHide());

export function setDefaultHide(hide: Category[]) {
  defaultHide.value = CATEGORIES.filter((c) => hide.includes(c));
  try {
    localStorage.setItem(HIDE_KEY, JSON.stringify(defaultHide.value));
  } catch {
    /* private mode: the default lasts for this page */
  }
}
