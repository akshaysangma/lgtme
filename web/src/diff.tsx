// The unified diff. Follows docs/design/ux-research.md "Performance rules":
// one light DiffLine per line (no handlers, no effects, re-rendered only when its
// flags change), one delegated mouse handler on the pane reading data-* attributes,
// and thread, draft and composer UI rendered as separate rows only where needed.
// Each file is split into tables of at most a few hundred rows (store.Chunk), each
// re-rendered only when something inside it changes, and the browser skips the
// layout of everything off screen (content-visibility in styles.css).
import { useComputed } from "@preact/signals";
import { Component, type ComponentChildren, type JSX } from "preact";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { Icon, SevChip, SourceChip, Sr } from "./bits";
import { coloursOf, coloursOn, wantColours } from "./colours";
import { Composer } from "./composer";
import { DocView, isMarkdown, renderedFiles, toggleRendered } from "./docview";
import { HiddenBanner } from "./hidden";
import { changedRows } from "./intraline";
import { isHidden } from "./hiding";
import { Markdown, plain } from "./markdown";
import { Overview } from "./overview";
import { isViewed, setViewed } from "./prefs";
import { anchorsOf, deleteDraft, drafts, files, type Bucket, type Chunk, type FileModel, type Pair, type PairChunk, type PathAnchors, type Row } from "./store";
import { SuggestionDiff } from "./suggestion";
import { ThreadView } from "./thread";
import type { Highlight, Line, Severity } from "./types";
import {
  addComment,
  askNew,
  clampToHunk,
  clearSelection,
  closeComposer,
  composer,
  composerKey,
  currentFile,
  cursor,
  dragging,
  drawerOpen,
  fileCollapsed,
  fileOpen,
  focusDraft,
  nav,
  openComposer,
  QUICK,
  range,
  sel,
  selInfo,
  setFileOpen,
  SEVERITIES,
  splitView,
  toastError,
  type Composer as ComposerState,
} from "./ui";

const F_SEL = 1,
  F_FIRST = 2,
  F_LAST = 4,
  F_CURSOR = 8,
  F_DRAFT = 16,
  F_RANGE = 32;

/** Files where every line is added (or removed) show one line-number column. */
type Only = FileModel["only"];

// Classes of the colour roles (internal/highlight); 0 is plain text.
const ROLE = ["", "tk", "ts", "tc", "tn", "tt", "tf", "ta"];

/** A line's colour runs: removed lines from the old side, the rest from the new. */
const runsOf = (hl: Highlight | null, l: Line) => (hl ? (l.k === "del" ? hl.old?.[l.o!] : hl.new?.[l.n!]) : undefined);

/**
 * A line's text as spans: its colour runs, with the changed parts (marks:
 * [start, end…]) layered over them as "ch". Runs that don't fit the line
 * (colours of another version of it) are dropped.
 */
function codeText(t: string, runs: number[] | undefined, marks: number[] | undefined): ComponentChildren {
  if (!t) return " ";
  if (runs) {
    let sum = 0;
    for (let j = 1; j < runs.length; j += 2) sum += runs[j];
    if (sum > t.length) runs = undefined;
  }
  if (!runs && !marks) return t;
  const out: ComponentChildren[] = [];
  const n = t.length;
  let pos = 0;
  let j = 0; // next run
  let role = 0;
  let runEnd = 0;
  let k = 0; // current mark
  while (pos < n) {
    while (pos >= runEnd) {
      if (runs && j + 1 < runs.length) {
        role = runs[j];
        runEnd += runs[j + 1];
        j += 2;
      } else {
        role = 0;
        runEnd = n;
      }
    }
    let end = runEnd;
    let marked = false;
    if (marks) {
      while (k < marks.length && marks[k + 1] <= pos) k += 2;
      if (k < marks.length) {
        if (marks[k] <= pos) {
          marked = true;
          end = Math.min(end, marks[k + 1]);
        } else end = Math.min(end, marks[k]);
      }
    }
    const c = marked ? (role ? ROLE[role] + " ch" : "ch") : ROLE[role];
    out.push(c ? <span class={c}>{t.slice(pos, end)}</span> : t.slice(pos, end));
    pos = end;
  }
  return out;
}

interface LineProps {
  row: Row;
  fi: number;
  flags: number;
  only: Only;
  runs: number[] | undefined;
  marks: number[] | undefined;
}

class DiffLine extends Component<LineProps> {
  shouldComponentUpdate(n: LineProps) {
    return n.flags !== this.props.flags || n.row !== this.props.row || n.fi !== this.props.fi || n.runs !== this.props.runs || n.marks !== this.props.marks;
  }
  render({ row, fi, flags, only, runs, marks }: LineProps) {
    const l = row.line;
    let cls: string = l.k;
    if (flags & F_SEL) cls += " sel";
    if (flags & F_FIRST) cls += " sel-first";
    if (flags & F_LAST) cls += " sel-last";
    if (flags & F_CURSOR) cls += " cursor";
    if (flags & F_DRAFT) cls += " has-draft";
    if (flags & F_RANGE) cls += " in-range";
    return (
      <tr class={cls} data-f={fi} data-i={row.i}>
        {only !== "add" && <td class="ln">{l.o || ""}</td>}
        {only !== "del" && <td class="ln">{l.n || ""}</td>}
        <td class="mk" />
        <td class="code">
          {codeText(l.t, runs, marks)}
          {l.nn ? <span class="nonl" title="No newline at end of file"> ⏎̸</span> : null}
        </td>
      </tr>
    );
  }
}

const cols = (only: Only) => (only ? 3 : 4);
const NO_MARKS = new Map<number, number[]>();

export function DiffPane() {
  const ref = useRef<HTMLElement>(null);
  const fs = files.value;
  useEffect(() => {
    const up = () => (dragging.value = false);
    window.addEventListener("mouseup", up);
    // Space and PageDown scroll the diff straight away.
    if (!document.activeElement || document.activeElement === document.body) ref.current?.focus({ preventScroll: true });
    return () => window.removeEventListener("mouseup", up);
  }, []);

  // The file you're reading is the one at the top of the pane. Checked on scroll, once per frame; right after a keyboard jump
  // (which sets currentFile itself) the check waits, then runs once.
  useEffect(() => {
    const pane = ref.current;
    if (!pane) return;
    let raf = 0;
    let timer = 0;
    const check = () => {
      raf = 0;
      const wait = 800 - (performance.now() - nav.at);
      if (wait > 0) {
        clearTimeout(timer);
        timer = window.setTimeout(check, wait);
        return;
      }
      // Probe just below the pane's scroll-padding-top (44px), where a file
      // you jumped to starts, and which is inside the file you're reading.
      const r = pane.getBoundingClientRect();
      const card = document.elementFromPoint(r.left + r.width / 2, r.top + 64)?.closest<HTMLElement>(".file-card");
      if (card && pane.contains(card)) currentFile.value = Number(card.dataset.fi);
    };
    const onScroll = () => {
      if (!raf) raf = requestAnimationFrame(check);
    };
    pane.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      pane.removeEventListener("scroll", onScroll);
      cancelAnimationFrame(raf);
      clearTimeout(timer);
    };
  }, []);

  // A row is a <tr data-i> in the unified view and a half (cells with data-i)
  // of a <tr data-f> in the split view.
  const rowOf = (t: EventTarget | null) => {
    const cell = (t as Element | null)?.closest?.("[data-i]") as HTMLElement | null;
    const tr = (t as Element | null)?.closest?.("tr[data-f]") as HTMLElement | null;
    if (!cell || !tr) return null;
    const fi = Number(tr.dataset.f);
    const i = Number(cell.dataset.i);
    const fm = files.value[fi];
    return fm && fm.rows[i] ? { fi, i, fm } : null;
  };

  const onMouseDown = (e: MouseEvent) => {
    if (e.button !== 0 || !(e.target as Element).closest?.("td.ln")) return;
    const r = rowOf(e.target);
    if (!r) return;
    e.preventDefault();
    const s = sel.value;
    closeComposer();
    currentFile.value = r.fi;
    if (e.shiftKey && s && s.fi === r.fi) {
      const b = clampToHunk(r.fm, s.a, r.i);
      sel.value = { fi: r.fi, a: s.a, b };
      cursor.value = { fi: r.fi, i: b };
      return;
    }
    if (s && s.fi === r.fi && s.a === r.i && s.b === r.i) {
      sel.value = null;
      return;
    }
    sel.value = { fi: r.fi, a: r.i, b: r.i };
    cursor.value = { fi: r.fi, i: r.i };
    dragging.value = true;
  };

  const onMouseOver = (e: MouseEvent) => {
    if (!dragging.value) return;
    const s = sel.value;
    const r = rowOf(e.target);
    if (!s || !r || r.fi !== s.fi) return;
    const b = clampToHunk(r.fm, s.a, r.i);
    if (b !== s.b) {
      sel.value = { ...s, b };
      cursor.value = { fi: s.fi, i: b };
    }
  };

  return (
    <section class="diff-pane" id="diff" ref={ref} tabIndex={0} onMouseDown={onMouseDown} onMouseOver={onMouseOver} aria-label="Changes">
      <HiddenBanner />
      <Overview />
      {fs.length === 0 ? <div class="empty">This pull request has no file changes.</div> : fs.map((fm) => <ShownFile key={fm.f.path} fm={fm} />)}
    </section>
  );
}

const STATUS_LETTER: Record<string, string> = { added: "A", removed: "D", modified: "M", changed: "M", renamed: "R", copied: "C" };

/** The file's status as a coloured letter (colour is never the only cue). */
export function FileStatus({ status }: { status: string }) {
  return (
    <span class={`fstat ${status}`} title={status}>
      <span aria-hidden="true">{STATUS_LETTER[status] || "•"}</span>
      <Sr>{status}</Sr>
    </span>
  );
}

/** Keeps the reader in place when a file folds while its header is stuck at the top. */
function keepInView(fi: number) {
  const card = document.getElementById(`file-${fi}`);
  const pane = document.getElementById("diff");
  if (card && pane && card.getBoundingClientRect().top < pane.getBoundingClientRect().top) {
    nav.at = performance.now();
    card.scrollIntoView({ block: "start" });
  }
}

export function toggleViewed(fm: FileModel) {
  const viewed = isViewed(fm.f.path, fm.vkey);
  setViewed(fm.f.path, viewed ? null : fm.vkey);
  // Viewed files fold; forget a manual expand or collapse so that applies.
  const m = new Map(fileOpen.value);
  m.delete(fm.f.path);
  fileOpen.value = m;
  if (!viewed) requestAnimationFrame(() => keepInView(fm.idx));
}

function FileHeader({ fm, collapsed }: { fm: FileModel; collapsed: boolean }) {
  const f = fm.f;
  const viewed = isViewed(f.path, fm.vkey);
  return (
    <div class="file-h">
      <button
        class="icon-btn fold"
        data-act="fold"
        aria-expanded={!collapsed}
        aria-label={`${collapsed ? "Expand" : "Collapse"} ${f.path}`}
        title={collapsed ? "Expand" : "Collapse"}
        onClick={() => {
          setFileOpen(f.path, collapsed);
          if (!collapsed) requestAnimationFrame(() => keepInView(fm.idx));
        }}
      >
        <Icon name="chev" />
      </button>
      <FileStatus status={f.status} />
      <span class="path">
        {f.prevPath && f.prevPath !== f.path ? (
          <>
            <span class="prev">{f.prevPath}</span> →{" "}
          </>
        ) : null}
        {f.path}
      </span>
      <span class="diffstat">
        <span class="a">+{f.additions}</span> <span class="d">−{f.deletions}</span>
      </span>
      <span class="spacer" />
      {isMarkdown(f.path) && !f.binary && f.status !== "removed" && (
        <button
          class={`btn sm view-btn ${renderedFiles.value.has(f.path) ? "on" : ""}`}
          data-act="rendered"
          aria-pressed={renderedFiles.value.has(f.path)}
          onClick={() => toggleRendered(f.path)}
          title="Show this document rendered, with changes marked"
        >
          <Icon name="doc" /> Rendered
        </button>
      )}
      <label class={`viewed ${viewed ? "on" : ""}`} title="Mark as viewed: the file folds and counts towards your progress (v)">
        <input type="checkbox" data-act="viewed" checked={viewed} onChange={() => toggleViewed(fm)} /> Viewed
      </label>
    </div>
  );
}

const ROW_H = 20;
const estimate = (fm: FileModel, split: boolean) => 40 + (split ? fm.pairs.length : fm.rows.length) * ROW_H + fm.hunkStart.length * 24;

/** Row index ranges [lo, hi] of the lines threads ask about. */
function rowRanges(p: PathAnchors | undefined, fm: FileModel): [number, number][] {
  if (!p) return [];
  const out: [number, number][] = [];
  for (const [s, e] of p.ranges) {
    const hi = fm.rowByKey.get(e);
    if (hi === undefined) continue;
    const lo = fm.rowByKey.get(s);
    out.push([lo !== undefined && lo <= hi ? lo : hi, hi]);
  }
  return out;
}

/** A file of a kind you hide renders nothing (it's listed in the tree's Hidden group). */
function ShownFile({ fm }: { fm: FileModel }) {
  return isHidden(fm.f.path).value ? null : <DiffFile fm={fm} />;
}

function DiffFile({ fm }: { fm: FileModel }) {
  const fi = fm.idx;
  const f = fm.f;
  const collapsed = fileCollapsed(fm);
  const anchors = anchorsOf(f.path).value;
  const mySel = useComputed(() => {
    const s = sel.value;
    return s && s.fi === fi ? { ...range(s), bar: !dragging.value } : null;
  }).value;
  const myCursor = useComputed(() => (cursor.value && cursor.value.fi === fi ? cursor.value.i : -1)).value;
  const myComposer = useComputed(() => (composer.value && composer.value.fi === fi ? composer.value : null)).value;
  const ranges = useMemo(() => rowRanges(anchors, fm), [anchors, fm]);
  // Files where every line is added or removed would leave one side empty.
  const split = splitView.value && !fm.only;
  const rendered = renderedFiles.value.has(f.path) && isMarkdown(f.path) && !f.binary;
  const est = useMemo(() => estimate(fm, split), [fm, split]);
  const hl = coloursOn.value ? coloursOf(f.path).value : null;
  const marks = useMemo(() => (collapsed ? NO_MARKS : changedRows(fm)), [fm, collapsed]);
  const card = useRef<HTMLDivElement>(null);
  // Colours load in the background once the file is laid out; plain text until then.
  const plainOnly = collapsed || f.binary || f.tooLarge || fm.rows.length === 0;
  useEffect(() => (plainOnly || !card.current ? undefined : wantColours(card.current, f.path, fi)), [plainOnly, f.path, fi, fm]);

  const fileLevel = anchors?.at.get("FILE");
  const orphans: Bucket[] = [];
  if (anchors) for (const [k, b] of anchors.at) if (k !== "FILE" && !fm.rowByKey.has(k)) orphans.push(b);

  let cls = "file-card";
  if (fm.only) cls += ` only-${fm.only}`;
  if (mySel || myComposer) cls += " has-sel";
  if (collapsed) cls += " collapsed";
  return (
    <div class={cls} ref={card} id={`file-${fi}`} data-fi={fi} data-path={f.path} style={{ containIntrinsicSize: `auto ${collapsed ? 40 : est}px` }}>
      <FileHeader fm={fm} collapsed={collapsed} />
      {!collapsed && (
        <>
          {f.binary ? (
            <div class="file-note">Binary file, not shown.</div>
          ) : f.tooLarge ? (
            <div class="file-note">This diff is too large for GitHub to send, so it can't be shown or commented on here.</div>
          ) : fm.rows.length === 0 ? (
            <div class="file-note">No changed lines (renamed or mode change only).</div>
          ) : null}
          {fileLevel && (
            <div class="file-level">
              <Extras b={fileLevel} />
            </div>
          )}
          {orphans.length > 0 && (
            <div class="orphans">
              <div class="orphans-h">Anchored to lines that aren't in this diff</div>
              {orphans.map((b, n) => (
                <Extras key={n} b={b} />
              ))}
            </div>
          )}
          {rendered && <DocView fm={fm} />}
          {!rendered &&
            !f.binary &&
            !f.tooLarge &&
            split &&
            fm.pairChunks.map((c) => {
              const inSel = mySel && mySel.hi >= c.lo && mySel.lo <= c.hi;
              const compP = myComposer ? fm.pairOfRow[myComposer.hi] : -1;
              return (
                <SplitChunkTable
                  key={`s${c.start}`}
                  fm={fm}
                  c={c}
                  selLo={inSel ? mySel.lo : -1}
                  selHi={inSel ? mySel.hi : -1}
                  cur={myCursor >= c.lo && myCursor <= c.hi ? myCursor : -1}
                  comp={myComposer && compP >= c.start && compP <= c.end ? myComposer : null}
                  at={anchors?.at}
                  ranges={ranges}
                  hl={hl}
                  marks={marks}
                />
              );
            })}
          {!rendered &&
            !f.binary &&
            !f.tooLarge &&
            !split &&
            fm.chunks.map((c) => {
              const inSel = mySel && mySel.hi >= c.start && mySel.lo <= c.end;
              return (
                <ChunkTable
                  key={c.start}
                  fm={fm}
                  c={c}
                  selLo={inSel ? mySel.lo : -1}
                  selHi={inSel ? mySel.hi : -1}
                  cur={myCursor >= c.start && myCursor <= c.end ? myCursor : -1}
                  comp={myComposer && myComposer.hi >= c.start && myComposer.hi <= c.end ? myComposer : null}
                  at={anchors?.at}
                  ranges={ranges}
                  hl={hl}
                  marks={marks}
                />
              );
            })}
          {!rendered && mySel && mySel.bar && !myComposer && <SelBar lo={mySel.lo} hi={mySel.hi} />}
        </>
      )}
    </div>
  );
}

export function Extras({ b }: { b: Bucket }) {
  return (
    <>
      {b.drafts.map((id) => (
        <DraftMini key={`d${id}`} id={id} />
      ))}
      {b.threads.map((id) => (
        <ThreadView key={`t${id}`} id={id} />
      ))}
    </>
  );
}

interface ChunkProps {
  fm: FileModel;
  c: Chunk;
  selLo: number;
  selHi: number;
  cur: number;
  comp: ComposerState | null;
  at: Map<string, Bucket> | undefined;
  ranges: [number, number][];
  hl: Highlight | null;
  marks: Map<number, number[]>;
}

class ChunkTable extends Component<ChunkProps> {
  shouldComponentUpdate(n: ChunkProps) {
    const p = this.props;
    return n.fm !== p.fm || n.c !== p.c || n.selLo !== p.selLo || n.selHi !== p.selHi || n.cur !== p.cur || n.comp !== p.comp || n.at !== p.at || n.ranges !== p.ranges || n.hl !== p.hl || n.marks !== p.marks;
  }
  render({ fm, c, selLo, selHi, cur, comp, at, ranges, hl, marks }: ChunkProps) {
    const fi = fm.idx;
    const only = fm.only;
    const span = cols(only);
    const body: JSX.Element[] = [];
    if (c.start === fm.hunkStart[c.hunk]) {
      body.push(
        <tr class="hunk" key="h">
          <td class="ln" colSpan={only ? 1 : 2}></td>
          <td colSpan={2}>{fm.f.hunks![c.hunk].header}</td>
        </tr>,
      );
    }
    for (let i = c.start; i <= c.end; i++) {
      const row = fm.rows[i];
      const l = row.line;
      let b1: Bucket | undefined;
      let b2: Bucket | undefined;
      if (at) {
        if (l.k === "del") b1 = at.get(`LEFT:${l.o}`);
        else {
          b1 = at.get(`RIGHT:${l.n}`);
          if (l.k === "ctx") b2 = at.get(`LEFT:${l.o}`);
        }
      }
      let flags = 0;
      if (i >= selLo && i <= selHi) flags |= F_SEL | (i === selLo ? F_FIRST : 0) | (i === selHi ? F_LAST : 0);
      if (i === cur) flags |= F_CURSOR;
      if (b1?.drafts.length || b2?.drafts.length) flags |= F_DRAFT;
      for (const [lo, hi] of ranges) if (i >= lo && i <= hi) flags |= F_RANGE;
      body.push(<DiffLine key={`l${i}`} row={row} fi={fi} flags={flags} only={only} runs={runsOf(hl, l)} marks={marks.get(i)} />);
      for (const b of [b1, b2]) {
        if (!b) continue;
        for (const id of b.drafts)
          body.push(
            <ExtraRow key={`d${id}`} span={span}>
              <DraftMini id={id} />
            </ExtraRow>,
          );
        for (const id of b.threads)
          body.push(
            <ExtraRow key={`t${id}`} span={span}>
              <ThreadView id={id} />
            </ExtraRow>,
          );
      }
      if (comp && comp.hi === i) {
        body.push(
          <ExtraRow key="composer" span={span}>
            <LineComposer c={comp} />
          </ExtraRow>,
        );
      }
    }
    const h = (c.end - c.start + 1) * ROW_H + (c.start === fm.hunkStart[c.hunk] ? 24 : 0);
    return (
      <div class="chunk" style={{ containIntrinsicSize: `auto ${h}px` }}>
        <table class="diff">
          <colgroup>
            {only !== "add" && <col class="c-ln" />}
            {only !== "del" && <col class="c-ln" />}
            <col class="c-mk" />
            <col />
          </colgroup>
          <tbody>{body}</tbody>
        </table>
      </div>
    );
  }
}

// ---------------------------------------------------------------- split view

/** Flags of row i: selection, cursor, a draft on it, inside a thread's lines. */
function rowFlags(i: number, selLo: number, selHi: number, cur: number, b: Bucket | undefined, ranges: [number, number][]): number {
  let flags = 0;
  if (i >= selLo && i <= selHi) flags |= F_SEL | (i === selLo ? F_FIRST : 0) | (i === selHi ? F_LAST : 0);
  if (i === cur) flags |= F_CURSOR;
  if (b?.drafts.length) flags |= F_DRAFT;
  for (const [lo, hi] of ranges) if (i >= lo && i <= hi) flags |= F_RANGE;
  return flags;
}

function flagClass(flags: number): string {
  let c = "";
  if (flags & F_SEL) c += " sel";
  if (flags & F_FIRST) c += " sel-first";
  if (flags & F_LAST) c += " sel-last";
  if (flags & F_CURSOR) c += " cursor";
  if (flags & F_DRAFT) c += " has-draft";
  if (flags & F_RANGE) c += " in-range";
  return c;
}

interface SplitLineProps {
  fm: FileModel;
  p: Pair;
  fi: number;
  lf: number;
  rf: number;
  hl: Highlight | null;
  marks: Map<number, number[]>;
}

/** One row of the split view: the old line (left) beside the new line (right). */
class SplitLine extends Component<SplitLineProps> {
  shouldComponentUpdate(n: SplitLineProps) {
    const p = this.props;
    return n.lf !== p.lf || n.rf !== p.rf || n.p !== p.p || n.fm !== p.fm || n.hl !== p.hl || n.marks !== p.marks;
  }
  render({ fm, p, fi, lf, rf, hl, marks }: SplitLineProps) {
    const half = (i: number, left: boolean, flags: number) => {
      const side = left ? "l" : "r";
      if (i < 0) return [<td key={`${side}n`} class={`ln empty ${side}`} />, <td key={`${side}m`} class={`mk empty ${side}`} />, <td key={`${side}c`} class={`code empty ${side}`} />];
      const l = fm.rows[i].line;
      const kind = l.k === "ctx" ? "ctx" : left ? "del" : "add";
      const f = flagClass(flags);
      return [
        <td key={`${side}n`} class={`ln ${kind} ${side}${f}`} data-i={i}>
          {(left ? l.o : l.n) || ""}
        </td>,
        <td key={`${side}m`} class={`mk ${kind} ${side}${f}`} />,
        <td key={`${side}c`} class={`code ${kind} ${side}${f}`} data-i={i}>
          {codeText(l.t, runsOf(hl, l), marks.get(i))}
          {l.nn ? <span class="nonl" title="No newline at end of file"> ⏎̸</span> : null}
        </td>,
      ];
    };
    return (
      <tr class="pair" data-f={fi}>
        {half(p.l, true, lf)}
        {half(p.r, false, rf)}
      </tr>
    );
  }
}

interface SplitChunkProps {
  fm: FileModel;
  c: PairChunk;
  selLo: number;
  selHi: number;
  cur: number;
  comp: ComposerState | null;
  at: Map<string, Bucket> | undefined;
  ranges: [number, number][];
  hl: Highlight | null;
  marks: Map<number, number[]>;
}

class SplitChunkTable extends Component<SplitChunkProps> {
  shouldComponentUpdate(n: SplitChunkProps) {
    const p = this.props;
    return n.fm !== p.fm || n.c !== p.c || n.selLo !== p.selLo || n.selHi !== p.selHi || n.cur !== p.cur || n.comp !== p.comp || n.at !== p.at || n.ranges !== p.ranges || n.hl !== p.hl || n.marks !== p.marks;
  }
  render({ fm, c, selLo, selHi, cur, comp, at, ranges, hl, marks }: SplitChunkProps) {
    const fi = fm.idx;
    const span = 6;
    const body: JSX.Element[] = [];
    const firstOfHunk = c.start === 0 || fm.pairs[c.start - 1].hunk !== c.hunk;
    if (firstOfHunk) {
      body.push(
        <tr class="hunk" key="h">
          <td class="ln" />
          <td colSpan={5}>{fm.f.hunks![c.hunk].header}</td>
        </tr>,
      );
    }
    for (let pi = c.start; pi <= c.end; pi++) {
      const p = fm.pairs[pi];
      const L = p.l >= 0 ? fm.rows[p.l].line : null;
      const R = p.r >= 0 ? fm.rows[p.r].line : null;
      // What is anchored here: the left line's old number, the right line's new number.
      const bl = at && L ? at.get(`LEFT:${L.o}`) : undefined;
      const br = at && R ? at.get(`RIGHT:${R.n}`) : undefined;
      body.push(<SplitLine key={`p${pi}`} fm={fm} p={p} fi={fi} hl={hl} marks={marks} lf={p.l >= 0 ? rowFlags(p.l, selLo, selHi, cur, bl, ranges) : 0} rf={p.r >= 0 ? rowFlags(p.r, selLo, selHi, cur, br, ranges) : 0} />);
      for (const b of p.l === p.r ? [br, bl] : [bl, br]) {
        if (!b) continue;
        for (const id of b.drafts)
          body.push(
            <ExtraRow key={`d${id}`} span={span}>
              <DraftMini id={id} />
            </ExtraRow>,
          );
        for (const id of b.threads)
          body.push(
            <ExtraRow key={`t${id}`} span={span}>
              <ThreadView id={id} />
            </ExtraRow>,
          );
      }
      if (comp && fm.pairOfRow[comp.hi] === pi) {
        body.push(
          <ExtraRow key="composer" span={span}>
            <LineComposer c={comp} />
          </ExtraRow>,
        );
      }
    }
    const h = (c.end - c.start + 1) * ROW_H + (firstOfHunk ? 24 : 0);
    return (
      <div class="chunk" style={{ containIntrinsicSize: `auto ${h}px` }}>
        <table class="diff split">
          <colgroup>
            <col class="c-ln" />
            <col class="c-mk" />
            <col />
            <col class="c-ln" />
            <col class="c-mk" />
            <col />
          </colgroup>
          <tbody>{body}</tbody>
        </table>
      </div>
    );
  }
}

function ExtraRow({ span, children }: { span: number; children: ComponentChildren }) {
  return (
    <tr class="thread-row">
      <td colSpan={span}>{children}</td>
    </tr>
  );
}

/** The bar under a selection. It floats over the diff, so moving it never re-lays out a table. */
function SelBar({ lo, hi }: { lo: number; hi: number }) {
  const info = selInfo.value;
  const ref = useRef<HTMLDivElement>(null);
  const place = () => {
    const bar = ref.current;
    const card = bar?.parentElement;
    if (!bar || !card) return;
    const at = (i: number) => card.querySelector<HTMLElement>(`tr[data-i="${i}"], td.code[data-i="${i}"]`);
    const last = at(hi);
    if (!last) return;
    const top0 = card.getBoundingClientRect().top + card.clientTop;
    let top = last.getBoundingClientRect().bottom - top0 + 4;
    const first = at(lo);
    if (top + bar.offsetHeight > card.clientHeight && first) top = Math.max(0, first.getBoundingClientRect().top - top0 - bar.offsetHeight - 4);
    bar.style.top = `${top}px`;
  };
  useLayoutEffect(place);
  // Rows move without this file re-rendering (an answer streaming into a
  // thread above, chunks laid out for the first time), and the card resizes.
  useEffect(() => {
    const card = ref.current?.parentElement;
    if (!card || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => place());
    ro.observe(card);
    return () => ro.disconnect();
  }, [lo, hi]);
  if (!info) return null;
  return (
    <div class="sel-bar" ref={ref} role="toolbar" aria-label={`Selected: ${info.label}`}>
      <span class="lbl">
        {info.label}
        {info.n > 1 ? ` · ${info.n} lines` : ""}
      </span>
      <button class="main" data-act="ask" onClick={() => openComposer("ask")} title="Ask AI about these lines (a)">
        <Icon name="ai" /> Ask AI <kbd>a</kbd>
      </button>
      <button data-act="ask-fresh" onClick={() => openComposer("fresh")} title="Ask in a new session that doesn't see this PR's conversation, for a second opinion">
        Ask fresh
      </button>
      <button data-act="comment" onClick={() => openComposer("comment")} title="Write your own comment (c)">
        <Icon name="comment" /> Comment <kbd>c</kbd>
      </button>
      <button class="clear" data-act="clear" onClick={clearSelection} aria-label="Clear selection" title="Clear selection (Esc)">
        <Icon name="x" />
      </button>
    </div>
  );
}

/** Ask AI or write a comment about the selected lines. */
export function LineComposer({ c }: { c: ComposerState }) {
  // Your own comments are mostly small: start at nit (agent findings keep their own severity).
  const [sev, setSev] = useState<Severity>("nit");
  const ask = c.mode !== "comment";
  const fresh = c.mode === "fresh";
  const done = (ok: boolean) => {
    if (ok) {
      composer.value = null;
      sel.value = null;
    }
    return ok;
  };
  return (
    <Composer
      id={composerKey(c.mode, c.anchor)}
      class={`line-composer ${ask ? "ask" : "comment"}`}
      autoFocus
      label={fresh ? "Question for a fresh session" : ask ? "Question for the AI" : "Comment"}
      placeholder={fresh ? "Ask without this PR's conversation, for a second opinion…" : ask ? "Ask about these lines…" : "Write a review comment (Markdown)"}
      sendLabel={fresh ? "Ask fresh" : ask ? "Ask AI" : "Add to drafts"}
      primary={!ask}
      head={
        <div class="cb-h">
          <Icon name={ask ? "ai" : "comment"} />
          <b>{fresh ? "Ask fresh" : ask ? "Ask AI" : "New comment"}</b>
          <span class="loc">{c.label}</span>
          {fresh && <span class="muted cb-note">A new session that doesn't see this PR's conversation</span>}
        </div>
      }
      chips={ask ? QUICK : undefined}
      left={
        ask ? undefined : (
          <label class="sev-pick">
            Severity{" "}
            <select value={sev} onChange={(e) => setSev((e.target as HTMLSelectElement).value as Severity)}>
              {SEVERITIES.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          </label>
        )
      }
      onCancel={(discard) => {
        closeComposer(discard);
        document.getElementById("diff")?.focus({ preventScroll: true });
      }}
      onSend={async (text) => done(ask ? await askNew(c.anchor, text, fresh) : await addComment(c.anchor, text, sev))}
    />
  );
}

function DraftMini({ id }: { id: string }) {
  const d = drafts.value.get(id);
  const [open, setOpen] = useState(false);
  if (!d) return null;
  return open ? (
    <div class="draft-card" data-draft={id}>
      <div class="dc-h">
        <SourceChip d={d} />
        <SevChip s={d.severity} />
        <span class="tag">Draft</span>
        <span class="spacer" />
        <button
          class="btn sm"
          onClick={() => {
            focusDraft.value = id;
            drawerOpen.value = true;
          }}
        >
          Edit
        </button>
        <button class="btn sm danger" onClick={() => deleteDraft(d.id).catch(toastError("Couldn't delete the draft"))}>
          Delete
        </button>
        <button class="btn sm" onClick={() => setOpen(false)}>
          Collapse
        </button>
      </div>
      <Markdown text={d.body} />
      {d.suggestion && <SuggestionDiff anchor={d.anchor} code={d.suggestion} />}
    </div>
  ) : (
    <button class="mini" data-draft={id} onClick={() => setOpen(true)} aria-expanded="false">
      <SourceChip d={d} />
      <SevChip s={d.severity} />
      <span class="tag">Draft</span>
      <span class="t">{plain(d.body)}</span>
      <Icon name="chev" />
    </button>
  );
}
