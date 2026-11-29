// The file tree: files by folder with change counts, threads and drafts, the
// file you're reading, and how many you've marked viewed.
import { Icon } from "./bits";
import { FileStatus } from "./diff";
import { isViewed } from "./prefs";
import { anchorIndex, drafts, files } from "./store";
import { currentFile, scrollToFile } from "./ui";

export function FileTree() {
  const fs = files.value;
  const idx = anchorIndex.value;
  const cur = currentFile.value;
  const groups = new Map<string, typeof fs>();
  const nDrafts = new Map<string, number>();
  for (const d of drafts.value.values()) nDrafts.set(d.anchor.path, (nDrafts.get(d.anchor.path) || 0) + 1);
  let viewed = 0;
  for (const fm of fs) {
    const p = fm.f.path;
    const dir = p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "";
    if (!groups.has(dir)) groups.set(dir, []);
    groups.get(dir)!.push(fm);
    if (isViewed(p, fm.vkey)) viewed++;
  }
  return (
    <nav class="tree" aria-label="Changed files">
      <div class="tree-h">
        <span>
          {fs.length} file{fs.length === 1 ? "" : "s"}
        </span>
        <span class="spacer" />
        <span class="progress-l" id="viewed-count">
          {viewed} of {fs.length} viewed
        </span>
      </div>
      <progress class="progress" max={fs.length || 1} value={viewed} aria-labelledby="viewed-count" />
      {[...groups].map(([dir, list]) => (
        <div key={dir} class="tree-group">
          {dir && <div class="tree-dir">{dir}/</div>}
          {list.map((fm) => {
            let nt = 0;
            for (const b of idx.get(fm.f.path)?.at.values() || []) nt += b.threads.length;
            const nd = nDrafts.get(fm.f.path) || 0;
            const name = fm.f.path.slice(fm.f.path.lastIndexOf("/") + 1);
            const seen = isViewed(fm.f.path, fm.vkey);
            const on = cur === fm.idx;
            return (
              <button
                key={fm.f.path}
                class={`tree-file ${on ? "on" : ""} ${dir ? "" : "root"} ${seen ? "seen" : ""}`}
                title={fm.f.path}
                aria-current={on ? "location" : undefined}
                onClick={() => scrollToFile(fm.idx)}
              >
                <FileStatus status={fm.f.status} />
                <span class="fname">{name}</span>
                {seen && (
                  <span class="seen-mark" title="Viewed">
                    <Icon name="check" label="viewed" />
                  </span>
                )}
                {nt > 0 && (
                  <span class="tc" title={`${nt} AI thread${nt === 1 ? "" : "s"}`}>
                    <Icon name="ai" label="AI threads" />
                    {nt}
                  </span>
                )}
                {nd > 0 && (
                  <span class="dc" title={`${nd} draft${nd === 1 ? "" : "s"}`}>
                    {nd}
                  </span>
                )}
                <span class="fdelta">
                  <span class="a">+{fm.f.additions}</span> <span class="d">−{fm.f.deletions}</span>
                </span>
              </button>
            );
          })}
        </div>
      ))}
    </nav>
  );
}
