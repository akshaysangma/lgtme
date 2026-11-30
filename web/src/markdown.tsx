// A small, safe Markdown renderer for agent text. It never builds HTML strings:
// the text is parsed into Preact nodes, so every character of the input ends up
// in a text node (escaped by the DOM) unless it is one of the supported
// constructs: paragraphs, headings (as bold lines), lists (nested by indent),
// tables, code spans and fences, bold, italics and http(s) links. HTML comments
// (PR templates are full of them) are dropped. Unterminated constructs, which
// are common while an answer is still streaming, fall back to plain text (or,
// for a code fence, to a code block that runs to the end).
import type { ComponentChildren, VNode } from "preact";

/**
 * Turns a code span into something richer (a link to a line in the diff), or
 * returns null to keep it plain code. Set by the app; the renderer stays pure.
 */
let codeRef: (code: string, key: number) => VNode | null = () => null;
export function setCodeRef(f: typeof codeRef) {
  codeRef = f;
}

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([\w+#.-]*)[^`]*$/;
const UL = /^(\s*)[-*+]\s+(.*)$/;
const OL = /^(\s*)(\d{1,9})[.)]\s+(.*)$/;
const HEADING = /^ {0,3}#{1,6}\s+(.*?)\s*#*\s*$/;
const RULE = /^ {0,3}([-*_])(\s*\1){2,}\s*$/;
const TABLE_SEP = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;

const indentOf = (l: string) => {
  let n = 0;
  for (const c of l) {
    if (c === " ") n++;
    else if (c === "\t") n += 4;
    else break;
  }
  return n;
};

/** Splits a table row into cells (a `\|` stays in the cell). */
function cells(l: string): string[] {
  let t = l.trim();
  if (t.startsWith("|")) t = t.slice(1);
  if (t.endsWith("|") && !t.endsWith("\\|")) t = t.slice(0, -1);
  const out: string[] = [];
  let cur = "";
  for (let i = 0; i < t.length; i++) {
    if (t[i] === "\\" && t[i + 1] === "|") {
      cur += "|";
      i++;
    } else if (t[i] === "|") {
      out.push(cur.trim());
      cur = "";
    } else cur += t[i];
  }
  out.push(cur.trim());
  return out;
}

/** Parses a list starting at lines[i]; nested lists are items indented further. */
function list(lines: string[], i: number, k: number): [VNode, number] {
  const ordered = !UL.test(lines[i]);
  const re = ordered ? OL : UL;
  const base = indentOf(lines[i]);
  const items: { text: string; kids: VNode[] }[] = [];
  let start = 1;
  while (i < lines.length) {
    const l = lines[i];
    if (!l.trim()) break;
    const ind = indentOf(l);
    const isItem = UL.test(l) || OL.test(l);
    if (isItem && ind >= base + 2 && items.length) {
      const [node, j] = list(lines, i, items[items.length - 1].kids.length);
      items[items.length - 1].kids.push(node);
      i = j;
      continue;
    }
    if (isItem && ind < base + 2) {
      const m = l.match(re);
      if (!m || ind < base) break; // another kind of list, or the parent's next item
      if (ordered && items.length === 0) start = parseInt(m[2], 10);
      items.push({ text: ordered ? m[3] : m[2], kids: [] });
      i++;
      continue;
    }
    if (items.length && ind > base && !startsBlock(l.trimStart())) {
      items[items.length - 1].text += " " + l.trim();
      i++;
      continue;
    }
    break;
  }
  const lis = items.map((it, n) => {
    const task = /^\[([ xX])\]\s+/.exec(it.text);
    return (
      <li key={n} class={task ? "task" : undefined}>
        {task ? <span class="tick" aria-label={task[1] === " " ? "not done" : "done"}>{task[1] === " " ? "☐" : "☑"}</span> : null}
        {inline(task ? it.text.slice(task[0].length) : it.text)}
        {it.kids}
      </li>
    );
  });
  return [
    ordered ? (
      <ol key={k} start={start === 1 ? undefined : start}>
        {lis}
      </ol>
    ) : (
      <ul key={k}>{lis}</ul>
    ),
    i,
  ];
}

const startsBlock = (l: string) => FENCE.test(l) || UL.test(l) || OL.test(l) || HEADING.test(l) || RULE.test(l);

export function Markdown({ text, class: cls }: { text: string; class?: string }) {
  return <div class={cls ? `md ${cls}` : "md"}>{blocks(text)}</div>;
}

export function blocks(src: string): VNode[] {
  return parseBlocks(src, false).map((b) => b.node);
}

/** A rendered block and the source lines (1-based, inclusive) it came from. */
export interface DocBlock {
  start: number;
  end: number;
  node: VNode;
}

/**
 * Renders a Markdown document (a file in the PR) block by block, keeping each
 * block's source lines so it can be mapped back to the diff. Headings are real
 * headings; images go through `image` (relative paths only, fetched from the PR
 * checkout); raw HTML stays text.
 */
export function docBlocks(src: string, image: (src: string, alt: string, key: number) => VNode): DocBlock[] {
  docImage = image;
  try {
    return parseBlocks(src, true);
  } finally {
    docImage = null;
  }
}

/** Set only while rendering a document: agent text never loads images. */
let docImage: ((src: string, alt: string, key: number) => VNode) | null = null;

const QUOTE = /^ {0,3}> ?(.*)$/;

function parseBlocks(src: string, doc: boolean): DocBlock[] {
  // HTML comments (PR templates are full of them) are dropped, keeping their
  // newlines so line numbers still match the file.
  const lines = dropComments(src.replace(/\r\n?/g, "\n"), (m) => m.replace(/[^\n]/g, "")).split("\n");
  const out: DocBlock[] = [];
  const add = (start: number, end: number, node: VNode) => out.push({ start: start + 1, end: end + 1, node });
  let i = 0;
  while (i < lines.length) {
    const l = lines[i];
    const from = i;
    const fm = l.match(FENCE);
    if (fm) {
      const marker = fm[1];
      const buf: string[] = [];
      i++;
      while (i < lines.length) {
        const t = lines[i].trim();
        if (t.startsWith(marker[0].repeat(marker.length)) && /^[`~]+$/.test(t)) {
          i++;
          break;
        }
        buf.push(lines[i]);
        i++;
      }
      add(
        from,
        i - 1,
        <pre key={out.length}>
          <code class={fm[2] ? `lang-${fm[2]}` : undefined}>{buf.join("\n")}</code>
        </pre>,
      );
      continue;
    }
    if (!l.trim()) {
      i++;
      continue;
    }
    if (RULE.test(l)) {
      add(from, i, <hr key={out.length} />);
      i++;
      continue;
    }
    const hm = l.match(HEADING);
    if (hm) {
      if (doc) {
        const level = Math.min(6, (l.trimStart().match(/^#+/) || ["#"])[0].length);
        const H = `h${level}` as "h1";
        add(from, i, <H key={out.length}>{inline(hm[1])}</H>);
      } else {
        add(
          from,
          i,
          <p key={out.length} class="md-h">
            <strong>{inline(hm[1])}</strong>
          </p>,
        );
      }
      i++;
      continue;
    }
    if (QUOTE.test(l)) {
      const buf: string[] = [];
      while (i < lines.length && QUOTE.test(lines[i])) buf.push(lines[i++].match(QUOTE)![1]);
      add(from, i - 1, <blockquote key={out.length}>{parseBlocks(buf.join("\n"), doc).map((b) => b.node)}</blockquote>);
      continue;
    }
    if (UL.test(l) || OL.test(l)) {
      const [node, j] = list(lines, i, out.length);
      add(from, j - 1, node);
      i = j;
      continue;
    }
    if (l.includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1]) && lines[i + 1].includes("-")) {
      const head = cells(l);
      const align = cells(lines[i + 1]).map((c) => (c.startsWith(":") && c.endsWith(":") ? "al-c" : c.endsWith(":") ? "al-r" : undefined));
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes("|")) rows.push(cells(lines[i++]));
      add(
        from,
        i - 1,
        <div class="md-table" key={out.length}>
          <table>
            <thead>
              <tr>
                {head.map((c, n) => (
                  <th key={n} class={align[n]}>
                    {inline(c)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r, rn) => (
                <tr key={rn}>
                  {head.map((_, n) => (
                    <td key={n} class={align[n]}>
                      {inline(r[n] || "")}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      );
      continue;
    }
    const buf: string[] = [];
    while (i < lines.length && lines[i].trim() && (buf.length === 0 || (!startsBlock(lines[i]) && !QUOTE.test(lines[i])))) {
      buf.push(lines[i].trim());
      i++;
    }
    add(from, i - 1, <p key={out.length}>{inline(buf.join(" "))}</p>);
  }
  return out;
}

/** Only absolute http and https URLs become links. */
export function safeHref(u: string): string | null {
  try {
    const url = new URL(u);
    return url.protocol === "http:" || url.protocol === "https:" ? url.href : null;
  } catch {
    return null;
  }
}

const isWord = (c: string | undefined) => !!c && /[\p{L}\p{N}_]/u.test(c);

export function inline(s: string): ComponentChildren[] {
  const out: ComponentChildren[] = [];
  let text = "";
  const flush = () => {
    if (text) out.push(text);
    text = "";
  };
  let i = 0;
  while (i < s.length) {
    const c = s[i];
    if (c === "\\" && i + 1 < s.length && /[!-/:-@[-`{-~]/.test(s[i + 1])) {
      text += s[i + 1];
      i += 2;
      continue;
    }
    if (c === "`") {
      let n = 1;
      while (s[i + n] === "`") n++;
      const fence = "`".repeat(n);
      const end = s.indexOf(fence, i + n);
      if (end > 0 && s[end + n] !== "`") {
        flush();
        let code = s.slice(i + n, end);
        if (code.length > 2 && code[0] === " " && code[code.length - 1] === " ") code = code.slice(1, -1);
        out.push(codeRef(code, out.length) || <code key={out.length}>{code}</code>);
        i = end + n;
        continue;
      }
      text += fence;
      i += n;
      continue;
    }
    if ((c === "*" || c === "_") && s[i + 1] === c) {
      const d = c + c;
      const end = s.indexOf(d, i + 2);
      const okOpen = s[i + 2] && s[i + 2] !== " " && (c === "*" || !isWord(s[i - 1]));
      if (okOpen && end > i + 2 && s[end - 1] !== " " && (c === "*" || !isWord(s[end + 2]))) {
        flush();
        out.push(<strong key={out.length}>{inline(s.slice(i + 2, end))}</strong>);
        i = end + 2;
        continue;
      }
    }
    if (c === "*" || c === "_") {
      const okOpen = s[i + 1] && s[i + 1] !== " " && s[i + 1] !== c && (c === "*" || !isWord(s[i - 1]));
      if (okOpen) {
        let end = i + 1;
        for (;;) {
          end = s.indexOf(c, end);
          if (end < 0) break;
          if (s[end + 1] === c) {
            end += 2;
            continue;
          }
          break;
        }
        if (end > i + 1 && s[end - 1] !== " " && (c === "*" || !isWord(s[end + 1]))) {
          flush();
          out.push(<em key={out.length}>{inline(s.slice(i + 1, end))}</em>);
          i = end + 1;
          continue;
        }
      }
    }
    if (c === "!" && s[i + 1] === "[" && docImage) {
      const m = /^!\[([^\]\n]*)\]\(([^()\s]+)(?:\s+"[^"]*")?\)/.exec(s.slice(i));
      if (m) {
        flush();
        out.push(docImage(m[2], m[1], out.length));
        i += m[0].length;
        continue;
      }
    }
    if (c === "[") {
      const m = /^\[([^\]\n]+)\]\(([^()\s]+)\)/.exec(s.slice(i));
      if (m) {
        const href = safeHref(m[2]);
        flush();
        if (href) {
          out.push(
            <a key={out.length} href={href} target="_blank" rel="noopener noreferrer">
              {inline(m[1])}
            </a>,
          );
        } else {
          out.push(...inline(m[1]));
        }
        i += m[0].length;
        continue;
      }
    }
    if ((c === "h" || c === "H") && !isWord(s[i - 1])) {
      const m = /^https?:\/\/[^\s<>"'`]+/i.exec(s.slice(i));
      if (m) {
        const raw = m[0].replace(/[.,;:!?)\]]+$/, "");
        const href = safeHref(raw);
        if (href) {
          flush();
          out.push(
            <a key={out.length} href={href} target="_blank" rel="noopener noreferrer">
              {raw}
            </a>,
          );
          i += raw.length;
          continue;
        }
      }
    }
    text += c;
    i++;
  }
  flush();
  return out;
}

// A fenced code block: an opening fence line, then up to a closing fence of the same kind (or the end).
const FENCED = /(^|\n) {0,3}(`{3,}|~{3,})[^\n`]*(?=\n|$)(?:\n[\s\S]*?)?(?:\n {0,3}\2[`~]*[ \t]*(?=\n|$)|$)/g;
const COMMENT = /<!--[\s\S]*?-->/g;
/** A code span, kept inside one paragraph: a stray backtick can't pair with
 * one paragraphs later and swallow the text in between. */
const CODE_SPAN = /(`+)(?!`)((?:(?!\n[ \t]*\n)[\s\S])*?[^`])\1(?!`)/g;

/** Replaces each closed HTML comment outside code with by(comment): fences,
 * code spans and comments are taken in order, whichever starts first. */
function dropComments(s: string, by: (comment: string) => string): string {
  const res = [COMMENT, FENCED, CODE_SPAN].map((r) => new RegExp(r.source, "g"));
  const next: (RegExpExecArray | null | undefined)[] = [undefined, undefined, undefined];
  let out = "";
  let i = 0;
  for (;;) {
    let best = -1;
    res.forEach((re, k) => {
      if (next[k] !== null && (next[k] === undefined || next[k]!.index < i)) {
        re.lastIndex = i;
        next[k] = re.exec(s);
      }
      const m = next[k];
      if (m && (best < 0 || m.index < next[best]!.index)) best = k;
    });
    if (best < 0) break;
    const m = next[best]!;
    out += s.slice(i, m.index) + (best === 0 ? by(m[0]) : m[0]);
    i = m.index + m[0].length;
  }
  return out + s.slice(i);
}

/** Markdown markup off prose (not code): links, headings, quotes, and emphasis markers that are emphasis. */
function plainProse(s: string): string {
  return s
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/(^|\n) {0,3}#{1,6}[ \t]+/g, "$1")
    .replace(/(^|\n) {0,3}>[ \t]?/g, "$1")
    .replace(/(^|[^\w*_])(\*\*|__)(?=\S)([\s\S]*?\S)\2(?![\w*_])/g, "$1$3")
    .replace(/(^|[^\w*_])([*_])(?=[^\s*_])([^\n]*?[^\s*_])\2(?![\w*_])/g, "$1$3");
}

/**
 * Plain text for one-line previews: code spans keep their text (without the
 * backticks), emphasis markers go only where they are emphasis (MAX_CELLS
 * stays), and a fenced block shows as "[code]".
 */
export function plain(s: string): string {
  s = dropComments(s, () => " ").replace(FENCED, "$1 [code] ");
  let out = "";
  let last = 0;
  for (const m of s.matchAll(CODE_SPAN)) {
    out += plainProse(s.slice(last, m.index)) + m[2].trim();
    last = m.index! + m[0].length;
  }
  out += plainProse(s.slice(last));
  return out.replace(/\s+/g, " ").trim();
}
