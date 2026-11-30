// A modal dialog: focus moves in when it opens, Tab stays inside, Esc closes
// (unless closing is blocked), and focus returns to where it was.
import type { ComponentChildren } from "preact";
import { useEffect, useRef } from "preact/hooks";

const FOCUSABLE = 'a[href], button:not([disabled]), textarea:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

export function focusables(root: Element): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => el.offsetParent !== null || el === document.activeElement);
}

/** Puts focus back on `el`, or on the diff when it's gone. */
export function restoreFocus(el: Element | null) {
  const target = el && el.isConnected && el !== document.body ? (el as HTMLElement) : document.getElementById("diff");
  target?.focus({ preventScroll: true });
}

export function Dialog({
  labelledBy,
  onClose,
  canClose = true,
  narrow,
  id,
  initialFocus,
  children,
}: {
  labelledBy: string;
  onClose: () => void;
  /** False while something must finish (Esc, the scrim and close buttons do nothing). */
  canClose?: boolean;
  narrow?: boolean;
  id?: string;
  /** A selector inside the dialog to focus first; else the first focusable element. */
  initialFocus?: string;
  children: ComponentChildren;
}) {
  const ref = useRef<HTMLDivElement>(null);
  // Read on the first render, not in the effect: by then a click may already
  // have moved focus into the dialog.
  const opener = useRef(document.activeElement);
  const state = useRef({ onClose, canClose });
  state.current = { onClose, canClose };

  useEffect(() => {
    const box = ref.current!;
    const first = (initialFocus && box.querySelector<HTMLElement>(initialFocus)) || focusables(box)[0] || box;
    first.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopImmediatePropagation();
        if (state.current.canClose) state.current.onClose();
        return;
      }
      if (e.key !== "Tab") return;
      const els = focusables(box);
      if (!els.length) {
        e.preventDefault();
        box.focus();
        return;
      }
      const i = els.indexOf(document.activeElement as HTMLElement);
      if (e.shiftKey && (i <= 0 || !box.contains(document.activeElement))) {
        e.preventDefault();
        els[els.length - 1].focus();
      } else if (!e.shiftKey && (i === els.length - 1 || !box.contains(document.activeElement))) {
        e.preventDefault();
        els[0].focus();
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      restoreFocus(opener.current);
    };
  }, []);

  return (
    <div class="scrim" onMouseDown={(e) => e.target === e.currentTarget && state.current.canClose && onClose()}>
      <div class={`modal ${narrow ? "narrow" : ""}`} role="dialog" aria-modal="true" aria-labelledby={labelledBy} ref={ref} id={id} tabIndex={-1}>
        {children}
      </div>
    </div>
  );
}
