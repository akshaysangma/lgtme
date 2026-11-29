// The drafts drawer: every pending review comment, editable before submitting.
import { useEffect, useRef, useState } from "preact/hooks";
import { Icon, SourceChip } from "./bits";
import { restoreFocus } from "./dialog";
import { SuggestionEditor } from "./suggestion";
import { anchorLabel, deleteDraft, key, locate, patchDraft, pendingProposals, sortedDrafts } from "./store";
import type { Draft, Severity } from "./types";
import { drawerOpen, focusDraft, jumpTo, proposalTarget, SEVERITIES, showWaiting, submitOpen, toastError } from "./ui";

export function Drawer() {
  const open = drawerOpen.value;
  const list = sortedDrafts.value;
  const pend = pendingProposals.value;
  const head = useRef<HTMLHeadingElement>(null);
  const opener = useRef<Element | null>(null);
  useEffect(() => {
    if (open) {
      opener.current = document.activeElement;
      // Move focus in (unless a draft is about to take it), so Tab and Esc work from the keyboard.
      // preventScroll: the drawer is still sliding in, and focusing it would scroll the page sideways.
      if (!focusDraft.value) head.current?.focus({ preventScroll: true });
    } else if (opener.current) {
      if (document.activeElement === document.body || document.getElementById("drawer")?.contains(document.activeElement)) restoreFocus(opener.current);
      opener.current = null;
    }
  }, [open]);
  return (
    <aside class={`drawer ${open ? "open" : ""}`} id="drawer" aria-labelledby="drawer-title" aria-hidden={open ? undefined : "true"} inert={!open}>
      <div class="drawer-h">
        <h2 id="drawer-title" tabIndex={-1} ref={head}>
          Review drafts
        </h2>
        <span class="spacer" />
        <button class="icon-btn" onClick={() => (drawerOpen.value = false)} aria-label="Close drafts" title="Close (d)">
          <Icon name="x" />
        </button>
      </div>
      <div class="drafts-list">
        {pend.length > 0 && (
          <div class="pend-note">
            <Icon name="ai" /> {pend.length} finding{pend.length === 1 ? " is" : "s are"} waiting for a decision.
            <button
              class="link"
              onClick={() => {
                drawerOpen.value = false;
                void showWaiting(proposalTarget(key(pend[0].id)));
              }}
            >
              Show
            </button>
          </div>
        )}
        {list.length ? (
          list.map((d) => <DraftItem key={key(d.id)} d={d} />)
        ) : (
          <div class="empty">
            No drafts yet.
            <br />
            Add an AI finding to drafts, or select lines and press <kbd>c</kbd> to write your own.
          </div>
        )}
      </div>
      <div class="drawer-f">
        <span class="muted">Saved on this machine until you submit.</span>
        <span class="spacer" />
        <button
          class="btn primary"
          onClick={() => {
            drawerOpen.value = false;
            submitOpen.value = true;
          }}
        >
          Submit review…
        </button>
      </div>
    </aside>
  );
}

const SAVE_AFTER = 1200;

function DraftItem({ d }: { d: Draft }) {
  const id = key(d.id);
  const [text, setText] = useState(d.body);
  const [emptyNote, setEmptyNote] = useState(false);
  const saved = useRef(d.body);
  const timer = useRef(0);
  const latest = useRef(d.body);
  const ta = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    // Take server updates unless the user is mid-edit.
    if (document.activeElement !== ta.current) {
      setText(d.body);
      latest.current = d.body;
      saved.current = d.body;
    }
  }, [d.body]);

  const save = async (body: string, keepalive = false) => {
    clearTimeout(timer.current);
    timer.current = 0;
    if (body === saved.current) return;
    if (!body.trim()) return; // an empty comment can't be saved; see onBlur
    saved.current = body;
    try {
      await patchDraft(d.id, { body }, keepalive);
    } catch (err) {
      saved.current = "";
      toastError("Couldn't save the draft")(err);
    }
  };

  // A pending save isn't lost when the drawer re-renders, the draft unmounts or the page goes away.
  useEffect(() => {
    const flush = () => timer.current && save(latest.current, true);
    window.addEventListener("pagehide", flush);
    return () => {
      window.removeEventListener("pagehide", flush);
      flush();
    };
  }, []);

  const target = focusDraft.value;
  useEffect(() => {
    if (target === id && drawerOpen.value) {
      focusDraft.value = null;
      setTimeout(() => {
        ta.current?.scrollIntoView({ block: "center" });
        ta.current?.focus();
      }, 200);
    }
  }, [target]);

  const setSev = async (severity: Severity) => {
    try {
      await patchDraft(d.id, { severity });
    } catch (err) {
      toastError("Couldn't change the severity")(err);
    }
  };
  const remove = () => deleteDraft(d.id).catch(toastError("Couldn't delete the draft"));
  const inDiff = !!locate(d.anchor);
  return (
    <div class={`draft ${!inDiff || d.outdated ? "warn" : ""}`} data-draft-item={id}>
      <div class="draft-h">
        <select value={d.severity} aria-label="Severity" onChange={(e) => setSev((e.target as HTMLSelectElement).value as Severity)}>
          {SEVERITIES.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </select>
        <button
          class="loc link"
          title="Show in the diff"
          onClick={() => {
            drawerOpen.value = false;
            jumpTo(d.anchor);
          }}
        >
          {anchorLabel(d.anchor)}
        </button>
        <span class="spacer" />
        <SourceChip d={d} />
        <button class="icon-btn" data-act="delete" onClick={remove} aria-label="Delete draft" title="Delete">
          <Icon name="trash" />
        </button>
      </div>
      <textarea
        ref={ta}
        value={text}
        aria-label={`Draft comment on ${anchorLabel(d.anchor, true)}`}
        onInput={(e) => {
          const v = (e.target as HTMLTextAreaElement).value;
          setText(v);
          latest.current = v;
          setEmptyNote(false);
          clearTimeout(timer.current);
          timer.current = window.setTimeout(() => save(v), SAVE_AFTER);
        }}
        onBlur={(e) => {
          const v = (e.target as HTMLTextAreaElement).value;
          if (!v.trim()) {
            // An empty comment isn't saved: put the saved text back and say so.
            clearTimeout(timer.current);
            timer.current = 0;
            setText(saved.current);
            latest.current = saved.current;
            setEmptyNote(true);
            return;
          }
          save(v);
        }}
      />
      <DraftSuggestion d={d} />
      {emptyNote && (
        <div class="draft-note" role="status" data-note="empty">
          <Icon name="warn" /> A comment can't be empty, so the saved text is back.{" "}
          <button class="link" data-act="delete-empty" onClick={remove}>
            Delete this draft
          </button>
        </div>
      )}
      {d.outdated ? (
        <div class="draft-note">
          <Icon name="warn" /> The code changed since this was written. Check it still applies.
        </div>
      ) : !inDiff ? (
        <div class="draft-note">
          <Icon name="warn" /> This line isn't in the diff, so GitHub can't attach the comment to it. It goes in the review body instead.
        </div>
      ) : null}
    </div>
  );
}

/** A draft's suggested change, saved as you type like the comment. Emptying it posts the comment without one. */
function DraftSuggestion({ d }: { d: Draft }) {
  const [had] = useState(!!d.suggestion);
  const [text, setText] = useState(d.suggestion || "");
  const saved = useRef(d.suggestion || "");
  const latest = useRef(text);
  const typing = useRef(false);
  const timer = useRef(0);

  useEffect(() => {
    if (!typing.current) {
      setText(d.suggestion || "");
      latest.current = saved.current = d.suggestion || "";
    }
  }, [d.suggestion]);

  const save = async (v: string, keepalive = false) => {
    clearTimeout(timer.current);
    timer.current = 0;
    if (v === saved.current) return;
    saved.current = v;
    try {
      await patchDraft(d.id, { suggestion: v }, keepalive);
    } catch (err) {
      saved.current = "\0"; // unknown: the next change saves again
      toastError("Couldn't save the suggested change")(err);
    }
  };
  useEffect(() => {
    const flush = () => timer.current && save(latest.current, true);
    window.addEventListener("pagehide", flush);
    return () => {
      window.removeEventListener("pagehide", flush);
      flush();
    };
  }, []);

  if (!had && !d.suggestion) return null;
  return (
    <SuggestionEditor
      anchor={d.anchor}
      value={text}
      onInput={(v) => {
        typing.current = true;
        setText(v);
        latest.current = v;
        clearTimeout(timer.current);
        timer.current = window.setTimeout(() => save(v), SAVE_AFTER);
      }}
      onBlur={(v) => {
        typing.current = false;
        save(v);
      }}
    />
  );
}
