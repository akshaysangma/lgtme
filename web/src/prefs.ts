// Per-PR view state kept in localStorage, so reopening a PR looks the way you
// left it: which threads you collapsed or expanded, and which files you marked viewed.
import { signal } from "@preact/signals";
import type { PRRef } from "./api";

interface Prefs {
  /** thread id → collapsed. Threads you never toggled follow the default. */
  threads: Record<string, boolean>;
  /** path → the file's diff signature when you marked it viewed; a new diff unmarks it. */
  viewed: Record<string, string>;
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
      if (j && typeof j === "object") p = { threads: j.threads || {}, viewed: j.viewed || {} };
    }
  } catch {
    /* storage disabled or corrupt: start fresh */
  }
  prefs.value = p;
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
