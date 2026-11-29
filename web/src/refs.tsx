// Code spans in answers that name a file of this PR (`retry.go:60`,
// `internal/fetch/retry.go:60-75`, `cmd/sync/main.go`) become links that jump
// to those lines in the diff. Paths that aren't in the PR stay plain code.
import { setCodeRef } from "./markdown";
import { fileIndex, files } from "./store";
import type { Anchor } from "./types";
import { jumpTo } from "./ui";

const REF = /^([\w.@+/-]+)(?::(\d+)(?:\s*[-–]\s*(\d+))?|#L(\d+)(?:-L?(\d+))?)?$/;

function resolvePath(p: string): string | null {
  p = p.replace(/^\.\//, "").replace(/^[ab]\//, "");
  if (fileIndex.value.has(p)) return p;
  let found: string | null = null;
  for (const fm of files.value) {
    if (fm.f.path.endsWith("/" + p)) {
      if (found) return null; // ambiguous
      found = fm.f.path;
    }
  }
  return found;
}

export function codeAnchor(code: string): Anchor | null {
  const m = REF.exec(code.trim());
  if (!m) return null;
  const line = Number(m[2] || m[4] || 0);
  const end = Number(m[3] || m[5] || 0) || line;
  // A bare name ("retry.go") is too often just a mention; a path or a line makes it a reference.
  if (!line && !m[1].includes("/")) return null;
  const path = resolvePath(m[1]);
  if (!path) return null;
  if (!line) return { path, fileLevel: true };
  const fm = fileIndex.value.get(path)!;
  for (const side of ["RIGHT", "LEFT"] as const) {
    if (fm.rowByKey.has(`${side}:${end}`)) {
      const a: Anchor = { path, side, line: end };
      if (end > line && fm.rowByKey.has(`${side}:${line}`)) {
        a.startSide = side;
        a.startLine = line;
      }
      return a;
    }
  }
  return { path, fileLevel: true }; // the file is in the PR but that line isn't in the diff
}

// A file:line reference anywhere in an answer, in a code span or not.
const LINE_REF = /[\w.@+/-]+:\d+(?:\s*[-–]\s*\d+)?|[\w.@+/-]+#L\d+(?:-L?\d+)?/g;
const LIST_ITEM = /^\s*(?:[-*+]|\d+[.)])\s+/;

/** The first range an answer cites in the thread's file (kept within one hunk), with its offset in the text. */
function citedRange(thread: Anchor, text: string): { anchor: Anchor; at: number } | null {
  for (const m of text.matchAll(LINE_REF)) {
    const a = codeAnchor(m[0]);
    if (!a || a.fileLevel || a.path !== thread.path) continue;
    const fm = fileIndex.value.get(a.path)!;
    if (a.startLine) {
      const lo = fm.rowByKey.get(`${a.startSide}:${a.startLine}`);
      const hi = fm.rowByKey.get(`${a.side}:${a.line}`);
      if (lo === undefined || hi === undefined || fm.rows[lo].hunk !== fm.rows[hi].hunk) {
        delete a.startSide;
        delete a.startLine;
      }
    }
    return { anchor: a, at: m.index! };
  }
  return null;
}

/** The fence a line opens or closes (3+ backticks or tildes, indented at most 3 spaces), or "". */
function fenceOf(line: string): string {
  const m = /^ {0,3}(`{3,}|~{3,})/.exec(line);
  return m ? m[1] : "";
}

interface Block {
  start: number; // offset of its first line in the text
  lines: string[];
}

/** Splits text into blocks at blank lines, never inside a fenced code block. */
function blocks(text: string): Block[] {
  const out: Block[] = [];
  let cur: Block | null = null;
  let fence = "";
  let at = 0;
  for (const l of text.split("\n")) {
    if (!fence && !l.trim()) cur = null;
    else {
      if (!cur) out.push((cur = { start: at, lines: [] }));
      cur.lines.push(l);
      const f = fenceOf(l);
      if (!fence && f) fence = f;
      else if (fence && f && f[0] === fence[0] && f.length >= fence.length && l.trim() === f) fence = "";
    }
    at += l.length + 1;
  }
  return out;
}

/**
 * In a list block, the top-level item holding offset at, with its nested
 * items, continuation lines and code (marker removed, dedented); otherwise
 * the whole block. Lines in fenced code are never list items.
 */
function unitAt(b: Block, at: number): string {
  let fence = "";
  let base = -1; // indent of the block's top-level items
  const tops: number[] = []; // indexes of top-level item lines
  b.lines.forEach((l, i) => {
    const f = fenceOf(l);
    if (fence) {
      if (f && f[0] === fence[0] && f.length >= fence.length && l.trim() === f) fence = "";
      return;
    }
    if (f) fence = f;
    const m = LIST_ITEM.exec(l);
    if (!m) return;
    const indent = l.length - l.trimStart().length;
    if (base < 0) base = indent;
    if (indent <= base) tops.push(i);
  });
  if (!tops.length) return b.lines.join("\n").trim();
  let pos = b.start;
  let from = 0;
  b.lines.forEach((l, i) => {
    if (tops.includes(i) && pos <= at) from = i;
    pos += l.length + 1;
  });
  const next = tops.find((i) => i > from);
  const lines = b.lines.slice(from, next ?? b.lines.length);
  const m = LIST_ITEM.exec(lines[0]);
  if (!m) return lines.join("\n").trim();
  const width = m[0].length;
  const dedent = (l: string) => l.replace(new RegExp(`^ {0,${width}}`), "");
  return [lines[0].slice(width), ...lines.slice(1).map(dedent)].join("\n").trim();
}

/**
 * "Draft a comment from this answer": the draft goes on the first lines the
 * answer cites in the thread's file (else the thread's own lines), pre-filled
 * with the part of the answer about them (the top-level list item or the
 * paragraph citing them, else the first paragraph), not the whole answer.
 */
export function draftFromAnswer(thread: Anchor, answer: string): { anchor: Anchor; text: string } {
  const text = answer.trim();
  const bs = blocks(text);
  const cited = citedRange(thread, text);
  if (!cited) return { anchor: thread, text: bs.length ? bs[0].lines.join("\n").trim() : text };
  const b = [...bs].reverse().find((x) => x.start <= cited.at) || bs[0];
  return { anchor: cited.anchor, text: unitAt(b, cited.at) };
}

setCodeRef((code, k) => {
  const a = codeAnchor(code);
  if (!a) return null;
  return (
    <button key={k} class="code-ref" data-ref={code} title={a.fileLevel ? "Show the file in the diff" : "Show these lines in the diff"} onClick={() => jumpTo(a)}>
      <code>{code}</code>
    </button>
  );
});
