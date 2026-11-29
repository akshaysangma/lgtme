// Suggested changes: the agent's exact replacement for a finding's lines,
// shown as a small diff and posted as a GitHub suggestion block.
import { files, locateRange } from "./store";
import type { Anchor } from "./types";

/** The text of the anchored lines in the PR's new version (empty when they aren't in the diff). */
function anchoredLines(a: Anchor): string[] {
  const r = locateRange(a);
  if (!r || r.lo < 0) return [];
  const fm = files.value[r.fi];
  const out: string[] = [];
  for (let i = r.lo; i <= r.hi; i++) if (fm.rows[i].line.k !== "del") out.push(fm.rows[i].line.t);
  return out;
}

/** The anchored lines against the suggested ones, labelled "Suggested change" (bare: no label, under an editor that has one). */
export function SuggestionDiff({ anchor, code, bare }: { anchor: Anchor; code: string; bare?: boolean }) {
  const old = anchoredLines(anchor);
  const next = code === "" ? [] : code.split("\n");
  return (
    <div class="sugg" data-suggestion>
      {!bare && <div class="sugg-h">Suggested change</div>}
      <pre class="sugg-d" aria-label="Suggested change: removed lines, then added lines">
        {old.map((t, i) => (
          <span class="sl del" key={`o${i}`}>
            <span class="m" aria-hidden="true">
              −
            </span>
            {t}
            {"\n"}
          </span>
        ))}
        {next.map((t, i) => (
          <span class="sl add" key={`n${i}`}>
            <span class="m" aria-hidden="true">
              +
            </span>
            {t}
            {"\n"}
          </span>
        ))}
      </pre>
    </div>
  );
}

/** Edits a suggested change; the diff below follows the text. Empty removes it. */
export function SuggestionEditor({ anchor, value, onInput, onBlur }: { anchor: Anchor; value: string; onInput: (v: string) => void; onBlur?: (v: string) => void }) {
  return (
    <div class="sugg-edit">
      <label class="sugg-h">
        Suggested change <span class="muted">(the new lines; leave empty to post without one)</span>
        <textarea
          class="mono"
          value={value}
          spellcheck={false}
          data-field="suggestion"
          onInput={(e) => onInput((e.target as HTMLTextAreaElement).value)}
          onBlur={onBlur && ((e) => onBlur((e.target as HTMLTextAreaElement).value))}
        />
      </label>
      {value.trim() !== "" && <SuggestionDiff anchor={anchor} code={value.replace(/\n+$/, "")} bare />}
    </div>
  );
}
