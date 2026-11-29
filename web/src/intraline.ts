// The changed part within a line: a removed line and the added line that
// replaces it (paired in order within a hunk, when the two runs of lines are
// about as long) are compared word by word, and the words that differ are
// marked. Lines that changed for the most part get no marks: marking nearly
// everything is noise.
import type { FileModel } from "./store";

/** Words, runs of whitespace, and single other characters (code points). */
const TOKEN = /[\p{L}\p{N}_]+|\s+|[^]/gu;
const isSpace = (s: string) => /^\s+$/.test(s);

/** Comparisons bigger than this (tokens × tokens) aren't marked. */
const MAX_CELLS = 250_000;
/** What a whole file may spend on comparisons (tokens × tokens, summed);
 * lines after that get no marks, so a big replaced block can't stall the page. */
export const FILE_CELLS = 3_000_000;
/** No marks when more than this share of a line's text (whitespace aside) changed. */
const MAX_CHANGED = 0.5;

/** Comparison work left (tokens × tokens). */
export interface Budget {
  cells: number;
}

/** Non-space characters in toks[from, to). */
function solid(toks: string[], from: number, to: number): number {
  let n = 0;
  for (let i = from; i < to; i++) if (!isSpace(toks[i])) n += toks[i].length;
  return n;
}

/**
 * The changed ranges of line a and of line b, each flattened as [start, end,
 * start, end…] in UTF-16 units; null when there's nothing worth marking, or
 * when comparing them would cost more than the budget has left.
 */
export function changedParts(a: string, b: string, budget: Budget = { cells: Infinity }): [number[], number[]] | null {
  if (a === b) return null;
  const ta = a.match(TOKEN) || [];
  const tb = b.match(TOKEN) || [];
  // Common ends first: most edits touch the middle of a line.
  let pre = 0;
  while (pre < ta.length && pre < tb.length && ta[pre] === tb[pre]) pre++;
  let suf = 0;
  while (suf < ta.length - pre && suf < tb.length - pre && ta[ta.length - 1 - suf] === tb[tb.length - 1 - suf]) suf++;
  const n = ta.length - pre - suf;
  const m = tb.length - pre - suf;
  if (n * m > MAX_CELLS) return null;
  if (n * m > budget.cells) {
    budget.cells = 0; // spent: the rest of the file isn't compared
    return null;
  }
  // A cheap bound before the real comparison: a token can only match as often
  // as it appears on the other side, so whatever can't match is changed for
  // sure. If that alone passes the cut-off, there will be no marks.
  if (n && m) {
    const count = new Map<string, number>();
    for (let i = pre; i < pre + n; i++) count.set(ta[i], (count.get(ta[i]) ?? 0) + 1);
    let matchable = 0;
    for (let j = pre; j < pre + m; j++) {
      const t = tb[j];
      const c = count.get(t);
      if (c) {
        count.set(t, c - 1);
        if (!isSpace(t)) matchable += t.length;
      }
    }
    if (solid(ta, pre, pre + n) - matchable > solid(ta, 0, ta.length) * MAX_CHANGED || solid(tb, pre, pre + m) - matchable > solid(tb, 0, tb.length) * MAX_CHANGED) return null;
  }
  budget.cells -= n * m;
  // Longest common subsequence of the middles.
  const w = m + 1;
  const lcs = new Uint16Array((n + 1) * w);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      lcs[i * w + j] = ta[pre + i] === tb[pre + j] ? lcs[(i + 1) * w + j + 1] + 1 : Math.max(lcs[(i + 1) * w + j], lcs[i * w + j + 1]);
    }
  }
  const keepA = new Uint8Array(ta.length).fill(1);
  const keepB = new Uint8Array(tb.length).fill(1);
  for (let i = 0; i < n; i++) keepA[pre + i] = 0;
  for (let j = 0; j < m; j++) keepB[pre + j] = 0;
  for (let i = 0, j = 0; i < n && j < m; ) {
    if (ta[pre + i] === tb[pre + j]) {
      keepA[pre + i] = keepB[pre + j] = 1;
      i++;
      j++;
    } else if (lcs[(i + 1) * w + j] >= lcs[i * w + j + 1]) i++;
    else j++;
  }
  const ra = ranges(ta, keepA);
  const rb = ranges(tb, keepB);
  if (!ra || !rb || (ra.length === 0 && rb.length === 0)) return null;
  return [ra, rb];
}

/** Ranges of the tokens not kept; a lone space between two changed words joins them. Null when most of the line changed. */
function ranges(toks: string[], keep: Uint8Array): number[] | null {
  for (let i = 1; i + 1 < toks.length; i++) if (keep[i] && !keep[i - 1] && !keep[i + 1] && isSpace(toks[i])) keep[i] = 0;
  const out: number[] = [];
  let at = 0;
  let changed = 0;
  let total = 0;
  for (let i = 0; i < toks.length; i++) {
    const t = toks[i];
    const sp = isSpace(t);
    if (!sp) total += t.length;
    // (a change of indentation alone isn't marked)
    if (!keep[i] && !(sp && i === 0)) {
      if (!sp) changed += t.length;
      if (out.length && out[out.length - 1] === at) out[out.length - 1] = at + t.length;
      else out.push(at, at + t.length);
    }
    at += t.length;
  }
  return changed > total * MAX_CHANGED ? null : out;
}

const cache = new WeakMap<FileModel, Map<number, number[]>>();

/** Row index → its changed ranges, for the paired lines of a file. */
export function changedRows(fm: FileModel): Map<number, number[]> {
  let out = cache.get(fm);
  if (out) return out;
  out = new Map();
  const rows = fm.rows;
  const budget: Budget = { cells: FILE_CELLS };
  for (let h = 0; h < fm.hunkStart.length; h++) {
    for (let i = fm.hunkStart[h]; i <= fm.hunkEnd[h]; ) {
      if (rows[i].line.k !== "del") {
        i++;
        continue;
      }
      const d0 = i;
      while (i <= fm.hunkEnd[h] && rows[i].line.k === "del") i++;
      const a0 = i;
      while (i <= fm.hunkEnd[h] && rows[i].line.k === "add") i++;
      const dels = a0 - d0;
      const adds = i - a0;
      // Paired in order, only when the two runs are about as long.
      if (adds === 0 || Math.abs(dels - adds) > Math.max(1, Math.floor(Math.max(dels, adds) / 4))) continue;
      for (let k = 0; k < Math.min(dels, adds); k++) {
        const p = changedParts(rows[d0 + k].line.t, rows[a0 + k].line.t, budget);
        if (!p) continue;
        if (p[0].length) out.set(d0 + k, p[0]);
        if (p[1].length) out.set(a0 + k, p[1]);
      }
    }
  }
  cache.set(fm, out);
  return out;
}
