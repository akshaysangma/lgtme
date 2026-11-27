// The submit dialog: choose a verdict, pick drafts, post one GitHub review.
import { useEffect, useRef, useState } from "preact/hooks";
import { api, ApiError } from "./api";
import { Icon, SevChip, Spinner } from "./bits";
import { plain } from "./markdown";
import { anchorLabel, key, locate, pendingProposals, pr, prRef, sortedDrafts } from "./store";
import type { SubmitResult } from "./types";
import { submitOpen } from "./ui";

type Verdict = "COMMENT" | "APPROVE" | "REQUEST_CHANGES";

const VERDICTS: [Verdict, string, string][] = [
  ["COMMENT", "Comment", "Feedback without approving or blocking."],
  ["APPROVE", "Approve", "The changes are good to merge."],
  ["REQUEST_CHANGES", "Request changes", "These must be addressed before merging."],
];

function explain(err: unknown): { title: string; text: string; reload?: boolean } {
  if (err instanceof ApiError) {
    switch (err.code) {
      case "head_moved":
        return {
          title: "The PR changed",
          text: "New commits were pushed since your drafts were written, so nothing was posted. Reload to see the new changes and check that your drafts still apply.",
          reload: true,
        };
      case "own_pr":
        return { title: "Not allowed on your own PR", text: "GitHub doesn't let you approve or request changes on your own pull request. Choose Comment instead." };
      case "github":
        return {
          title: "GitHub rejected the review",
          text: `${err.message.replace(/[.\s]+$/, "")}. Your drafts are still here, so you can try again; a retry continues the same pending review.`,
        };
      case "network":
        return { title: "LGTMe isn't reachable", text: err.message };
    }
    return { title: "Couldn't submit", text: err.message };
  }
  return { title: "Couldn't submit", text: String(err) };
}

export function SubmitDialog() {
  const info = pr.value;
  const all = sortedDrafts.value;
  const pend = pendingProposals.value.length;
  const own = !!info?.isOwn;
  const [verdict, setVerdict] = useState<Verdict | null>(own ? "COMMENT" : null);
  const [summary, setSummary] = useState("");
  const [excluded, setExcluded] = useState<Set<string>>(new Set());
  const [phase, setPhase] = useState<"edit" | "sending" | "done">("edit");
  const [result, setResult] = useState<SubmitResult | null>(null);
  const [error, setError] = useState<ReturnType<typeof explain> | null>(null);
  const dialog = useRef<HTMLDivElement>(null);
  useEffect(() => {
    dialog.current?.querySelector<HTMLElement>("textarea, button.primary")?.focus();
  }, [phase]);

  if (!info) return null;
  const close = () => (submitOpen.value = false);
  const included = all.filter((d) => !excluded.has(key(d.id)));
  const isInline = (d: (typeof all)[number]) => !!locate(d.anchor) && !d.outdated;
  const inlineN = included.filter(isInline).length;
  const uneditedN = included.filter((d) => d.source === "agent" && d.unedited).length;
  const empty = included.length === 0 && !summary.trim() && verdict !== "APPROVE";
  const canSubmit = !!verdict && phase === "edit" && !empty;

  const submit = async () => {
    const ref = prRef.value;
    if (!ref || !verdict) return;
    setPhase("sending");
    setError(null);
    try {
      const r = await api.submit(
        ref,
        verdict,
        summary.trim(),
        included.map((d) => d.id),
      );
      setResult(r);
      setPhase("done");
    } catch (err) {
      setError(explain(err));
      setPhase("edit");
    }
  };

  return (
    <div class="scrim" onMouseDown={(e) => e.target === e.currentTarget && phase !== "sending" && close()}>
      <div class="modal" role="dialog" aria-modal="true" aria-labelledby="submit-title" ref={dialog} id="submit-dialog">
        {phase === "done" && result ? (
          <div class="modal-b success">
            <div class="ok-big">
              <Icon name="check" />
            </div>
            <h2 id="submit-title">Review submitted</h2>
            <p class="muted">
              {result.inline} inline comment{result.inline === 1 ? "" : "s"}
              {result.bodyNotes ? `, ${result.bodyNotes} note${result.bodyNotes === 1 ? "" : "s"} in the review body` : ""}.
            </p>
            {safeUrl(result.url) && (
              <p>
                <a class="btn" href={safeUrl(result.url)!} target="_blank" rel="noopener noreferrer" id="review-url">
                  View the review on GitHub <Icon name="ext" />
                </a>
              </p>
            )}
            <button class="btn primary" onClick={close}>
              Done
            </button>
          </div>
        ) : (
          <>
            <div class="modal-h">
              <h2 id="submit-title">Submit review</h2>
              <span class="mono muted">
                {info.owner}/{info.repo}#{info.number} @ {info.headSha.slice(0, 7)}
              </span>
              <span class="spacer" />
              <button class="icon-btn" onClick={close} aria-label="Close" disabled={phase === "sending"}>
                <Icon name="x" />
              </button>
            </div>
            <div class="modal-b">
              {error && (
                <div class="alert danger" role="alert">
                  <b>{error.title}.</b> {error.text}
                  {error.reload && (
                    <button class="btn sm" onClick={() => location.reload()}>
                      Reload
                    </button>
                  )}
                </div>
              )}
              <label class="field-l" for="summary">
                Summary <span class="muted">(optional)</span>
              </label>
              <textarea id="summary" value={summary} placeholder="Overall comment for the review" onInput={(e) => setSummary((e.target as HTMLTextAreaElement).value)} />
              <div class="field-l" id="verdict-l">Verdict</div>
              <div class="verdicts" role="radiogroup" aria-labelledby="verdict-l">
                {VERDICTS.map(([v, t, d]) => {
                  const disabled = own && v !== "COMMENT";
                  return (
                    <label key={v} class={`verdict ${verdict === v ? "on" : ""} ${disabled ? "disabled" : ""}`}>
                      <input type="radio" name="verdict" value={v} checked={verdict === v} disabled={disabled} onChange={() => setVerdict(v)} />
                      <span>
                        <b>{t}</b>
                        <span class="vd">{disabled ? "GitHub doesn't allow this on your own pull request." : d}</span>
                      </span>
                    </label>
                  );
                })}
              </div>
              <div class="field-l">
                Comments to include <span class="spacer" />
                <span class="muted">
                  {included.length} of {all.length}
                </span>
              </div>
              <div class="inc-list">
                {all.length === 0 && <div class="empty sm">No draft comments.</div>}
                {all.map((d) => {
                  const k = key(d.id);
                  const inl = isInline(d);
                  return (
                    <label class="inc" key={k}>
                      <input
                        type="checkbox"
                        data-draft={k}
                        checked={!excluded.has(k)}
                        onChange={(e) => {
                          const s = new Set(excluded);
                          if ((e.target as HTMLInputElement).checked) s.delete(k);
                          else s.add(k);
                          setExcluded(s);
                        }}
                      />
                      <SevChip s={d.severity} />
                      <span class="loc">{anchorLabel(d.anchor)}</span>
                      <span class="txt">{plain(d.body)}</span>
                      {d.source === "agent" && d.unedited && <span class="unedited">unedited</span>}
                      <span class={`where ${inl ? "inline" : "body"}`}>{inl ? "inline" : "→ body"}</span>
                    </label>
                  );
                })}
              </div>
              {uneditedN > 0 && (
                <div class="alert warning" data-warn="unedited">
                  <Icon name="warn" /> {uneditedN} comment{uneditedN === 1 ? " uses" : "s use"} the AI's wording unedited and will be posted under your name.
                </div>
              )}
              {pend > 0 && (
                <div class="alert warning" data-warn="pending">
                  <Icon name="warn" /> {pend} AI finding{pend === 1 ? " is" : "s are"} still waiting for a decision and won't be included.
                </div>
              )}
              {own && <div class="alert info">This is your own pull request, so the review can only be a comment.</div>}
            </div>
            <div class="modal-f">
              <span class="muted">
                {inlineN} inline · {included.length - inlineN} in body
              </span>
              <span class="spacer" />
              <button class="btn" onClick={close} disabled={phase === "sending"}>
                Cancel
              </button>
              <button class="btn primary" data-act="submit" disabled={!canSubmit} onClick={submit} title={!verdict ? "Choose a verdict first" : empty ? "Add a summary or include a comment" : undefined}>
                {phase === "sending" ? (
                  <>
                    <Spinner /> Submitting…
                  </>
                ) : !verdict ? (
                  "Choose a verdict"
                ) : (
                  "Submit review"
                )}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

function safeUrl(u: string): string | null {
  try {
    const x = new URL(u);
    return x.protocol === "https:" || x.protocol === "http:" ? x.href : null;
  } catch {
    return null;
  }
}
