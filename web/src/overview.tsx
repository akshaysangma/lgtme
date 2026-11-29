// The top of the scroll column: what the PR is (description), its design
// overview, the conversation about the whole PR, and a one-line hint until
// you've asked about any lines.
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { Icon } from "./bits";
import { Composer } from "./composer";
import { DesignButton, DesignPanel } from "./design";
import { Markdown } from "./markdown";
import { setThreadCollapsed } from "./prefs";
import { key, pr, prThreads, threads } from "./store";
import { ThreadView } from "./thread";
import { askNew } from "./ui";

export function Overview() {
  return (
    <>
      <Description />
      <DesignPanel />
      <PRConversation />
      <Hint />
    </>
  );
}

function Description() {
  const info = pr.value;
  const [open, setOpen] = useState(false);
  const [long, setLong] = useState(false);
  const md = useRef<HTMLDivElement>(null);
  const body = info?.body.replace(/<!--[\s\S]*?(-->|$)/g, "").trim() || "";
  useLayoutEffect(() => {
    const el = md.current;
    if (el) setLong(el.scrollHeight > el.clientHeight + 4 || open);
  }, [body]);
  if (!info) return null;
  return (
    <section class="pr-intro" aria-label="About this pull request">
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
        <span class="spacer" />
        <DesignButton />
        <a href={info.url} target="_blank" rel="noopener noreferrer" class="gh-link">
          View on GitHub <Icon name="ext" />
        </a>
      </div>
      {body ? (
        <div class={`pr-body ${open ? "open" : ""} ${long && !open ? "clipped" : ""}`}>
          <div class="pr-md" ref={md}>
            <Markdown text={body} />
          </div>
          {long && (
            <button class="link" data-act="description" onClick={() => setOpen(!open)} aria-expanded={open}>
              {open ? "Show less" : "Show the full description"}
            </button>
          )}
        </div>
      ) : (
        <p class="muted pr-body">No description.</p>
      )}
    </section>
  );
}

/** PR-level threads, or a box to start one. `a` without a selection lands here. */
function PRConversation() {
  const list = prThreads.value;
  useEffect(() => {
    const f = () => {
      const last = prThreads.value[prThreads.value.length - 1];
      if (last) setThreadCollapsed(key(last.id), false);
      setTimeout(() => {
        const ta = last ? document.getElementById(`reply-${key(last.id)}`) : document.getElementById("pr-ask");
        ta?.focus();
        ta?.scrollIntoView({ block: "nearest" });
      }, 0);
    };
    window.addEventListener("lgtme:ask-pr", f);
    return () => window.removeEventListener("lgtme:ask-pr", f);
  }, []);
  return (
    <div class="pr-conv">
      {list.map((t) => (
        <ThreadView key={key(t.id)} id={key(t.id)} />
      ))}
      {list.length === 0 && (
        <Composer
          id="ask|pr"
          compact
          class="pr-ask"
          inputId="pr-ask"
          label="Ask about this PR"
          placeholder="Ask AI about this PR…"
          sendLabel="Ask AI"
          head={<Icon name="ai" />}
          onSend={(text) => askNew(null, text)}
        />
      )}
    </div>
  );
}

function Hint() {
  for (const t of threads.value.values()) if (t.kind === "lines") return null;
  return (
    <p class="hint-line">
      Click a line number (or drag over several) to select lines, then <b>Ask AI</b> or <b>Comment</b>. Press <kbd>?</kbd> for shortcuts.
    </p>
  );
}
