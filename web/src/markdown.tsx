// A small, safe Markdown renderer for agent text. It never builds HTML strings:
// the text is parsed into Preact nodes, so every character of the input ends up
// in a text node (escaped by the DOM) unless it is one of the supported
// constructs: paragraphs, headings (as bold lines), lists, code spans and
// fences, bold, italics and http(s) links. Unterminated constructs, which are
// common while an answer is still streaming, fall back to plain text (or, for
// a code fence, to a code block that runs to the end).
import type { ComponentChildren, VNode } from "preact";

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([\w+#.-]*)[^`]*$/;
const UL = /^(\s*)[-*+]\s+(.*)$/;
const OL = /^(\s*)(\d{1,9})[.)]\s+(.*)$/;
const HEADING = /^ {0,3}#{1,6}\s+(.*?)\s*#*\s*$/;
const RULE = /^ {0,3}([-*_])(\s*\1){2,}\s*$/;

export function Markdown({ text, class: cls }: { text: string; class?: string }) {
  return <div class={cls ? `md ${cls}` : "md"}>{blocks(text)}</div>;
}

export function blocks(src: string): VNode[] {
  const lines = src.replace(/\r\n?/g, "\n").split("\n");
  const out: VNode[] = [];
  let i = 0;
  const startsBlock = (l: string) => FENCE.test(l) || UL.test(l) || OL.test(l) || HEADING.test(l) || RULE.test(l);
  while (i < lines.length) {
    const l = lines[i];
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
      out.push(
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
      out.push(<hr key={out.length} />);
      i++;
      continue;
    }
    const hm = l.match(HEADING);
    if (hm) {
      out.push(
        <p key={out.length} class="md-h">
          <strong>{inline(hm[1])}</strong>
        </p>,
      );
      i++;
      continue;
    }
    if (UL.test(l) || OL.test(l)) {
      const ordered = !UL.test(l);
      const re = ordered ? OL : UL;
      const items: string[] = [];
      let start = 1;
      while (i < lines.length) {
        const m = lines[i].match(re);
        if (m) {
          if (ordered && items.length === 0) start = parseInt(m[2], 10);
          items.push(ordered ? m[3] : m[2]);
          i++;
        } else if (items.length && lines[i].trim() && /^\s+/.test(lines[i]) && !startsBlock(lines[i].trimStart())) {
          items[items.length - 1] += " " + lines[i].trim();
          i++;
        } else break;
      }
      const lis = items.map((it, k) => <li key={k}>{inline(it)}</li>);
      out.push(
        ordered ? (
          <ol key={out.length} start={start === 1 ? undefined : start}>
            {lis}
          </ol>
        ) : (
          <ul key={out.length}>{lis}</ul>
        ),
      );
      continue;
    }
    const buf: string[] = [];
    while (i < lines.length && lines[i].trim() && (buf.length === 0 || !startsBlock(lines[i]))) {
      buf.push(lines[i].trim());
      i++;
    }
    out.push(<p key={out.length}>{inline(buf.join(" "))}</p>);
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
        out.push(<code key={out.length}>{code}</code>);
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

/** Plain text for one-line previews. */
export function plain(s: string): string {
  return s
    .replace(/```[\s\S]*?(```|$)/g, " ")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/[*_`#>]+/g, "")
    .replace(/\s+/g, " ")
    .trim();
}
