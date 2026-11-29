// Page layout: header, banners, file tree, diff, drawer, dialogs and toasts.
import { Component, type ComponentChildren } from "preact";
import { useEffect, useLayoutEffect, useState } from "preact/hooks";
import type { PRRef } from "./api";
import { Icon, Logo, Spinner } from "./bits";
import { DiffPane } from "./diff";
import { Drawer } from "./drafts";
import { Help } from "./help";
import { hiddenPermissions } from "./hiding";
import { onKey } from "./keys";
import { inline } from "./markdown";
import { ModelChip } from "./model";
import { loadPrefs } from "./prefs";
import "./refs";
import {
  agent,
  anchorLabel,
  answered,
  connect,
  connection,
  drafts,
  key,
  loadError,
  pendingPermissions,
  pendingProposals,
  pr,
  prRef,
  reloadView,
  resetStores,
  staleHead,
  threads,
  workspace,
} from "./store";
import { SubmitDialog } from "./submit";
import { FileTree, FilterControl } from "./tree";
import { dismissToast, drawerOpen, helpOpen, nextWaiting, permissionTarget, proposalTarget, reloadLatest, resetUI, splitChosen, splitView, submitOpen, toasts, toggleSplit, wideEnough } from "./ui";

export const openCommand = (r: PRRef | null) => (r ? `lgtme open ${r.owner}/${r.repo}#${r.number}` : "lgtme open");

export function Gate({ title, children }: { title: string; children: ComponentChildren }) {
  return (
    <div class="gate">
      <div class="gate-card">
        <Logo size={28} />
        <h1>{title}</h1>
        {children}
      </div>
    </div>
  );
}

export function NoToken({ route }: { route: PRRef | null }) {
  return (
    <Gate title="Open this page from the terminal">
      <p>For your safety, LGTMe only accepts browsers it opened itself. Run this in a terminal and it will open {route ? "the pull request" : "LGTMe"} here:</p>
      <pre class="cmd">{openCommand(route)}</pre>
      <p class="muted">The link it opens works once. If this tab was restored or copied, run the command again.</p>
    </Gate>
  );
}

/** Shows a readable page instead of a blank one if rendering fails. */
export class ErrorBoundary extends Component<{ children: ComponentChildren; what?: string }, { error: string | null }> {
  state = { error: null as string | null };
  static getDerivedStateFromError(err: unknown) {
    return { error: err instanceof Error ? err.message : String(err) };
  }
  render() {
    if (!this.state.error) return this.props.children;
    return (
      <Gate title={`Something went wrong showing ${this.props.what ?? "this pull request"}`}>
        <p>Your drafts and threads are saved by LGTMe. Reload the page to continue.</p>
        <pre class="cmd">{this.state.error}</pre>
        <button class="btn primary" onClick={() => location.reload()}>
          Reload
        </button>
      </Gate>
    );
  }
}

export function PRPage({ route }: { route: PRRef }) {
  // Before paint: a new PR never shows the previous one's data, selection or panels.
  useLayoutEffect(() => {
    resetStores();
    resetUI();
    loadPrefs(route);
    prRef.value = route;
    return connect(route);
  }, [route.owner, route.repo, route.number]);
  useEffect(() => {
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const info = pr.value;
  useTitle();

  if (!info) {
    if (loadError.value)
      return (
        <Gate title="Couldn't open this pull request">
          <p>{loadError.value}</p>
          <p class="muted">
            Check the PR exists and that your GitHub login can see it, then run <code>{openCommand(route)}</code> again.
          </p>
          <a class="btn" href="#/" data-act="home">
            Back to home
          </a>
        </Gate>
      );
    return (
      <div class="boot">
        <Spinner /> {connection.value === "reconnecting" ? "Waiting for LGTMe…" : "Loading the pull request…"}
      </div>
    );
  }
  return (
    <div class="shell">
      <Header />
      <Banners />
      <div class="body">
        <FileTree />
        <DiffPane />
        <Drawer />
      </div>
      {submitOpen.value && <SubmitDialog />}
      {helpOpen.value && <Help />}
      <Toasts />
      <Announcer />
    </div>
  );
}

function Header() {
  const info = pr.value!;
  const nd = drafts.value.size;
  const pend = pendingProposals.value;
  const hperm = hiddenPermissions.value;
  const w = workspace.value;
  return (
    <header class="topbar">
      <a class="home-link" href="#/" title="Home: your PRs and recent ones" data-act="home">
        <Logo />
      </a>
      <h1 class="pr-title" title={info.title}>
        <span class="tt">{info.title}</span> <span class="num">#{info.number}</span>
      </h1>
      <span class="spacer" />
      {connection.value === "reconnecting" && (
        <span class="pill warn" role="status">
          <Spinner /> Reconnecting…
        </span>
      )}
      {w.state !== "ready" && (
        <span class={`pill ws st-${w.state}`} id="workspace-pill" title={w.message}>
          {w.state === "preparing" ? <Spinner /> : <span class="dot" />}
          {w.state === "preparing" ? "Preparing worktree…" : "Worktree error"}
        </span>
      )}
      <AgentPill />
      <ModelChip />
      <FilterControl compact />
      {pend.length + hperm.length > 0 && (
        <button
          class="btn sm accent"
          data-act="findings"
          title={hperm.length ? "Show the next finding or permission request (in a file you hide) that needs a decision" : "Show the next finding that needs a decision"}
          onClick={() => nextWaiting([...pend.map((p) => proposalTarget(key(p.id))), ...hperm.map((p) => permissionTarget(key(p.id)))])}
        >
          {[pend.length && `${pend.length} finding${pend.length === 1 ? "" : "s"}`, hperm.length && `${hperm.length} permission${hperm.length === 1 ? "" : "s"}`].filter(Boolean).join(" and ")} waiting
        </button>
      )}
      <button
        class={`btn sm view-btn ${splitView.value ? "on" : ""}`}
        data-act="split"
        aria-pressed={splitChosen.value}
        onClick={toggleSplit}
        title={wideEnough.value ? "Split view: old and new side by side (s)" : "Split view needs a wider window (s)"}
      >
        <Icon name="split" /> Split
      </button>
      <button class="icon-btn kbd-btn" onClick={() => (helpOpen.value = true)} aria-label="Keyboard shortcuts" title="Keyboard shortcuts (?)">
        ?
      </button>
      <button class="btn" onClick={() => (drawerOpen.value = !drawerOpen.value)} aria-expanded={drawerOpen.value} aria-controls="drawer" data-act="drafts">
        Drafts <span class="count">{nd}</span>
      </button>
      <button class="btn primary" onClick={() => (submitOpen.value = true)} data-act="open-submit">
        Submit review
      </button>
    </header>
  );
}

const MODES: Record<string, string> = { bypassPermissions: "doesn't ask", acceptEdits: "accepts edits", auto: "auto mode", plan: "plan mode", dontAsk: "doesn't ask" };

/** Where the agent works, and why it isn't your clone when it isn't. */
function folderNote(): string {
  const w = workspace.value;
  if (w.state !== "ready") return "";
  if (w.homeKind === "clone") return `Works in your clone: ${w.home}`;
  if (w.homeKind === "clean") return `Works in LGTMe's clean folder${w.message ? `, because ${w.message}` : ""}.`;
  return "";
}

function AgentPill() {
  const a = agent.value;
  const label = { idle: "idle", starting: "starting…", busy: "busy", error: "error" }[a.state] || a.state;
  const mode = a.permissionMode && a.permissionMode !== "default" ? MODES[a.permissionMode] || a.permissionMode : "";
  const title = [a.error, folderNote()].filter(Boolean).join("\n\n");
  return (
    <>
      <span class={`pill agent st-${a.state}`} title={title || undefined} id="agent-pill">
        {a.state === "busy" || a.state === "starting" ? <Spinner /> : <span class="dot" />}
        Agent: {a.name || "none"} · {label}
      </span>
      {mode && (
        <span class="mode" id="agent-mode" tabIndex={0} title={`From your ${a.name || "agent"} settings: actions run without asking. Set LGTME_ALWAYS_ASK=1 to make LGTMe ask.`}>
          {mode}
        </span>
      )}
    </>
  );
}

function Banners() {
  const st = staleHead.value;
  const err = loadError.value;
  const a = agent.value;
  const w = workspace.value;
  const [busy, setBusy] = useState(false);
  const retry = (f: () => Promise<void>) => async () => {
    setBusy(true);
    await f();
    setBusy(false);
  };
  return (
    <>
      {st && (
        <div class="banner info" role="status" data-banner="stale">
          <Icon name="warn" /> <b>This PR has new commits.</b> <span>Reload to review the latest; your drafts stay (check any marked outdated).</span>
          <button class="btn sm" data-act="reload-latest" disabled={busy} onClick={retry(reloadLatest)}>
            Reload
          </button>
        </div>
      )}
      {err && (
        <div class="banner danger" role="alert" data-banner="refresh">
          <Icon name="warn" /> <b>Couldn't refresh this pull request.</b> <span>{err} You're seeing what was loaded before.</span>
          <button class="btn sm" disabled={busy} onClick={retry(reloadView)}>
            Try again
          </button>
        </div>
      )}
      {w.state === "error" && (
        <div class="banner danger" role="alert" data-banner="workspace">
          <Icon name="warn" /> <b>Couldn't prepare the PR's worktree, so the AI can't read its code yet.</b> <span>{w.message ? inline(w.message) : null}</span>
          <button class="btn sm" disabled={busy} onClick={retry(reloadView)}>
            Try again
          </button>
          <span class="muted">If it keeps failing, the details are in the log under ~/.lgtme/logs.</span>
        </div>
      )}
      {a.state === "error" && (
        <div class="banner danger" role="alert" data-banner="agent">
          <Icon name="warn" /> <b>The agent can't answer right now.</b> <span>{inline(a.error || "It stopped with an error.")}</span>
        </div>
      )}
    </>
  );
}

/** "Needs your permission" / "Answer ready" in the tab title, for when you're in another tab. */
function useTitle() {
  const info = pr.value;
  const perms = pendingPermissions.value.length;
  const n = answered.value.n;
  const [ready, setReady] = useState(false);
  useEffect(() => {
    if (n && document.hidden) setReady(true);
  }, [n]);
  useEffect(() => {
    const f = () => !document.hidden && setReady(false);
    document.addEventListener("visibilitychange", f);
    return () => document.removeEventListener("visibilitychange", f);
  }, []);
  useEffect(() => {
    const base = info ? `${info.title} · ${info.owner}/${info.repo}#${info.number} · LGTMe` : "LGTMe";
    document.title = (perms ? "(!) Needs your permission · " : ready ? "✓ Answer ready · " : "") + base;
  }, [info?.title, perms, ready]);
}

/** Tells screen readers when an answer is ready or the AI is waiting for you. */
function Announcer() {
  const [text, setText] = useState("");
  const a = answered.value;
  const perms = pendingPermissions.value;
  useEffect(() => {
    if (!a.n) return;
    const t = threads.value.get(a.threadId);
    setText(`The AI answered your question about ${t?.anchor ? anchorLabel(t.anchor) : "this PR"}.`);
  }, [a.n]);
  useEffect(() => {
    if (perms.length) setText(`The AI needs your permission to use ${perms[perms.length - 1].tool}.`);
  }, [perms.length]);
  return (
    <div class="sr" role="status" aria-live="polite" id="announcer">
      {text}
    </div>
  );
}

function Toasts() {
  return (
    <div class="toasts" aria-live="polite">
      {toasts.value.map((t) => (
        <div key={t.id} class={`toast ${t.kind}`} role={t.kind === "error" ? "alert" : "status"}>
          <span>{t.text}</span>
          {t.link && (
            <a href={t.link.href} target="_blank" rel="noopener noreferrer">
              {t.link.label} <Icon name="ext" />
            </a>
          )}
          {t.action && (
            <button
              class="btn sm"
              onClick={() => {
                dismissToast(t.id);
                t.action!.run();
              }}
            >
              {t.action.label}
            </button>
          )}
          <button class="icon-btn" onClick={() => dismissToast(t.id)} aria-label="Dismiss">
            <Icon name="x" />
          </button>
        </div>
      ))}
    </div>
  );
}
