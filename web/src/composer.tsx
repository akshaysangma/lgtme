// The one text box for asking and commenting: the Ask/Comment box on selected
// lines, thread replies and the PR question box. Unsent text is kept per box
// (ui.composerTexts), so closing or re-rendering one never loses what you typed.
import type { ComponentChildren } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { composerFill, composerTexts } from "./ui";

export interface Chip {
  label: string;
  prompt: string;
}

export function Composer({
  id,
  label,
  placeholder,
  sendLabel,
  primary,
  onSend,
  onCancel,
  autoFocus,
  chips,
  left,
  extra,
  head,
  compact,
  class: cls,
  inputId,
}: {
  /** Key for the unsent text. */
  id: string;
  label: string;
  placeholder: string;
  sendLabel: string;
  /** Filled send button (else the accent style). */
  primary?: boolean;
  /** Sends; resolves true when the text was accepted (the box then empties). */
  onSend: (text: string) => Promise<boolean>;
  /** Shows a Cancel button (discards) and makes Esc close (keeps the text). */
  onCancel?: (discard: boolean) => void;
  autoFocus?: boolean;
  /** Ready-made questions, sent with one click. */
  chips?: Chip[];
  /** Footer controls on the left (e.g. a severity picker). */
  left?: ComponentChildren;
  /** Buttons before Send (e.g. Stop). */
  extra?: ComponentChildren;
  head?: ComponentChildren;
  /** A one-line box that grows as you type. */
  compact?: boolean;
  class?: string;
  inputId?: string;
}) {
  const [text, setText] = useState(() => composerTexts.get(id) ?? "");
  const [busy, setBusy] = useState(false);
  const ta = useRef<HTMLTextAreaElement>(null);
  useEffect(() => setText(composerTexts.get(id) ?? ""), [id]);
  // Text put into this box from elsewhere (ui.fillComposer).
  const fill = composerFill.value;
  useEffect(() => {
    if (fill?.id === id) setText(composerTexts.get(id) ?? "");
  }, [fill]);
  useEffect(() => {
    if (!autoFocus || !ta.current) return;
    ta.current.focus();
    const n = ta.current.value.length;
    ta.current.setSelectionRange(n, n);
  }, [autoFocus, id]);

  const update = (v: string) => {
    setText(v);
    if (v) composerTexts.set(id, v);
    else composerTexts.delete(id);
  };
  const send = async (chip?: string) => {
    const v = (chip ?? text).trim();
    if (!v || busy) return;
    setBusy(true);
    const ok = await onSend(v);
    setBusy(false);
    if (ok && chip === undefined) update("");
  };

  return (
    <div class={`composer ${compact ? "compact" : ""} ${cls || ""}`}>
      {head}
      <textarea
        ref={ta}
        id={inputId}
        rows={compact ? 1 : 3}
        value={text}
        aria-label={label}
        placeholder={placeholder}
        onInput={(e) => update((e.target as HTMLTextAreaElement).value)}
        onKeyDown={(e) => {
          // keyCode 229: Safari reports an input method's Enter without isComposing.
          if (e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
            e.preventDefault();
            send();
          } else if (e.key === "Escape" && onCancel) {
            e.preventDefault();
            e.stopPropagation();
            onCancel(false);
          }
        }}
      />
      <div class="cmp-f">
        {chips && chips.length > 0 && (
          <div class="quick" role="group" aria-label="Suggested questions">
            {chips.map((c) => (
              <button key={c.label} class="chip-btn" data-act="chip" title={c.prompt} onClick={() => send(c.prompt)} disabled={busy}>
                {c.label}
              </button>
            ))}
          </div>
        )}
        {left}
        <span class="spacer" />
        <span class="hint">
          <kbd>Enter</kbd> to send · <kbd>Shift</kbd>+<kbd>Enter</kbd> new line
        </span>
        {onCancel && (
          <button class="btn sm" onClick={() => onCancel(true)}>
            Cancel
          </button>
        )}
        {extra}
        <button class={`btn sm ${primary ? "primary" : "accent"}`} data-act="send" disabled={!text.trim() || busy} onClick={() => send()}>
          {sendLabel}
        </button>
      </div>
    </div>
  );
}
