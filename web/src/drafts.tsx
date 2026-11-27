// The drafts drawer: every pending review comment, editable before submitting.
import { useEffect, useRef, useState } from "preact/hooks";
import { api } from "./api";
import { Icon, SourceChip } from "./bits";
import { deleteDraft } from "./diff";
import { anchorLabel, key, locate, pendingProposals, sortedDrafts, upsertDraft } from "./store";
import type { Draft, Severity } from "./types";
import { drawerOpen, focusDraft, jumpTo, SEVERITIES, submitOpen, toastError } from "./ui";

export function Drawer() {
  const open = drawerOpen.value;
  const list = sortedDrafts.value;
  const pend = pendingProposals.value;
  const inline = list.filter((d) => locate(d.anchor) && !d.outdated).length;
  return (
    <aside class={`drawer ${open ? "open" : ""}`} id="drawer" aria-label="Review drafts" aria-hidden={open ? undefined : "true"} inert={!open}>
      <div class="drawer-h">
        <h2>Review drafts</h2>
        <span class="muted">
          {list.length} draft{list.length === 1 ? "" : "s"} · {inline} inline · {list.length - inline} in body
        </span>
        <span class="spacer" />
        <button class="icon-btn" onClick={() => (drawerOpen.value = false)} aria-label="Close drafts" title="Close (d)">
          <Icon name="x" />
        </button>
      </div>
      <div class="drafts-list">
        {pend.length > 0 && (
          <div class="pend-note">
            <Icon name="ai" /> {pend.length} AI finding{pend.length === 1 ? " is" : "s are"} waiting for a decision.
            <button
              class="link"
              onClick={() => {
                drawerOpen.value = false;
                const el = document.querySelector(`[data-proposal="${key(pend[0].id)}"]`);
                el?.scrollIntoView({ block: "center" });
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

function DraftItem({ d }: { d: Draft }) {
  const id = key(d.id);
  const [text, setText] = useState(d.body);
  const saved = useRef(d.body);
  const timer = useRef(0);
  const ta = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    // Take server updates unless the user is mid-edit.
    if (document.activeElement !== ta.current) {
      setText(d.body);
      saved.current = d.body;
    }
  }, [d.body]);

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

  const save = async (body: string) => {
    clearTimeout(timer.current);
    if (body === saved.current || !body.trim()) return;
    saved.current = body;
    try {
      upsertDraft(await api.patchDraft(d.id, { body }));
    } catch (err) {
      saved.current = "";
      toastError("Couldn't save the draft")(err);
    }
  };
  const setSev = async (severity: Severity) => {
    try {
      upsertDraft(await api.patchDraft(d.id, { severity }));
    } catch (err) {
      toastError("Couldn't change the severity")(err);
    }
  };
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
        <button class="icon-btn" data-act="delete" onClick={() => deleteDraft(d)} aria-label="Delete draft" title="Delete">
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
          clearTimeout(timer.current);
          timer.current = window.setTimeout(() => save(v), 1200);
        }}
        onBlur={(e) => save((e.target as HTMLTextAreaElement).value)}
      />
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
