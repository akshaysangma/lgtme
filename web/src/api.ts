import type { Anchor, Draft, ID, Message, Permission, PRView, Proposal, Severity, StreamEvent, SubmitResult, Thread } from "./types";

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

/** An error response from the server: `{error, code}` plus the HTTP status. */
export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
  ) {
    super(message);
  }
}

/** Called when the server rejects the token, so the app can show the sign-in screen. */
export let onUnauthorized: () => void = () => {};
export function setOnUnauthorized(f: () => void) {
  onUnauthorized = f;
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  const t = token();
  if (t) headers["X-LGTMe-Token"] = t;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: "no-store" });
  } catch {
    throw new ApiError(0, "network", "LGTMe isn't reachable. Is `lgtme serve` still running?");
  }
  if (!res.ok) {
    let code = "http_" + res.status;
    let msg = res.statusText || "Request failed";
    try {
      const j = await res.json();
      if (j && typeof j.error === "string") msg = j.error;
      if (j && typeof j.code === "string") code = j.code;
    } catch {
      /* not JSON */
    }
    if (res.status === 401) onUnauthorized();
    throw new ApiError(res.status, code, msg);
  }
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
  createThread: (r: PRRef, anchor: Anchor | null, question: string) => call<Thread>("POST", `${prPath(r)}/threads`, { anchor, question }),
  ask: (threadId: ID, question: string) => call<Message>("POST", `/api/threads/${enc(String(threadId))}/ask`, { question }),
  stop: (threadId: ID) => call<object>("POST", `/api/threads/${enc(String(threadId))}/stop`),
  decide: (id: ID, decision: "allow" | "deny") => call<Permission>("POST", `/api/permissions/${enc(String(id))}`, { decision }),
  accept: (id: ID, body?: string) => call<Draft>("POST", `/api/proposals/${enc(String(id))}/accept`, body === undefined ? {} : { body }),
  dismiss: (id: ID) => call<Proposal>("POST", `/api/proposals/${enc(String(id))}/dismiss`),
  undo: (id: ID) => call<Proposal>("POST", `/api/proposals/${enc(String(id))}/undo`),
  createDraft: (r: PRRef, anchor: Anchor, body: string, severity: Severity) => call<Draft>("POST", `${prPath(r)}/drafts`, { anchor, body, severity }),
  patchDraft: (id: ID, patch: { body?: string; severity?: Severity }) => call<Draft>("PATCH", `/api/drafts/${enc(String(id))}`, patch),
  deleteDraft: (id: ID) => call<object>("DELETE", `/api/drafts/${enc(String(id))}`),
  submit: (r: PRRef, event: string, body: string, draftIds: ID[]) => call<SubmitResult>("POST", `${prPath(r)}/submit`, { event, body, draftIds }),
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
  if (!res.ok || !res.body) {
    if (res.status === 401) onUnauthorized();
    throw new ApiError(res.status, "http_" + res.status, "event stream refused");
  }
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
