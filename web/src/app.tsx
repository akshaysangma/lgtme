// Page layout: header, file tree, diff, drawer, dialogs, toasts and keyboard shortcuts.
import { Fragment, type ComponentChildren } from "preact";
import { useEffect, useState } from "preact/hooks";
import type { PRRef } from "./api";
import { Icon, LogoMark, Spinner } from "./bits";
import { DiffPane } from "./diff";
import { Drawer } from "./drafts";
import { inline, Markdown } from "./markdown";
import { agent, anchorIndex, connect, connection, drafts, files, loadError, pr, prRef, workspace } from "./store";
import { SubmitDialog } from "./submit";
import {
  askSelection,
  clampToHunk,
  clearSelection,
  composer,
  currentFile,
  cursor,
  dismissToast,
  drawerOpen,
  helpOpen,
  openComposer,
  QUICK,
  sel,
  selInfo,
  smooth,
  submitOpen,
  toasts,
} from "./ui";

export function Gate({ title, children }: { title: string; children: ComponentChildren }) {
  return (
    <div class="gate">
      <div class="gate-card">
        <div class="logo">
          <LogoMark size={28} /> LGTMe
        </div>
        <h1>{title}</h1>
        {children}
      </div>
    </div>
  );
}

export function NoToken() {
  return (
    <Gate title="Open this page from the terminal">
      <p>
        For your safety, LGTMe only accepts browsers it opened itself. Run this in a terminal and it will open the pull request here:
      </p>
      <pre class="cmd">lgtme open owner/repo#123</pre>
      <p class="muted">The link it opens works once. If this tab was restored or copied, run the command again.</p>
    </Gate>
  );
}

export function PRPage({ route }: { route: PRRef }) {
  useEffect(() => {
    prRef.value = route;
    const stop = connect(route, (msg) => (loadError.value = msg));
    return stop;
  }, [route.owner, route.repo, route.number]);
  useEffect(() => {
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const info = pr.value;
  useEffect(() => {
    document.title = info ? `${info.title} · ${info.owner}/${info.repo}#${info.number} · LGTMe` : "LGTMe";
  }, [info?.title]);

  if (loadError.value)
    return (
      <Gate title="Couldn't open this pull request">
        <p>{loadError.value}</p>
        <p class="muted">Check the PR exists and that your GitHub login can see it.</p>
      </Gate>
    );
  if (!info)
    return (
      <div class="boot">
        <Spinner /> {connection.value === "reconnecting" ? "Waiting for LGTMe…" : "Loading the pull request…"}
      </div>
    );
  const nd = drafts.value.size;
  return (
    <div class="shell">
      <header class="topbar">
        <span class="logo">
          <LogoMark /> LGTMe
        </span>
        <nav class="crumbs" aria-label="Pull request">
          <span>{info.owner}</span>
          <span class="sep">/</span>
          <span>{info.repo}</span>
          <span class="sep">#</span>
          <b>{info.number}</b>
        </nav>
        <span class="spacer" />
        {connection.value === "reconnecting" && (
          <span class="pill warn" role="status">
            <Spinner /> Reconnecting…
          </span>
        )}
        <WorkspacePill />
        <AgentPill />
        <button class="icon-btn kbd-btn" onClick={() => (helpOpen.value = true)} aria-label="Keyboard shortcuts" title="Keyboard shortcuts (?)">
          ?
        </button>
      </header>
      <div class="pr-head">
        <div class="pr-head-main">
          <h1>
            {info.title} <span class="num">#{info.number}</span>
          </h1>
          <div class="pr-sub">
            <b>{info.author}</b>
            <span>wants to merge</span>
            <span class="branch">{info.headRef}</span>
            <span>into</span>
            <span class="branch">{info.baseRef}</span>
            <span class="mono muted" title={info.headSha}>
              @ {info.headSha.slice(0, 7)}
            </span>
            {info.isOwn && <span class="tag">Your PR</span>}
            <a href={info.url} target="_blank" rel="noopener noreferrer" class="gh-link">
              View on GitHub <Icon name="ext" />
            </a>
          </div>
          {info.body.trim() && <PRBody body={info.body} />}
        </div>
        <div class="pr-actions">
          <button class="btn" onClick={() => (drawerOpen.value = !drawerOpen.value)} aria-expanded={drawerOpen.value} data-act="drafts">
            Drafts <span class="count">{nd}</span>
          </button>
          <button class="btn primary" onClick={() => (submitOpen.value = true)} data-act="open-submit">
            Submit review <span class="count">{nd}</span>
          </button>
        </div>
      </div>
      {agent.value.state === "error" && (
        <div class="banner danger" role="alert">
          <Icon name="warn" /> <b>The agent can't answer right now.</b> <span>{inline(agent.value.error || "It stopped with an error.")}</span>
        </div>
      )}
      <div class="body">
        <FileTree />
        <DiffPane />
        <Drawer />
      </div>
      {submitOpen.value && <SubmitDialog />}
      {helpOpen.value && <Help />}
      <Toasts />
    </div>
  );
}

function PRBody({ body }: { body: string }) {
  const [open, setOpen] = useState(false);
  const long = body.trim().includes("\n") || body.length > 160;
  return (
    <div class={`pr-body ${open || !long ? "open" : ""}`}>
      <Markdown text={body} />
      {long && (
        <button class="link" onClick={() => setOpen(!open)} aria-expanded={open}>
          {open ? "Show less" : "Show description"}
        </button>
      )}
    </div>
  );
}

function AgentPill() {
  const a = agent.value;
  const label = { idle: "idle", starting: "starting…", busy: "busy", error: "error" }[a.state] || a.state;
  return (
    <span class={`pill agent st-${a.state}`} title={a.error || (a.worktree ? `Runs in ${a.worktree}` : undefined)} id="agent-pill">
      {a.state === "busy" || a.state === "starting" ? <Spinner /> : <span class="dot" />}
      Agent: {a.name || "none"} · {label}
    </span>
  );
}

function WorkspacePill() {
  const w = workspace.value;
  return (
    <span class={`pill ws st-${w.state}`} title={w.message} id="workspace-pill">
      {w.state === "preparing" ? <Spinner /> : <span class="dot" />}
      {w.state === "preparing" ? "Preparing worktree…" : w.state === "ready" ? "Worktree ready" : `Worktree error${w.message ? `: ${w.message}` : ""}`}
    </span>
  );
}

function FileTree() {
  const fs = files.value;
  const idx = anchorIndex.value;
  const cur = currentFile.value;
  const groups = new Map<string, typeof fs>();
  for (const fm of fs) {
    const p = fm.f.path;
    const dir = p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "";
    if (!groups.has(dir)) groups.set(dir, []);
    groups.get(dir)!.push(fm);
  }
  return (
    <nav class="tree" aria-label="Changed files">
      <div class="tree-h">
        {fs.length} file{fs.length === 1 ? "" : "s"} changed
      </div>
      {[...groups].map(([dir, list]) => (
        <div key={dir} class="tree-group">
          {dir && <div class="tree-dir">{dir}/</div>}
          {list.map((fm) => {
            let nt = 0;
            let nd = 0;
            for (const b of idx.get(fm.f.path)?.values() || []) {
              nt += b.threads.length;
              nd += b.drafts.length;
            }
            const name = fm.f.path.slice(fm.f.path.lastIndexOf("/") + 1);
            return (
              <button
                key={fm.f.path}
                class={`tree-file ${cur === fm.idx ? "on" : ""} ${dir ? "" : "root"}`}
                title={fm.f.path}
                aria-current={cur === fm.idx ? "true" : undefined}
                onClick={() => scrollToFile(fm.idx)}
              >
                <span class={`fstat ${fm.f.status}`} />
                <span class="fname">{name}</span>
                {nt > 0 && (
                  <span class="tc" title={`${nt} AI thread${nt === 1 ? "" : "s"}`}>
                    <Icon name="ai" />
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
          })}
        </div>
      ))}
    </nav>
  );
}

function scrollToFile(fi: number) {
  const n = files.value.length;
  if (!n) return;
  fi = Math.max(0, Math.min(n - 1, fi));
  currentFile.value = fi;
  document.getElementById(`file-${fi}`)?.scrollIntoView({ block: "start", behavior: smooth() });
}

function Toasts() {
  return (
    <div class="toasts" role="status" aria-live="polite">
      {toasts.value.map((t) => (
        <div key={t.id} class={`toast ${t.kind}`} role={t.kind === "error" ? "alert" : undefined}>
          <span>{t.text}</span>
          <button class="icon-btn" onClick={() => dismissToast(t.id)} aria-label="Dismiss">
            <Icon name="x" />
          </button>
        </div>
      ))}
    </div>
  );
}

const KEYS: [string, string][] = [
  ["?", "Show this help"],
  ["↑ ↓", "Move the line cursor"],
  ["Shift + ↑ ↓", "Extend the selection (within one hunk)"],
  ["a", "Ask AI about the selection (or the whole PR)"],
  ["1 2 3", "Quick questions about the selection"],
  ["c", "Comment on the selection"],
  ["j / k", "Next / previous file"],
  ["n / p", "Next / previous AI thread"],
  ["d", "Open or close drafts"],
  ["⌘/Ctrl + Enter", "Send in a thread or comment box"],
  ["Esc", "Close · clear the selection"],
];

function Help() {
  return (
    <div class="scrim" onMouseDown={(e) => e.target === e.currentTarget && (helpOpen.value = false)}>
      <div class="modal narrow" role="dialog" aria-modal="true" aria-labelledby="help-title">
        <div class="modal-h">
          <h2 id="help-title">Keyboard shortcuts</h2>
          <span class="spacer" />
          <button class="icon-btn" onClick={() => (helpOpen.value = false)} aria-label="Close">
            <Icon name="x" />
          </button>
        </div>
        <div class="modal-b">
          <dl class="kbd-grid">
            {KEYS.map(([k, d]) => (
              <Fragment key={k}>
                <dt>
                  <kbd>{k}</kbd>
                </dt>
                <dd>{d}</dd>
              </Fragment>
            ))}
          </dl>
          <p class="muted sm">Click a line number to select it; Shift-click or drag to select a range.</p>
        </div>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------- keyboard

function moveCursor(delta: number, extend: boolean) {
  const fs = files.value;
  if (!fs.some((f) => f.rows.length)) return;
  const s = sel.value;
  let c = cursor.value ?? (s ? { fi: s.fi, i: s.b } : null);
  if (!c) {
    let fi = currentFile.value;
    while (fi < fs.length && !fs[fi].rows.length) fi++;
    if (fi >= fs.length) fi = fs.findIndex((f) => f.rows.length);
    c = { fi, i: 0 };
  } else if (extend) {
    const fm = fs[c.fi];
    const base = s && s.fi === c.fi ? s : { fi: c.fi, a: c.i, b: c.i };
    const b = clampToHunk(fm, base.a, base.b + delta);
    sel.value = { ...base, b };
    c = { fi: c.fi, i: b };
  } else {
    let { fi, i } = c;
    i += delta;
    while (i < 0 || i >= fs[fi].rows.length) {
      const nf = i < 0 ? fi - 1 : fi + 1;
      if (nf < 0 || nf >= fs.length) {
        i = Math.max(0, Math.min(fs[fi].rows.length - 1, i));
        break;
      }
      fi = nf;
      i = delta < 0 ? fs[fi].rows.length - 1 : 0;
    }
    c = { fi, i };
    if (sel.value) sel.value = null;
  }
  composer.value = null;
  cursor.value = c;
  currentFile.value = c.fi;
  document.querySelector(`#diff tr[data-f="${c.fi}"][data-i="${c.i}"]`)?.scrollIntoView({ block: "nearest" });
}

function selectCursorLine() {
  if (sel.value) return true;
  const c = cursor.value;
  if (!c) return false;
  sel.value = { fi: c.fi, a: c.i, b: c.i };
  return true;
}

function jumpThread(dir: 1 | -1) {
  const pane = document.getElementById("diff");
  if (!pane) return;
  const top = pane.getBoundingClientRect().top;
  const els = [...pane.querySelectorAll<HTMLElement>("[data-thread]")];
  const target = dir > 0 ? els.find((el) => el.getBoundingClientRect().top > top + 64) : els.reverse().find((el) => el.getBoundingClientRect().top < top - 8);
  if (target) target.scrollIntoView({ block: "start", behavior: smooth() });
}

function onKey(e: KeyboardEvent) {
  const t = e.target as HTMLElement | null;
  const typing = !!t?.closest?.("input, textarea, select, [contenteditable='true']");
  if (e.key === "Escape") {
    if (helpOpen.value) helpOpen.value = false;
    else if (submitOpen.value) submitOpen.value = false;
    else if (typing) t!.blur();
    else if (composer.value) composer.value = null;
    else if (drawerOpen.value) drawerOpen.value = false;
    else if (sel.value || cursor.value) {
      clearSelection();
      cursor.value = null;
    } else return;
    e.preventDefault();
    return;
  }
  if (typing || e.altKey || e.metaKey || e.ctrlKey) return;
  if (helpOpen.value || submitOpen.value) {
    if (e.key === "?") helpOpen.value = false;
    return;
  }
  let handled = true;
  switch (e.key) {
    case "?":
      helpOpen.value = true;
      break;
    case "j":
      scrollToFile(currentFile.value + 1);
      break;
    case "k":
      scrollToFile(currentFile.value - 1);
      break;
    case "n":
      jumpThread(1);
      break;
    case "p":
      jumpThread(-1);
      break;
    case "d":
      drawerOpen.value = !drawerOpen.value;
      break;
    case "a":
      if (selectCursorLine()) openComposer("ask");
      else window.dispatchEvent(new Event("lgtme:ask-pr"));
      break;
    case "c":
      if (selectCursorLine()) openComposer("comment");
      else handled = false;
      break;
    case "1":
    case "2":
    case "3":
      if (selInfo.value) askSelection(QUICK[Number(e.key) - 1].prompt);
      else handled = false;
      break;
    case "ArrowDown":
    case "ArrowUp":
      moveCursor(e.key === "ArrowDown" ? 1 : -1, e.shiftKey);
      break;
    default:
      handled = false;
  }
  if (handled) e.preventDefault();
}
