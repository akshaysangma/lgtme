// Keyboard shortcuts (the list is in help.tsx).
import { files } from "./store";
import { toggleViewed } from "./diff";
import {
  clampToHunk,
  clearSelection,
  closeComposer,
  composer,
  currentFile,
  cursor,
  drawerOpen,
  fileCollapsed,
  helpOpen,
  nav,
  openComposer,
  scrollBehavior,
  rowEl,
  scrollToFile,
  sel,
  submitOpen,
  toggleSplit,
} from "./ui";

/** The first diff row visible below the sticky file header, if any. */
function firstVisibleRow(): { fi: number; i: number } | null {
  const pane = document.getElementById("diff");
  if (!pane) return null;
  const r = pane.getBoundingClientRect();
  for (let y = r.top + 48; y < r.bottom; y += 16) {
    const hit = document.elementFromPoint(r.left + r.width / 4, y);
    const cell = hit?.closest?.("[data-i]") as HTMLElement | null;
    const tr = hit?.closest?.("tr[data-f]") as HTMLElement | null;
    if (cell && tr) return { fi: Number(tr.dataset.f), i: Number(cell.dataset.i) };
  }
  return null;
}

function moveCursor(delta: number, extend: boolean) {
  const fs = files.value;
  const open = (fi: number) => fs[fi].rows.length > 0 && !fileCollapsed(fs[fi]);
  if (!fs.some((_, fi) => open(fi))) return;
  const s = sel.value;
  let c = cursor.value ?? (s ? { fi: s.fi, i: s.b } : null);
  if (c && !fs[c.fi]?.rows[c.i]) c = null;
  if (!c) {
    c = firstVisibleRow();
    if (!c) {
      let fi = currentFile.value;
      while (fi < fs.length && !open(fi)) fi++;
      if (fi >= fs.length) fi = fs.findIndex((_, i) => open(i));
      c = { fi, i: 0 };
    }
  } else if (extend) {
    const fm = fs[c.fi];
    const base = s && s.fi === c.fi ? s : { fi: c.fi, a: c.i, b: c.i };
    const b = clampToHunk(fm, base.a, base.b + delta);
    sel.value = { ...base, b };
    c = { fi: c.fi, i: b };
  } else {
    let { fi, i } = c;
    i += delta;
    while (i < 0 || i >= fs[fi].rows.length || !open(fi)) {
      const nf = i < 0 ? fi - 1 : fi + 1;
      if (nf < 0 || nf >= fs.length) {
        ({ fi, i } = c);
        break;
      }
      fi = nf;
      i = delta < 0 ? fs[fi].rows.length - 1 : 0;
    }
    c = { fi, i };
    if (sel.value) sel.value = null;
  }
  closeComposer();
  cursor.value = c;
  currentFile.value = c.fi;
  nav.at = performance.now();
  const el = rowEl(c.fi, c.i);
  el?.scrollIntoView({ block: "nearest", behavior: scrollBehavior(el) === "auto" ? "auto" : "instant" });
}

function selectCursorLine() {
  if (sel.value) return true;
  const c = cursor.value;
  if (!c) return false;
  sel.value = { fi: c.fi, a: c.i, b: c.i };
  return true;
}

function jumpThread(dir: 1 | -1) {
  const pane = document.getElementById("diff");
  if (!pane) return;
  const top = pane.getBoundingClientRect().top;
  const els = [...pane.querySelectorAll<HTMLElement>("[data-thread]")];
  const target = dir > 0 ? els.find((el) => el.getBoundingClientRect().top > top + 64) : els.reverse().find((el) => el.getBoundingClientRect().top < top - 8);
  if (target) {
    nav.at = performance.now();
    target.scrollIntoView({ block: "start", behavior: scrollBehavior(target) });
  }
}

export function onKey(e: KeyboardEvent) {
  // Open dialogs handle their own keys (dialog.tsx).
  if (helpOpen.value || submitOpen.value) return;
  const t = e.target as HTMLElement | null;
  const typing = !!t?.closest?.("input, textarea, select, [contenteditable='true']");
  if (e.key === "Escape") {
    if (typing) t!.blur();
    else if (composer.value) closeComposer();
    else if (drawerOpen.value) drawerOpen.value = false;
    else if (sel.value || cursor.value) {
      clearSelection();
      cursor.value = null;
    } else return;
    e.preventDefault();
    return;
  }
  if (typing || e.altKey || e.metaKey || e.ctrlKey) return;
  let handled = true;
  switch (e.key) {
    case "?":
      helpOpen.value = true;
      break;
    case "j":
      scrollToFile(currentFile.value + 1);
      break;
    case "k":
      scrollToFile(currentFile.value - 1);
      break;
    case "s":
      toggleSplit();
      break;
    case "v": {
      const fm = files.value[currentFile.value];
      if (fm) toggleViewed(fm);
      break;
    }
    case "n":
      jumpThread(1);
      break;
    case "p":
      jumpThread(-1);
      break;
    case "d":
      drawerOpen.value = !drawerOpen.value;
      break;
    case "a":
      if (selectCursorLine()) openComposer("ask");
      else window.dispatchEvent(new Event("lgtme:ask-pr"));
      break;
    case "c":
      if (selectCursorLine()) openComposer("comment");
      else handled = false;
      break;
    case "ArrowDown":
    case "ArrowUp":
      moveCursor(e.key === "ArrowDown" ? 1 : -1, e.shiftKey);
      break;
    default:
      handled = false;
  }
  if (handled) e.preventDefault();
}
