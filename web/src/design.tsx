// The design view: the agent's overview of the PR's program design (new and
// changed types, signatures, the call flow it touches), shown above the diff
// so the reviewer sees the shape of the change before its lines. Every item
// links to its lines in the diff.
import { Icon, Spinner } from "./bits";
import { inline } from "./markdown";
import { designCollapsed, setDesignCollapsed } from "./prefs";
import { anchorLabel, design, designThread, fileIndex, key, messagesOf, pr, threads } from "./store";
import type { Anchor, DesignItem, DesignKind, DesignReport, DesignStep, ID } from "./types";
import { jumpTo, prefillPRQuestion, requestDesign, showThread } from "./ui";

const GROUPS: [DesignKind, string][] = [
  ["type", "Types"],
  ["interface", "Interfaces"],
  ["function", "Functions"],
  ["config", "Config"],
  ["flow", "Flow"],
  ["other", "Other"],
];

const short = (sha: string) => sha.slice(0, 7);

/** Where an item or step links to: its line, or its file when the line isn't in the diff. */
const target = (a: Anchor, unanchored?: boolean): Anchor => (unanchored ? { path: a.path, fileLevel: true } : a);

/** The latest design request: running, finished without a new overview, or nothing to say. */
function request(r: DesignReport | null) {
  const t = designThread.value;
  if (!t) return null;
  const first = messagesOf(t.id).value.find((m) => m.role === "agent");
  const running = !first || first.status === "queued" || first.status === "streaming";
  // The report came from this request or a later thread: nothing to add.
  const order = [...threads.value.keys()];
  const answered = !!r && r.threadId !== undefined && order.indexOf(key(r.threadId)) >= order.indexOf(key(t.id));
  return { id: t.id, running, queued: first?.status === "queued", missing: !running && !answered, error: first?.status === "error" ? first.error : undefined };
}

/** "Explain the design": shown in the PR header until there is an overview or a request. */
export function DesignButton() {
  if (design.value || designThread.value) return null;
  return (
    <button
      class="btn sm accent"
      data-act="design"
      onClick={() => requestDesign()}
      title="Ask the AI for the shape of this change: new and changed types, signatures and the call flow, each linked to its lines"
    >
      <Icon name="design" /> Explain the design
    </button>
  );
}

export function DesignPanel() {
  const r = design.value;
  const req = request(r);
  if (!r && !req) return null;
  const info = pr.value;
  const outdated = !!r && !!info && r.headSha !== info.headSha;
  const collapsed = designCollapsed();
  const items = r?.items || [];
  const flow = r?.flow || [];
  const concerns = r?.concerns || [];
  const conversation = (id: ID) => (
    <button class="link" data-act="design-thread" onClick={() => showThread(id)}>
      Show the conversation
    </button>
  );

  return (
    <section class={`design-panel ${outdated ? "outdated" : ""}`} id="design" aria-label="Design of this PR">
      <div class="dp-h">
        <button class="dp-toggle" onClick={() => setDesignCollapsed(!collapsed)} aria-expanded={!collapsed} aria-controls="design-body">
          <Icon name="design" />
          <b>Design</b>
          {r && !collapsed && <span class="muted">{items.length === 1 ? "1 declaration" : `${items.length} declarations`}</span>}
          {r && collapsed && <span class="dp-sum">{r.summary}</span>}
        </button>
        {req?.running && (
          <span class="badge busy" data-flag="design-running">
            <Spinner /> {req.queued ? "queued" : "reading the code"}
          </span>
        )}
        {outdated && (
          <span class="tag warn" data-flag="outdated" title={`Written for ${short(r!.headSha)}; the PR is now at ${short(info!.headSha)}`}>
            outdated
          </span>
        )}
        <span class="spacer" />
        {r && !req?.running && (
          <button class={`btn sm ${outdated ? "accent" : "ghost"}`} data-act="design-refresh" onClick={() => requestDesign()} title="Ask the AI to describe the design again, for the current code">
            Refresh
          </button>
        )}
        <button class="icon-btn dp-chev" onClick={() => setDesignCollapsed(!collapsed)} aria-label={collapsed ? "Expand the design" : "Collapse the design"} aria-expanded={!collapsed}>
          <Icon name="chev" />
        </button>
      </div>
      {!collapsed && (
        <div class="dp-body" id="design-body">
          {req?.running && !r && (
            <p class="dp-note" role="status">
              The AI is reading the code to describe the design: the types, signatures and call flow this PR adds or changes. {conversation(req.id)}
            </p>
          )}
          {req?.missing && (
            <p class="dp-note warn" role="status" data-flag="design-missing">
              <Icon name="warn" /> {req.error ? `The design request failed: ${req.error}` : "The AI finished without sending a design overview."}{" "}
              <button class="link" data-act="design-retry" onClick={() => requestDesign()}>
                Try again
              </button>{" "}
              · {conversation(req.id)}
            </p>
          )}
          {r && (
            <>
              {outdated && (
                <p class="dp-note warn">
                  Written for {short(r.headSha)}; the PR has new commits since. Lines may have moved.{" "}
                  {!req?.running && (
                    <button class="link" onClick={() => requestDesign()}>
                      Refresh it
                    </button>
                  )}
                </p>
              )}
              <p class="dp-summary">{inline(r.summary)}</p>
              {GROUPS.map(([kind, title]) => {
                const list = items.filter((it) => it.kind === kind);
                return list.length ? <Group key={kind} title={title} items={list} /> : null;
              })}
              {flow.length > 0 && <Flow steps={flow} />}
              {concerns.length > 0 && (
                <div class="dg concerns">
                  <h4>Design concerns</h4>
                  <ul>
                    {concerns.map((c, i) => (
                      <li key={i} data-concern={i}>
                        <span class="dc-t">{inline(c)}</span>
                        <button
                          class="link"
                          data-act="ask-concern"
                          onClick={() => prefillPRQuestion(`About the design concern "${c}": is it a real problem in this PR, and what would you change?`, r.threadId)}
                        >
                          Ask about this
                        </button>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              <p class="dp-foot">
                Described by the AI from the code at {short(r.headSha)}. It explains the change; it doesn't vouch for it.
                {r.threadId !== undefined && threads.value.has(key(r.threadId)) && <> {conversation(r.threadId)}</>}
              </p>
            </>
          )}
        </div>
      )}
    </section>
  );
}

function Group({ title, items }: { title: string; items: DesignItem[] }) {
  return (
    <div class="dg">
      <h4>
        {title} <span class="n">{items.length}</span>
      </h4>
      <ul class="dg-items">
        {items.map((it, i) => (
          <li key={i} class="di" data-design-item={it.name}>
            <div class="di-h">
              <span class={`chg chg-${it.change}`}>{it.change}</span>
              <button class="di-name" data-act="design-item" onClick={() => jumpTo(target(it.anchor, it.unanchored))} title="Show in the diff">
                {it.name}
              </button>
              <Where a={it.anchor} unanchored={it.unanchored} />
            </div>
            {it.signature && <code class="di-sig">{it.signature}</code>}
            {it.note && <div class="di-note">{inline(it.note)}</div>}
          </li>
        ))}
      </ul>
    </div>
  );
}

function Flow({ steps }: { steps: DesignStep[] }) {
  return (
    <div class="dg">
      <h4>Call flow</h4>
      <ol class="dflow">
        {steps.map((s, i) => (
          <li key={i} data-step={i}>
            <span class="df-t">{inline(s.label)}</span> {s.anchor && <Where a={s.anchor} unanchored={s.unanchored} />}
          </li>
        ))}
      </ol>
    </div>
  );
}

/** A place in the code: a link into the diff when the file is in the PR, else plain text. */
function Where({ a, unanchored }: { a: Anchor; unanchored?: boolean }) {
  const inPR = fileIndex.value.has(a.path);
  const label = inPR ? anchorLabel(a) : `${a.path}${a.line ? `:${a.line}` : ""}`;
  if (!inPR) {
    return (
      <span class="loc" title="Not in this PR's diff">
        {label}
      </span>
    );
  }
  return (
    <button
      class="loc link"
      data-act="design-loc"
      onClick={() => jumpTo(target(a, unanchored))}
      title={unanchored && !a.fileLevel ? "That line isn't in the diff; shows the file" : "Show in the diff"}
    >
      {label}
      {unanchored && !a.fileLevel && <span class="muted"> · outside the diff</span>}
    </button>
  );
}
