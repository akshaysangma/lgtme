// The submit dialog: choose a verdict, pick drafts, post one GitHub review.
import { useEffect, useRef, useState } from "preact/hooks";
import { api, ApiError } from "./api";
import { Icon, SevChip, Spinner } from "./bits";
import { Dialog } from "./dialog";
import { UnopenedNote } from "./hidden";
import { plain, safeHref } from "./markdown";
import { anchorLabel, key, locate, pendingProposals, postedDrafts, pr, prRef, sortedDrafts, staleHead } from "./store";
import type { ForeignPending, SubmitResult } from "./types";
import { reloadLatest, submitOpen, toast } from "./ui";

type Verdict = "COMMENT" | "APPROVE" | "REQUEST_CHANGES";

const VERDICTS: [Verdict, string, string][] = [
  ["COMMENT", "Comment", "Feedback without approving or blocking."],
  ["APPROVE", "Approve", "The changes are good to merge."],
  ["REQUEST_CHANGES", "Request changes", "These must be addressed before merging."],
];

interface Problem {
  title: string;
  text: string;
  reload?: boolean;
}

function explain(err: unknown): Problem {
  if (err instanceof ApiError) {
    switch (err.code) {
      case "head_moved":
        return {
          title: "The PR changed",
          text: "New commits were pushed since your drafts were written, so nothing was posted. Reload to see the new changes and check that your drafts still apply.",
          reload: true,
        };
      case "moved_while_posting":
        return { title: "The PR changed while posting", text: err.message, reload: true };
      case "own_pr":
        return { title: "Not allowed on your own PR", text: "GitHub doesn't let you approve or request changes on your own pull request. Choose Comment instead." };
      case "github":
        return { title: "GitHub rejected the review", text: `${err.message.replace(/[.\s]+$/, "")}. Your drafts are still here, so you can try again.` };
      case "network":
        return { title: "LGTMe isn't reachable", text: err.message };
    }
    return { title: "Couldn't submit", text: err.message };
  }
  return { title: "Couldn't submit", text: String(err) };
}

const asForeign = (d: unknown): ForeignPending | null => (d && typeof d === "object" && "count" in d ? (d as ForeignPending) : null);

export function SubmitDialog() {
  const info = pr.value;
  const all = sortedDrafts.value;
  const pend = pendingProposals.value.length;
  const own = !!info?.isOwn;
  const [verdict, setVerdict] = useState<Verdict | null>(own ? "COMMENT" : null);
  const [summary, setSummary] = useState("");
  const [excluded, setExcluded] = useState<Set<string>>(new Set());
  const [phase, setPhase] = useState<"edit" | "sending" | "busy" | "done">("edit");
  const [result, setResult] = useState<SubmitResult | null>(null);
  const [error, setError] = useState<Problem | null>(null);
  const [foreign, setForeign] = useState<ForeignPending | null>(null);
  const mounted = useRef(true);
  useEffect(
    () => () => {
      mounted.current = false;
    },
    [],
  );

  if (!info) return null;
  const close = () => (submitOpen.value = false);
  const included = all.filter((d) => !excluded.has(key(d.id)));
  const isInline = (d: (typeof all)[number]) => !!locate(d.anchor) && !d.outdated;
  const uneditedN = included.filter((d) => d.source === "agent" && d.unedited).length;
  const empty = included.length === 0 && !summary.trim() && verdict !== "APPROVE";
  const canSubmit = !!verdict && phase === "edit" && !empty;

  const submit = async (includeForeign = false) => {
    const ref = prRef.value;
    if (!ref || !verdict) return;
    const ids = included.map((d) => d.id);
    setPhase("sending");
    setError(null);
    try {
      const r = await api.submit(ref, verdict, summary.trim(), ids, pr.value?.headSha || "", includeForeign);
      postedDrafts(ids);
      if (!mounted.current) {
        const href = safeHref(r.url);
        toast("Review submitted.", "info", href ? { href, label: "View it on GitHub" } : undefined);
        return;
      }
      setResult(r);
      setForeign(null);
      setPhase("done");
    } catch (err) {
      if (!mounted.current) {
        toast(`The review wasn't submitted: ${explain(err).text}`, "error");
        return;
      }
      if (err instanceof ApiError && err.code === "submitting") {
        // Another submit of this review is running (another tab, or a retry): don't send it twice.
        setPhase("busy");
        return;
      }
      const f = err instanceof ApiError && err.code === "foreign_pending" ? asForeign(err.details) : null;
      if (f) setForeign(f);
      else {
        setForeign(null);
        setError(explain(err));
        if (err instanceof ApiError && (err.code === "head_moved" || err.code === "moved_while_posting") && !staleHead.value) staleHead.value = {};
      }
      setPhase("edit");
    }
  };

  if (phase === "done" && result) {
    const href = safeHref(result.url);
    return (
      <Dialog labelledBy="submit-title" onClose={close} id="submit-dialog" initialFocus="#review-url">
        <div class="modal-b success">
          <div class="ok-big">
            <Icon name="check" />
          </div>
          <h2 id="submit-title">Review submitted</h2>
          <p class="muted">
            {result.inline} inline comment{result.inline === 1 ? "" : "s"}
            {result.bodyNotes ? `, ${result.bodyNotes} note${result.bodyNotes === 1 ? "" : "s"} in the review body` : ""}.
          </p>
          {href && (
            <p>
              <a class="btn" href={href} target="_blank" rel="noopener noreferrer" id="review-url">
                View the review on GitHub <Icon name="ext" />
              </a>
            </p>
          )}
          <button class="btn primary" data-act="done" onClick={close}>
            Done
          </button>
        </div>
      </Dialog>
    );
  }

  const sending = phase === "sending";
  const foreignUrl = foreign && safeHref(foreign.reviewUrl);
  return (
    <Dialog labelledBy="submit-title" onClose={close} canClose={!sending} id="submit-dialog" initialFocus="#summary">
      <div class="modal-h">
        <h2 id="submit-title">Submit review</h2>
        <span class="mono muted">
          {info.owner}/{info.repo}#{info.number} @ {info.headSha.slice(0, 7)}
        </span>
        <span class="spacer" />
        <button class="icon-btn" onClick={close} aria-label="Close" disabled={sending}>
          <Icon name="x" />
        </button>
      </div>
      <div class="modal-b">
        {error && (
          <div class="alert danger" role="alert">
            <b>{error.title}.</b> {error.text}
            {error.reload && (
              <button
                class="btn sm"
                data-act="reload"
                onClick={() => {
                  close();
                  reloadLatest();
                }}
              >
                Reload
              </button>
            )}
          </div>
        )}
        {phase === "busy" && (
          <div class="alert info" role="status" data-warn="submitting">
            <Spinner /> Already submitting this review (from another tab or an earlier try). Check the PR on GitHub in a moment; nothing was sent twice.
          </div>
        )}
        {foreign && (
          <div class="alert warning foreign" role="alert" data-warn="foreign">
            <div>
              <b>
                Your pending review on GitHub already has {foreign.count} comment{foreign.count === 1 ? "" : "s"} you wrote there.
              </b>{" "}
              They would be published with this review.
              {foreignUrl && (
                <>
                  {" "}
                  <a href={foreignUrl} target="_blank" rel="noopener noreferrer">
                    Open it on GitHub <Icon name="ext" />
                  </a>
                </>
              )}
            </div>
            <ul class="foreign-list">
              {(foreign.comments || []).map((c, n) => (
                <li key={n}>
                  <span class="loc">{c.line ? `${c.path}:${c.line}` : c.path}</span> <span class="txt">{plain(c.body)}</span>
                </li>
              ))}
              {foreign.count > (foreign.comments || []).length && <li class="muted">and {foreign.count - (foreign.comments || []).length} more</li>}
            </ul>
            <div class="acts">
              <button class="btn sm primary" data-act="include-foreign" onClick={() => submit(true)}>
                Submit including them
              </button>
              <button class="btn sm" data-act="cancel-foreign" onClick={() => setForeign(null)} title="Remove them on GitHub, then submit again">
                Cancel
              </button>
            </div>
          </div>
        )}
        <label class="field-l" for="summary">
          Summary <span class="muted">(optional)</span>
        </label>
        <textarea id="summary" value={summary} placeholder="Overall comment for the review" onInput={(e) => setSummary((e.target as HTMLTextAreaElement).value)} />
        <div class="field-l" id="verdict-l">
          Verdict
        </div>
        <div class="verdicts" role="radiogroup" aria-labelledby="verdict-l">
          {VERDICTS.map(([v, t, d]) => {
            const disabled = own && v !== "COMMENT";
            return (
              <label key={v} class={`verdict ${verdict === v ? "on" : ""} ${disabled ? "disabled" : ""}`}>
                <input type="radio" name="verdict" value={v} checked={verdict === v} disabled={disabled} onChange={() => setVerdict(v)} />
                <span>
                  <b>{t}</b>
                  <span class="vd">{d}</span>
                </span>
              </label>
            );
          })}
        </div>
        {own && <div class="alert info">This is your own pull request, so GitHub only allows a comment.</div>}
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
        <UnopenedNote />
        {pend > 0 && (
          <div class="alert warning" data-warn="pending">
            <Icon name="warn" /> {pend} finding{pend === 1 ? " is" : "s are"} still waiting for a decision and won't be included.
          </div>
        )}
      </div>
      <div class="modal-f">
        <span class="spacer" />
        <button class="btn" onClick={close} disabled={sending}>
          Cancel
        </button>
        <button class="btn primary" data-act="submit" disabled={!canSubmit || !!foreign} onClick={() => submit()} title={!verdict ? "Choose a verdict first" : empty ? "Add a summary or include a comment" : undefined}>
          {sending ? (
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
    </Dialog>
  );
}
