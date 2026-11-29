// The agent pill in the header and the agent details it opens: the agent,
// its permission mode, folder, session and model, and the command that
// continues the PR's conversation in a terminal (Claude Code, OpenCode).
// Esc and outside clicks close the panel and focus returns to the pill.
import { signal } from "@preact/signals";
import { useLayoutEffect, useRef } from "preact/hooks";
import { api, ApiError } from "./api";
import { Icon, Spinner } from "./bits";
import { modelLabel } from "./model";
import { setTerminalMark } from "./prefs";
import { agent, answerRunning, latestMessage, prRef, workspace } from "./store";
import { toast, toastError } from "./ui";

export const agentMenuOpen = signal(false);

const MODES: Record<string, string> = { bypassPermissions: "doesn't ask", acceptEdits: "accepts edits", auto: "auto mode", plan: "plan mode", dontAsk: "doesn't ask" };

const STATES: Record<string, string> = { idle: "idle", starting: "starting…", busy: "busy", error: "error" };

/** Where the agent works, and why it isn't your clone when it isn't. */
function folderNote(): string {
  const w = workspace.value;
  if (w.state !== "ready") return "";
  if (w.homeKind === "clone") return `Works in your clone: ${w.home}`;
  if (w.homeKind === "clean") return `Works in LGTMe's clean folder${w.message ? `, because ${w.message}` : ""}.`;
  return "";
}

/** "HH:MM" in local time. */
export const clock = (ms: number) => {
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
};

export function AgentPill() {
  const a = agent.value;
  const btn = useRef<HTMLButtonElement>(null);
  const open = agentMenuOpen.value;
  const label = STATES[a.state] || a.state;
  const mode = a.permissionMode && a.permissionMode !== "default" ? MODES[a.permissionMode] || a.permissionMode : "";
  const title = [a.error, folderNote()].filter(Boolean).join("\n\n") || "Agent details";
  const close = (refocus: boolean) => {
    agentMenuOpen.value = false;
    if (refocus) btn.current?.focus();
  };
  return (
    <>
      <span class="model-wrap agent-wrap">
        <button
          ref={btn}
          class={`pill agent st-${a.state}`}
          title={title}
          id="agent-pill"
          aria-haspopup="dialog"
          aria-expanded={open}
          aria-controls={open ? "agent-menu" : undefined}
          onClick={() => (agentMenuOpen.value = !open)}
        >
          {a.state === "busy" || a.state === "starting" ? <Spinner /> : <span class="dot" />}
          Agent: {a.name || "none"} · {label}
        </button>
        {open && <AgentMenu onClose={close} />}
      </span>
      {mode && (
        <span class="mode" id="agent-mode" tabIndex={0} title={`From your ${a.name || "agent"} settings: actions run without asking. Set LGTME_ALWAYS_ASK=1 to make LGTMe ask.`}>
          {mode}
        </span>
      )}
    </>
  );
}

/** Copies text: the async clipboard, else a selection copy of the command shown. */
async function copyText(text: string, shown: HTMLElement | null): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    /* no clipboard permission: fall back to the selection */
  }
  if (!shown) return false;
  const sel = window.getSelection();
  const range = document.createRange();
  range.selectNodeContents(shown);
  sel?.removeAllRanges();
  sel?.addRange(range);
  try {
    return document.execCommand("copy");
  } catch {
    return false;
  }
}

function AgentMenu({ onClose }: { onClose: (refocus: boolean) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const cmdRef = useRef<HTMLElement>(null);
  const a = agent.value;
  const w = workspace.value;
  const busy = a.state === "busy" || a.state === "starting" || answerRunning.value;

  useLayoutEffect(() => {
    box.current?.focus();
    const down = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node) && !(e.target as Element).closest?.("#agent-pill")) onClose(false);
    };
    document.addEventListener("mousedown", down, true);
    return () => document.removeEventListener("mousedown", down, true);
  }, []);

  const onKeyDown = (e: KeyboardEvent) => {
    // Keys typed here never reach the page's shortcuts.
    e.stopPropagation();
    if (e.key === "Escape") {
      e.preventDefault();
      onClose(true);
    }
  };
  const onFocusOut = (e: FocusEvent) => {
    const to = e.relatedTarget as Node | null;
    if (to && box.current && !box.current.contains(to) && !(to as Element).closest?.("#agent-pill")) onClose(false);
  };

  const copy = async () => {
    const r = prRef.value;
    const cmd = a.resumeCommand;
    if (busy || !r || !cmd) return;
    // LGTMe first stops its own copy of the agent; it refuses while an answer
    // runs or waits (one may have started since the panel last rendered).
    try {
      agent.value = await api.continueInTerminal(r);
    } catch (e) {
      if (e instanceof ApiError && e.code === "busy") toast("Not copied: wait for the answer to finish.", "error");
      else toastError("Not copied")(e);
      return;
    }
    if (!(await copyText(cmd, cmdRef.current))) {
      toast("Couldn't copy the command. Select it and copy it yourself.", "error");
      return;
    }
    const at = latestMessage();
    if (at) setTerminalMark({ thread: at.thread, after: at.message, at: Date.now() });
    toast("Copied. Paste it in a terminal to continue this conversation there.");
  };

  const mode = !a.permissionMode ? "" : a.permissionMode === "default" ? "asks before actions" : MODES[a.permissionMode] || a.permissionMode;
  const folderKind = w.homeKind === "clone" ? "your clone" : w.homeKind === "clean" ? "LGTMe's clean folder" : "";
  const m = a.model;
  const canResume = a.name === "Claude Code" || a.name === "OpenCode";

  return (
    <div class="model-menu agent-menu" id="agent-menu" role="dialog" aria-label="Agent details" tabIndex={-1} ref={box} onKeyDown={onKeyDown} onFocusOut={onFocusOut}>
      <div class="mm-h">
        <b>Agent details</b>
        <span class="muted">{STATES[a.state] || a.state}</span>
      </div>
      <dl class="ad-list">
        <dt>Agent</dt>
        <dd data-field="agent">{a.name || "none"}</dd>
        <dt>Permissions</dt>
        <dd data-field="mode">{mode || <span class="muted">shown once a session is open</span>}</dd>
        <dt>Folder</dt>
        <dd data-field="folder">
          {w.home ? <code>{w.home}</code> : <span class="muted">{w.state === "ready" ? "unknown" : "being prepared…"}</span>}
          {folderKind && <span class="muted"> · {folderKind}</span>}
        </dd>
        <dt>Session</dt>
        <dd data-field="session">{a.sessionId ? <code>{a.sessionId}</code> : <span class="muted">none yet: it starts with your first question</span>}</dd>
        <dt>Model</dt>
        <dd data-field="model">
          {m ? modelLabel(m) : <span class="muted">unknown</span>}
          {m?.active && m.active !== m.model && <span class="muted"> · the session reports {m.active}</span>}
        </dd>
      </dl>
      {a.resumeCommand ? (
        <section class="ad-term" aria-label="Continue in terminal">
          <div class="ad-term-h">
            <b>Continue in terminal</b>
            <button
              class={`btn sm ${busy ? "is-disabled" : ""}`}
              data-act="copy-resume"
              aria-disabled={busy}
              title={busy ? "wait for the answer to finish" : "Copy the command"}
              onClick={() => void copy()}
            >
              <Icon name="copy" /> Copy
            </button>
          </div>
          <code class="ad-cmd" ref={cmdRef} id="resume-command">
            {a.resumeCommand}
          </code>
          <p class="mm-note">In the terminal, your agent's own rules apply.</p>
          <p class="mm-note">Changes in LGTMe's checkout can be lost when the PR updates; make real fixes in your own clone.</p>
        </section>
      ) : (
        canResume &&
        !a.sessionId && (
          <p class="mm-note" data-note="no-session">
            Ask a question first; then you can continue the conversation in a terminal.
          </p>
        )
      )}
    </div>
  );
}
