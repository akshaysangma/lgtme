# LGTMe brand assets

The mark is a heavy **L** holding an indigo block: the block is the lines you
selected, and the "me" in LGTMe. The wordmark repeats it: **LGTM** followed by
the same block with the **e** knocked out of it, then a text caret, like
selected text. There is no check mark on purpose: LGTMe helps you review; it
doesn't approve anything for you. Design notes: `docs/design/logo-brief.md`.

| File | Use |
|---|---|
| `lockup-dark.svg`, `lockup-light.svg` | Mark + wordmark, for dark / light backgrounds (README, site) |
| `wordmark-dark.svg`, `wordmark-light.svg` | Wordmark alone, the preferred horizontal logo |
| `mark-dark.svg`, `mark-light.svg` | Mark alone, for dark / light backgrounds |
| `mark-mono.svg` | One colour (`currentColor`), for embossing, stickers, single-ink print |
| `app-icon.svg` | App and social icon (mark on a graphite tile) |
| `favicon.svg` | Browser tab icon: the pixel-snapped 16 px variant on a tile |

- Accent: indigo `#6C6FF0`. Neutrals: white / graphite `#16181D`.
- On a 64 grid the L spans 8–56 with 14-unit strokes; the block is 22×22 at
  (30, 12), radius 3. Keep the gap between block and L; flush, it reads as a
  shadowed square.
- The 16 px variant (favicon) uses a 16-unit stroke and a 24×24 block so every
  edge lands on a whole pixel.
- The wordmark is Inter ExtraBold converted to outlines (no font needed to
  render it). Inter is © The Inter Project Authors, SIL Open Font License 1.1
  (`INTER-LICENSE.txt`). Drop the caret below about 24 px height if it clutters.
- Don't recolour the block, add effects, or put the mark inside a speech
  bubble or next to a check mark.
