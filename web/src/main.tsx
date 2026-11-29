// Entry point: exchanges the one-time key from the URL for a session token,
// then routes to the PR page (/#/pr/{owner}/{repo}/{number}).
import { signal } from "@preact/signals";
import { render } from "preact";
import { api, getToken, setOnUnauthorized, setToken, type PRRef } from "./api";
import { ErrorBoundary, Gate, NoToken, openCommand, PRPage } from "./app";
import { Spinner } from "./bits";

const authed = signal(!!getToken());
const route = signal<PRRef | null>(null);
const authError = signal<string | null>(null);
const exchanging = signal(false);

setOnUnauthorized(() => {
  setToken(null);
  authed.value = false;
});

function parseRoute(hash: string): { ref: PRRef | null; key: string | null } {
  const h = hash.replace(/^#/, "");
  const m = /^\/pr\/([^/?&#]+)\/([^/?&#]+)\/(\d+)/.exec(h);
  if (m) return { ref: { owner: decodeURIComponent(m[1]), repo: decodeURIComponent(m[2]), number: Number(m[3]) }, key: null };
  const q = new URLSearchParams(h);
  const k = q.get("k");
  const p = q.get("pr");
  let ref: PRRef | null = null;
  const pm = p ? /^([^/]+)\/([^/#]+)(?:\/|#)(\d+)$/.exec(p) : null;
  if (pm) ref = { owner: pm[1], repo: pm[2], number: Number(pm[3]) };
  return { ref, key: k };
}

const routeHash = (r: PRRef | null) => (r ? `#/pr/${encodeURIComponent(r.owner)}/${encodeURIComponent(r.repo)}/${r.number}` : "#/");

async function boot() {
  const { ref, key } = parseRoute(location.hash);
  route.value = ref;
  if (key) {
    // Never leave the one-time key in the address bar or history.
    history.replaceState(null, "", location.pathname + location.search + routeHash(ref));
    exchanging.value = true;
    try {
      const { token } = await api.session(key);
      setToken(token);
      authed.value = true;
    } catch {
      authError.value = "This link has already been used or has expired.";
    } finally {
      exchanging.value = false;
    }
  }
}

window.addEventListener("hashchange", () => {
  const { ref, key } = parseRoute(location.hash);
  if (key) boot();
  else route.value = ref;
});

function Root() {
  if (exchanging.value)
    return (
      <div class="boot">
        <Spinner /> Signing in…
      </div>
    );
  if (!authed.value) {
    if (authError.value)
      return (
        <Gate title="This link has expired">
          <p>{authError.value} Each link from the terminal works once; run the command again for a new one:</p>
          <pre class="cmd">{openCommand(route.value)}</pre>
        </Gate>
      );
    return <NoToken route={route.value} />;
  }
  const r = route.value;
  if (!r)
    return (
      <Gate title="Which pull request?">
        <p>Open a pull request from the terminal:</p>
        <pre class="cmd">{openCommand(null)}</pre>
      </Gate>
    );
  const k = `${r.owner}/${r.repo}/${r.number}`;
  return (
    <ErrorBoundary key={k}>
      <PRPage key={k} route={r} />
    </ErrorBoundary>
  );
}

boot();
render(<Root />, document.getElementById("app")!);
