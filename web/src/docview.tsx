// The rendered ("rich") view of a Markdown file: the document as it reads in
// the PR, with changed blocks marked and removed text shown where it was. Each
// block keeps its source lines, so selecting a block asks or comments on those
// exact lines of the diff, like selecting them in the code view.
import { signal } from "@preact/signals";
import type { VNode } from "preact";
import { useEffect, useMemo, useState } from "preact/hooks";
import { api } from "./api";
import { Icon, Spinner } from "./bits";
import { Extras, LineComposer } from "./diff";
import { docBlocks, type DocBlock } from "./markdown";
import { anchorsOf, pr, prRef, workspace, type Bucket, type FileModel } from "./store";
import { closeComposer, composer, openComposer, sel } from "./ui";

/** Markdown files can be shown rendered. */
export const isMarkdown = (path: string) => /\.(md|markdown|mdown)$/i.test(path);

/** Paths shown rendered (this page only; the code view is the default). */
export const renderedFiles = signal<Set<string>>(new Set());
export function toggleRendered(path: string) {
  const s = new Set(renderedFiles.value);
  if (s.has(path)) s.delete(path);
  else s.add(path);
  renderedFiles.value = s;
  closeComposer();
  sel.value = null;
}

type Loaded = { text: string } | { error: string };
const texts = new Map<string, Promise<Loaded>>();

function loadText(path: string, head: string): Promise<Loaded> {
  const k = `${path}@${head}`;
  let p = texts.get(k);
  if (!p) {
    const ref = prRef.value!;
    p = api.fileText(ref, path, "new").then(
      (r) => ({ text: r.text }),
      (e: Error) => {
        texts.delete(k); // not cached: the checkout may just not be ready yet
        return { error: e.message };
      },
    );
    texts.set(k, p);
  }
  return p;
}

const images = new Map<string, Promise<string>>();

/** An image from the PR checkout, fetched with the session token. */
function DocImage({ path, alt }: { path: string; alt: string }) {
  const [src, setSrc] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let p = images.get(path);
    if (!p) {
      p = api.image(prRef.value!, path);
      images.set(path, p);
    }
    let live = true;
    p.then(
      (u) => live && setSrc(u),
      () => live && setFailed(true),
    );
    return () => {
      live = false;
    };
  }, [path]);
  if (src) return <img class="doc-img" src={src} alt={alt} />;
  return <span class="doc-img-alt">{failed ? `[image: ${alt || path}]` : alt || "image"}</span>;
}

/** Resolves an image reference in a document; remote images are links, not loaded. */
function imageFor(docPath: string) {
  const dir = docPath.includes("/") ? docPath.slice(0, docPath.lastIndexOf("/") + 1) : "";
  return (src: string, alt: string, key: number): VNode => {
    if (/^[a-z][a-z0-9+.-]*:/i.test(src) || src.startsWith("//")) {
      return (
        <a key={key} class="doc-img-alt" href={/^https?:/i.test(src) ? src : undefined} target="_blank" rel="noopener noreferrer">
          [image: {alt || src}]
        </a>
      );
    }
    const clean = src.split(/[?#]/)[0];
    const parts: string[] = [];
    for (const seg of (clean.startsWith("/") ? clean.slice(1) : dir + clean).split("/")) {
      if (seg === "..") parts.pop();
      else if (seg && seg !== ".") parts.push(seg);
    }
    return <DocImage key={key} path={parts.join("/")} alt={alt} />;
  };
}

interface Removed {
  after: number; // new-file line the removal comes after (0 = before the first line)
  lines: string[];
  rows: number[]; // row indices of the removed lines
}

/** Where text was removed, as positions in the new file. */
function removals(fm: FileModel): Removed[] {
  const out: Removed[] = [];
  let lastNew = 0;
  let cur: Removed | null = null;
  fm.f.hunks?.forEach((h, hi) => {
    const m = /\+(\d+)/.exec(h.header);
    lastNew = m ? Math.max(0, parseInt(m[1], 10) - 1) : lastNew;
    for (let i = fm.hunkStart[hi]; i <= fm.hunkEnd[hi]; i++) {
      const l = fm.rows[i].line;
      if (l.k === "del") {
        if (!cur) out.push((cur = { after: lastNew, lines: [], rows: [] }));
        cur.lines.push(l.t);
        cur.rows.push(i);
      } else {
        cur = null;
        lastNew = l.n || lastNew;
      }
    }
    cur = null;
  });
  return out;
}

/** The rows a block can anchor to: its changed lines, within one hunk (the one covering most of it). */
function blockRows(fm: FileModel, b: DocBlock): { lo: number; hi: number } | null {
  const byHunk = new Map<number, number[]>();
  for (let n = b.start; n <= b.end; n++) {
    const i = fm.rowByKey.get(`RIGHT:${n}`);
    if (i === undefined) continue;
    const h = fm.rows[i].hunk;
    byHunk.set(h, [...(byHunk.get(h) || []), i]);
  }
  let best: number[] | null = null;
  for (const rows of byHunk.values()) if (!best || rows.length > best.length) best = rows;
  return best ? { lo: Math.min(...best), hi: Math.max(...best) } : null;
}

export function DocView({ fm }: { fm: FileModel }) {
  const head = pr.value?.headSha || "";
  const ready = workspace.value.state === "ready";
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  useEffect(() => {
    let live = true;
    setLoaded(null);
    loadText(fm.f.path, head).then((r) => live && setLoaded(r));
    return () => {
      live = false;
    };
  }, [fm.f.path, head, ready]);

  const blocks = useMemo(() => (loaded && "text" in loaded ? docBlocks(loaded.text, imageFor(fm.f.path)) : []), [loaded, fm.f.path]);
  const added = useMemo(() => {
    const s = new Set<number>();
    for (const r of fm.rows) if (r.line.k === "add" && r.line.n) s.add(r.line.n);
    return s;
  }, [fm]);
  const removed = useMemo(() => removals(fm), [fm]);
  const at = anchorsOf(fm.f.path).value?.at;
  const s = sel.value && sel.value.fi === fm.idx ? sel.value : null;
  const comp = composer.value && composer.value.fi === fm.idx ? composer.value : null;
  const [picked, setPicked] = useState<number>(-1); // block index whose bar is open

  if (!loaded)
    return (
      <div class="file-note">
        <Spinner /> Loading the document…
      </div>
    );
  if ("error" in loaded) return <div class="file-note">Couldn't show this document rendered: {loaded.error}</div>;

  const bucketsFor = (keys: string[]): Bucket[] => (at ? (keys.map((k) => at.get(k)).filter(Boolean) as Bucket[]) : []);
  // Each removal shows after the last block starting at or before it (or at the top).
  const target = (after: number) => {
    let t = -1;
    blocks.forEach((b, bi) => {
      if (b.start <= after) t = bi;
    });
    return t;
  };
  const markers = (bi: number, key: string) =>
    removed
      .filter((r) => target(r.after) === bi)
      .map((r, n) => (
        <div class="doc-removed" key={`${key}-${n}`} data-rows={r.rows.join(" ")}>
          <details>
            <summary>
              − {r.lines.length} line{r.lines.length === 1 ? "" : "s"} removed
            </summary>
            <pre>{r.lines.join("\n")}</pre>
          </details>
          {bucketsFor(r.rows.map((i) => `LEFT:${fm.rows[i].line.o}`)).map((b, k) => (
            <Extras key={k} b={b} />
          ))}
        </div>
      ));

  const out: VNode[] = [...markers(-1, "top")];
  blocks.forEach((b, bi) => {
    let nAdded = 0;
    let nText = 0;
    for (let n = b.start; n <= b.end; n++) {
      nText++;
      if (added.has(n)) nAdded++;
    }
    const state = nAdded === 0 ? "" : nAdded === nText ? "added" : "changed";
    const rows = blockRows(fm, b);
    const selected = !!s && !!rows && Math.min(s.a, s.b) === rows.lo && Math.max(s.a, s.b) === rows.hi;
    const keys: string[] = [];
    for (let n = b.start; n <= b.end; n++) keys.push(`RIGHT:${n}`);
    const select = () => {
      closeComposer();
      if (rows) sel.value = { fi: fm.idx, a: rows.lo, b: rows.hi };
      else sel.value = null;
      setPicked(bi);
    };
    out.push(
      <div key={`b${bi}`} class={`doc-block ${state} ${selected ? "sel" : ""}`} data-lines={`${b.start}-${b.end}`}>
        <button class="doc-bar" onClick={select} title={rows ? `Select (lines ${b.start}–${b.end})` : `Lines ${b.start}–${b.end} didn't change`} aria-label={`Select lines ${b.start} to ${b.end}`} />
        <div class="doc-body">{b.node}</div>
      </div>,
    );
    if (picked === bi && !comp) {
      out.push(
        <div key={`bar${bi}`} class="doc-actions" role="toolbar" aria-label="Selected block">
          {rows ? (
            <>
              <span class="lbl">
                Lines {b.start}–{b.end}
              </span>
              <button class="btn sm primary" data-act="ask" onClick={() => openComposer("ask") && setPicked(-1)}>
                <Icon name="ai" /> Ask AI
              </button>
              <button class="btn sm" data-act="comment" onClick={() => openComposer("comment") && setPicked(-1)}>
                <Icon name="comment" /> Comment
              </button>
            </>
          ) : (
            <span class="lbl">This part didn't change in the PR, so it can't take a line comment. Ask about the whole PR at the top instead.</span>
          )}
          <button
            class="icon-btn"
            aria-label="Close"
            onClick={() => {
              setPicked(-1);
              sel.value = null;
            }}
          >
            <Icon name="x" />
          </button>
        </div>,
      );
    }
    if (comp && rows && comp.hi === rows.hi) out.push(<div key={`c${bi}`} class="doc-composer"><LineComposer c={comp} /></div>);
    for (const bk of bucketsFor(keys)) out.push(<div key={`x${bi}-${out.length}`} class="doc-extras"><Extras b={bk} /></div>);
    out.push(...markers(bi, `m${bi}`));
  });
  return <div class="doc md">{out}</div>;
}
