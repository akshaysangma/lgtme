// Hidden files never bury what matters: a banner at the top of the diff names
// the hidden files that hold threads or drafts (sticky while something there
// waits for you), and a new AI finding or permission request in a hidden file
// says so in a notice. Permission cards that run PR code and the submit
// dialog name the hidden files you haven't opened.
import { effect, untracked, type ReadonlySignal } from "@preact/signals";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import { Icon } from "./bits";
import { CATEGORIES } from "./filters";
import { hiddenFindings, hiddenPaths, hiddenThreadPath, reveal, unopened } from "./hiding";
import { fileIndex, key, permissions, pr, proposals, shortPath } from "./store";
import { permissionTarget, proposalTarget, scrollToFile, showWaiting, toast, type Waiting } from "./ui";

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

export function HiddenBanner() {
  const list = hiddenFindings.value;
  const ref = useRef<HTMLDivElement>(null);
  let nt = 0;
  let nd = 0;
  let waiting = false;
  for (const f of list) {
    nt += f.threads;
    nd += f.drafts;
    waiting ||= f.waiting;
  }
  // While something waits, the banner sticks to the top of the diff and the
  // file headers stick just below it.
  useLayoutEffect(() => {
    const pane = document.getElementById("diff");
    if (!pane) return;
    const stuck = waiting && ref.current;
    pane.classList.toggle("note-stuck", !!stuck);
    if (stuck) pane.style.setProperty("--note-h", `${ref.current!.offsetHeight}px`);
    return () => pane.classList.remove("note-stuck");
  });
  if (!list.length) return null;
  const what = [nt && plural(nt, "AI thread"), nd && plural(nd, "draft")].filter(Boolean).join(" and ");
  const show = () => {
    const first = list[0].path;
    reveal(...list.map((f) => f.path));
    const fm = fileIndex.value.get(first);
    if (fm) setTimeout(() => scrollToFile(fm.idx), 0);
  };
  return (
    <div ref={ref} class={`hidden-note ${waiting ? "waiting" : ""}`} role="status" data-banner="hidden">
      <Icon name={waiting ? "warn" : "eye"} />
      <span>
        <b>
          {what} in hidden file{list.length === 1 ? "" : "s"}
        </b>
        {waiting && " · waiting for your decision"}: <span class="files">{list.map((f) => shortPath(f.path)).join(", ")}</span>
      </span>
      <button class="btn sm" data-act="show-hidden-findings" onClick={show}>
        Show
      </button>
    </div>
  );
}

/** Raises a notice for each new item (by id) that waits in a hidden file.
 * Items already there when the PR loaded are covered by the banner. */
function noticeNew<T extends { state: string }>(items: ReadonlySignal<Map<string, T>>, pending: string, notice: (k: string, item: T) => { path?: string; text: string; target: Waiting }) {
  let seen: Set<string> | null = null;
  effect(() => {
    const m = items.value;
    if (!pr.value) {
      seen = null;
      return;
    }
    if (!seen) {
      seen = new Set(m.keys());
      return;
    }
    for (const [k, item] of m) {
      if (seen.has(k)) continue;
      seen.add(k);
      if (item.state !== pending) continue;
      untracked(() => {
        const n = notice(k, item);
        if (n.path) toast(n.text.replace("{file}", shortPath(n.path)), "info", undefined, { label: "Show", run: () => void showWaiting(n.target) });
      });
    }
  });
}

noticeNew(proposals, "proposed", (k, p) => {
  const hp = hiddenPaths.value;
  return {
    path: hiddenThreadPath(key(p.threadId)) || (hp.has(p.anchor.path) ? p.anchor.path : undefined),
    text: "New AI finding on {file}, a file you hide.",
    target: proposalTarget(k),
  };
});

noticeNew(permissions, "pending", (k, p) => ({
  path: hiddenThreadPath(key(p.threadId)),
  text: "The AI needs your permission in a thread on {file}, a file you hide.",
  target: permissionTarget(k),
}));

/** Shows hidden files and scrolls to the first one. */
function showFiles(paths: string[]) {
  reveal(...paths);
  const fm = paths.length ? fileIndex.value.get(paths[0]) : undefined;
  if (fm) setTimeout(() => scrollToFile(fm.idx), 0);
}

/** On a permission card that runs PR code: the hidden tests and generated code
 * you haven't opened, which that run will use. */
export function HiddenRunNote() {
  const { runs } = unopened.value;
  if (!runs.paths.length) return null;
  const what = [runs.tests && plural(runs.tests, "hidden test file"), runs.generated && plural(runs.generated, "hidden generated code file")].filter(Boolean).join(" and ");
  return (
    <div class="hidden-run" data-note="hidden-run">
      <Icon name="eye" />
      <span>
        {what} {runs.paths.length === 1 ? "isn't" : "aren't"} opened yet and will run.
      </span>
      <button class="link" data-act="show-hidden-run" onClick={() => showFiles(runs.paths)}>
        Show
      </button>
    </div>
  );
}

/** In the submit dialog: hidden files you never opened. */
export function UnopenedNote() {
  const u = unopened.value;
  const [shown, setShown] = useState(0);
  if (shown && !u.paths.length)
    return (
      <div class="alert quiet" data-note="unopened">
        <Icon name="eye" /> {plural(shown, "file is", "files are")} now shown in the diff. Close this dialog to read {shown === 1 ? "it" : "them"}.
      </div>
    );
  if (!u.paths.length) return null;
  const parts = CATEGORIES.filter((c) => u.byCat[c]).map((c) => `${c} ${u.byCat[c]}`);
  return (
    <div class="alert quiet" data-note="unopened">
      <Icon name="eye" /> {plural(u.paths.length, "hidden file wasn't", "hidden files weren't")} opened ({parts.join(", ")}).
      <button
        class="link"
        data-act="show-unopened"
        onClick={() => {
          setShown(u.paths.length);
          reveal(...u.paths);
        }}
      >
        Show
      </button>
    </div>
  );
}
