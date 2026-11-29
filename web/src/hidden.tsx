// Hidden files never bury what matters: a banner at the top of the diff names
// the hidden files that hold threads or drafts, and a new AI finding in a
// hidden file says so in a notice.
import { effect, untracked } from "@preact/signals";
import { Icon } from "./bits";
import { hiddenFindings, hiddenPaths, reveal } from "./hiding";
import { setThreadCollapsed } from "./prefs";
import { fileIndex, key, pr, proposals, shortPath, threads } from "./store";
import { scrollToFile, showFinding, toast } from "./ui";

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

export function HiddenBanner() {
  const list = hiddenFindings.value;
  if (!list.length) return null;
  let nt = 0;
  let nd = 0;
  let waiting = false;
  for (const f of list) {
    nt += f.threads;
    nd += f.drafts;
    waiting ||= f.waiting;
  }
  const what = [nt && plural(nt, "AI thread"), nd && plural(nd, "draft")].filter(Boolean).join(" and ");
  const show = () => {
    const first = list[0].path;
    reveal(...list.map((f) => f.path));
    const fm = fileIndex.value.get(first);
    if (fm) setTimeout(() => scrollToFile(fm.idx), 0);
  };
  return (
    <div class={`hidden-note ${waiting ? "waiting" : ""}`} role="status" data-banner="hidden">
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

// A new finding in a hidden file gets a notice. Findings already there when
// the PR loaded are covered by the banner.
let seen: Set<string> | null = null;
effect(() => {
  const ps = proposals.value;
  if (!pr.value) {
    seen = null;
    return;
  }
  if (!seen) {
    seen = new Set(ps.keys());
    return;
  }
  for (const [k, p] of ps) {
    if (seen.has(k)) continue;
    seen.add(k);
    if (p.state !== "proposed") continue;
    untracked(() => {
      const tk = key(p.threadId);
      const hp = hiddenPaths.value;
      const path = [threads.value.get(tk)?.anchor?.path, p.anchor.path].find((x) => x && hp.has(x));
      if (!path) return;
      toast(`New AI finding on ${shortPath(path)}, a file you hide.`, "info", undefined, {
        label: "Show",
        run: () => void showFinding(k, (t) => setThreadCollapsed(t, false), () => tk),
      });
    });
  }
});
