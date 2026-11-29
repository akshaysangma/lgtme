// The file tree: files by folder with change counts, threads and drafts, the
// file you're reading, and how many you've marked viewed. Files of a kind you
// hide (filters.ts) sit in a collapsed "Hidden" group; the header's filter
// control chooses which kinds, for this PR or as your default.
import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { Icon } from "./bits";
import { FileStatus } from "./diff";
import { CATEGORIES, CATEGORY_HINT, CATEGORY_LABEL, NEVER_HIDDEN, type Category } from "./filters";
import { catCounts, fileCats, filteredPaths, hiddenCats, hiddenFindings, hiddenPaths, showHidden } from "./hiding";
import { defaultHide, isViewed, prefs, setDefaultHide, setPRHide } from "./prefs";
import { anchorIndex, drafts, files, shortPath, type FileModel } from "./store";
import { currentFile, scrollToFile } from "./ui";

const SHORT: Record<Category, string> = { tests: "test", docs: "doc", config: "config", generated: "generated" };

export function FileTree() {
  const fs = files.value;
  const hidden = hiddenPaths.value;
  const idx = anchorIndex.value;
  const cur = currentFile.value;
  const nDrafts = new Map<string, number>();
  for (const d of drafts.value.values()) nDrafts.set(d.anchor.path, (nDrafts.get(d.anchor.path) || 0) + 1);
  const row = (fm: FileModel, root: boolean, hide = false) => {
    let nt = 0;
    for (const b of idx.get(fm.f.path)?.at.values() || []) nt += b.threads.length;
    return <TreeFile key={fm.f.path} fm={fm} root={root} hidden={hide} on={!hide && cur === fm.idx} nt={nt} nd={nDrafts.get(fm.f.path) || 0} />;
  };
  const groups = new Map<string, FileModel[]>();
  const hiddenList: FileModel[] = [];
  let viewed = 0;
  for (const fm of fs) {
    const p = fm.f.path;
    if (hidden.has(p)) {
      hiddenList.push(fm);
      continue;
    }
    const dir = p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "";
    if (!groups.has(dir)) groups.set(dir, []);
    groups.get(dir)!.push(fm);
    if (isViewed(p, fm.vkey)) viewed++;
  }
  const shown = fs.length - hiddenList.length;
  return (
    <nav class="tree" aria-label="Changed files">
      <div class="tree-h">
        <FilterControl />
        <span class="spacer" />
        <span class="progress-l" id="viewed-count" title={hiddenList.length ? `Hidden files aren't counted (${hiddenList.length})` : undefined}>
          {viewed} of {shown} viewed
        </span>
      </div>
      <progress class="progress" max={shown || 1} value={viewed} aria-labelledby="viewed-count" />
      {[...groups].map(([dir, list]) => (
        <div key={dir} class="tree-group">
          {dir && <div class="tree-dir">{dir}/</div>}
          {list.map((fm) => row(fm, !dir))}
        </div>
      ))}
      {hiddenList.length > 0 && <HiddenGroup rows={hiddenList.map((fm) => row(fm, true, true))} />}
    </nav>
  );
}

interface TreeFileProps {
  fm: FileModel;
  root: boolean;
  hidden: boolean;
  on: boolean;
  nt: number;
  nd: number;
}

function TreeFile({ fm, root, hidden, on, nt, nd }: TreeFileProps) {
  const path = fm.f.path;
  const name = hidden ? shortPath(path) : path.slice(path.lastIndexOf("/") + 1);
  const seen = isViewed(path, fm.vkey);
  const cat = fileCats.value.get(path);
  return (
    <button
      class={`tree-file ${on ? "on" : ""} ${root || hidden ? "root" : ""} ${seen ? "seen" : ""} ${hidden ? "hidden-file" : ""}`}
      title={hidden ? `${path}: hidden (${cat ? CATEGORY_LABEL[cat].toLowerCase() : "filtered"}). Click to show it.` : path}
      aria-current={on ? "location" : undefined}
      data-path={path}
      onClick={() => scrollToFile(fm.idx)}
    >
      <FileStatus status={fm.f.status} />
      <span class="fname">{name}</span>
      {hidden && cat && <span class="fcat">{SHORT[cat]}</span>}
      {seen && (
        <span class="seen-mark" title="Viewed">
          <Icon name="check" label="viewed" />
        </span>
      )}
      {nt > 0 && (
        <span class="tc" title={`${nt} AI thread${nt === 1 ? "" : "s"}`}>
          <Icon name="ai" label="AI threads" />
          {nt}
        </span>
      )}
      {nd > 0 && (
        <span class="dc" title={`${nd} draft${nd === 1 ? "" : "s"}`}>
          {nd}
        </span>
      )}
      <span class="fdelta">
        <span class="a">+{fm.f.additions}</span> <span class="d">−{fm.f.deletions}</span>
      </span>
    </button>
  );
}

/** Hidden files, collapsed; greyed but still clickable (that shows the file). */
function HiddenGroup({ rows }: { rows: JSX.Element[] }) {
  const [open, setOpen] = useState(false);
  let n = 0;
  let waiting = false;
  for (const f of hiddenFindings.value) {
    n += f.threads + f.drafts;
    waiting ||= f.waiting;
  }
  return (
    <div class="tree-group hidden-group">
      <button class="tree-hidden-h" data-act="hidden-group" aria-expanded={open} aria-controls="hidden-files" onClick={() => setOpen(!open)}>
        <Icon name="chev" />
        <span class="fname">Hidden ({rows.length})</span>
        {n > 0 && (
          <span class={`hc ${waiting ? "waiting" : ""}`} title={`${n} AI thread${n === 1 ? "" : "s"} or draft${n === 1 ? "" : "s"} in hidden files${waiting ? ", waiting for your decision" : ""}`}>
            <Icon name={waiting ? "warn" : "ai"} />
            {n}
          </span>
        )}
      </button>
      {open && (
        <div id="hidden-files">{rows}</div>
      )}
    </div>
  );
}

const same = (a: readonly Category[], b: ReadonlySet<Category>) => a.length === b.size && a.every((c) => b.has(c));

/** "12 files · 5 hidden": opens the choice of which kinds of files to hide.
 * The compact one ("5 hidden") sits in the header, for windows too narrow for the tree. */
export function FilterControl({ compact = false }: { compact?: boolean }) {
  const total = files.value.length;
  const hidden = hiddenPaths.value.size;
  const [open, setOpen] = useState(false);
  const btn = useRef<HTMLButtonElement>(null);
  const pop = useRef<HTMLDivElement>(null);
  const cats = hiddenCats.value;
  const counts = catCounts.value;
  const own = prefs.value.hide !== undefined;
  const all = showHidden.value && filteredPaths.value.size > 0;
  // These buttons go away once used: keep focus in the popover.
  const refocus = () => setTimeout(() => pop.current?.querySelector<HTMLElement>("input")?.focus(), 0);
  const close = (focus: boolean) => {
    setOpen(false);
    if (focus) btn.current?.focus();
  };
  useEffect(() => {
    if (!open) return;
    pop.current?.querySelector<HTMLElement>("input")?.focus();
    const down = (e: MouseEvent) => {
      const t = e.target as Node;
      if (!pop.current?.contains(t) && !btn.current?.contains(t)) setOpen(false);
    };
    document.addEventListener("mousedown", down);
    return () => document.removeEventListener("mousedown", down);
  }, [open]);
  // A choice equal to your default follows the default (and its later changes).
  const choose = (list: Category[]) => setPRHide(same(list, new Set(defaultHide.value)) ? null : list);
  const toggle = (c: Category) => choose(CATEGORIES.filter((x) => (x === c ? !cats.has(x) : cats.has(x))));
  const label = compact
    ? hidden
      ? `${hidden} hidden`
      : "all shown"
    : `${total} file${total === 1 ? "" : "s"}${hidden ? ` · ${hidden} hidden` : all ? " · all shown" : ""}`;
  if (compact && !filteredPaths.value.size) return null;
  return (
    <span class={`ff ${compact ? "compact" : ""}`}>
      <button
        ref={btn}
        class={`ff-btn ${hidden ? "on" : ""}`}
        data-act={compact ? "file-filter-compact" : "file-filter"}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={compact ? "file-filter-compact" : "file-filter"}
        title="Choose which kinds of files to hide"
        onClick={() => setOpen(!open)}
      >
        <Icon name="eye" />
        {label}
        <Icon name="chev" />
      </button>
      {open && (
        <div
          ref={pop}
          class="ff-pop"
          id={compact ? "file-filter-compact" : "file-filter"}
          role="dialog"
          aria-label="Hide files"
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.stopPropagation();
              e.preventDefault();
              close(true);
            }
          }}
          onFocusOut={(e) => {
            const to = e.relatedTarget as Node | null;
            if (to && !pop.current?.contains(to) && !btn.current?.contains(to)) setOpen(false);
          }}
        >
          <div class="ff-h">Hide in this PR</div>
          {CATEGORIES.map((c) => (
            <label key={c} class={`ff-row ${counts[c] ? "" : "none"}`} title={CATEGORY_HINT[c]}>
              <input type="checkbox" data-cat={c} checked={cats.has(c)} onChange={() => toggle(c)} aria-describedby={`ff-hint-${c}${compact ? "-c" : ""}`} />
              <span class="ff-l">
                {CATEGORY_LABEL[c]}
                <span class="ff-hint" id={`ff-hint-${c}${compact ? "-c" : ""}`}>
                  {CATEGORY_HINT[c]}
                </span>
              </span>
              <span class="ff-n" aria-label={`${counts[c]} file${counts[c] === 1 ? "" : "s"}`}>
                {counts[c]}
              </span>
            </label>
          ))}
          <div class="ff-acts">
            <button class="btn sm" data-act="show-all" onClick={() => choose([])}>
              Show all
            </button>
            <button class="btn sm" data-act="hide-all" onClick={() => choose([...CATEGORIES])}>
              Hide all
            </button>
          </div>
          <div class="ff-def">
            {own ? (
              <>
                <span>This PR has its own setting.</span>
                <button
                  class="link"
                  data-act="make-default"
                  onClick={() => {
                    setDefaultHide([...cats]);
                    setPRHide(null);
                    refocus();
                  }}
                >
                  Make this my default
                </button>
                <button
                  class="link"
                  data-act="use-default"
                  onClick={() => {
                    setPRHide(null);
                    refocus();
                  }}
                >
                  Use my default
                </button>
              </>
            ) : (
              <span>Your default for every PR.</span>
            )}
          </div>
          <p class="ff-note">
            Never hidden: {NEVER_HIDDEN}. Threads, drafts and requests in hidden files are always shown above the diff. <kbd>h</kbd> shows everything for now.
          </p>
        </div>
      )}
    </span>
  );
}
