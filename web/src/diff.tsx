// The unified diff. Follows docs/design/ux-research.md "Performance rules":
// one light DiffLine per line (no handlers, no effects, re-rendered only when its
// flags change), one delegated mouse handler on the pane reading data-* attributes,
// and thread, draft and composer UI rendered as separate rows only where needed.
import { useComputed } from "@preact/signals";
import { Component, Fragment, type ComponentChildren, type JSX } from "preact";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Markdown, plain } from "./markdown";
import { anchorIndex, drafts, files, key, pendingProposals, threads, type Bucket, type FileModel, type Row } from "./store";
import { PRConversation, ThreadView } from "./thread";
import type { Draft, Severity } from "./types";
import { addComment, askNew, askSelection, clampToHunk, clearSelection, composer, cursor, dragging, drawerOpen, focusDraft, openComposer, QUICK, range, sel, selInfo, SEVERITIES, toastError, type Composer } from "./ui";
import { api } from "./api";
import { Icon, SevChip, SourceChip } from "./bits";

const F_SEL = 1,
  F_FIRST = 2,
  F_LAST = 4,
  F_CURSOR = 8,
  F_DRAFT = 16,
  F_THREAD = 32;

interface LineProps {
  row: Row;
  fi: number;
  flags: number;
}

class DiffLine extends Component<LineProps> {
  shouldComponentUpdate(n: LineProps) {
    return n.flags !== this.props.flags || n.row !== this.props.row || n.fi !== this.props.fi;
  }
  render({ row, fi, flags }: LineProps) {
    const l = row.line;
    let cls: string = l.k;
    if (flags & F_SEL) cls += " sel";
    if (flags & F_FIRST) cls += " sel-first";
    if (flags & F_LAST) cls += " sel-last";
    if (flags & F_CURSOR) cls += " cursor";
    if (flags & F_DRAFT) cls += " has-draft";
    if (flags & F_THREAD) cls += " has-thread";
    return (
      <tr class={cls} data-f={fi} data-i={row.i} aria-selected={flags & F_SEL ? "true" : undefined}>
        <td class="ln">{l.o || ""}</td>
        <td class="ln">{l.n || ""}</td>
        <td class="mk">{l.k === "add" ? "+" : l.k === "del" ? "−" : ""}</td>
        <td class="code">
          {l.t || " "}
          {l.nn ? <span class="nonl" title="No newline at end of file"> ⏎̸</span> : null}
        </td>
      </tr>
    );
  }
}

export function DiffPane() {
  const ref = useRef<HTMLElement>(null);
  useEffect(() => {
    const up = () => (dragging.value = false);
    window.addEventListener("mouseup", up);
    return () => window.removeEventListener("mouseup", up);
  }, []);

  const rowOf = (t: EventTarget | null) => {
    const tr = (t as Element | null)?.closest?.("tr[data-i]") as HTMLElement | null;
    if (!tr) return null;
    const fi = Number(tr.dataset.f);
    const i = Number(tr.dataset.i);
    const fm = files.value[fi];
    return fm && fm.rows[i] ? { fi, i, fm } : null;
  };

  const onMouseDown = (e: MouseEvent) => {
    if (e.button !== 0 || !(e.target as Element).closest?.("td.ln")) return;
    const r = rowOf(e.target);
    if (!r) return;
    e.preventDefault();
    const s = sel.value;
    composer.value = null;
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

  const fs = files.value;
  return (
    <section class="diff-pane" id="diff" ref={ref} onMouseDown={onMouseDown} onMouseOver={onMouseOver} aria-label="Changes">
      <PRConversation />
      {fs.length === 0 ? <div class="empty">This pull request has no file changes.</div> : fs.map((fm) => <DiffFile key={fm.f.path} fm={fm} />)}
      <StatusBar />
    </section>
  );
}

function DiffFile({ fm }: { fm: FileModel }) {
  const fi = fm.idx;
  const mySel = useComputed(() => {
    const s = sel.value;
    return s && s.fi === fi ? { ...range(s), bar: !dragging.value } : null;
  }).value;
  const myCursor = useComputed(() => (cursor.value && cursor.value.fi === fi ? cursor.value.i : -1)).value;
  const myComposer = useComputed(() => (composer.value && composer.value.fi === fi ? composer.value : null)).value;
  const buckets = anchorIndex.value.get(fm.f.path);
  const rowKeys = useMemo(() => new Set(fm.rowByKey.keys()), [fm]);

  const f = fm.f;
  const orphans: Bucket[] = [];
  if (buckets) for (const [k, b] of buckets) if (!rowKeys.has(k)) orphans.push(b);

  const body: JSX.Element[] = [];
  if (!f.binary && !f.tooLarge) {
    let lastHunk = -1;
    for (const row of fm.rows) {
      if (row.hunk !== lastHunk) {
        lastHunk = row.hunk;
        const h = f.hunks![row.hunk];
        body.push(
          <tr class="hunk" key={`h${row.hunk}`}>
            <td class="ln" colSpan={2}></td>
            <td colSpan={2}>{h.header}</td>
          </tr>,
        );
      }
      const i = row.i;
      const l = row.line;
      let b1: Bucket | undefined;
      let b2: Bucket | undefined;
      if (buckets) {
        if (l.k === "del") b1 = buckets.get(`LEFT:${l.o}`);
        else {
          b1 = buckets.get(`RIGHT:${l.n}`);
          if (l.k === "ctx") b2 = buckets.get(`LEFT:${l.o}`);
        }
      }
      let flags = 0;
      if (mySel && i >= mySel.lo && i <= mySel.hi) flags |= F_SEL | (i === mySel.lo ? F_FIRST : 0) | (i === mySel.hi ? F_LAST : 0);
      if (i === myCursor) flags |= F_CURSOR;
      if (b1?.drafts.length || b2?.drafts.length) flags |= F_DRAFT;
      if (b1?.threads.length || b2?.threads.length) flags |= F_THREAD;
      body.push(<DiffLine key={`l${i}`} row={row} fi={fi} flags={flags} />);
      for (const b of [b1, b2]) {
        if (!b) continue;
        for (const id of b.drafts) body.push(<ExtraRow key={`d${id}`}>{<DraftMini id={id} />}</ExtraRow>);
        for (const id of b.threads) body.push(<ExtraRow key={`t${id}`}>{<ThreadView id={id} />}</ExtraRow>);
      }
      if (myComposer && myComposer.hi === i) {
        body.push(
          <ExtraRow key="composer">
            <ComposerBox c={myComposer} />
          </ExtraRow>,
        );
      } else if (mySel && mySel.bar && mySel.hi === i && !myComposer) {
        body.push(
          <tr class="selbar-row" key="selbar">
            <td colSpan={4}>
              <SelBar />
            </td>
          </tr>,
        );
      }
    }
  }

  return (
    <div class="file-card" id={`file-${fi}`} data-path={f.path}>
      <div class="file-h">
        <span class={`fstat ${f.status}`} title={f.status}></span>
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
      </div>
      {f.binary ? (
        <div class="file-note">Binary file, not shown.</div>
      ) : f.tooLarge ? (
        <div class="file-note">
          This diff is too large for GitHub to send, so it can't be shown or commented on here.
        </div>
      ) : fm.rows.length === 0 ? (
        <div class="file-note">No changed lines (renamed or mode change only).</div>
      ) : null}
      {orphans.length > 0 && (
        <div class="orphans">
          <div class="orphans-h">Anchored to lines that aren't in this diff</div>
          {orphans.map((b, n) => (
            <Fragment key={n}>
              {b.drafts.map((id) => (
                <DraftMini key={`d${id}`} id={id} />
              ))}
              {b.threads.map((id) => (
                <ThreadView key={`t${id}`} id={id} />
              ))}
            </Fragment>
          ))}
        </div>
      )}
      {body.length > 0 && (
        <table class="diff">
          <colgroup>
            <col class="c-ln" />
            <col class="c-ln" />
            <col class="c-mk" />
            <col />
          </colgroup>
          <tbody>{body}</tbody>
        </table>
      )}
    </div>
  );
}

function ExtraRow({ children }: { children: ComponentChildren }) {
  return (
    <tr class="thread-row">
      <td colSpan={4}>{children}</td>
    </tr>
  );
}

function SelBar() {
  const info = selInfo.value;
  if (!info) return null;
  return (
    <div class="sel-bar" role="toolbar" aria-label="Selected lines">
      <span class="lbl">
        {info.label} · {info.n} line{info.n === 1 ? "" : "s"}
      </span>
      <button class="main" data-act="ask" onClick={() => openComposer("ask")} title="Ask AI about these lines (a)">
        <Icon name="spark" /> Ask AI <kbd>a</kbd>
      </button>
      <span class="div" />
      {QUICK.map((q, n) => (
        <button key={q.label} data-act="quick" title={`Ask: ${q.prompt} (${n + 1})`} onClick={() => askSelection(q.prompt)}>
          {q.label}
        </button>
      ))}
      <span class="div" />
      <button data-act="comment" onClick={() => openComposer("comment")} title="Write your own comment (c)">
        <Icon name="comment" /> Comment <kbd>c</kbd>
      </button>
      <button class="x" data-act="clear" onClick={clearSelection} aria-label="Clear selection" title="Clear selection (Esc)">
        ✕
      </button>
    </div>
  );
}

function ComposerBox({ c }: { c: Composer }) {
  const [text, setText] = useState("");
  const [sev, setSev] = useState<Severity>("minor");
  const [busy, setBusy] = useState(false);
  const ta = useRef<HTMLTextAreaElement>(null);
  useEffect(() => ta.current?.focus(), [c.mode, c.lo, c.hi]);
  const ask = c.mode === "ask";
  const send = async (q?: string) => {
    const v = (q ?? text).trim();
    if (!v || busy) return;
    setBusy(true);
    const ok = ask ? await askNew(c.anchor, v) : await addComment(c.anchor, v, sev);
    setBusy(false);
    if (ok) clearSelection();
  };
  return (
    <div class={`composer-box ${ask ? "ask" : "comment"}`} data-mode={c.mode}>
      <div class="cb-h">
        {ask ? <Icon name="spark" /> : <Icon name="comment" />}
        <b>{ask ? "Ask AI" : "New comment"}</b>
        <span class="loc">{c.label}</span>
      </div>
      <textarea
        ref={ta}
        value={text}
        aria-label={ask ? "Question for the AI" : "Comment"}
        placeholder={ask ? "Ask about these lines…" : "Write a review comment (Markdown)"}
        onInput={(e) => setText((e.target as HTMLTextAreaElement).value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
            e.preventDefault();
            send();
          } else if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            composer.value = null;
          }
        }}
      />
      <div class="cb-f">
        {ask ? (
          <div class="quick">
            {QUICK.map((q) => (
              <button key={q.label} class="chip-btn" onClick={() => send(q.prompt)} disabled={busy}>
                {q.label}
              </button>
            ))}
          </div>
        ) : (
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
        )}
        <span class="spacer" />
        <span class="hint">
          <kbd>{navigator.platform.startsWith("Mac") ? "⌘" : "Ctrl"}</kbd>+<kbd>Enter</kbd>
        </span>
        <button class="btn sm" onClick={() => (composer.value = null)}>
          Cancel
        </button>
        <button class={`btn sm ${ask ? "accent" : "primary"}`} data-act="send" disabled={!text.trim() || busy} onClick={() => send()}>
          {ask ? "Ask AI" : "Add to drafts"}
        </button>
      </div>
    </div>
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
        <button class="btn sm danger" onClick={() => deleteDraft(d)}>
          Delete
        </button>
        <button class="btn sm" onClick={() => setOpen(false)}>
          Collapse
        </button>
      </div>
      <Markdown text={d.body} />
    </div>
  ) : (
    <button class="mini" data-draft={id} onClick={() => setOpen(true)} aria-expanded="false">
      <SourceChip d={d} />
      <SevChip s={d.severity} />
      <span class="tag">Draft</span>
      <span class="t">{plain(d.body)}</span>
      <span class="chev">▸</span>
    </button>
  );
}

export async function deleteDraft(d: Draft) {
  try {
    await api.deleteDraft(d.id);
    const m = new Map(drafts.value);
    m.delete(key(d.id));
    drafts.value = m;
  } catch (err) {
    toastError("Couldn't delete the draft")(err);
  }
}

function StatusBar() {
  let nThreads = 0;
  for (const t of threads.value.values()) if (t.kind === "lines") nThreads++;
  const nPending = pendingProposals.value.length;
  const nd = drafts.value.size;
  return (
    <div class="statusbar" id="statusbar">
      <span>
        {nThreads} AI thread{nThreads === 1 ? "" : "s"}
      </span>
      <span class={nPending ? "hi" : ""}>
        {nPending} finding{nPending === 1 ? "" : "s"} waiting
      </span>
      <span>
        {nd} draft{nd === 1 ? "" : "s"}
      </span>
      <span class="spacer" />
      <span class="kb">
        <kbd>↑</kbd>
        <kbd>↓</kbd> lines · <kbd>n</kbd>/<kbd>p</kbd> threads · <kbd>d</kbd> drafts · <kbd>?</kbd> keys
      </span>
    </div>
  );
}
