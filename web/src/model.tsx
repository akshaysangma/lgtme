// The model picker: a chip in the header showing the model the PR's next
// question uses, and a menu to choose another (for this PR, or as the
// default for the agent). Keyboard: the list moves with ↑ ↓ Home End and
// chooses with Enter or Space; Esc closes and returns to the chip.
import { signal } from "@preact/signals";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { api } from "./api";
import { Icon } from "./bits";
import { agent, prRef } from "./store";
import type { AgentModel, ModelState } from "./types";
import { toast, toastError } from "./ui";

/** Open the menu (the m shortcut). */
export const modelMenuOpen = signal(false);

/** A model's display name: its name in the agent's list, else its id. */
export function modelName(m: ModelState, id: string): string {
  return m.available?.find((x) => x.id === id)?.name || id;
}

/** What the chip says. */
export function modelLabel(m: ModelState): string {
  return m.model === "" ? "Agent default" : modelName(m, m.model);
}

function sourceText(m: ModelState, agentName: string): string {
  switch (m.source) {
    case "pr":
      return "chosen for this PR";
    case "env":
      return "from LGTME_AGENT_MODEL";
    case "default":
      return "your default";
  }
  return `${agentName}'s own setting`;
}

function switchNote(m: ModelState, agentName: string): { text: string; warn?: boolean } | null {
  switch (m.switch) {
    case "live":
      return { text: "Switching keeps the conversation: your next question uses the new model." };
    case "resume":
      return { text: `Switching restarts ${agentName} and resumes this conversation with the new model.` };
    case "new":
      return { text: `${agentName} can't change models mid-conversation: after a switch, the next question starts a new conversation.`, warn: true };
    case "none":
      return { text: `${agentName} doesn't let LGTMe choose its model here. Set it in ${agentName}'s own settings.`, warn: true };
  }
  return null;
}

async function choose(model: string | null, setDefault = false) {
  const r = prRef.value;
  if (!r) return false;
  const busy = agent.value.state === "busy";
  try {
    agent.value = await api.chooseModel(r, model, setDefault);
  } catch (e) {
    toastError("Couldn't change the model")(e);
    return false;
  }
  const m = agent.value.model;
  if (setDefault) toast(m?.env ? `Saved as your default. LGTME_AGENT_MODEL=${m.env} replaces it while it's set.` : "Saved as your default model.");
  else if (busy && m) toast(`The answer being written keeps its model; your next question uses ${modelLabel(m)}.`);
  return true;
}

export function ModelChip() {
  const a = agent.value;
  const m = a.model;
  const btn = useRef<HTMLButtonElement>(null);
  const open = modelMenuOpen.value;
  if (!m) return null;
  const name = a.name || "the agent";
  const close = (refocus: boolean) => {
    modelMenuOpen.value = false;
    if (refocus) btn.current?.focus();
  };
  const active = m.active && m.active !== m.model ? ` The open session reports ${m.active}.` : "";
  return (
    <span class="model-wrap">
      <button
        ref={btn}
        class={`model-chip ${m.error ? "warn" : ""}`}
        id="model-chip"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? "model-menu" : undefined}
        title={`Model: ${modelLabel(m)} (${sourceText(m, name)}).${active}${m.error ? " The last try failed: " + m.error : ""} Change it (m).`}
        onClick={() => (modelMenuOpen.value = !open)}
      >
        {m.error && <Icon name="warn" />}
        <span class="mc-v">{modelLabel(m)}</span>
        <Icon name="chev" />
      </button>
      {open && <ModelMenu m={m} agentName={name} busy={a.state === "busy"} onClose={close} />}
    </span>
  );
}

type Option = { id: string; label: string; detail: string };

function ModelMenu({ m, agentName, busy, onClose }: { m: ModelState; agentName: string; busy: boolean; onClose: (refocus: boolean) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const filterRef = useRef<HTMLInputElement>(null);
  const [filter, setFilter] = useState("");
  const [other, setOther] = useState("");
  const avail: AgentModel[] = m.available || [];
  const showFilter = avail.length > 8;

  const all: Option[] = [{ id: "", label: "Agent default", detail: m.agentDefault ? modelName(m, m.agentDefault) : `${agentName}'s own setting` }];
  if (m.model && !avail.some((x) => x.id === m.model)) all.push({ id: m.model, label: m.model, detail: "typed in" });
  for (const x of avail) all.push({ id: x.id, label: x.name || x.id, detail: x.name && x.name !== x.id ? x.id : x.description || "" });
  const f = filter.trim().toLowerCase();
  const opts = f ? all.filter((o) => o.id === "" || (o.label + " " + o.id).toLowerCase().includes(f)) : all;
  const selected = opts.findIndex((o) => o.id === m.model);
  const [active, setActive] = useState(Math.max(0, selected));
  const at = Math.min(active, opts.length - 1);

  // Layout effect: focus moves and outside clicks close from the first frame.
  useLayoutEffect(() => {
    (filterRef.current || list.current)?.focus();
    const down = (e: MouseEvent) => {
      if (box.current && !box.current.contains(e.target as Node) && !(e.target as Element).closest?.("#model-chip")) onClose(false);
    };
    document.addEventListener("mousedown", down, true);
    return () => document.removeEventListener("mousedown", down, true);
  }, []);
  useEffect(() => {
    document.getElementById(`mm-opt-${at}`)?.scrollIntoView({ block: "nearest" });
  }, [at, opts.length]);

  const pick = async (id: string) => {
    if (id === m.model && m.source === "pr") return onClose(true);
    if (await choose(id)) onClose(true);
  };
  const listKeys = (e: KeyboardEvent) => {
    const n = opts.length;
    const go = (i: number) => {
      e.preventDefault();
      setActive(Math.max(0, Math.min(n - 1, i)));
    };
    switch (e.key) {
      case "ArrowDown":
        return go(at + 1);
      case "ArrowUp":
        return go(at - 1);
      case "Home":
        return e.target === list.current ? go(0) : undefined;
      case "End":
        return e.target === list.current ? go(n - 1) : undefined;
      case "Enter":
      case " ":
        if (e.key === " " && e.target !== list.current) return;
        e.preventDefault();
        if (opts[at]) void pick(opts[at].id);
    }
  };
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
    if (to && box.current && !box.current.contains(to) && !(to as Element).closest?.("#model-chip")) onClose(false);
  };
  const note = switchNote(m, agentName);
  const def = m.env ? m.env : m.default;
  const defLabel = def ? modelName(m, def) : "Agent default";
  const isDefault = m.model === m.default;
  const activeId = opts[at] ? `mm-opt-${at}` : undefined;

  return (
    <div class="model-menu" id="model-menu" role="dialog" aria-label="Model for this PR" ref={box} onKeyDown={onKeyDown} onFocusOut={onFocusOut}>
      <div class="mm-h">
        <b>Model for this PR</b>
        <span class="muted">{agentName}</span>
      </div>
      {showFilter && (
        <input
          ref={filterRef}
          class="mm-filter"
          type="search"
          placeholder="Filter models"
          aria-label="Filter models"
          role="combobox"
          aria-expanded="true"
          aria-controls="model-list"
          aria-activedescendant={activeId}
          value={filter}
          onInput={(e) => {
            setFilter((e.target as HTMLInputElement).value);
            setActive(0);
          }}
          onKeyDown={listKeys}
        />
      )}
      <ul class="mm-list" id="model-list" role="listbox" aria-label="Models" tabIndex={showFilter ? -1 : 0} ref={list} aria-activedescendant={activeId} onKeyDown={listKeys}>
        {opts.map((o, i) => (
          <li
            key={o.id || "(default)"}
            id={`mm-opt-${i}`}
            role="option"
            aria-selected={o.id === m.model}
            data-model={o.id}
            class={`mm-opt ${i === at ? "active" : ""} ${o.id === m.model ? "on" : ""}`}
            onMouseMove={() => i !== at && setActive(i)}
            onClick={() => void pick(o.id)}
          >
            <span class="mm-tick">{o.id === m.model && <Icon name="check" />}</span>
            <span class="mm-name">{o.label}</span>
            {o.detail && <span class="mm-id">{o.detail}</span>}
          </li>
        ))}
        {opts.length === 1 && f && <li class="mm-empty">No model matches “{filter.trim()}”.</li>}
      </ul>
      {m.custom && (
        <form
          class="mm-other"
          onSubmit={(e) => {
            e.preventDefault();
            const v = other.trim();
            if (v) void pick(v);
          }}
        >
          <label for="mm-other-in">Other</label>
          <input id="mm-other-in" value={other} placeholder={agentName === "Claude Code" ? "e.g. claude-sonnet-4-5" : "Model name"} autoComplete="off" spellcheck={false} onInput={(e) => setOther((e.target as HTMLInputElement).value)} />
          <button class="btn sm" type="submit" disabled={!other.trim()} data-act="model-other">
            Use
          </button>
        </form>
      )}
      {!avail.length && m.switch !== "none" && m.custom && agentName !== "Claude Code" && (
        <p class="mm-note">{agentName} lists its models when it starts; ask a question to load them, or type a name.</p>
      )}
      {note && <p class={`mm-note ${note.warn ? "warn" : ""}`}>{note.text}</p>}
      {m.resumeKeepsModel && !m.agentDefault && (m.model === "" || opts[at]?.id === "") && (
        <p class="mm-note" data-note="sticky-default">
          {agentName} doesn't tell LGTMe its default model, so “Agent default” keeps the model this conversation last used. Pick a model to switch, or set “model” in
          {" " + agentName}'s settings.
        </p>
      )}
      {busy && <p class="mm-note">The answer being written keeps its model.</p>}
      {m.error && (
        <p class="mm-note err" role="alert">
          <Icon name="warn" /> {m.error}
        </p>
      )}
      <div class="mm-foot">
        <span class="mm-def">
          Default: <b>{defLabel}</b>
          {m.env && <span class="muted"> (LGTME_AGENT_MODEL)</span>}
        </span>
        {m.source === "pr" && (
          <button class="btn sm ghost" data-act="model-follow" onClick={() => void choose(null).then((ok) => ok && onClose(true))} title={`Use the default (${defLabel}) for this PR`}>
            Follow default
          </button>
        )}
        <button
          class="btn sm"
          data-act="model-default"
          disabled={isDefault}
          onClick={() => void choose(m.model, true).then((ok) => ok && onClose(true))}
          title={isDefault ? "This is already your default" : `Use ${modelLabel(m)} for PRs that don't choose a model`}
        >
          Use as default
        </button>
      </div>
      {m.env && <p class="mm-note">LGTME_AGENT_MODEL={m.env} is set, so it replaces your saved default until you unset it.</p>}
    </div>
  );
}
