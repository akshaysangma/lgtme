// The home page (/#/): open a pasted PR, the PRs waiting for your review,
// your own, the ones opened in LGTMe before, and the agent. Keys: / paste, j/k or ↑/↓
// move, Enter opens, r refreshes.
import { signal } from "@preact/signals";
import type { ComponentChildren } from "preact";
import { useEffect, useLayoutEffect, useState } from "preact/hooks";
import { modeText } from "./agentinfo";
import { api, ApiError } from "./api";
import { Icon, Logo, Spinner } from "./bits";
import { modelName } from "./model";
import type { AgentOverview, HomeLists, PRSummary, RecentPR } from "./types";

// Module state survives leaving the page, so coming back from a PR shows the
// lists at once while they refresh quietly.
const lists = signal<HomeLists | null>(null);
const listsError = signal<string | null>(null);
const recent = signal<RecentPR[] | null>(null);
const recentError = signal<string | null>(null);
const refreshing = signal(false);
const agentInfo = signal<AgentOverview | null>(null);
const now = signal(Date.now());
/** The PR last opened from here: its row gets focus when you come back. */
let lastOpened = "";

const STALE_MS = 60_000;
const enc = encodeURIComponent;
const keyOf = (o: string, r: string, n: number) => `${o}/${r}/${n}`.toLowerCase();
export const prHash = (o: string, r: string, n: number) => `#/pr/${enc(o.toLowerCase())}/${enc(r.toLowerCase())}/${n}`;
const msgOf = (e: unknown) => (e instanceof ApiError ? e.message : String(e));

async function loadLists(refresh: boolean): Promise<HomeLists | null> {
  if (refresh) refreshing.value = true;
  try {
    const h = await api.home(refresh);
    lists.value = h;
    listsError.value = null;
    return h;
  } catch (e) {
    // Keep what's shown; say why it couldn't be updated.
    if (lists.value) lists.value = { ...lists.value, error: { code: e instanceof ApiError ? e.code : "network", message: msgOf(e) } };
    else listsError.value = msgOf(e);
    return null;
  } finally {
    if (refresh) refreshing.value = false;
  }
}

async function loadRecent() {
  try {
    recent.value = (await api.recent()) ?? [];
    recentError.value = null;
  } catch (e) {
    if (!recent.value) recentError.value = msgOf(e);
  }
}

async function loadAgent() {
  try {
    agentInfo.value = await api.agent();
  } catch {
    /* the card stays hidden */
  }
}

function refreshAll() {
  if (refreshing.value) return;
  loadRecent();
  loadLists(true);
}

/** "5m ago", "3h ago", "2d ago", or a date. */
export function ago(iso: string, at = now.value): string {
  const t = Date.parse(iso);
  if (!t) return "";
  const m = Math.floor(Math.max(0, at - t) / 60_000);
  if (m < 1) return "just now";
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  const d = Math.floor(h / 24);
  if (d < 30) return `${d}d ago`;
  const date = new Date(t);
  return date.toLocaleDateString(undefined, { month: "short", day: "numeric", ...(date.getFullYear() !== new Date(at).getFullYear() ? { year: "numeric" } : {}) });
}

const rows = () => [...document.querySelectorAll<HTMLElement>(".hrow")];
const pasteBox = () => document.getElementById("paste") as HTMLInputElement | null;

function onKey(e: KeyboardEvent) {
  if (e.altKey || e.metaKey || e.ctrlKey || e.defaultPrevented) return;
  const t = e.target as HTMLElement | null;
  const rs = rows();
  if (t?.closest?.("input, textarea, select")) {
    if (e.key === "Escape") t.blur();
    else if (e.key === "ArrowDown" && rs.length && t.tagName !== "SELECT") rs[0].focus();
    else return;
    e.preventDefault();
    return;
  }
  const i = rs.indexOf(document.activeElement as HTMLElement);
  switch (e.key) {
    case "/":
      pasteBox()?.focus();
      break;
    case "j":
    case "ArrowDown":
      rs[i < 0 ? 0 : Math.min(i + 1, rs.length - 1)]?.focus();
      break;
    case "k":
    case "ArrowUp":
      if (i > 0) rs[i - 1].focus();
      else if (i < 0) rs[0]?.focus();
      else if (e.key === "ArrowUp") pasteBox()?.focus();
      break;
    case "r":
      refreshAll();
      break;
    default:
      return;
  }
  e.preventDefault();
}

export function Home() {
  // A layout effect, as for the PR page's keys (app.tsx).
  useLayoutEffect(() => {
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  useEffect(() => {
    document.title = "LGTMe";
    loadRecent();
    loadAgent();
    loadLists(false).then((h) => h?.stale && !h.error && loadLists(true));
    const tick = setInterval(() => (now.value = Date.now()), 30_000);
    // Back to the tab after a while: refresh quietly.
    const onVisible = () => {
      const l = lists.value;
      if (!document.hidden && l && Date.now() - Date.parse(l.fetchedAt) > STALE_MS) refreshAll();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      clearInterval(tick);
    };
  }, []);
  // Coming back from a PR: focus its row once it's there (after the key
  // handler above is in place, so keys pressed on the row work).
  useEffect(() => {
    if (!lastOpened || (document.activeElement && document.activeElement !== document.body)) return;
    const el = document.querySelector<HTMLElement>(`.hrow[data-pr="${CSS.escape(lastOpened)}"]`);
    if (el) {
      lastOpened = "";
      el.focus();
    }
  });

  const l = lists.value;
  const byKey = new Map((recent.value ?? []).map((r) => [keyOf(r.owner, r.repo, r.number), r]));
  return (
    <div class="home">
      <header class="topbar">
        <Logo />
        <span class="spacer" />
        {refreshing.value && (
          <span class="pill" role="status">
            <Spinner /> Refreshing…
          </span>
        )}
        {l && !refreshing.value && (
          <span class="muted sm" id="home-updated" title={new Date(l.fetchedAt).toLocaleString()}>
            From GitHub {ago(l.fetchedAt)}
          </span>
        )}
        {l?.viewer && (
          <span class="pill" title="Your GitHub login">
            @{l.viewer}
          </span>
        )}
        <button class="btn sm" data-act="refresh" onClick={refreshAll} disabled={refreshing.value} title="Refresh the lists (r)">
          Refresh
        </button>
      </header>
      <main class="home-main">
        <div class="home-col">
          <PasteBox />
          {l?.error && (
            <div class="alert warning" role="alert" data-home-alert>
              <Icon name="warn" /> <b>Couldn't refresh from GitHub.</b> <span>{l.error.message}</span>
              <span>Showing the lists from {ago(l.fetchedAt)}.</span>
            </div>
          )}
          <AgentCard />
          <Section id="requested" title="Review requested from you" count={l?.requested?.length}>
            <GitHubList items={l?.requested} byKey={byKey} empty="Nothing is waiting for your review." />
          </Section>
          <Section id="mine" title="Your pull requests" count={l?.mine?.length}>
            <GitHubList items={l?.mine} byKey={byKey} empty="You have no open pull requests." />
          </Section>
          <Section id="recent" title="Recent in LGTMe" count={recent.value?.length}>
            <RecentList />
          </Section>
          <p class="hint-line">
            <kbd>/</kbd> paste a PR · <kbd>j</kbd> <kbd>k</kbd> or <kbd>↑</kbd> <kbd>↓</kbd> move · <kbd>Enter</kbd> open · <kbd>r</kbd> refresh
          </p>
        </div>
      </main>
    </div>
  );
}

/** The agent LGTMe runs, its permission mode (chosen here, and as it reported it) and the default model. */
function AgentCard() {
  const a = agentInfo.value;
  const [other, setOther] = useState("");
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState<{ text: string; err?: boolean } | null>(null);
  if (!a) return null;
  const m = a.model;
  const change = async (req: () => Promise<AgentOverview>, done: string, failed: string) => {
    setBusy(true);
    try {
      agentInfo.value = await req();
      setNote({ text: done });
      return true;
    } catch (e) {
      setNote({ text: `${failed}: ${msgOf(e)}`, err: true });
      return false;
    } finally {
      setBusy(false);
    }
  };
  const save = async (model: string) => {
    if (await change(() => api.setDefaultModel(model), "Saved as your default model.", "Couldn't change the default model")) setOther("");
  };
  const avail = m.available || [];
  const options = [{ id: "", label: `Agent default${m.agentDefault ? ` (${modelName(m, m.agentDefault)})` : ""}` }];
  if (m.default && !avail.some((x) => x.id === m.default)) options.push({ id: m.default, label: m.default });
  for (const x of avail) options.push({ id: x.id, label: x.name || x.id });
  return (
    <Section id="agent" title="Agent">
      <dl class="agent-card">
        <dt>
          <label for="agent-choice">Agent</label>
        </dt>
        <dd data-field="agent">
          <select
            id="agent-choice"
            value={a.id}
            disabled={busy || a.fixed}
            onChange={(e) => void change(() => api.chooseAgent((e.target as HTMLSelectElement).value), "Your next questions use this agent.", "Couldn't change the agent")}
          >
            {a.agents.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name}
              </option>
            ))}
          </select>
          {a.fixed && <span class="muted">LGTME_AGENT sets it while LGTMe runs.</span>}
        </dd>
        <dt>
          <label for="mode-choice">Permissions</label>
        </dt>
        <dd data-field="mode">
          {a.modes && a.modes.length > 0 ? (
            <select
              id="mode-choice"
              value={a.modeChoice || ""}
              disabled={busy}
              onChange={(e) => void change(() => api.chooseMode((e.target as HTMLSelectElement).value), "Your next questions use this mode.", "Couldn't change the mode")}
            >
              <option value="">Your {a.name} settings</option>
              {a.modes.map((x) => (
                <option key={x} value={x}>
                  {modeText(x)}
                </option>
              ))}
            </select>
          ) : (
            <span class="muted">set in your {a.name} config</span>
          )}
          <span class="muted" data-reported>
            {a.permissionMode ? `${modeText(a.permissionMode)} · as ${a.name} reports it` : `shown once ${a.name} reports it, after your first question`}
          </span>
        </dd>
        <dt>
          <label for="default-model">Default model</label>
        </dt>
        <dd data-field="model">
          <select id="default-model" value={m.default} disabled={busy} onChange={(e) => void save((e.target as HTMLSelectElement).value)}>
            {options.map((o) => (
              <option key={o.id || "(default)"} value={o.id}>
                {o.label}
              </option>
            ))}
          </select>
          {m.custom && (
            <form
              class="agent-other"
              onSubmit={(e) => {
                e.preventDefault();
                const v = other.trim();
                if (v) void save(v);
              }}
            >
              <input aria-label="Other model" value={other} placeholder="Other model name" autoComplete="off" spellcheck={false} onInput={(e) => setOther((e.target as HTMLInputElement).value)} />
              <button class="btn sm" type="submit" disabled={busy || !other.trim()} data-act="default-model-other">
                Use
              </button>
            </form>
          )}
          {m.env && <span class="muted">LGTME_AGENT_MODEL={m.env} replaces it while it's set.</span>}
          {note && (
            <span class={note.err ? "paste-err" : "muted"} role={note.err ? "alert" : "status"} data-note="agent">
              {note.text}
            </span>
          )}
        </dd>
      </dl>
    </Section>
  );
}

function PasteBox() {
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const submit = async (e: Event) => {
    e.preventDefault();
    const v = value.trim();
    if (!v || busy) return;
    setBusy(true);
    setErr(null);
    try {
      const r = await api.open(v);
      lastOpened = keyOf(r.owner, r.repo, r.number);
      location.hash = prHash(r.owner, r.repo, r.number);
    } catch (x) {
      setErr(msgOf(x));
      setBusy(false);
    }
  };
  return (
    <form class="paste" onSubmit={submit}>
      <label class="paste-l" for="paste">
        Open a pull request
      </label>
      <div class={`paste-box ${err ? "bad" : ""}`}>
        <input
          id="paste"
          type="text"
          autocomplete="off"
          spellcheck={false}
          placeholder="owner/repo#123 or https://github.com/owner/repo/pull/123"
          value={value}
          aria-invalid={!!err}
          aria-describedby={err ? "paste-err" : undefined}
          onInput={(e) => {
            setValue((e.target as HTMLInputElement).value);
            setErr(null);
          }}
        />
        <kbd aria-hidden="true">/</kbd>
        <button class="btn primary" type="submit" disabled={busy || !value.trim()} data-act="open">
          {busy ? (
            <>
              <Spinner /> Opening…
            </>
          ) : (
            "Open"
          )}
        </button>
      </div>
      {err && (
        <p class="paste-err" id="paste-err" role="alert">
          <Icon name="warn" /> {err}
        </p>
      )}
    </form>
  );
}

function Section({ id, title, count, children }: { id: string; title: string; count?: number; children: ComponentChildren }) {
  return (
    <section class="hsec" id={id} aria-labelledby={`${id}-h`}>
      <h2 class="hsec-h" id={`${id}-h`}>
        {title}
        {count ? <span class="n">{count}</span> : null}
      </h2>
      {children}
    </section>
  );
}

function Msg({ error, children }: { error?: boolean; children: ComponentChildren }) {
  return (
    <div class={`hsec-msg ${error ? "err" : ""}`} role={error ? "alert" : undefined}>
      {children}
    </div>
  );
}

function GitHubList({ items, byKey, empty }: { items: PRSummary[] | null | undefined; byKey: Map<string, RecentPR>; empty: string }) {
  if (items === undefined) {
    if (listsError.value)
      return (
        <Msg error>
          <Icon name="warn" /> <span>{listsError.value}</span>
          <button class="btn sm" onClick={() => loadLists(true)} disabled={refreshing.value}>
            Try again
          </button>
        </Msg>
      );
    return (
      <Msg>
        <Spinner /> Loading from GitHub…
      </Msg>
    );
  }
  if (!items?.length) return <Msg>{empty}</Msg>;
  return (
    <ul class="hlist">
      {items.map((p) => {
        const mine = byKey.get(keyOf(p.owner, p.repo, p.number));
        return (
          <Row key={keyOf(p.owner, p.repo, p.number)} owner={p.owner} repo={p.repo} number={p.number} title={p.title} author={p.author} at={p.updatedAt} atLabel="Updated">
            {p.isDraft && <span class="tag">draft PR</span>}
            {p.viaTeam && (
              <span class="tag" title="Requested from a team you're in">
                team
              </span>
            )}
            <Local r={mine} />
          </Row>
        );
      })}
    </ul>
  );
}

function RecentList() {
  const rs = recent.value;
  if (!rs) {
    if (recentError.value)
      return (
        <Msg error>
          <Icon name="warn" /> <span>{recentError.value}</span>
        </Msg>
      );
    return (
      <Msg>
        <Spinner /> Loading…
      </Msg>
    );
  }
  if (!rs.length) return <Msg>Pull requests you open in LGTMe show up here.</Msg>;
  return (
    <ul class="hlist">
      {rs.map((r) => (
        <Row key={keyOf(r.owner, r.repo, r.number)} owner={r.owner} repo={r.repo} number={r.number} title={r.title} author={r.author} at={r.openedAt} atLabel="You opened it">
          {r.isDraft && <span class="tag">draft PR</span>}
          {(r.state === "MERGED" || r.state === "CLOSED") && <span class={`tag st-${r.state.toLowerCase()}`}>{r.state.toLowerCase()}</span>}
          <Local r={r} />
        </Row>
      ))}
    </ul>
  );
}

/** What LGTMe holds for a PR: your unsent drafts and AI threads. */
function Local({ r }: { r?: RecentPR }) {
  if (!r) return null;
  return (
    <>
      {r.drafts > 0 && (
        <span class="tag accent" data-drafts={r.drafts} title={`${r.drafts} review comment${r.drafts === 1 ? "" : "s"} you haven't submitted`}>
          <Icon name="comment" /> {r.drafts} draft{r.drafts === 1 ? "" : "s"}
        </span>
      )}
      {r.threads > 0 && (
        <span class="hrow-threads" title={`${r.threads} AI thread${r.threads === 1 ? "" : "s"}`}>
          <Icon name="ai" /> {r.threads}
        </span>
      )}
    </>
  );
}

function Row(p: { owner: string; repo: string; number: number; title: string; author: string; at: string; atLabel: string; children?: ComponentChildren }) {
  const k = keyOf(p.owner, p.repo, p.number);
  return (
    <li>
      <a class="hrow" href={prHash(p.owner, p.repo, p.number)} data-pr={k} onClick={() => (lastOpened = k)}>
        <span class="hrow-ref">
          {p.owner}/{p.repo}
          <span class="hrow-num">#{p.number}</span>
        </span>
        <span class="hrow-title">{p.title || <span class="muted">Title loads when you open it</span>}</span>
        <span class="hrow-tags">{p.children}</span>
        <span class="hrow-author">{p.author}</span>
        <time class="hrow-time" dateTime={p.at} title={`${p.atLabel} ${new Date(p.at).toLocaleString()}`}>
          {ago(p.at)}
        </time>
      </a>
    </li>
  );
}
