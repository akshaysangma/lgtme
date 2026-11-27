// Shapes of the HTTP API (docs/design/thin-slice.md, "HTTP API").

export type ID = string | number;
export type Side = "LEFT" | "RIGHT";
export type LineKind = "ctx" | "add" | "del";
export type Severity = "blocker" | "major" | "minor" | "nit";

export interface Line {
  k: LineKind;
  o?: number;
  n?: number;
  t: string;
  nn?: boolean;
}

export interface Hunk {
  header: string;
  lines: Line[];
}

export interface DiffFile {
  path: string;
  prevPath?: string;
  status: string;
  additions: number;
  deletions: number;
  binary?: boolean;
  tooLarge?: boolean;
  hunks: Hunk[] | null;
}

export interface Anchor {
  path: string;
  fileLevel?: boolean;
  startSide?: Side;
  startLine?: number;
  side?: Side;
  line?: number;
}

export interface ToolStep {
  id: ID;
  name: string;
  summary: string;
  status: "running" | "done" | "error";
}

export interface Message {
  id: ID;
  threadId: ID;
  role: "user" | "agent";
  text: string;
  status: "queued" | "streaming" | "done" | "error" | "stopped";
  tools: ToolStep[] | null;
  error?: string;
  costUsd?: number;
}

export interface Thread {
  id: ID;
  kind: "pr" | "lines";
  anchor: Anchor | null;
  messages: Message[] | null;
}

export interface Permission {
  id: ID;
  threadId: ID;
  messageId: ID;
  tool: string;
  summary: string;
  reason: string;
  state: "pending" | "allowed" | "denied";
}

export interface Proposal {
  id: ID;
  threadId: ID;
  messageId?: ID; // not in the contract yet; used when present
  anchor: Anchor;
  severity: Severity;
  body: string;
  evidence: string;
  state: "proposed" | "accepted" | "dismissed" | "posted";
  draftId?: ID;
}

export interface Draft {
  id: ID;
  anchor: Anchor;
  severity: Severity;
  body: string;
  source: "agent" | "you";
  unedited: boolean;
  outdated: boolean;
}

export interface PRInfo {
  owner: string;
  repo: string;
  number: number;
  title: string;
  url: string;
  author: string;
  baseRef: string;
  headRef: string;
  headSha: string;
  isOwn: boolean;
  body: string;
}

export interface AgentState {
  name: string;
  state: "idle" | "starting" | "busy" | "error";
  error?: string;
  sessionId?: string;
  cwd?: string;
  worktree?: string;
}

export interface WorkspaceState {
  state: "preparing" | "ready" | "error";
  message?: string;
}

export interface PRView {
  pr: PRInfo;
  files: DiffFile[] | null;
  threads: Thread[] | null;
  proposals: Proposal[] | null;
  drafts: Draft[] | null;
  permissions?: Permission[] | null; // not in the contract yet; used when present
  agent: AgentState;
  workspace: WorkspaceState;
  seq?: number; // not in the contract yet; events with seq <= this are skipped
}

export interface StreamEvent {
  seq?: number;
  type: string;
  data?: unknown;
}

export interface SubmitResult {
  url: string;
  inline: number;
  bodyNotes: number;
}
