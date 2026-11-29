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

/** Code colours of a file's diff lines: by line number, runs of role and
 * length (UTF-16 units), flattened. Old: removed lines; new: added and context lines. */
export interface Highlight {
  old?: Record<number, number[]>;
  new?: Record<number, number[]>;
  skip?: string;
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
  /** Agent answers: the model that wrote it, as the agent reported it. */
  model?: string;
}

export interface Thread {
  id: ID;
  /** design: a PR-level thread that asked for the design overview. */
  kind: "pr" | "lines" | "design";
  anchor: Anchor | null;
  /** Answered in a separate, one-question session that didn't see the PR's conversation. */
  fresh?: boolean;
  messages: Message[] | null;
}

export interface Permission {
  id: ID;
  threadId: ID;
  messageId: ID;
  tool: string;
  summary: string;
  /** Everything being approved: the full command, a file path and content, a URL or JSON. */
  detail?: string;
  /** cancelled: the turn was stopped while the request was pending. */
  state: "pending" | "allowed" | "denied" | "cancelled";
}

export interface Proposal {
  id: ID;
  threadId: ID;
  messageId?: ID; // the agent message it was proposed in (absent only on very old proposals)
  anchor: Anchor;
  severity: Severity;
  body: string;
  evidence: string;
  state: "proposed" | "accepted" | "dismissed" | "posted";
  draftId?: ID;
  /** The anchor the agent gave, when its line was a little off and LGTMe placed the finding on the line it quoted. */
  agentAnchor?: Anchor;
  /** The agent's exact replacement for the anchored lines (RIGHT side only), posted as a suggestion block. */
  suggestion?: string;
  /** Not part of what the user asked: the agent noticed it on the way. */
  sideRemark?: boolean;
}

export interface Draft {
  id: ID;
  anchor: Anchor;
  severity: Severity;
  body: string;
  source: "agent" | "you";
  /** Replaces the anchored lines; posted as a GitHub suggestion block. */
  suggestion?: string;
  /** The comment or its suggested change is still the agent's text. */
  unedited: boolean;
  outdated: boolean;
}

export type DesignKind = "type" | "function" | "interface" | "flow" | "config" | "other";

/** A place in the code the overview points at. Items and flow steps follow one rule:
 * anchored → its line; unanchored → its file if the PR changes it, else plain text. */
export interface DesignPlace {
  path?: string;
  line?: number; // 0 or absent: no line
  side?: Side;
  /** No line, a line outside the diff, a line that doesn't contain the name, or a file the PR doesn't change. */
  unanchored?: boolean;
}

/** A declaration in the design overview. */
export interface DesignItem extends DesignPlace {
  kind: DesignKind;
  name: string;
  change: "added" | "changed" | "removed";
  path: string;
  signature?: string;
  note?: string;
}

/** A step of the call flow the PR touches. */
export interface DesignStep extends DesignPlace {
  label: string;
}

/** The agent's design overview of the PR (report_design). */
export interface DesignReport {
  headSha: string; // the head it describes
  threadId?: ID; // the thread it was reported in
  createdAt: string;
  summary: string;
  items: DesignItem[] | null;
  flow: DesignStep[] | null;
  concerns: string[] | null;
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
  /** The PR's conversation: the open session's, else the one the next question resumes. */
  sessionId?: string;
  /** The shell command that continues the conversation in a terminal (Claude Code, OpenCode). */
  resumeCommand?: string;
  /** The open session's permission mode, as the agent CLI reports it. */
  permissionMode?: string;
  model?: ModelState;
}

/** GET /api/agent: the home page's Agent card. */
export interface AgentOverview {
  id: string;
  name: string;
  /** The installed agents that can be chosen; fixed: LGTME_AGENT sets it. */
  agents: { id: string; name: string }[];
  fixed?: boolean;
  /** The permission modes the agent's CLI takes from LGTMe; modeChoice "" or absent: its own settings. */
  modes?: string[];
  modeChoice?: string;
  /** The mode the agent reported last; absent before its first session. */
  permissionMode?: string;
  /** With no PR: model is what PRs that don't choose one use. */
  model: ModelState;
}

export interface AgentModel {
  id: string;
  name?: string;
  description?: string;
}

/** The model picker's state for a PR. */
export interface ModelState {
  /** What the next question uses; "" is the agent's own default. */
  model: string;
  /** pr: chosen for this PR; env: LGTME_AGENT_MODEL; default: LGTMe's saved default; agent: nothing chosen. */
  source: "pr" | "env" | "default" | "agent";
  /** LGTMe's saved default for this agent ("" = the agent's own). */
  default: string;
  /** LGTME_AGENT_MODEL, which replaces the saved default while it's set. */
  env?: string;
  /** The agent's own default, if it said. */
  agentDefault?: string;
  /** The model the open session reports using. */
  active?: string;
  available: AgentModel[] | null;
  /** Other names may be typed in. */
  custom: boolean;
  /** What a switch does to the conversation. */
  switch?: "live" | "resume" | "none";
  /** With no model named, a resumed conversation keeps the one it last used (Claude Code). */
  resumeKeepsModel?: boolean;
  /** Why the model was last refused. */
  error?: string;
}

export interface WorkspaceState {
  state: "preparing" | "ready" | "error";
  message?: string;
  worktree?: string; // absolute path of the PR checkout
  home?: string; // the agent's working folder
  homeKind?: "clone" | "clean"; // your clone, or LGTMe's clean folder (message says why your clone wasn't used)
}

export interface PRView {
  pr: PRInfo;
  files: DiffFile[] | null;
  threads: Thread[] | null;
  proposals: Proposal[] | null;
  drafts: Draft[] | null;
  permissions: Permission[] | null;
  /** The latest design overview, or null. */
  design?: DesignReport | null;
  agent: AgentState;
  workspace: WorkspaceState;
  seq: number; // events with seq <= this are already in the view
}

/** Data of the `pr.updated` event: the server saw new commits. */
export interface PRUpdated {
  headSha: string;
  previousHeadSha: string;
}

export interface StreamEvent {
  seq?: number;
  type: string;
  data?: unknown;
}

/** `details` of a 409 foreign_pending: comments you wrote on github.com in your pending review. */
export interface ForeignPending {
  reviewUrl: string;
  count: number;
  comments: { path: string; line: number; body: string }[] | null;
}

export interface SubmitResult {
  url: string;
  inline: number;
  bodyNotes: number;
}

/** A PR in one of the home page's GitHub lists. */
export interface PRSummary {
  owner: string;
  repo: string;
  number: number;
  title: string;
  url: string;
  author: string;
  isDraft: boolean;
  updatedAt: string;
  /** Your review was requested through a team, not from you by name. */
  viaTeam?: boolean;
}

/** GET /api/home/prs */
export interface HomeLists {
  viewer: string;
  requested: PRSummary[] | null;
  mine: PRSummary[] | null;
  fetchedAt: string;
  /** Older than a minute: ask again with refresh. */
  stale?: boolean;
  /** The last refresh failed; these are the earlier results. */
  error?: { code: string; message: string };
}

/** GET /api/home/recent: a PR opened in LGTMe before. */
export interface RecentPR {
  owner: string;
  repo: string;
  number: number;
  /** "" until opened again (PRs from before the home page). */
  title: string;
  url: string;
  author: string;
  isDraft: boolean;
  state: string;
  openedAt: string;
  drafts: number;
  threads: number;
}
