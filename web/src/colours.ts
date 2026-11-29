// Code colours in the diff. The server tokenizes whole files and sends, per
// line, runs of (role, length); the diff renders plain text first and these
// arrive in the background, files on screen first. Each file's colours are a
// signal read at the file level, so a file's lines re-render once when its
// colours land.
import { effect, signal, type Signal } from "@preact/signals";
import { api, ApiError } from "./api";
import { pr, prRef, workspace } from "./store";
import type { Highlight } from "./types";

// ---------------------------------------------------------------- the setting

const KEY = "lgtme.codeColours";
const readOn = () => {
  try {
    return localStorage.getItem(KEY) !== "off";
  } catch {
    return true;
  }
};
/** Code colours are on (the default), remembered across PRs. */
export const coloursOn = signal(readOn());

export function toggleColours() {
  coloursOn.value = !coloursOn.value;
  try {
    localStorage.setItem(KEY, coloursOn.value ? "on" : "off");
  } catch {
    // private mode: the choice lasts for this page
  }
  if (coloursOn.value) schedule();
}

// ---------------------------------------------------------------- loading

const loaded = new Map<string, Signal<Highlight | null>>();
const fileKey = (path: string) => {
  const r = prRef.value;
  return r ? `${r.owner}/${r.repo}#${r.number}@${pr.value?.headSha ?? ""}\0${path}` : "";
};

/** The colours of a file of the PR at its current head (null until they arrive, or when there are none). */
export function coloursOf(path: string): Signal<Highlight | null> {
  const k = fileKey(path);
  let s = loaded.get(k);
  if (!s) {
    s = signal<Highlight | null>(null);
    loaded.set(k, s);
  }
  return s;
}

interface Want {
  path: string;
  order: number; // the file's place in the diff
  visible: boolean;
}

const wants = new Map<Element, Want>(); // file cards that want colours
const done = new Set<string>(); // keys fetched or being fetched
const failed = new Map<string, number>(); // keys → failed requests (other than "not ready yet")
/** A failed request is tried again once, after this long; then the file stays plain until the page is reloaded. */
const RETRIES = 1;
const RETRY_MS = 3000;
let active = 0;
let timer = 0;
const PARALLEL = 2;

const observer =
  typeof IntersectionObserver === "undefined"
    ? null
    : new IntersectionObserver(
        (entries) => {
          for (const e of entries) {
            const w = wants.get(e.target);
            if (w) w.visible = e.isIntersecting;
          }
          schedule();
        },
        { rootMargin: "600px 0px" },
      );

/** A file card wants its colours; returns the cleanup for when it goes. */
export function wantColours(el: Element, path: string, order: number): () => void {
  wants.set(el, { path, order, visible: false });
  observer?.observe(el);
  schedule();
  return () => {
    wants.delete(el);
    observer?.unobserve(el);
  };
}

// Waits a moment so the observer reports which files are on screen first.
function schedule() {
  if (!timer) timer = window.setTimeout(pump, 30);
}

function next(): Want | null {
  let best: Want | null = null;
  for (const w of wants.values()) {
    if (done.has(fileKey(w.path))) continue;
    if (!best || (w.visible && !best.visible) || (w.visible === best.visible && w.order < best.order)) best = w;
  }
  return best;
}

function pump() {
  timer = 0;
  const ref = prRef.value;
  const head = pr.value?.headSha;
  if (!coloursOn.value || !ref || !head || workspace.value.state !== "ready") return;
  while (active < PARALLEL) {
    const w = next();
    if (!w) return;
    const k = fileKey(w.path);
    const into = coloursOf(w.path); // for this PR and head, even if the page moves on
    done.add(k);
    active++;
    api.highlight(ref, w.path).then(
      (h) => {
        if (h.old || h.new) into.value = h;
      },
      (e) => {
        const again = () => {
          done.delete(k);
          schedule();
        };
        // Not ready after all (the head moved, the checkout is being redone): try again when it is.
        if (e instanceof ApiError && e.code === "preparing") setTimeout(again, 2000);
        else {
          const n = (failed.get(k) ?? 0) + 1;
          failed.set(k, n);
          if (n <= RETRIES) setTimeout(again, RETRY_MS);
        }
      },
    ).finally(() => {
      active--;
      if (workspace.value.state === "ready") schedule();
    });
  }
}

// A checkout that becomes ready (again) lets waiting files load.
effect(() => {
  if (workspace.value.state === "ready" && pr.value?.headSha) schedule();
});

/** Forgets every file's colours, for a fresh PR page. */
export function resetColours() {
  loaded.clear();
  done.clear();
  failed.clear();
}
