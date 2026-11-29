// Code spans in answers that name a file of this PR (`retry.go:60`,
// `internal/fetch/retry.go:60-75`, `cmd/sync/main.go`) become links that jump
// to those lines in the diff. Paths that aren't in the PR stay plain code.
import { setCodeRef } from "./markdown";
import { fileIndex, files } from "./store";
import type { Anchor } from "./types";
import { jumpTo } from "./ui";

const REF = /^([\w.@+/-]+)(?::(\d+)(?:\s*[-–]\s*(\d+))?|#L(\d+)(?:-L?(\d+))?)?$/;

function resolvePath(p: string): string | null {
  p = p.replace(/^\.\//, "").replace(/^[ab]\//, "");
  if (fileIndex.value.has(p)) return p;
  let found: string | null = null;
  for (const fm of files.value) {
    if (fm.f.path.endsWith("/" + p)) {
      if (found) return null; // ambiguous
      found = fm.f.path;
    }
  }
  return found;
}

export function codeAnchor(code: string): Anchor | null {
  const m = REF.exec(code.trim());
  if (!m) return null;
  const line = Number(m[2] || m[4] || 0);
  const end = Number(m[3] || m[5] || 0) || line;
  // A bare name ("retry.go") is too often just a mention; a path or a line makes it a reference.
  if (!line && !m[1].includes("/")) return null;
  const path = resolvePath(m[1]);
  if (!path) return null;
  if (!line) return { path, fileLevel: true };
  const fm = fileIndex.value.get(path)!;
  for (const side of ["RIGHT", "LEFT"] as const) {
    if (fm.rowByKey.has(`${side}:${end}`)) {
      const a: Anchor = { path, side, line: end };
      if (end > line && fm.rowByKey.has(`${side}:${line}`)) {
        a.startSide = side;
        a.startLine = line;
      }
      return a;
    }
  }
  return { path, fileLevel: true }; // the file is in the PR but that line isn't in the diff
}

setCodeRef((code, k) => {
  const a = codeAnchor(code);
  if (!a) return null;
  return (
    <button key={k} class="code-ref" data-ref={code} title={a.fileLevel ? "Show the file in the diff" : "Show these lines in the diff"} onClick={() => jumpTo(a)}>
      <code>{code}</code>
    </button>
  );
});
