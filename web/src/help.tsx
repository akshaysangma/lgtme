// The keyboard shortcuts dialog (?).
import { Fragment } from "preact";
import { Icon } from "./bits";
import { Dialog } from "./dialog";
import { helpOpen } from "./ui";

const KEYS: [string, string][] = [
  ["?", "Show this help"],
  ["↑ ↓", "Move the line cursor"],
  ["Shift + ↑ ↓", "Extend the selection (within one hunk)"],
  ["a", "Ask AI about the selection (or the whole PR)"],
  ["c", "Comment on the selection"],
  ["j / k", "Next / previous file"],
  ["v", "Mark the current file as viewed"],
  ["h", "Show or hide the files you hide (tests, docs, config, generated)"],
  ["s", "Split view: old and new side by side (on or off)"],
  ["n / p", "Next / previous AI thread"],
  ["d", "Open or close drafts"],
  ["m", "Choose the AI model for this PR"],
  ["Enter", "Send in a question, reply or comment box"],
  ["Shift + Enter", "New line in those boxes"],
  ["Esc", "Close · clear the selection"],
];

export function Help() {
  const close = () => (helpOpen.value = false);
  return (
    <Dialog labelledBy="help-title" onClose={close} narrow id="help">
      <div class="modal-h">
        <h2 id="help-title">Keyboard shortcuts</h2>
        <span class="spacer" />
        <button class="icon-btn" onClick={close} aria-label="Close">
          <Icon name="x" />
        </button>
      </div>
      <div class="modal-b">
        <dl class="kbd-grid">
          {KEYS.map(([k, d]) => (
            <Fragment key={k}>
              <dt>
                <kbd>{k}</kbd>
              </dt>
              <dd>{d}</dd>
            </Fragment>
          ))}
        </dl>
        <p class="muted sm">Click a line number to select it; Shift-click or drag to select a range.</p>
      </div>
    </Dialog>
  );
}
