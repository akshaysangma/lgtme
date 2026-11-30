import type { AgentOverview, AgentState, Anchor, Draft, Highlight, HomeLists, ID, Message, Permission, PRView, Proposal, RecentPR, Severity, StreamEvent, SubmitResult, Thread } from "./types";

const TOKEN_KEY = "lgtme.token";

export function getToken(): string | null {
  try {
    return sessionStorage.getItem(TOKEN_KEY);
  } catch {
    return null;
  }
}

export function setToken(t: string | null) {
  try {
    if (t) sessionStorage.setItem(TOKEN_KEY, t);
    else sessionStorage.removeItem(TOKEN_KEY);
  } catch {
    /* storage disabled: the token lives only in memory */
  }
  memToken = t;
}

let memToken: string | null = null;
const token = () => getToken() ?? memToken;

/** An error response from the server: `{error, code, details?}` plus the HTTP status. */
export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public details?: unknown,
  ) {
    super(message);
  }
}

async function errorOf(res: Response): Promise<ApiError> {
  let code = "http_" + res.status;
  let msg = res.statusText || "Request failed";
  let details: unknown;
  try {
    const j = await res.json();
    if (j && typeof j.error === "string") msg = j.error;
    if (j && typeof j.code === "string") code = j.code;
    if (j && j.details !== undefined) details = j.details;
  } catch {
    /* not JSON */
  }
  if (res.status === 401) onUnauthorized();
  return new ApiError(res.status, code, msg, details);
}

/** Called when the server rejects the token, so the app can show the sign-in screen. */
export let onUnauthorized: () => void = () => {};
export function setOnUnauthorized(f: () => void) {
  onUnauthorized = f;
}

async function call<T>(method: string, path: string, body?: unknown, keepalive = false): Promise<T> {
  const headers: Record<string, string> = {};
  const t = token();
  if (t) headers["X-LGTMe-Token"] = t;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: "no-store", keepalive });
  } catch {
    throw new ApiError(0, "network", "LGTMe isn't reachable. Is `lgtme serve` still running?");
  }
  if (!res.ok) throw await errorOf(res);
  const text = await res.text();
  return (text ? JSON.parse(text) : {}) as T;
}

export interface PRRef {
  owner: string;
  repo: string;
  number: number;
}

const enc = encodeURIComponent;
const prPath = (r: PRRef) => `/api/prs/${enc(r.owner)}/${enc(r.repo)}/${r.number}`;

export const api = {
  session: (key: string) => call<{ token: string }>("POST", "/api/session", { key }),
  pr: (r: PRRef) => call<PRView>("GET", prPath(r)),
  /** The home page's GitHub lists; refresh asks GitHub instead of returning earlier results. */
  home: (refresh = false) => call<HomeLists>("GET", `/api/home/prs${refresh ? "?refresh=1" : ""}`),
  recent: () => call<RecentPR[] | null>("GET", "/api/home/recent"),
  /** Resolves a pasted owner/repo#N or PR link and loads the PR. */
  agent: () => call<AgentOverview>("GET", "/api/agent"),
  /** Saves the agent's default model ("" = the agent's own), like "Use as default" on a PR. */
  setDefaultModel: (model: string) => call<AgentOverview>("PUT", "/api/agent/model", { model }),
  /** Makes another installed agent the one new questions use. */
  chooseAgent: (agent: string) => call<AgentOverview>("PUT", "/api/agent/agent", { agent }),
  /** Saves the agent's permission mode ("" = its CLI's own settings). */
  chooseMode: (mode: string) => call<AgentOverview>("PUT", "/api/agent/mode", { mode }),
  open: (input: string) => call<PRRef & { title: string }>("POST", "/api/open", { input }),
  /** A PR file's text as it is in the PR ("new") or before it ("old"). */
  fileText: (r: PRRef, path: string, side: "new" | "old") => call<{ text: string }>("GET", `${prPath(r)}/file?path=${encodeURIComponent(path)}&side=${side}`),
  /** Code colours of a file's diff lines. */
  highlight: (r: PRRef, path: string) => call<Highlight>("GET", `${prPath(r)}/highlight?path=${encodeURIComponent(path)}`),
  /** An image from the PR checkout, as a blob: URL (img tags can't send the token). */
  image: async (r: PRRef, path: string): Promise<string> => {
    const t = token();
    let res: Response;
    try {
      res = await fetch(`${prPath(r)}/image?path=${encodeURIComponent(path)}`, { headers: t ? { "X-LGTMe-Token": t } : {}, cache: "no-store" });
    } catch {
      throw new ApiError(0, "network", "LGTMe isn't reachable");
    }
    if (!res.ok) throw await errorOf(res);
    return URL.createObjectURL(await res.blob());
  },
  // headSha is the head the user is looking at; the server answers 409 head_moved if it changed.
  // fresh asks in a separate session that doesn't see the PR's conversation (a second opinion).
  createThread: (r: PRRef, anchor: Anchor | null, question: string, headSha: string, fresh = false) =>
    call<Thread>("POST", `${prPath(r)}/threads`, fresh ? { anchor, question, headSha, fresh } : { anchor, question, headSha }),
  /** Asks the agent for the design overview; returns the design thread (the report arrives as design.upserted). */
  design: (r: PRRef, headSha: string) => call<Thread>("POST", `${prPath(r)}/design`, { headSha }),
  /** The PR's model: null follows the default, "" is the agent's own default; setDefault also saves it as the default. */
  chooseModel: (r: PRRef, model: string | null, setDefault = false) => call<AgentState>("PUT", `${prPath(r)}/model`, { model, setDefault }),
  /** Tells LGTMe the user copied the terminal command: it stops the idle agent, so its next answer resumes what the terminal added. */
  continueInTerminal: (r: PRRef) => call<AgentState>("POST", `${prPath(r)}/terminal`),
  ask: (threadId: ID, question: string) => call<Message>("POST", `/api/threads/${enc(String(threadId))}/ask`, { question }),
  stop: (threadId: ID) => call<object>("POST", `/api/threads/${enc(String(threadId))}/stop`),
  decide: (id: ID, decision: "allow" | "deny") => call<Permission>("POST", `/api/permissions/${enc(String(id))}`, { decision }),
  /** Accepts a proposal; body and suggestion, when given, are the user's edits ("" suggestion removes it). */
  accept: (id: ID, edits: { body?: string; suggestion?: string } = {}) => call<Draft>("POST", `/api/proposals/${enc(String(id))}/accept`, edits),
  dismiss: (id: ID) => call<Proposal>("POST", `/api/proposals/${enc(String(id))}/dismiss`),
  undo: (id: ID) => call<Proposal>("POST", `/api/proposals/${enc(String(id))}/undo`),
  createDraft: (r: PRRef, anchor: Anchor, body: string, severity: Severity, headSha: string) => call<Draft>("POST", `${prPath(r)}/drafts`, { anchor, body, severity, headSha }),
  // keepalive lets a save started while the page is being hidden or closed finish.
  patchDraft: (id: ID, patch: { body?: string; severity?: Severity; suggestion?: string }, keepalive = false) => call<Draft>("PATCH", `/api/drafts/${enc(String(id))}`, patch, keepalive),
  deleteDraft: (id: ID) => call<object>("DELETE", `/api/drafts/${enc(String(id))}`),
  // includeForeign also publishes comments you started on github.com in the same pending review.
  submit: (r: PRRef, event: string, body: string, draftIds: ID[], headSha: string, includeForeign = false) =>
    call<SubmitResult>("POST", `${prPath(r)}/submit`, { event, body, draftIds, includeForeign, headSha }),
};

/**
 * Streams NDJSON events. Resolves when the stream ends; rejects on errors.
 * `onOpen` runs once the server has accepted the request.
 */
export async function streamEvents(r: PRRef, signal: AbortSignal, onOpen: () => void, onEvent: (e: StreamEvent) => void): Promise<void> {
  const headers: Record<string, string> = { Accept: "application/x-ndjson" };
  const t = token();
  if (t) headers["X-LGTMe-Token"] = t;
  const res = await fetch(`${prPath(r)}/events`, { headers, signal, cache: "no-store" });
  if (!res.ok) throw await errorOf(res);
  if (!res.body) throw new ApiError(res.status, "http_" + res.status, "The event stream has no body.");
  onOpen();
  const reader = res.body.getReader();
  const dec = new TextDecoder();
  let buf = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buf += dec.decode(value, { stream: true });
    let nl: number;
    while ((nl = buf.indexOf("\n")) >= 0) {
      const line = buf.slice(0, nl).trim();
      buf = buf.slice(nl + 1);
      if (!line) continue;
      let ev: StreamEvent;
      try {
        ev = JSON.parse(line);
      } catch {
        continue;
      }
      onEvent(ev);
    }
  }
}
