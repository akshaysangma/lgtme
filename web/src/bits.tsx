// Small shared pieces: icons (drawn for LGTMe), chips, the logo mark and
// keyboard hints.
import type { Draft, Severity } from "./types";

const PATHS = {
  // A small robot head: the neutral "AI" glyph.
  ai: "M7.25 1.5a.75.75 0 0 1 1.5 0V3h2.5A2.75 2.75 0 0 1 14 5.75v5.5A2.75 2.75 0 0 1 11.25 14h-6.5A2.75 2.75 0 0 1 2 11.25v-5.5A2.75 2.75 0 0 1 4.75 3h2.5ZM4.75 4.5c-.69 0-1.25.56-1.25 1.25v5.5c0 .69.56 1.25 1.25 1.25h6.5c.69 0 1.25-.56 1.25-1.25v-5.5c0-.69-.56-1.25-1.25-1.25ZM6 7a1 1 0 1 1 0 2 1 1 0 0 1 0-2Zm4 0a1 1 0 1 1 0 2 1 1 0 0 1 0-2Z",
  comment: "M2.5 3.75c0-.69.56-1.25 1.25-1.25h8.5c.69 0 1.25.56 1.25 1.25v5.5c0 .69-.56 1.25-1.25 1.25H8.6l-2.85 2.38A.5.5 0 0 1 5 12.5v-2H3.75c-.69 0-1.25-.56-1.25-1.25ZM3.75 1A2.75 2.75 0 0 0 1 3.75v5.5A2.75 2.75 0 0 0 3.5 12v.5a2 2 0 0 0 3.28 1.54L9.15 12h3.1A2.75 2.75 0 0 0 15 9.25v-5.5A2.75 2.75 0 0 0 12.25 1Z",
  trash: "M6.5 1A1.5 1.5 0 0 0 5 2.5V3H2.75a.75.75 0 0 0 0 1.5h.3l.7 8.6A2 2 0 0 0 5.74 15h4.52a2 2 0 0 0 1.99-1.9l.7-8.6h.3a.75.75 0 0 0 0-1.5H11v-.5A1.5 1.5 0 0 0 9.5 1Zm3 2h-3v-.5h3Zm-4.94 1.5h6.88l-.69 8.48a.5.5 0 0 1-.5.52H5.74a.5.5 0 0 1-.5-.52Z",
  check: "M13.78 4.22a.75.75 0 0 1 0 1.06l-7.25 7.25a.75.75 0 0 1-1.06 0L2.22 9.28a.75.75 0 1 1 1.06-1.06L6 10.94l6.72-6.72a.75.75 0 0 1 1.06 0Z",
  x: "M3.72 3.72a.75.75 0 0 1 1.06 0L8 6.94l3.22-3.22a.75.75 0 1 1 1.06 1.06L9.06 8l3.22 3.22a.75.75 0 1 1-1.06 1.06L8 9.06l-3.22 3.22a.75.75 0 0 1-1.06-1.06L6.94 8 3.72 4.78a.75.75 0 0 1 0-1.06Z",
  warn: "M8 1.5a1.6 1.6 0 0 1 1.4.82l5.3 9.6A1.6 1.6 0 0 1 13.3 14.3H2.7a1.6 1.6 0 0 1-1.4-2.38l5.3-9.6A1.6 1.6 0 0 1 8 1.5Zm0 4a.75.75 0 0 0-.75.75v3a.75.75 0 0 0 1.5 0v-3A.75.75 0 0 0 8 5.5Zm0 7a1 1 0 1 0 0-2 1 1 0 0 0 0 2Z",
  chev: "M3.3 5.3a1 1 0 0 1 1.4 0L8 8.6l3.3-3.3a1 1 0 1 1 1.4 1.4l-4 4a1 1 0 0 1-1.4 0l-4-4a1 1 0 0 1 0-1.4Z",
  // Two columns in a frame: the split (side-by-side) view.
  split: "M2.75 2h10.5c.97 0 1.75.78 1.75 1.75v8.5c0 .97-.78 1.75-1.75 1.75H2.75C1.78 14 1 13.22 1 12.25v-8.5C1 2.78 1.78 2 2.75 2Zm0 1.5a.25.25 0 0 0-.25.25v8.5c0 .14.11.25.25.25h4.5v-9Zm6 0v9h4.5a.25.25 0 0 0 .25-.25v-8.5a.25.25 0 0 0-.25-.25Z",
  // Angle brackets: code colours.
  code: "M5.47 3.97a.75.75 0 0 1 .06 1.06L2.76 8l2.77 2.97a.75.75 0 1 1-1.1 1.02l-3.24-3.48a.75.75 0 0 1 0-1.02l3.24-3.48a.75.75 0 0 1 1.04-.04Zm5.06 0a.75.75 0 0 1 1.04.04l3.24 3.48a.75.75 0 0 1 0 1.02l-3.24 3.48a.75.75 0 1 1-1.1-1.02L13.24 8l-2.77-2.97a.75.75 0 0 1 .06-1.06Z",
  // A page with a folded corner and text lines: the rendered (rich) view of a document.
  doc: "M3.75 1h5.5c.2 0 .39.08.53.22l3 3c.14.14.22.33.22.53v8.5c0 .97-.78 1.75-1.75 1.75h-7.5C2.78 15 2 14.22 2 13.25V2.75C2 1.78 2.78 1 3.75 1Zm0 1.5a.25.25 0 0 0-.25.25v10.5c0 .14.11.25.25.25h7.5a.25.25 0 0 0 .25-.25V5.5H9.25a.75.75 0 0 1-.75-.75V2.5ZM5 8h6v1.5H5Zm0 2.75h4.5v1.5H5Z",
  // Two boxes joined by a connector: the shape (design) of a change.
  design: "M2 2H8V7H2ZM3.5 3.5V5.5H6.5V3.5ZM4.25 7H5.75V9.5H9.5V11H4.25ZM9.5 8H14V13H9.5ZM11 9.5V11.5H12.5V9.5Z",
  // An eye: which files are shown.
  eye: "M8 3C11.5 3 14.1 5.3 15.1 7.6a1 1 0 0 1 0 .8C14.1 10.7 11.5 13 8 13S1.9 10.7.9 8.4a1 1 0 0 1 0-.8C1.9 5.3 4.5 3 8 3Zm0 1.5C5.4 4.5 3.3 6.2 2.4 8c.9 1.8 3 3.5 5.6 3.5s4.7-1.7 5.6-3.5c-.9-1.8-3-3.5-5.6-3.5ZM8 6a2 2 0 1 1 0 4 2 2 0 1 1 0-4Z",
  // Two overlapping sheets: copy.
  copy: "M2.75 5h6.5C10.22 5 11 5.78 11 6.75v6.5c0 .97-.78 1.75-1.75 1.75h-6.5C1.78 15 1 14.22 1 13.25v-6.5C1 5.78 1.78 5 2.75 5Zm-.25 1.75v6.5c0 .14.11.25.25.25h6.5a.25.25 0 0 0 .25-.25v-6.5a.25.25 0 0 0-.25-.25h-6.5a.25.25 0 0 0-.25.25ZM5 3.5v-.75C5 1.78 5.78 1 6.75 1h6.5C14.22 1 15 1.78 15 2.75v6.5c0 .97-.78 1.75-1.75 1.75h-.75V9.5h.75a.25.25 0 0 0 .25-.25v-6.5a.25.25 0 0 0-.25-.25h-6.5a.25.25 0 0 0-.25.25v.75Z",
  // A prompt and a cursor: a terminal.
  term: "M2.75 2h10.5c.97 0 1.75.78 1.75 1.75v8.5c0 .97-.78 1.75-1.75 1.75H2.75C1.78 14 1 13.22 1 12.25v-8.5C1 2.78 1.78 2 2.75 2Zm0 1.5a.25.25 0 0 0-.25.25v8.5c0 .14.11.25.25.25h10.5a.25.25 0 0 0 .25-.25v-8.5a.25.25 0 0 0-.25-.25ZM4.22 5.72a.75.75 0 0 1 1.06 0l2 2a.75.75 0 0 1 0 1.06l-2 2a.75.75 0 0 1-1.06-1.06L5.69 8.25 4.22 6.78a.75.75 0 0 1 0-1.06ZM8.5 9.5h3a.75.75 0 0 1 0 1.5h-3a.75.75 0 0 1 0-1.5Z",
  ext: "M9.5 2a.75.75 0 0 1 0-1.5h5.25a.75.75 0 0 1 .75.75V6.5a.75.75 0 0 1-1.5 0V3.06L8.53 8.53a.75.75 0 0 1-1.06-1.06L12.94 2ZM2.5 4.75c0-.14.11-.25.25-.25H6a.75.75 0 0 0 0-1.5H2.75A1.75 1.75 0 0 0 1 4.75v8.5c0 .97.78 1.75 1.75 1.75h8.5A1.75 1.75 0 0 0 13 13.25V10a.75.75 0 0 0-1.5 0v3.25a.25.25 0 0 1-.25.25h-8.5a.25.25 0 0 1-.25-.25Z",
};

export type IconName = keyof typeof PATHS;

export function Icon({ name, label }: { name: IconName; label?: string }) {
  return (
    <svg class="ico" viewBox="0 0 16 16" aria-hidden={label ? undefined : "true"} role={label ? "img" : undefined} aria-label={label}>
      <path d={PATHS[name]} />
    </svg>
  );
}

/** The LGTMe mark: a heavy L holding an indigo block (assets/brand). The L follows the text colour. */
export function LogoMark({ size = 20 }: { size?: number }) {
  return (
    <svg class="logo-mark" width={size} height={size} viewBox="0 0 64 64" aria-hidden="true">
      <path fill="currentColor" d="M10 8h10a2 2 0 0 1 2 2v32h32a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2Z" />
      <rect class="lm-block" x="30" y="12" width="22" height="22" rx="3" />
    </svg>
  );
}

/** Mark and wordmark: live "LGTM" text, then the "e" knocked out of the indigo block. */
export function Logo({ size = 20 }: { size?: number }) {
  return (
    <span class="logo" aria-label="LGTMe" role="img">
      <LogoMark size={size} />
      <span class="wordmark" aria-hidden="true">
        LGTM<span class="wm-e">e</span>
      </span>
    </span>
  );
}

export function SevChip({ s }: { s: Severity }) {
  return <span class={`sev sev-${s}`}>{s}</span>;
}

export function SourceChip({ d }: { d: Draft }) {
  return d.source === "agent" ? (
    <>
      <span class="src ai" title="Written by the AI">
        <Icon name="ai" /> AI
      </span>
      {d.unedited && (
        <span class="unedited" title="You haven't changed the AI's wording; it will be posted under your name">
          unedited
        </span>
      )}
    </>
  ) : (
    <span class="src you">You</span>
  );
}

export const Spinner = () => <span class="spin" aria-hidden="true" />;

/** Text for screen readers only. */
export const Sr = ({ children }: { children: string }) => <span class="sr">{children}</span>;

/** The modifier for "send" shortcuts on this platform. */
export const modKey = () => (navigator.platform.startsWith("Mac") ? "⌘" : "Ctrl");
