/* LGTMe mockup (round 3): inline Claude threads in the diff. Vanilla JS, all behaviour simulated. */
(() => {
  "use strict";
  const M = window.MOCK;
  const $ = (s, el = document) => el.querySelector(s);
  const $$ = (s, el = document) => [...el.querySelectorAll(s)];
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const short = (p) => p.split("/").pop();
  const ICON = {
    comment: '<svg class="ico" viewBox="0 0 16 16"><path d="M1 2.75C1 1.78 1.78 1 2.75 1h10.5c.97 0 1.75.78 1.75 1.75v7.5A1.75 1.75 0 0 1 13.25 12H9.06l-2.57 2.57A1.46 1.46 0 0 1 4 13.54V12H2.75A1.75 1.75 0 0 1 1 10.25Zm1.75-.25a.25.25 0 0 0-.25.25v7.5c0 .14.11.25.25.25h2a.75.75 0 0 1 .75.75v2.19l2.72-2.72a.75.75 0 0 1 .53-.22h4.5a.25.25 0 0 0 .25-.25v-7.5a.25.25 0 0 0-.25-.25Z"/></svg>',
    trash: '<svg class="ico" viewBox="0 0 16 16"><path d="M11 1.75V3h2.25a.75.75 0 0 1 0 1.5H2.75a.75.75 0 0 1 0-1.5H5V1.75C5 .78 5.78 0 6.75 0h2.5C10.22 0 11 .78 11 1.75ZM4.5 6a.75.75 0 0 1 .75.75v6.5h5.5v-6.5a.75.75 0 0 1 1.5 0v6.5A1.75 1.75 0 0 1 10.5 15h-5a1.75 1.75 0 0 1-1.75-1.75v-6.5A.75.75 0 0 1 4.5 6Zm2-4.5a.25.25 0 0 0-.25.25V3h3.5V1.75a.25.25 0 0 0-.25-.25Z"/></svg>',
    pr: '<svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor"><path d="M1.5 3.25a2.25 2.25 0 1 1 3 2.122v5.256a2.251 2.251 0 1 1-1.5 0V5.372A2.25 2.25 0 0 1 1.5 3.25Zm5.677-.177L9.573.677A.25.25 0 0 1 10 .854V2.5h1A2.5 2.5 0 0 1 13.5 5v5.628a2.251 2.251 0 1 1-1.5 0V5a1 1 0 0 0-1-1h-1v1.646a.25.25 0 0 1-.427.177L7.177 3.427a.25.25 0 0 1 0-.354ZM3.75 2.5a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Zm0 9.5a.75.75 0 1 0 0 1.5.75.75 0 0 0 0-1.5Zm8.25.75a.75.75 0 1 0 1.5 0 .75.75 0 0 0-1.5 0Z"/></svg>',
  };

  // ------------------------------------------------------------------ data prep
  const pr = M.prs["acme/payments#482"];
  pr.files.forEach((f, fi) => {
    f.idx = fi;
    f.flat = [];
    f.hunks.forEach((h, hi) => h.rows.forEach((r) => { r.hunk = hi; r.i = f.flat.length; f.flat.push(r); }));
    f.add = f.flat.filter((r) => r.t === "add").length;
    f.del = f.flat.filter((r) => r.t === "del").length;
  });

  const S = {
    view: "dashboard",
    sel: null, dragging: false, barHidden: false,
    drafts: pr.drafts.map((d) => ({ ...d, original: d.source === "claude" ? d.body : null })),
    props: [], nextPid: 1, nextDraftId: 10,
    threads: [], nextTid: 1,
    queue: [], streaming: null, permWait: null,
    expanded: new Set(), loaded: new Set(),
    viewed: new Set(), commentBox: null,
    drawer: false, focusDraft: null,
    tour: new Set(), tourOpen: true,
    dashFilter: "", dashSeg: "all",
    submit: null, learning: false, alwaysAllow: [],
  };

  // PR-level thread holding the earlier session.
  (() => {
    const th = { tid: S.nextTid++, kind: "pr", label: "Whole PR", msgs: [], collapsed: false, input: "" };
    for (const h of pr.history) {
      if (h.day) { th.msgs.push({ t: "day", text: `Earlier session · ${h.day}` }); continue; }
      if (h.role === "user") { th.msgs.push({ t: "q", text: h.text }); continue; }
      const findings = (h.findings || []).map((id) => {
        const d = S.drafts.find((x) => x.id === id);
        const p = { pid: S.nextPid++, tid: th.tid, path: d.path, side: d.side, start: d.start, end: d.end, severity: d.severity, body: d.body, original: d.body, state: "accepted", draftId: d.id };
        S.props.push(p);
        return p.pid;
      });
      th.msgs.push({ t: "a", tools: h.tools, toolsDone: h.tools.length, text: h.text, findings, cost: h.cost, streaming: false });
    }
    th.collapsed = true;
    S.threads.push(th);
  })();

  // ------------------------------------------------------------------ helpers
  function avatar(login, size = 22) {
    const p = M.people[login] || { color: "#555", init: login.slice(0, 2).toUpperCase() };
    return `<span class="avatar" title="${esc(login)}" style="background:${p.color};width:${size}px;height:${size}px;font-size:${Math.max(8, size * 0.42)}px">${p.init}</span>`;
  }
  const lineOf = (r) => (r.t === "del" ? { side: "LEFT", line: r.o } : { side: "RIGHT", line: r.n });
  const fileByPath = (p) => pr.files.find((f) => f.path === p);
  const threadById = (tid) => S.threads.find((t) => t.tid === tid);
  const propById = (pid) => S.props.find((p) => p.pid === pid);
  function findRow(f, side, line) {
    return f.flat.find((r) => { const l = lineOf(r); return l.side === side && l.line === line; })
      || (side === "RIGHT" ? f.flat.find((r) => r.t === "ctx" && r.n === line) : null);
  }
  function fmtRange(a, b) {
    const one = (x) => `L${x.line}${x.side === "LEFT" ? " (old)" : ""}`;
    return a.side === b.side && a.line === b.line ? one(a) : `${one(a)}–${one(b)}`;
  }
  function selInfo(sel = S.sel) {
    if (!sel) return null;
    const f = pr.files[sel.f];
    const lo = Math.min(sel.a, sel.b), hi = Math.max(sel.a, sel.b);
    const rows = f.flat.slice(lo, hi + 1);
    const start = lineOf(rows[0]), end = lineOf(rows[rows.length - 1]);
    return { f: sel.f, lo, hi, path: f.path, start, end, label: `${short(f.path)} ${fmtRange(start, end)}`, full: `${f.path}:${fmtRange(start, end)}`, code: rows.map((r) => r.s).join("\n") };
  }
  function inDiff(d) {
    const f = fileByPath(d.path);
    if (!f) return false;
    const a = findRow(f, d.side, d.start), b = findRow(f, d.side, d.end);
    return !!(a && b && a.hunk === b.hunk);
  }
  const unedited = (d) => d.source === "claude" && d.original != null && d.body.trim() === d.original.trim();
  function sortedDrafts() {
    return S.drafts.slice().sort((x, y) => pr.files.indexOf(fileByPath(x.path)) - pr.files.indexOf(fileByPath(y.path)) || x.start - y.start);
  }
  const pendingProps = () => S.props.filter((p) => p.state === "proposed");
  const isOwnPR = () => pr.author === M.viewer;

  // Go highlighter (server-side chroma in the real app).
  const GO_RE = /(\/\/.*$)|("(?:[^"\\]|\\.)*"|`[^`]*`)|\b(package|import|func|return|if|else|for|range|type|struct|interface|var|const|defer|go|nil|true|false|map|chan|select|case|switch|break|continue)\b|\b(\d+)\b|\b(string|int|int32|int64|bool|error|any|byte)\b|\b([A-Za-z_]\w*)(?=\()/gm;
  function hl(src) {
    let out = "", last = 0, m;
    GO_RE.lastIndex = 0;
    while ((m = GO_RE.exec(src))) {
      out += esc(src.slice(last, m.index));
      const cls = m[1] ? "c" : m[2] ? "s" : m[3] ? "k" : m[4] ? "n" : m[5] ? "t" : "f";
      out += `<span class="tok-${cls}">${esc(m[0])}</span>`;
      last = m.index + m[0].length;
      if (m[0].length === 0) GO_RE.lastIndex++;
    }
    return out + esc(src.slice(last));
  }
  function inline(s) {
    const codes = [];
    s = s.replace(/`([^`]+)`/g, (_, c) => { codes.push(c); return `\u0000${codes.length - 1}\u0000`; });
    let h = esc(s);
    h = h.replace(/\[([^\]]+)\]\(#loc:([^)]+)\)/g, (_, t, loc) => `<a class="loc" href="#" data-act="goto" data-loc="${loc}">${t}</a>`);
    h = h.replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>").replace(/(^|[^*])\*([^*\s][^*]*)\*/g, "$1<i>$2</i>");
    return h.replace(/\u0000(\d+)\u0000/g, (_, i) => `<code>${esc(codes[+i])}</code>`);
  }
  function md(src) {
    const L = src.split("\n"), out = [];
    let i = 0;
    while (i < L.length) {
      const l = L[i];
      if (l.startsWith("```")) {
        const buf = []; i++;
        while (i < L.length && !L[i].startsWith("```")) buf.push(L[i++]);
        i++;
        out.push(`<pre><code>${hl(buf.join("\n"))}</code></pre>`);
      } else if (/^\s*[-*] /.test(l)) {
        const items = [];
        while (i < L.length && /^\s*[-*] /.test(L[i])) items.push(L[i++].replace(/^\s*[-*] /, ""));
        out.push(`<ul>${items.map((x) => `<li>${inline(x)}</li>`).join("")}</ul>`);
      } else if (/^\d+\. /.test(l)) {
        const items = [];
        while (i < L.length && /^\d+\. /.test(L[i])) items.push(L[i++].replace(/^\d+\. /, ""));
        out.push(`<ol>${items.map((x) => `<li>${inline(x)}</li>`).join("")}</ol>`);
      } else if (!l.trim()) {
        i++;
      } else {
        const buf = [];
        while (i < L.length && L[i].trim() && !/^(```|\s*[-*] |\d+\. )/.test(L[i])) buf.push(L[i++]);
        out.push(`<p>${inline(buf.join(" "))}</p>`);
      }
    }
    return out.join("");
  }
  const plain = (s) => s.replace(/\*\*|`|\*/g, "").replace(/\[([^\]]+)\]\([^)]+\)/g, "$1");
  const firstSentence = (s) => plain(s).split("\n").find((l) => l.trim()).split(/(?<=[.:])\s/)[0];

  function toast(html, ms = 2600) {
    const t = document.createElement("div");
    t.className = "toast";
    t.innerHTML = html;
    $("#toasts").appendChild(t);
    setTimeout(() => t.remove(), ms);
  }
  function tourDone(step) {
    if (S.tour.has(step)) return;
    S.tour.add(step);
    if (S.tour.size === 6) S.tourOpen = false;
    renderTour();
  }

  // ------------------------------------------------------------------ dashboard
  function ciLabel(p) {
    const n = p.checks.length;
    const ok = p.checks.filter((c) => c.state === "success").length;
    const bad = p.checks.filter((c) => c.state === "failure").length;
    const pend = p.checks.filter((c) => c.state === "pending").length;
    if (p.ci === "success") return `✓ ${ok}/${n} passed`;
    if (p.ci === "failure") return `✕ ${bad} of ${n} failing`;
    if (p.ci === "pending") return `<span class="spin"></span> ${pend} of ${n} running`;
    return "No checks";
  }
  const ciIco = (state) => `<span class="ci-ico ${state}">${state === "success" ? "✓" : state === "failure" ? "✕" : "●"}</span>`;
  function ciBadge(p) {
    const rows = p.checks.map((c) => `<div class="check-row">${ciIco(c.state)}<span class="name">${esc(c.name)}</span><span class="dur">${c.state === "pending" ? "running" : c.dur}</span><a href="#" data-act="noop" title="Open logs">↗</a></div>`).join("");
    return `<div class="ci-wrap"><span class="badge ${p.ci}">${ciLabel(p)}</span><div class="popover">${rows}</div></div>`;
  }
  function reviewBadge(p) {
    if (p.draft) return `<span class="badge none">Draft</span>`;
    if (p.decision === "APPROVED") return p.mergeable ? `<span class="badge ready">✓ Ready to merge</span>` : `<span class="badge approved">✓ Approved</span>`;
    if (p.decision === "CHANGES_REQUESTED") return `<span class="badge changes">± Changes requested</span>`;
    if (p.decision === "REVIEW_REQUIRED") return `<span class="badge required">○ Review required</span>`;
    return `<span class="badge none">No reviewers</span>`;
  }
  function reviewerStack(list) {
    const label = { APPROVED: "✓", CHANGES_REQUESTED: "±", PENDING: "•", COMMENTED: "…" };
    const title = { APPROVED: "approved", CHANGES_REQUESTED: "requested changes", PENDING: "review pending", COMMENTED: "commented" };
    return `<span class="stack">${list.map(([u, st]) => `<span class="rv" title="${esc(u)}: ${title[st]}">${avatar(u, 20)}<span class="mark ${st}">${label[st]}</span></span>`).join("")}</span>`;
  }
  function youChip(p) {
    if (p.author === M.viewer) return `<span class="you-chip mine">Your PR</span>`;
    const me = p.reviewers.find(([u]) => u === M.viewer);
    if (!me) return "";
    const txt = { PENDING: "You: review pending", APPROVED: "You: approved", CHANGES_REQUESTED: "You: changes requested", COMMENTED: "You: commented" }[me[1]];
    return `<span class="you-chip ${me[1]}">${txt}</span>`;
  }
  function prRow(p) {
    const lgtme = p.lgtme
      ? `<span class="badge claude">✦ ${p.lgtme.questions} asked</span><span>${p.lgtme.drafts ? `<b style="color:#f0b49f">${p.lgtme.drafts} drafts unsent</b>` : `last ${p.lgtme.last}`}</span>`
      : `<span style="color:var(--fg-3)">-</span>`;
    return `<div class="pr-row" data-act="open-pr" data-id="${esc(p.id)}">
      <span class="pr-icon ${p.draft ? "draft" : ""}">${ICON.pr}</span>
      <div class="pr-main">
        <div class="pr-title">${esc(p.title)}${p.draft ? `<span class="draft-tag">Draft</span>` : ""}${p.newCommits ? ` <span class="badge new" style="margin-left:6px">${p.newCommits} new commits since your review</span>` : ""}</div>
        <div class="pr-meta"><span class="repo">${esc(p.repo)}#${p.num}</span>·${avatar(p.author, 16)}<span>${esc(p.author)}</span>·<span>updated ${esc(p.updated)}</span></div>
      </div>
      ${ciBadge(p)}
      <div class="reviewers"><div class="line">${reviewBadge(p)}${reviewerStack(p.reviewers)}</div>${youChip(p)}</div>
      <div class="lgtme-col">${lgtme}</div>
      <div class="diffstat" style="text-align:right"><span class="a">+${p.add}</span> <span class="d">−${p.del}</span><div style="color:var(--fg-3);font-family:var(--sans)">${p.files} files</div></div>
    </div>`;
  }
  function renderDashboard() {
    const D = M.dashboard;
    const all = [...D.review, ...D.mine, ...D.reviewed];
    const filt = (list) => list.filter((p) => {
      const q = S.dashFilter.toLowerCase();
      if (q && !(p.title + " " + p.id + " " + p.author).toLowerCase().includes(q)) return false;
      if (S.dashSeg === "failing" && p.ci !== "failure") return false;
      if (S.dashSeg === "drafts" && !(p.lgtme && p.lgtme.drafts)) return false;
      return true;
    });
    const section = (title, hint, list) => {
      const rows = filt(list);
      return `<div class="section"><h3 class="section-h">${title} <span class="count">${rows.length}</span><span class="hint">${hint}</span></h3>
        <div class="pr-list">${rows.length ? rows.map(prRow).join("") : `<div class="empty">Nothing here.</div>`}</div></div>`;
    };
    const unsent = all.reduce((n, p) => n + (p.lgtme ? p.lgtme.drafts : 0), 0);
    $("#main").innerHTML = `<div class="dash"><div class="dash-inner">
      <div class="dash-head">
        <div><h1>Pull requests</h1><div class="sub">Signed in as <b>akshaysangma</b> · loaded from cache instantly, synced 12s ago · auto-refresh every 60s</div></div>
        <div class="spacer"></div>
        <button class="btn" data-act="refresh">↻ Refresh</button>
      </div>
      <div class="stats">
        <div class="stat attn"><span class="n">${D.review.length}</span><span class="l">Waiting on your review</span></div>
        <div class="stat bad"><span class="n">${D.mine.filter((p) => p.ci === "failure").length}</span><span class="l">Your PRs with failing CI</span></div>
        <div class="stat good"><span class="n">${D.mine.filter((p) => p.decision === "APPROVED" && p.mergeable).length}</span><span class="l">Your PRs ready to merge</span></div>
        <div class="stat"><span class="n" style="color:#f0b49f">${unsent}</span><span class="l">Unsubmitted draft comments</span></div>
      </div>
      <div class="filters">
        <input id="dash-q" placeholder="Filter by title, repo, author…" value="${esc(S.dashFilter)}">
        <div class="seg">
          <button class="${S.dashSeg === "all" ? "on" : ""}" data-act="seg" data-seg="all">All</button>
          <button class="${S.dashSeg === "failing" ? "on" : ""}" data-act="seg" data-seg="failing">CI failing</button>
          <button class="${S.dashSeg === "drafts" ? "on" : ""}" data-act="seg" data-seg="drafts">Has unsent drafts</button>
        </div>
      </div>
      ${section("Needs your review", "review requested from you or your teams", D.review)}
      ${section("Your pull requests", "", D.mine)}
      ${section("Reviewed by you", "still open · shows new commits since your review", D.reviewed)}
    </div></div>`;
    const q = $("#dash-q");
    q.addEventListener("input", () => { S.dashFilter = q.value; const pos = q.selectionStart; renderDashboard(); const n = $("#dash-q"); n.focus(); n.setSelectionRange(pos, pos); });
  }

  // ------------------------------------------------------------------ PR view
  function prSummary() {
    return M.dashboard.review.find((x) => x.id === pr.id) || M.dashboard.reviewed.find((x) => x.id === pr.id) || pr;
  }
  function renderPR() {
    const p = prSummary();
    $("#main").innerHTML = `<div class="prv">
      <div class="pr-head">
        <div class="pr-head-top">
          <div style="min-width:0">
            <h1>${esc(pr.title)} <span class="num">#${pr.num}</span></h1>
            <div class="pr-sub">
              <span class="state-open">● Open</span>
              ${avatar(pr.author, 18)}<span><b style="color:var(--fg)">${esc(pr.author)}</b> wants to merge into <span class="branch">${pr.base}</span> from <span class="branch">${pr.head}</span></span>
              <span class="mono" style="color:var(--fg-3)">@ ${pr.headSha}</span>
              ${ciBadge(pr)}
              ${reviewBadge(p)}${reviewerStack(p.reviewers)}${youChip(p)}
            </div>
            <div style="color:var(--fg-2);font-size:13px;margin-top:8px;max-width:900px" class="md">${inline(pr.body)}</div>
          </div>
          <div class="spacer"></div>
          <div class="pr-actions">
            <a class="btn" href="#" data-act="noop">View on GitHub ↗</a>
            <button class="btn" data-act="drawer" id="drafts-btn"></button>
            <button class="btn primary" data-act="submit-open" id="submit-btn"></button>
          </div>
        </div>
        <div class="pr-toolbar">
          <div class="seg scope-seg" style="margin:0">
            <button class="on">All changes</button>
            <button disabled title="You haven't reviewed this PR yet. After your first review this shows only what changed since.">Since your review</button>
          </div>
          <span style="color:var(--claude)">✦</span><span>Claude session <span class="sid">${pr.session.id.slice(0, 8)}</span></span>
          <span class="badge claude" style="font-size:11px">resumed</span>
          <span title="The session always runs in this PR's own worktree">in <span class="mono">~/Library/Application Support/lgtme/wt/acme/payments/482</span></span>
          <span class="spacer"></span>
          <span id="session-state"></span>
          <select title="What Claude may do without asking you"><option>Ask before risky actions</option><option>Read-only</option></select>
          <button class="icon-btn" data-act="copy-resume" title="Stop LGTMe's Claude process and continue this session in a terminal">⌘ Continue in terminal</button>
        </div>
      </div>
      <div class="prv-body inline">
        <aside class="tree" id="tree"></aside>
        <section class="diff-pane" id="diff"></section>
        <aside class="drawer" id="drawer"></aside>
      </div>
    </div>`;
    renderTree();
    renderDiff();
    renderDrawer();
    renderCounts();
  }

  function renderCounts() {
    const db = $("#drafts-btn");
    if (db) db.innerHTML = `Drafts <span class="count">${S.drafts.length}</span>${pendingProps().length ? ` <span class="dotc" title="${pendingProps().length} proposals waiting"></span>` : ""}`;
    const sb = $("#submit-btn");
    if (sb) sb.innerHTML = `Submit review <span class="count">${S.drafts.length}</span>`;
    const ss = $("#session-state");
    if (ss) ss.innerHTML = S.streaming ? `<span class="badge claude"><span class="spin"></span> answering${S.queue.length ? ` · ${S.queue.length} queued` : ""}</span>` : `<span style="color:var(--fg-3)">idle</span>`;
    const st = $("#statusbar");
    if (st) st.outerHTML = statusbarHTML();
  }

  function renderTree() {
    const el = $("#tree");
    if (!el) return;
    const dirs = {};
    pr.files.forEach((f) => { const d = f.path.includes("/") ? f.path.split("/").slice(0, -1).join("/") : "(root)"; (dirs[d] ||= []).push(f); });
    const viewedN = pr.files.filter((f) => S.viewed.has(f.path)).length;
    let h = `<div class="tree-h"><span>${pr.files.length} files changed</span><span>${viewedN}/${pr.files.length} viewed</span></div>
      <div class="tree-progress"><i style="width:${(viewedN / pr.files.length) * 100}%"></i></div>`;
    for (const [d, files] of Object.entries(dirs)) {
      h += `<div class="tree-dir">▾ ${esc(d)}</div>`;
      for (const f of files) {
        const dc = S.drafts.filter((x) => x.path === f.path).length;
        const tc = S.threads.filter((t) => t.kind !== "pr" && t.f === f.idx).length;
        const gc = pr.threads.filter((x) => x.path === f.path).length;
        h += `<div class="tree-file ${S.viewed.has(f.path) ? "viewed" : ""}" data-act="tree-file" data-f="${f.idx}">
          <span class="fstat ${f.status}"></span><span class="fname">${esc(short(f.path))}</span>
          ${f.generated ? `<span class="tc">gen</span>` : ""}
          ${tc ? `<span class="tc" style="color:var(--claude)" title="Claude threads">✦${tc}</span>` : ""}
          ${gc ? `<span class="tc" title="GitHub threads">${ICON.comment}${gc}</span>` : ""}
          ${dc ? `<span class="dc" title="Draft comments">${dc}</span>` : ""}
        </div>`;
      }
    }
    el.innerHTML = h;
  }

  // ---------- inline Claude threads
  function toolHTML(t, state) {
    const ico = state === "done" ? `<span class="ok">✓</span>` : state === "denied" ? `<span style="color:var(--red)">✕</span>` : `<span class="spin" style="color:var(--claude)"></span>`;
    return `<div class="tool"><span class="ti">${ico}</span><span><b>${esc(t[0])}</b> ${esc(t[1])}</span>${state === "done" || state === "denied" ? `<span class="res">· ${esc(t[2])}</span>` : ""}</div>`;
  }
  function proposalHTML(p) {
    const loc = `${short(p.path)} ${fmtRange({ side: p.side, line: p.start }, { side: p.side, line: p.end })}`;
    let right = "";
    if (p.state === "proposed") right = `<span class="prop-tag">Proposed comment</span>`;
    else if (p.state === "accepted") right = `<span class="added">✓ In drafts</span> <button class="undo" data-act="prop-undo" data-pid="${p.pid}">Undo</button>`;
    else right = `<span style="font-size:12px;color:var(--fg-3)">Dismissed</span> <button class="undo" data-act="prop-undo" data-pid="${p.pid}">Undo</button>`;
    const body = p.editing
      ? `<textarea id="pe-${p.pid}">${esc(p.body)}</textarea><div class="acts"><button class="btn sm primary" data-act="prop-save" data-pid="${p.pid}">Add to drafts</button><button class="btn sm" data-act="prop-cancel" data-pid="${p.pid}">Cancel</button></div>`
      : `<div class="md">${md(p.body)}</div>${p.state === "proposed" ? `<div class="acts">
          <button class="btn sm primary" data-act="prop-accept" data-pid="${p.pid}">✓ Add to drafts</button>
          <button class="btn sm" data-act="prop-edit" data-pid="${p.pid}">✎ Edit first</button>
          <button class="btn sm" data-act="prop-dismiss" data-pid="${p.pid}">Dismiss</button></div>` : ""}`;
    return `<div class="finding ${p.state === "proposed" ? "proposed" : ""} ${p.state === "dismissed" ? "dismissed" : ""}" data-pid="${p.pid}">
      <div class="fh"><span class="sev ${p.severity}">${p.severity}</span>
        <span class="loc" data-act="goto" data-loc="${esc(p.path)}:${p.start}">${esc(loc)}</span><span class="spacer"></span>${right}</div>
      ${body}</div>`;
  }
  function permHTML(th, a) {
    const pm = a.perm;
    if (pm.state === "waiting") {
      return `<div class="perm"><div class="ph">⚠ Claude wants to run a command</div><pre>${esc(pm.cmd)}</pre>
        <div class="pd">In this PR's worktree. Running commands isn't covered by your permission rules.</div>
        <div class="pa"><button class="btn sm primary" data-act="perm" data-v="once" data-tid="${th.tid}">Allow once</button>
          <button class="btn sm" data-act="perm" data-v="always" data-tid="${th.tid}">Always allow <span class="mono">go test *</span> in acme/payments</button>
          <button class="btn sm danger" data-act="perm" data-v="deny" data-tid="${th.tid}">Deny</button></div></div>`;
    }
    const out = { once: "Allowed once", always: "Always allowed (rule saved)", deny: "Denied: Claude continues without it", auto: "Allowed by your rule" }[pm.state];
    return `<div class="perm done"><span class="outcome">⚠ <span class="mono">${esc(pm.cmd)}</span> · ${out}</span></div>`;
  }
  function msgHTML(th, m, idx) {
    if (m.t === "day") return `<div class="ct-day">${esc(m.text)}</div>`;
    if (m.t === "q") {
      return `<div class="ct-q">${avatar(M.viewer, 18)}<div class="qb"><b>You${m.queued ? ` · <span style="color:var(--yellow)">queued: Claude is answering another thread</span>` : ""}</b>${esc(m.text)}</div></div>`;
    }
    const nTools = m.tools.length;
    const fold = !m.streaming && nTools > 2 && !m.toolsOpen;
    const tools = m.tools.map((t, i) => {
      if (i < m.toolsDone) return toolHTML(t, t[2] === "denied by you" ? "denied" : "done");
      if (i === m.toolsDone && m.streaming) return toolHTML(t, "run");
      return "";
    }).join("");
    const findings = m.findings.map((pid) => proposalHTML(propById(pid))).join("");
    const canComment = th.kind === "lines" && !m.streaming && m.text && idx === th.msgs.length - 1;
    return `<div class="ct-a"><span class="ai">✦</span><div class="ab">
      ${nTools ? `<div class="ct-tools ${fold ? "folded" : ""}">${fold ? `<button class="more" data-act="tools-open" data-tid="${th.tid}" data-mi="${idx}">+${nTools - 1} more steps</button>` : ""}${tools}</div>` : ""}
      ${m.perm ? permHTML(th, m) : ""}
      ${m.text ? `<div class="md ${m.streaming ? "caret" : ""}">${md(m.text)}</div>` : m.streaming && !m.perm ? `<div class="md caret"></div>` : ""}
      ${m.interrupted ? `<div style="color:var(--fg-3);font-size:12px">Stopped</div>` : ""}
      ${findings}
      ${!m.streaming ? `<div class="ct-foot">${m.cost ? `<span>${esc(m.cost)}</span>` : ""}<span class="spacer" style="flex:1"></span>
        ${canComment ? `<span class="msg-acts"><button data-act="answer-to-comment" data-tid="${th.tid}" data-mi="${idx}">+ Turn into comment</button></span>` : ""}</div>` : ""}
    </div></div>`;
  }
  function threadLoc(th) {
    if (th.kind === "pr") return "Whole PR";
    if (th.kind === "file") return `${pr.files[th.f].path} · whole file`;
    return th.full;
  }
  function threadHeadHTML(th) {
    const busy = S.streaming && S.streaming.tid === th.tid;
    const nQ = th.msgs.filter((m) => m.t === "q").length;
    return `<div class="ct-h"><span class="star">✦</span><b style="color:var(--fg)">${th.kind === "pr" ? "PR conversation" : "Claude"}</b><span class="loc">${esc(threadLoc(th))}</span>
      ${busy ? `<span class="badge claude" style="font-size:11px"><span class="spin"></span> answering</span>` : ""}
      <span class="spacer"></span><span>${nQ} question${nQ === 1 ? "" : "s"}</span>
      <button class="btn sm" data-act="thread-collapse" data-tid="${th.tid}">Collapse</button></div>`;
  }
  function composerHTML(th) {
    const busy = S.streaming && S.streaming.tid === th.tid;
    const ph = th.kind === "pr" ? "Ask about the whole PR…" : th.kind === "file" ? "Ask about this file…" : th.msgs.length ? "Reply to Claude…" : `Ask about ${th.label}…`;
    return `<div class="ct-composer"><div class="row">
        <textarea id="ta-${th.tid}" data-tid="${th.tid}" rows="1" placeholder="${esc(ph)}">${esc(th.input)}</textarea>
        <button class="send ${busy ? "stop" : ""}" data-act="${busy ? "stop" : "thread-send"}" data-tid="${th.tid}" title="${busy ? "Stop (interrupts Claude)" : "Send (Enter)"}">${busy ? "■" : "↑"}</button></div>
      <div class="quick">${M.quick.map((q) => `<button data-act="quick" data-kind="${q.kind}" data-tid="${th.tid}">${esc(q.label)}</button>`).join("")}</div></div>`;
  }
  function threadHTML(th) {
    return `<div class="cthread ${th.kind === "pr" ? "pr-level" : ""}" id="ct-${th.tid}">
      ${threadHeadHTML(th)}
      <div class="ct-msgs">${th.msgs.length ? th.msgs.map((m, i) => msgHTML(th, m, i)).join("") : `<div style="color:var(--fg-3);font-size:12.5px">Ask anything about ${th.kind === "lines" ? "these lines" : "this"}. Claude sees the selection, the PR and the whole repo in its worktree.</div>`}</div>
      ${composerHTML(th)}</div>`;
  }
  function threadMiniHTML(th) {
    const q = th.msgs.filter((m) => m.t === "q").pop();
    const a = th.msgs.filter((m) => m.t === "a").pop();
    const props = th.msgs.flatMap((m) => m.findings || []).map(propById);
    const pend = props.filter((p) => p.state === "proposed").length;
    const acc = props.filter((p) => p.state === "accepted").length;
    return `<div class="mini pending" data-act="thread-expand" data-tid="${th.tid}" style="${th.kind === "pr" ? "max-width:none;margin-bottom:14px;border-radius:10px;padding:6px 12px" : ""}">
      <span style="color:var(--claude)">✦</span><b style="color:var(--fg);font-weight:600">${th.kind === "pr" ? "PR conversation" : "Claude"}</b>
      <span class="t">${q ? `You: ${esc(q.text)}` : "No questions yet"}${a && a.text ? ` · Claude: ${esc(firstSentence(a.text))}` : ""}</span>
      ${pend ? `<span class="prop-tag">${pend} proposed</span>` : ""}${acc ? `<span style="color:var(--green);font-size:11px">${acc} in drafts</span>` : ""}
      <span class="chev">▸</span></div>`;
  }
  function threadBlock(th) { return th.collapsed ? threadMiniHTML(th) : threadHTML(th); }

  function updateThread(tid) {
    const th = threadById(tid);
    const el = $(`#ct-${tid}`);
    if (!th || !el) return;
    $(".ct-msgs", el).innerHTML = th.msgs.map((m, i) => msgHTML(th, m, i)).join("");
    $(".ct-h", el).outerHTML = threadHeadHTML(th);
    const busy = S.streaming && S.streaming.tid === tid;
    const b = $(".send", el);
    if (b) { b.className = `send ${busy ? "stop" : ""}`; b.dataset.act = busy ? "stop" : "thread-send"; b.textContent = busy ? "■" : "↑"; }
  }

  // ---------- GitHub threads + draft markers
  function ghThreadMini(t, key) {
    const first = t.items[0];
    return `<div class="mini" data-act="expand" data-key="${key}">${avatar(first.who, 16)}<b style="color:var(--fg);font-weight:600">${esc(first.who)}</b>
      <span class="t">${esc(plain(first.body))}</span><span>${t.items.length > 1 ? `+${t.items.length - 1} repl${t.items.length > 2 ? "ies" : "y"}` : ""}</span><span class="chev">▸</span></div>`;
  }
  function ghThreadFull(t, key) {
    return `<div class="thread">${t.items.map((it) => `<div class="thread-item">
      <div class="thread-meta">${avatar(it.who, 18)}<b>${esc(it.who)}</b><span>commented ${esc(it.when)}</span></div>
      <div class="thread-body md">${md(it.body)}</div></div>`).join("")}
      <div class="thread-item" style="display:flex;gap:8px;align-items:center;font-size:12px;color:var(--fg-3)">GitHub thread · read-only in the MVP<span style="flex:1"></span><button class="btn sm" data-act="collapse" data-key="${key}">Collapse</button></div></div>`;
  }
  function draftMini(d) {
    return `<div class="mini pending" data-act="expand" data-key="d${d.id}">${d.source === "claude" ? `<span style="color:var(--claude)">✦</span>` : avatar(M.viewer, 16)}
      <span class="sev ${d.severity}">${d.severity}</span><span class="pending-tag">Draft</span><span class="t">${esc(plain(d.body))}</span><span class="chev">▸</span></div>`;
  }
  function draftFull(d) {
    return `<div class="thread pending"><div class="thread-item">
      <div class="thread-meta">${d.source === "claude" ? `<span class="src">✦ From Claude</span>${unedited(d) ? `<span class="unedited">unedited</span>` : ""}` : `${avatar(M.viewer, 18)}<b>You</b>`}
        <span class="sev ${d.severity}">${d.severity}</span><span class="pending-tag">Draft</span><span style="flex:1"></span>
        <button class="btn sm" data-act="edit-draft" data-id="${d.id}">Edit</button>
        <button class="btn sm danger" data-act="del-draft" data-id="${d.id}">Delete</button>
        <button class="btn sm" data-act="collapse" data-key="d${d.id}">Collapse</button></div>
      <div class="thread-body md">${md(d.body)}</div></div></div>`;
  }
  function commentBoxHTML() {
    const info = selInfo({ f: S.commentBox.f, a: S.commentBox.lo, b: S.commentBox.hi });
    return `<div class="thread comment-box" style="padding:10px 12px">
      <div class="thread-meta">${avatar(M.viewer, 18)}<b>New comment</b><span class="mono">${esc(info.full)}</span></div>
      <textarea id="cb-text" placeholder="Leave a comment (Markdown and \`\`\`suggestion blocks supported)"></textarea>
      <div class="row"><select id="cb-sev"><option>blocker</option><option>major</option><option selected>minor</option><option>nit</option></select>
        <span class="spacer"></span>
        <button class="btn sm" data-act="cancel-comment">Cancel</button>
        <button class="btn sm primary" data-act="add-comment">Add to drafts</button></div></div>`;
  }
  const rowWrap = (html, compact) => `<tr class="thread-row ${compact ? "compact" : ""}"><td colspan="4" style="padding-left:62px">${html}</td></tr>`;

  function statusbarHTML() {
    const open = S.threads.filter((t) => t.kind !== "pr").length;
    const viewedN = pr.files.filter((f) => S.viewed.has(f.path)).length;
    const pend = pendingProps().length;
    return `<div class="statusbar" id="statusbar">
      <span><span style="color:var(--claude)">✦</span> ${open} thread${open === 1 ? "" : "s"}</span>
      <span class="${pend ? "hi" : ""}">${pend} proposal${pend === 1 ? "" : "s"} waiting</span>
      <span>${S.drafts.length} draft${S.drafts.length === 1 ? "" : "s"}</span>
      <span>${viewedN}/${pr.files.length} files viewed</span>
      <span class="spacer"></span>
      <span class="kb"><kbd>n</kbd>/<kbd>p</kbd> threads · <kbd>d</kbd> drafts · <kbd>?</kbd> keys</span>
      <button class="btn sm" data-act="drawer">Drafts</button>
      <button class="btn sm primary" data-act="submit-open">Submit review</button></div>`;
  }

  function renderDiff() {
    const pane = $("#diff");
    if (!pane) return;
    // Preserve focus and caret across re-renders.
    const ae = document.activeElement;
    const focusId = ae && ae.id && pane.contains(ae) ? ae.id : null;
    const caret = focusId ? [ae.selectionStart, ae.selectionEnd] : null;
    const scroll = pane.scrollTop;

    const asked = new Map();
    for (const th of S.threads) if (th.kind === "lines") for (let i = th.lo; i <= th.hi; i++) asked.set(`${th.f}:${i}`, th.tid);

    let h = "";
    const prT = S.threads.find((t) => t.kind === "pr");
    h += threadBlock(prT);
    for (const f of pr.files) {
      const viewed = S.viewed.has(f.path);
      const gen = f.generated && !S.loaded.has(f.path);
      h += `<div class="file-card ${viewed ? "collapsed" : ""}" id="file-${f.idx}">
        <div class="file-card-h">
          <span class="fstat ${f.status}"></span><span class="path">${esc(f.path)}</span>
          <span class="diffstat"><span class="a">+${f.add}</span> <span class="d">−${f.del}</span></span>
          <span class="spacer"></span>
          ${f.generated ? "" : `<button class="btn sm claude" data-act="ask-file" data-f="${f.idx}">✦ Ask about file</button>`}
          <label><input type="checkbox" data-act="toggle-viewed" data-f="${f.idx}" ${viewed ? "checked" : ""}> Viewed</label>
        </div>`;
      if (gen) {
        h += `<div style="padding:14px 16px;color:var(--fg-2);font-size:13px;display:flex;gap:10px;align-items:center">Generated file, hidden by default to keep the review fast. <button class="btn sm" data-act="load-diff" data-path="${esc(f.path)}">Load diff</button></div></div>`;
        continue;
      }
      h += `<table class="diff"><colgroup><col class="ln"><col class="ln"><col class="mk"><col></colgroup><tbody>`;
      for (const th of S.threads) if (th.kind === "file" && th.f === f.idx) h += rowWrap(threadBlock(th), th.collapsed);
      f.hunks.forEach((hk) => {
        if (hk.header) h += `<tr class="hunk"><td class="ln" colspan="2"></td><td colspan="2">${esc(hk.header)}</td></tr>`;
        for (const r of hk.rows) {
          const l = lineOf(r);
          const tid = asked.get(`${f.idx}:${r.i}`);
          h += `<tr class="${r.t}${tid ? " asked" : ""}" data-f="${f.idx}" data-i="${r.i}">
            <td class="ln" data-sel="1">${r.o ?? ""}</td><td class="ln" data-sel="1">${r.n ?? ""}</td>
            <td class="mk" ${tid ? `data-act="goto-thread" data-tid="${tid}" title="Open Claude thread"` : ""}>${r.t === "add" ? "+" : r.t === "del" ? "−" : ""}</td><td class="code">${hl(r.s) || " "}</td></tr>`;
          pr.threads.forEach((t, ti) => {
            if (t.path === f.path && t.side === l.side && t.line === l.line) {
              const key = `g${ti}`;
              h += rowWrap(S.expanded.has(key) ? ghThreadFull(t, key) : ghThreadMini(t, key), !S.expanded.has(key));
            }
          });
          for (const d of S.drafts) if (d.path === f.path && d.side === l.side && d.end === l.line) h += rowWrap(S.expanded.has(`d${d.id}`) ? draftFull(d) : draftMini(d), !S.expanded.has(`d${d.id}`));
          for (const th of S.threads) if (th.kind === "lines" && th.f === f.idx && th.hi === r.i) h += rowWrap(threadBlock(th), th.collapsed);
          if (S.commentBox && S.commentBox.f === f.idx && S.commentBox.hi === r.i) h += rowWrap(commentBoxHTML());
        }
      });
      h += `</tbody></table></div>`;
    }
    h += `<div class="sel-bar" id="sel-bar" style="display:none"></div>`;
    h += statusbarHTML();
    pane.innerHTML = h;
    pane.scrollTop = scroll;
    if (focusId) { const el = document.getElementById(focusId); if (el) { el.focus(); if (caret && el.setSelectionRange) el.setSelectionRange(caret[0], caret[1]); } }
    applySel();
  }

  function applySel() {
    $$("#diff tr.sel").forEach((tr) => tr.classList.remove("sel", "sel-first", "sel-last"));
    if (!S.sel) { placeSelBar(); return; }
    const info = selInfo();
    for (let i = info.lo; i <= info.hi; i++) {
      const tr = $(`#diff tr[data-f="${info.f}"][data-i="${i}"]`);
      if (!tr) continue;
      tr.classList.add("sel");
      if (i === info.lo) tr.classList.add("sel-first");
      if (i === info.hi) tr.classList.add("sel-last");
    }
    if (!S.dragging) placeSelBar();
  }
  function placeSelBar() {
    const bar = $("#sel-bar");
    if (!bar) return;
    if (!S.sel || S.commentBox || S.barHidden) { bar.style.display = "none"; return; }
    const info = selInfo();
    const tr = $(`#diff tr[data-f="${info.f}"][data-i="${info.hi}"]`);
    if (!tr) return;
    const pane = $("#diff");
    const top = tr.getBoundingClientRect().bottom - pane.getBoundingClientRect().top + pane.scrollTop + 4;
    const n = info.hi - info.lo + 1;
    bar.innerHTML = `<span class="lbl">${esc(info.label)} · ${n} line${n > 1 ? "s" : ""}</span>
      <button class="main" data-act="ask-sel">✦ Ask Claude <kbd>A</kbd></button>
      <button data-act="comment-sel">${ICON.comment} Comment <kbd>C</kbd></button>
      <span class="div"></span>
      ${M.quick.slice(0, 3).map((q, i) => `<button data-act="quick" data-kind="${q.kind}" title="Key ${i + 1}">${esc(q.label)}</button>`).join("")}
      <button data-act="clear-sel" title="Clear selection (Esc)">✕</button>`;
    bar.style.top = `${top}px`;
    bar.style.left = `70px`;
    bar.style.display = "flex";
  }

  // ------------------------------------------------------------------ asking
  function openThreadForSelection() {
    const info = selInfo();
    if (!info) return null;
    let th = S.threads.find((t) => t.kind === "lines" && t.f === info.f && t.lo === info.lo && t.hi === info.hi);
    if (!th) {
      th = { tid: S.nextTid++, kind: "lines", f: info.f, lo: info.lo, hi: info.hi, path: info.path, start: info.start, end: info.end, label: info.label, full: info.full, code: info.code, msgs: [], collapsed: false, input: "" };
      S.threads.push(th);
    }
    th.collapsed = false;
    S.barHidden = true;
    renderDiff();
    renderTree();
    return th;
  }
  function openFileThread(fi) {
    let th = S.threads.find((t) => t.kind === "file" && t.f === fi);
    if (!th) { th = { tid: S.nextTid++, kind: "file", f: fi, label: short(pr.files[fi].path), msgs: [], collapsed: false, input: "" }; S.threads.push(th); }
    th.collapsed = false;
    renderDiff();
    renderTree();
    return th;
  }
  function focusThread(th) {
    const el = document.getElementById(`ct-${th.tid}`);
    if (!el) return;
    el.scrollIntoView({ block: "nearest", behavior: "smooth" });
    $(`#ta-${th.tid}`)?.focus();
  }

  function ask(th, text, kind) {
    text = text.trim();
    if (!text) return;
    th.input = "";
    const ta = $(`#ta-${th.tid}`);
    if (ta) ta.value = "";
    const q = { t: "q", text, queued: !!S.streaming };
    th.msgs.push(q);
    th.collapsed = false;
    const isFollowup = th.msgs.filter((m) => m.t === "q").length > 1;
    let script = null;
    if (!isFollowup && th.kind === "lines") script = M.scripts.find((s) => s.kind === kind && s.path === th.path && th.start.side === "RIGHT" && th.start.line <= s.to && th.end.line >= s.from) || null;
    if (isFollowup && th.scriptKind === "errors") script = M.followupFix;
    if (script && !isFollowup) th.scriptKind = script.kind;
    if (isFollowup) tourDone("reply");
    if (script && script.kind === "necessary") tourDone("ask");
    S.queue.push({ th, q, script: script || genericScript(th, text, isFollowup) });
    if (S.streaming) { updateThread(th.tid); renderCounts(); return; }
    runQueue();
  }

  function genericScript(th, text, followup) {
    const where = th.kind === "lines" ? `\`${th.full}\`` : th.kind === "file" ? `\`${pr.files[th.f].path}\`` : "the whole PR";
    return {
      tools: th.kind === "pr" ? [["Bash", "git diff --stat origin/main...HEAD", "6 files changed"]] : [["Read", th.kind === "lines" ? th.path : pr.files[th.f].path, "read"], ["Grep", "callers of the selected code", "2 matches"]],
      text: `*(Mockup: canned answer${followup ? " to a follow-up" : ""}.)* In the real app your question goes to this PR's Claude session along with ${where}. Claude reads the surrounding code, searches the repo and runs what you allow, streaming the answer here, right next to the code.\n\nScripted examples:\n- \`retry.go\` lines **66–72** → *Is this necessary?*\n- \`retry.go\` lines **14–23** → *Overengineered?*\n- \`retry.go\` lines **48–64** → *Error cases covered?*, then reply with any follow-up`,
      findings: [],
      cost: "$0.02 · 4s",
    };
  }

  async function runQueue() {
    while (S.queue.length) {
      const job = S.queue.shift();
      job.q.queued = false;
      await stream(job.th, job.script);
    }
    renderCounts();
  }

  async function stream(th, sc) {
    const run = { tid: th.tid, cancel: false };
    S.streaming = run;
    const a = { t: "a", tools: [], toolsDone: 0, text: "", findings: [], cost: "", streaming: true, perm: null };
    th.msgs.push(a);
    updateThread(th.tid);
    renderCounts();
    await sleep(400);
    for (const t of sc.tools) {
      if (run.cancel) break;
      a.tools.push(t.slice());
      updateThread(th.tid);
      if (t[3] === "perm") {
        if (S.alwaysAllow.includes("go test *")) {
          a.perm = { cmd: t[1], state: "auto" };
        } else {
          a.perm = { cmd: t[1], state: "waiting" };
          updateThread(th.tid);
          focusThread(th);
          const v = await new Promise((res) => { S.permWait = res; });
          S.permWait = null;
          a.perm.state = v;
          tourDone("perm");
          if (v === "always") { S.alwaysAllow.push("go test *"); toast("Saved rule: always allow <span class='mono'>go test *</span> in acme/payments"); }
          if (v === "deny") a.tools[a.tools.length - 1][2] = "denied by you";
        }
        updateThread(th.tid);
      }
      if (a.tools[a.tools.length - 1][2] !== "denied by you") await sleep(500 + Math.random() * 450);
      a.toolsDone++;
      updateThread(th.tid);
    }
    let i = 0;
    let lastPaint = 0;
    while (i < sc.text.length && !run.cancel) {
      i = Math.min(sc.text.length, i + 3 + Math.floor(Math.random() * 6));
      a.text = sc.text.slice(0, i);
      const now = performance.now();
      if (now - lastPaint > 16) { updateThread(th.tid); lastPaint = now; }
      await sleep(12);
    }
    if (run.cancel) {
      a.interrupted = true;
    } else {
      for (const f of sc.findings) {
        await sleep(300);
        const p = { pid: S.nextPid++, tid: th.tid, path: f.path, side: "RIGHT", start: f.start, end: f.end, severity: f.severity, body: f.body, original: f.body, state: "proposed" };
        S.props.push(p);
        a.findings.push(p.pid);
        updateThread(th.tid);
        renderCounts();
      }
      a.cost = sc.cost;
    }
    a.streaming = false;
    S.streaming = null;
    updateThread(th.tid);
    renderTree();
    renderDrawer();
    renderCounts();
  }

  // ------------------------------------------------------------------ proposals
  function acceptProp(p, body) {
    if (body != null) p.body = body;
    const d = { id: S.nextDraftId++, path: p.path, side: p.side, start: p.start, end: p.end, severity: p.severity, source: "claude", body: p.body, original: p.original, created: "just now", pid: p.pid };
    S.drafts.push(d);
    p.state = "accepted";
    p.editing = false;
    p.draftId = d.id;
    tourDone("accept");
    afterPropChange(p);
  }
  function afterPropChange(p) {
    updateThread(p.tid);
    renderDiff();
    renderTree();
    renderDrawer();
    renderCounts();
  }

  // ------------------------------------------------------------------ drafts drawer
  function renderDrawer() {
    const el = $("#drawer");
    if (!el) return;
    el.classList.toggle("open", S.drawer);
    const ds = sortedDrafts();
    const pend = pendingProps();
    const inl = ds.filter(inDiff).length;
    el.innerHTML = `
      <div class="drawer-h"><h3>Review drafts</h3><span style="font-size:12px;color:var(--fg-2)">${ds.length} drafts · ${inl} inline · ${ds.length - inl} in body</span><span class="spacer"></span><button class="icon-btn" data-act="drawer" title="Close (d)">✕</button></div>
      <div class="drafts-list">
        ${pend.length ? `<div class="prop-section"><div class="ph">✦ ${pend.length} proposed by Claude<span class="spacer"></span><button class="btn sm" data-act="prop-accept-all">Accept all</button></div>${pend.map(proposalHTML).join("")}</div>` : ""}
        ${ds.length ? ds.map((d) => {
          const ok = inDiff(d);
          return `<div class="draft ${ok ? "" : "warn"}" id="draft-${d.id}">
            <div class="draft-h">
              <select data-sev-id="${d.id}">${["blocker", "major", "minor", "nit"].map((s) => `<option ${s === d.severity ? "selected" : ""}>${s}</option>`).join("")}</select>
              <span class="loc" data-act="goto" data-loc="${esc(d.path)}:${d.start}">${esc(short(d.path))} ${fmtRange({ side: d.side, line: d.start }, { side: d.side, line: d.end })}</span>
              <span class="spacer"></span>
              ${d.source === "claude" ? `<span class="src">✦ Claude</span>${unedited(d) ? `<span class="unedited" title="You haven't changed Claude's wording">unedited</span>` : ""}` : `<span class="src you">You</span>`}
              <button class="icon-btn" data-act="del-draft" data-id="${d.id}" title="Delete">${ICON.trash}</button>
            </div>
            <textarea data-draft-id="${d.id}">${esc(d.body)}</textarea>
            ${ok ? "" : `<div class="draft-note">⚠ Line ${d.start} is outside the diff, so GitHub can't anchor it. It goes in the review body as <span class="mono">${esc(d.path)}:L${d.start}</span>.</div>`}
          </div>`;
        }).join("") : `<div class="empty">No drafts yet.<br>Accept Claude's proposals or add your own comment.</div>`}
      </div>
      <div class="drafts-foot"><span style="font-size:12px;color:var(--fg-3)">Saved locally · kept across restarts</span><span class="spacer"></span>
        <button class="btn primary" data-act="submit-open">Submit review…</button></div>`;
    $$("textarea[data-draft-id]", el).forEach((ta) => {
      ta.addEventListener("input", () => { const d = S.drafts.find((x) => x.id === +ta.dataset.draftId); if (d) d.body = ta.value; });
      ta.addEventListener("change", () => renderDiff());
    });
    $$("select[data-sev-id]", el).forEach((s) => s.addEventListener("change", () => {
      const d = S.drafts.find((x) => x.id === +s.dataset.sevId);
      if (d) { d.severity = s.value; renderDiff(); }
    }));
    if (S.focusDraft) {
      const ta = $(`#draft-${S.focusDraft} textarea`);
      if (ta) setTimeout(() => { ta.scrollIntoView({ block: "center" }); ta.focus(); }, 200);
      S.focusDraft = null;
    }
  }
  function toggleDrawer(open) {
    S.drawer = open ?? !S.drawer;
    renderDrawer();
    if (S.drawer) tourDone("drafts");
  }

  // ------------------------------------------------------------------ submit modal
  function openSubmit() {
    const pend = pendingProps().length;
    S.submit = { verdict: isOwnPR() ? "COMMENT" : null, summary: "", include: new Set(S.drafts.map((d) => d.id)), state: "edit", pendWarn: pend };
    renderSubmit();
  }
  function renderSubmit() {
    const root = $("#modal-root");
    if (!S.submit) { root.innerHTML = ""; return; }
    const sub = S.submit;
    if (sub.state === "done") {
      root.innerHTML = `<div class="scrim" data-act="submit-close"><div class="modal">
        <div class="modal-b"><div class="success-big"><div class="ok">✓</div>
          <h2 style="margin:0 0 6px">Review submitted</h2>
          <div style="color:var(--fg-2)">${esc(pr.id)} · <b>${{ COMMENT: "Comment", APPROVE: "Approved", REQUEST_CHANGES: "Changes requested" }[sub.verdict]}</b> · ${sub.inlineN} inline comment${sub.inlineN === 1 ? "" : "s"}${sub.bodyN ? `, ${sub.bodyN} note${sub.bodyN === 1 ? "" : "s"} in the body` : ""}</div>
          <div style="color:var(--fg-3);font-size:12px;margin-top:6px">Posted as a pending review, comment by comment, then submitted. Safe to retry.</div>
          <div style="margin-top:16px;display:flex;gap:8px;justify-content:center"><a class="btn" href="#" data-act="noop">View on GitHub ↗</a><button class="btn primary" data-act="submit-close">Back to dashboard</button></div>
        </div></div></div></div>`;
      return;
    }
    const ds = sortedDrafts();
    const inc = ds.filter((d) => sub.include.has(d.id));
    const inlineN = inc.filter(inDiff).length, bodyN = inc.length - inlineN;
    const uneditedN = inc.filter(unedited).length;
    const V = [
      ["COMMENT", "Comment", "General feedback without explicit approval."],
      ["APPROVE", "Approve", "Give your approval to merge these changes."],
      ["REQUEST_CHANGES", "Request changes", "Feedback that must be addressed before merging."],
    ];
    root.innerHTML = `<div class="scrim" data-act="submit-close"><div class="modal">
      <div class="modal-h"><h2>Submit review</h2><span class="mono" style="color:var(--fg-3)">${esc(pr.id)} @ ${pr.headSha}</span><span class="spacer"></span><button class="icon-btn" data-act="submit-close">✕</button></div>
      <div class="modal-b">
        ${sub.pendWarn ? `<div class="draft-note" style="padding:0 0 10px">✦ ${sub.pendWarn} Claude proposal${sub.pendWarn === 1 ? " is" : "s are"} still waiting and won't be included. <a href="#" data-act="open-proposals">Review them</a></div>` : ""}
        <div class="field-l">Summary <span class="spacer"></span><button class="btn sm claude" data-act="summary-ai">✦ Draft summary with Claude <span class="v1">v1</span></button></div>
        <textarea id="sum" placeholder="Leave an overall comment (optional)">${esc(sub.summary)}</textarea>
        <div class="verdicts">${V.map(([v, t, d]) => {
          const dis = isOwnPR() && v !== "COMMENT";
          return `<label class="verdict ${sub.verdict === v ? "on" : ""}" style="${dis ? "opacity:.45;cursor:not-allowed" : ""}"><input type="radio" name="verdict" value="${v}" ${sub.verdict === v ? "checked" : ""} ${dis ? "disabled" : ""}><div><b>${t}</b><span>${dis ? "GitHub doesn't allow this on your own PR." : d}</span></div></label>`;
        }).join("")}</div>
        <div class="field-l">Comments to include <span class="spacer"></span><span style="font-weight:400;color:var(--fg-3)">${inc.length} of ${ds.length}</span></div>
        <div class="inc-list">${ds.map((d) => `<label class="inc"><input type="checkbox" data-id="${d.id}" ${sub.include.has(d.id) ? "checked" : ""}>
          <span class="sev ${d.severity}">${d.severity}</span><span class="loc">${esc(short(d.path))}:${d.start}${d.end !== d.start ? "-" + d.end : ""}</span>
          <span class="txt">${esc(d.body)}</span>${unedited(d) ? `<span class="unedited">✦ unedited</span>` : ""}
          <span class="where ${inDiff(d) ? "inline" : "body"}">${inDiff(d) ? "inline" : "→ body"}</span></label>`).join("") || `<div class="empty" style="padding:14px">No draft comments.</div>`}</div>
        ${uneditedN ? `<div class="draft-note" style="padding:8px 0 0">✦ ${uneditedN} comment${uneditedN === 1 ? " uses" : "s use"} Claude's wording unedited and will be posted under your name.</div>` : ""}
      </div>
      <div class="modal-f"><span style="font-size:12px;color:var(--fg-2)">${inlineN} inline · ${bodyN} in body</span><span class="spacer"></span>
        <button class="btn" data-act="submit-close">Cancel</button>
        <button class="btn primary" data-act="submit-do" ${sub.state === "sending" || !sub.verdict ? "disabled" : ""} title="${sub.verdict ? "" : "Choose Comment, Approve or Request changes"}">${sub.state === "sending" ? `<span class="spin"></span> Submitting…` : sub.verdict ? "Submit review" : "Choose a verdict"}</button></div>
    </div></div>`;
    $("#sum").addEventListener("input", (e) => { sub.summary = e.target.value; });
    $$("input[name=verdict]", root).forEach((r) => r.addEventListener("change", () => { sub.verdict = r.value; renderSubmit(); }));
    $$(".inc input", root).forEach((c) => c.addEventListener("change", () => { c.checked ? sub.include.add(+c.dataset.id) : sub.include.delete(+c.dataset.id); renderSubmit(); }));
  }
  async function summaryAI() {
    const ds = sortedDrafts().filter((d) => S.submit.include.has(d.id));
    const top = ds.filter((d) => d.severity === "blocker" || d.severity === "major").slice(0, 4);
    const txt = `Thanks @${pr.author}, a retry layer for the ledger 502s is the right call. A few things before this merges:\n\n${top.map((d) => `- **${d.severity}** (${short(d.path)}:${d.start}): ${firstSentence(d.body)}`).join("\n")}${ds.length > top.length ? `\n- Plus ${ds.length - top.length} smaller notes inline.` : ""}\n\nHappy to re-review once these are addressed.`;
    for (let i = 0; i <= txt.length; i += 4) {
      const ta = $("#sum");
      if (!S.submit || !ta) return;
      S.submit.summary = txt.slice(0, i);
      ta.value = S.submit.summary;
      ta.scrollTop = ta.scrollHeight;
      await sleep(10);
    }
    S.submit.summary = txt;
    $("#sum").value = txt;
  }
  async function doSubmit() {
    const sub = S.submit;
    if (!sub.verdict) return;
    const inc = S.drafts.filter((d) => sub.include.has(d.id));
    sub.inlineN = inc.filter(inDiff).length;
    sub.bodyN = inc.length - sub.inlineN;
    sub.state = "sending";
    renderSubmit();
    await sleep(1100);
    S.drafts = S.drafts.filter((d) => !sub.include.has(d.id));
    const p = M.dashboard.review.find((x) => x.id === pr.id);
    if (p) {
      const map = { APPROVE: "APPROVED", REQUEST_CHANGES: "CHANGES_REQUESTED", COMMENT: "COMMENTED" };
      p.reviewers = p.reviewers.map(([u, s]) => [u, u === M.viewer ? map[sub.verdict] : s]);
      if (sub.verdict !== "COMMENT") p.decision = map[sub.verdict];
      p.lgtme = { questions: S.threads.reduce((n, t) => n + t.msgs.filter((m) => m.t === "q").length, 0), drafts: S.drafts.length, last: "just now" };
      p.updated = "just now";
      M.dashboard.review = M.dashboard.review.filter((x) => x !== p);
      M.dashboard.reviewed.unshift(p);
    }
    sub.state = "done";
    tourDone("submit");
    renderSubmit();
  }

  // ------------------------------------------------------------------ onboarding, settings, help
  function switchHTML(id, on, disabled) {
    return `<label class="switch"><input type="checkbox" id="${id}" ${on ? "checked" : ""} ${disabled ? "disabled" : ""}><i></i></label>`;
  }
  function openOnboarding() {
    $("#modal-root").innerHTML = `<div class="scrim"><div class="modal welcome" style="width:600px">
      <div class="modal-b" style="padding:22px 24px">
        <div class="logo" style="margin-bottom:10px"><span class="logo-mark"><i></i><i></i></span>LGTMe</div>
        <h2>Review PRs one-on-one with your Claude Code</h2>
        <p class="lead">Everything runs on this machine. LGTMe uses your GitHub login and your local <span class="mono">claude</span>, and never handles your Claude credentials.</p>
        <div class="check-list">
          <div><span class="ok">✓</span><span>GitHub: <b>akshaysangma</b> via <span class="mono">gh auth token</span></span></div>
          <div><span class="ok">✓</span><span>Claude Code 2.1.310: logged in (Max plan). Usage counts against your plan.</span></div>
          <div><span class="sh"><svg class="ico" viewBox="0 0 16 16"><path d="M7.47.22a.75.75 0 0 1 1.06 0c1.18 1.18 2.9 1.78 5.22 1.78a.75.75 0 0 1 .75.75V7c0 4.28-2.6 7.34-6.25 8.72a.75.75 0 0 1-.5 0C4.1 14.34 1.5 11.28 1.5 7V2.75A.75.75 0 0 1 2.25 2c2.32 0 4.04-.6 5.22-1.78ZM3 3.48V7c0 3.38 1.95 5.85 5 7.08 3.05-1.23 5-3.7 5-7.08V3.48c-2.02-.13-3.68-.73-5-1.76-1.32 1.03-2.98 1.63-5 1.76Z"/></svg></span><span>Claude runs in each PR's own worktree with <b>your settings only</b>. Hooks and MCP servers inside a PR are never loaded. <a href="#" data-act="noop">Why?</a></span></div>
        </div>
        <div class="sec-h">Optional, off by default</div>
        <div class="opt">${switchHTML("ob-learn", S.learning)}<div><b>Learn from my reviews</b><span class="d">Records what you ask and which proposals you keep, edit or dismiss, so LGTMe can learn your review style later. Stays on this machine. Change any time in Settings.</span></div></div>
        <div class="opt">${switchHTML("ob-pre", false, true)}<div><b>Background pre-review <span class="v1">phase 2</span></b><span class="d">Check PRs against your patterns before you open them.</span></div></div>
        <div class="opt">${switchHTML("ob-auto", false, true)}<div><b>Automation <span class="v1">phase 2</span></b><span class="d">Claude drafts or runs whole reviews, unlocked by measured accuracy.</span></div></div>
      </div>
      <div class="modal-f"><span style="font-size:12px;color:var(--fg-3)">You can change all of this in Settings.</span><span class="spacer"></span><button class="btn primary" data-act="onboard-done">Get started</button></div>
    </div></div>`;
  }
  function openSettings() {
    $("#modal-root").innerHTML = `<div class="scrim" data-act="modal-close"><div class="modal" style="width:680px">
      <div class="modal-h"><h2>Settings</h2><span class="spacer"></span><button class="icon-btn" data-act="modal-close">✕</button></div>
      <div class="modal-b">
        <div class="sec-h" style="margin-top:0">Connections</div>
        <div class="settings-row"><span class="l">GitHub</span><div>✓ <b>akshaysangma</b> via <span class="mono">gh auth token</span><div class="hint">Scopes: repo, read:org · or set GH_TOKEN</div></div></div>
        <div class="settings-row"><span class="l">Claude Code</span><div>✓ 2.1.310 · logged in (Max plan)<div class="hint">LGTMe runs your local <span class="mono">claude</span> and never reads its credentials</div></div></div>
        <div class="sec-h">Claude in PR worktrees</div>
        <div class="settings-row"><span class="l">Settings loaded</span><div><b>Your settings only</b> (<span class="mono">--setting-sources user</span>)<div class="hint">A PR's own <span class="mono">.claude/</span> hooks and <span class="mono">.mcp.json</span> are never loaded</div></div></div>
        <div class="settings-row"><span class="l">Trusted repos</span><div><span class="chip scope">akshaysangma/*</span> <button class="btn sm">+ Add repo</button><div class="hint">Also load the repo's own Claude settings. Never applies to PRs from forks.</div></div></div>
        <div class="settings-row"><span class="l">Permissions</span><div>Claude asks you in the thread before risky actions<div class="hint">Always-allowed: ${S.alwaysAllow.length ? S.alwaysAllow.map((r) => `<span class="mono">${esc(r)}</span>`).join(", ") : "none yet"}</div></div></div>
        <div class="settings-row"><span class="l">Worktrees</span><div class="mono">~/Library/Application Support/lgtme/wt<div class="hint" style="font-family:var(--sans)">One per PR, fixed path · pruned 14 days after the PR closes</div></div></div>
        <div class="sec-h">Learning and automation · all opt-in</div>
        <div class="opt">${switchHTML("st-learn", S.learning)}<div><b>Learn from my reviews</b><span class="d">Record questions and proposal decisions locally.</span></div></div>
        <div class="opt">${switchHTML("st-pre", false, true)}<div><b>Background pre-review <span class="v1">phase 2</span></b><span class="d">Check review requests before you open them (light pass, daily limit).</span></div></div>
        <div class="opt">${switchHTML("st-auto", false, true)}<div><b>Automation <span class="v1">phase 2</span></b><span class="d">Level 2 drafts, level 3 auto-review, each unlocked separately.</span></div></div>
        <div style="margin-top:8px"><button class="btn sm danger" data-act="forget">Forget everything LGTMe learned</button></div>
        <div class="sec-h">Quick questions</div>
        <div>${M.quick.map((q) => `<span class="chip scope" style="margin:2px">${esc(q.label)}</span>`).join("")} <button class="btn sm">Edit…</button></div>
      </div></div></div>`;
    $("#st-learn").addEventListener("change", (e) => { S.learning = e.target.checked; toast(S.learning ? "Learning on: questions and decisions are recorded on this machine" : "Learning off: nothing is recorded"); });
  }
  function openHelp() {
    const k = [["?", "Show shortcuts"], ["↑ ↓", "Move the line cursor"], ["Shift + ↑ ↓", "Extend the selection"], ["A", "Ask Claude about the selection"], ["C", "Comment on the selection"], ["1 2 3", "Quick question: necessary / overengineered / errors"], ["N / P", "Next / previous Claude thread"], ["J / K", "Next / previous file"], ["V", "Mark file as viewed"], ["D", "Open drafts"], ["Enter", "Send in a thread (Shift+Enter for a new line)"], ["Esc", "Clear selection · close"], ["⌘ ⏎", "Submit review"], ["G then D", "Dashboard"]];
    $("#modal-root").innerHTML = `<div class="scrim" data-act="modal-close"><div class="modal" style="width:460px">
      <div class="modal-h"><h2>Keyboard shortcuts</h2><span class="spacer"></span><button class="icon-btn" data-act="modal-close">✕</button></div>
      <div class="modal-b"><div class="kbd-grid">${k.map(([a, b]) => `<div><kbd>${a}</kbd></div><div>${b}</div>`).join("")}</div></div></div></div>`;
  }

  // ------------------------------------------------------------------ tour
  function renderTour() {
    const root = $("#tour-root");
    const steps = [
      ["open", "Open <b>acme/payments#482</b>"],
      ["ask", "In <b>retry.go</b> select lines <b>66–72</b> (click 66, shift-click 72), then <b>Is this necessary?</b>"],
      ["accept", "In the thread, <b>Add to drafts</b> (or <b>Edit first</b>)"],
      ["perm", "Select <b>48–64</b> → <b>Error cases covered?</b>, and answer Claude's request to run tests"],
      ["reply", "Reply in that thread, e.g. <i>show me the fix</i>"],
      ["submit", "Open <b>Drafts</b> (<kbd>d</kbd>), then <b>Submit review</b> (choose a verdict)"],
    ];
    const done = steps.filter(([k]) => S.tour.has(k)).length;
    if (!S.tourOpen) { root.innerHTML = `<div class="tour min" data-act="tour-open"><h4 style="margin:0">✦ Guided demo (${done}/6)</h4></div>`; return; }
    root.innerHTML = `<div class="tour"><h4>✦ Guided demo <span class="spacer"></span><button class="x" data-act="tour-close">–</button></h4>
      <ol>${steps.map(([k, t]) => `<li class="${S.tour.has(k) ? "done" : ""}">${t}</li>`).join("")}</ol></div>`;
  }

  // ------------------------------------------------------------------ routing
  function render() {
    const c = $("#crumbs");
    if (S.view === "dashboard") {
      c.innerHTML = `<b>Pull requests</b>`;
      renderDashboard();
    } else {
      c.innerHTML = `<a href="#" data-act="home">Pull requests</a><span class="sep">/</span><span>${esc(pr.repo)}</span><span class="sep">/</span><b>#${pr.num}</b>`;
      renderPR();
    }
    renderTour();
  }
  function goto(loc) {
    const m = loc.match(/^(.*):(\d+)$/);
    if (!m) return;
    const f = fileByPath(m[1]);
    if (!f) return;
    if (S.viewed.has(f.path)) { S.viewed.delete(f.path); renderDiff(); renderTree(); }
    const r = findRow(f, "RIGHT", +m[2]) || findRow(f, "LEFT", +m[2]);
    const tr = r && $(`#diff tr[data-f="${f.idx}"][data-i="${r.i}"]`);
    if (!tr) return;
    tr.scrollIntoView({ block: "center", behavior: "smooth" });
    tr.classList.remove("flash"); void tr.offsetWidth; tr.classList.add("flash");
  }
  function jumpThread(dir) {
    const els = $$("#diff .cthread, #diff .mini.pending[data-act=thread-expand]");
    if (!els.length) return;
    const pane = $("#diff");
    const y = pane.scrollTop + 60;
    const tops = els.map((e) => e.getBoundingClientRect().top - pane.getBoundingClientRect().top + pane.scrollTop);
    let idx = dir > 0 ? tops.findIndex((t) => t > y + 5) : (() => { let k = -1; tops.forEach((t, i) => { if (t < y - 5) k = i; }); return k; })();
    if (idx < 0) idx = dir > 0 ? 0 : els.length - 1;
    pane.scrollTo({ top: tops[idx] - 50, behavior: "smooth" });
  }
  function moveCursor(delta, extend) {
    if (!S.sel) { S.sel = { f: 0, a: 0, b: 0 }; }
    else {
      const f = pr.files[S.sel.f];
      const nb = Math.max(0, Math.min(f.flat.length - 1, S.sel.b + delta));
      if (extend) { if (f.flat[nb].hunk === f.flat[S.sel.a].hunk) S.sel.b = nb; }
      else S.sel = { f: S.sel.f, a: nb, b: nb };
    }
    S.barHidden = false;
    applySel();
    $(`#diff tr[data-f="${S.sel.f}"][data-i="${S.sel.b}"]`)?.scrollIntoView({ block: "nearest" });
  }

  // ------------------------------------------------------------------ events
  document.addEventListener("mousedown", (e) => {
    const td = e.target.closest("#diff td[data-sel]");
    if (!td) return;
    const tr = td.parentElement;
    const f = +tr.dataset.f, i = +tr.dataset.i;
    e.preventDefault();
    if (e.shiftKey && S.sel && S.sel.f === f && pr.files[f].flat[S.sel.a].hunk === pr.files[f].flat[i].hunk) {
      S.sel.b = i;
    } else {
      S.sel = { f, a: i, b: i };
      S.dragging = true;
      if (S.commentBox) { S.commentBox = null; renderDiff(); }
    }
    S.barHidden = false;
    applySel();
  });
  document.addEventListener("mouseover", (e) => {
    if (!S.dragging) return;
    const tr = e.target.closest("#diff tr[data-i]");
    if (!tr || +tr.dataset.f !== S.sel.f) return;
    const f = pr.files[S.sel.f];
    if (f.flat[+tr.dataset.i].hunk !== f.flat[S.sel.a].hunk) return;
    if (S.sel.b !== +tr.dataset.i) { S.sel.b = +tr.dataset.i; applySel(); }
  });
  document.addEventListener("mouseup", () => {
    if (!S.dragging) return;
    S.dragging = false;
    placeSelBar();
  });
  document.addEventListener("input", (e) => {
    const ta = e.target.closest("textarea[data-tid]");
    if (!ta) return;
    const th = threadById(+ta.dataset.tid);
    if (th) th.input = ta.value;
    ta.style.height = "auto";
    ta.style.height = Math.min(ta.scrollHeight, 140) + "px";
  });

  document.addEventListener("click", (e) => {
    const a = e.target.closest("[data-act]");
    if (!a) return;
    const act = a.dataset.act;
    const tid = a.dataset.tid ? +a.dataset.tid : null;
    const pid = a.dataset.pid ? +a.dataset.pid : null;
    switch (act) {
      case "home": e.preventDefault(); S.view = "dashboard"; S.sel = null; S.drawer = false; render(); break;
      case "open-pr":
        if (e.target.closest(".ci-wrap a")) return;
        if (a.dataset.id !== pr.id) { toast(`Mockup: only <b>${esc(pr.id)}</b> has a full demo. In the app every PR opens like it.`); return; }
        S.view = "pr"; tourDone("open"); render(); break;
      case "tree-file": {
        $(`#file-${a.dataset.f}`)?.scrollIntoView({ block: "start", behavior: "smooth" });
        $$(".tree-file").forEach((x) => x.classList.toggle("on", x === a));
        break;
      }
      case "toggle-viewed": {
        const f = pr.files[+a.dataset.f];
        S.viewed.has(f.path) ? S.viewed.delete(f.path) : S.viewed.add(f.path);
        renderTree(); $(`#file-${f.idx}`).classList.toggle("collapsed", S.viewed.has(f.path)); renderCounts();
        break;
      }
      case "load-diff": S.loaded.add(a.dataset.path); renderDiff(); break;
      case "ask-sel": { const th = openThreadForSelection(); if (th) focusThread(th); break; }
      case "ask-file": { const th = openFileThread(+a.dataset.f); focusThread(th); break; }
      case "quick": {
        const q = M.quick.find((x) => x.kind === a.dataset.kind);
        const th = tid ? threadById(tid) : openThreadForSelection();
        if (th) ask(th, q.prompt, q.kind);
        break;
      }
      case "thread-send": { const th = threadById(tid); ask(th, $(`#ta-${tid}`).value, null); break; }
      case "stop": if (S.streaming) { S.streaming.cancel = true; if (S.permWait) S.permWait("deny"); } break;
      case "perm": if (S.permWait) S.permWait(a.dataset.v); break;
      case "thread-collapse": threadById(tid).collapsed = true; renderDiff(); break;
      case "thread-expand": threadById(tid).collapsed = false; renderDiff(); break;
      case "goto-thread": { const th = threadById(tid); th.collapsed = false; renderDiff(); document.getElementById(`ct-${tid}`)?.scrollIntoView({ block: "center", behavior: "smooth" }); break; }
      case "tools-open": { const th = threadById(tid); th.msgs[+a.dataset.mi].toolsOpen = true; updateThread(tid); break; }
      case "answer-to-comment": {
        const th = threadById(tid);
        const m = th.msgs[+a.dataset.mi];
        const p = { pid: S.nextPid++, tid, path: th.path, side: th.end.side, start: th.start.side === th.end.side ? th.start.line : th.end.line, end: th.end.line, severity: "minor", body: plain(m.text.split("\n\n")[0]), original: null, state: "proposed", editing: true };
        S.props.push(p);
        m.findings.push(p.pid);
        updateThread(tid); renderCounts();
        setTimeout(() => $(`#pe-${p.pid}`)?.focus(), 30);
        break;
      }
      case "prop-accept": acceptProp(propById(pid)); break;
      case "prop-accept-all": pendingProps().forEach((p) => acceptProp(p)); break;
      case "prop-edit": { const p = propById(pid); p.editing = true; afterPropChange(p); setTimeout(() => $(`#pe-${pid}`)?.focus(), 30); break; }
      case "prop-save": { const p = propById(pid); acceptProp(p, $(`#pe-${pid}`).value); break; }
      case "prop-cancel": { const p = propById(pid); p.editing = false; afterPropChange(p); break; }
      case "prop-dismiss": { const p = propById(pid); p.state = "dismissed"; afterPropChange(p); break; }
      case "prop-undo": {
        const p = propById(pid);
        if (p.state === "accepted") S.drafts = S.drafts.filter((d) => d.id !== p.draftId);
        p.state = "proposed";
        afterPropChange(p);
        break;
      }
      case "open-proposals": e.preventDefault(); S.submit = null; renderSubmit(); toggleDrawer(true); break;
      case "expand": S.expanded.add(a.dataset.key); renderDiff(); break;
      case "collapse": S.expanded.delete(a.dataset.key); renderDiff(); break;
      case "clear-sel": S.sel = null; applySel(); break;
      case "comment-sel": {
        const info = selInfo();
        if (!info) return;
        S.commentBox = { f: info.f, lo: info.lo, hi: info.hi };
        renderDiff(); $("#cb-text")?.focus(); break;
      }
      case "cancel-comment": S.commentBox = null; renderDiff(); break;
      case "add-comment": {
        const body = $("#cb-text").value.trim();
        if (!body) { $("#cb-text").focus(); return; }
        const info = selInfo({ f: S.commentBox.f, a: S.commentBox.lo, b: S.commentBox.hi });
        S.drafts.push({ id: S.nextDraftId++, path: info.path, side: info.end.side, start: info.start.side === info.end.side ? info.start.line : info.end.line, end: info.end.line, severity: $("#cb-sev").value, source: "you", body, created: "just now" });
        S.commentBox = null; S.sel = null;
        renderDiff(); renderTree(); renderDrawer(); renderCounts();
        toast("Added to drafts"); break;
      }
      case "del-draft": {
        const id = +a.dataset.id;
        S.drafts = S.drafts.filter((d) => d.id !== id);
        const p = S.props.find((x) => x.draftId === id);
        if (p) { p.state = "dismissed"; updateThread(p.tid); }
        renderDiff(); renderTree(); renderDrawer(); renderCounts(); break;
      }
      case "edit-draft": S.focusDraft = +a.dataset.id; toggleDrawer(true); break;
      case "goto": e.preventDefault(); goto(a.dataset.loc); break;
      case "drawer": toggleDrawer(); break;
      case "submit-open": openSubmit(); break;
      case "submit-close":
        if (e.target !== a && a.classList.contains("scrim")) return;
        { const done = S.submit && S.submit.state === "done"; S.submit = null; renderSubmit(); if (done) { S.view = "dashboard"; S.drawer = false; render(); } }
        break;
      case "summary-ai": summaryAI(); break;
      case "submit-do": doSubmit(); break;
      case "settings": openSettings(); break;
      case "modal-close":
        if (e.target !== a && a.classList.contains("scrim")) return;
        $("#modal-root").innerHTML = ""; break;
      case "onboard-done":
        S.learning = $("#ob-learn").checked;
        try { localStorage.setItem("lgtme-mock-onboarded", "1"); } catch { /* file:// may block storage */ }
        $("#modal-root").innerHTML = "";
        if (S.learning) toast("Learning on: recorded on this machine only");
        break;
      case "forget": toast("All learning data and the playbook were deleted"); break;
      case "copy-resume":
        toast(`LGTMe stopped its Claude process. Copied: <span class="mono">cd ~/Library/Application\\ Support/lgtme/wt/acme/payments/482 &amp;&amp; claude --resume ${pr.session.id.slice(0, 8)}…</span>`, 4500); break;
      case "tour-close": S.tourOpen = false; renderTour(); break;
      case "tour-open": S.tourOpen = true; renderTour(); break;
      case "jump": toast("⌘K: open any PR by URL or <span class='mono'>owner/repo#N</span>, jump to files, run any action"); break;
      case "refresh": toast("Synced with GitHub · 9 PRs · 0.6s"); break;
      case "seg": S.dashSeg = a.dataset.seg; renderDashboard(); break;
      case "noop": e.preventDefault(); toast("Opens GitHub in the real app"); break;
    }
  });

  let gPressed = false;
  document.addEventListener("keydown", (e) => {
    const typing = e.target.closest("textarea, input, select");
    const ta = e.target.closest("textarea[data-tid]");
    if (ta && e.key === "Enter" && !e.shiftKey) { e.preventDefault(); ask(threadById(+ta.dataset.tid), ta.value, null); return; }
    if (e.key === "Escape") {
      if ($("#modal-root").innerHTML && !$("#ob-learn")) { S.submit = null; $("#modal-root").innerHTML = ""; return; }
      if (S.drawer) { toggleDrawer(false); return; }
      if (S.commentBox) { S.commentBox = null; renderDiff(); return; }
      if (typing) { e.target.blur(); return; }
      if (S.sel) { S.sel = null; applySel(); }
      return;
    }
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && S.submit && S.submit.state === "edit") { doSubmit(); return; }
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); toast("⌘K: open any PR, jump to files, run any action"); return; }
    if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.key === "?") { openHelp(); return; }
    if (gPressed && e.key === "d") { S.view = "dashboard"; S.sel = null; render(); gPressed = false; return; }
    gPressed = e.key === "g";
    if (S.view !== "pr" || $("#modal-root").innerHTML) return;
    const k = e.key.toLowerCase();
    if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); moveCursor(e.key === "ArrowDown" ? 1 : -1, e.shiftKey); }
    else if (k === "a" && S.sel) { e.preventDefault(); const th = openThreadForSelection(); if (th) focusThread(th); }
    else if (k === "c" && S.sel) { e.preventDefault(); $("[data-act=comment-sel]")?.click(); }
    else if (["1", "2", "3"].includes(k) && S.sel) { const q = M.quick[+k - 1]; const th = openThreadForSelection(); ask(th, q.prompt, q.kind); }
    else if (k === "n" || k === "p") jumpThread(k === "n" ? 1 : -1);
    else if (k === "d") toggleDrawer();
    else if (k === "j" || k === "k") {
      const cards = $$(".file-card");
      const pane = $("#diff");
      const top = pane.scrollTop;
      let idx = k === "j" ? cards.findIndex((c) => c.offsetTop > top + 20) : Math.max(0, cards.findIndex((c) => c.offsetTop >= top - 5) - 1);
      if (idx < 0) idx = cards.length - 1;
      cards[idx].scrollIntoView({ block: "start", behavior: "smooth" });
    } else if (k === "v") {
      const cards = $$(".file-card");
      const pane = $("#diff");
      const cur = cards.filter((c) => c.offsetTop <= pane.scrollTop + 40).pop() || cards[0];
      cur.querySelector("input[type=checkbox]")?.click();
    }
  });
  window.addEventListener("resize", () => placeSelBar());

  render();
  let onboarded = false;
  try { onboarded = localStorage.getItem("lgtme-mock-onboarded") === "1"; } catch { /* ignore */ }
  if (!onboarded) openOnboarding();
})();
