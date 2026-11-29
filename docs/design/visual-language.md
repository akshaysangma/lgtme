# Visual language

LGTMe has its own look. The mockup (`mockup/`) fixes layout and interaction (inline
threads, selection bar, drafts drawer, dialogs); it is not a colour or brand spec. All
tokens live as CSS custom properties at the top of `web/src/styles.css`. Components use
only the role tokens, never raw colours, so a theme is just a different set of values.

## Principles
- **Calm and dense.** Reviewing code is reading. Chrome stays quiet (graphite neutrals,
  hairline borders, small type) so the diff and the conversation carry the contrast.
- **One accent, used for "LGTMe and the AI act here".** Indigo marks the brand, the AI
  (Ask AI, AI threads, findings), selection and focus. Nothing else is indigo.
- **Meaning never depends on hue alone.** Every coloured state also has a shape or
  text: `+`/`−` markers in the diff, icons in tool steps, words on severity chips.
- **Universal diff conventions stay.** Green tints for added lines, red tints for
  deleted ones. We don't reinvent what every reviewer already reads fluently.

## Tokens

| Group | Tokens | Notes |
|---|---|---|
| Neutrals | `--gray-0` … `--gray-9` | Graphite with a slight cool cast (dark: `#0f1114` → `#e7e9ec`). Not GitHub's palette. |
| Roles | `--bg`, `--surface`, `--raised`, `--raised-2`, `--hover`, `--border`, `--border-strong`, `--text`, `--text-muted`, `--text-subtle` | Surfaces step up in lightness (dark) or are white on a tinted page (light). |
| Accent | `--accent` (text and icons), `--accent-solid` (filled buttons), `--accent-on`, `--accent-tint`, `--accent-tint-2`, `--accent-border` | LGTMe indigo. Text accent and fill differ so both pass contrast. |
| Semantic | `--success`, `--warning`, `--danger`, `--info`, each with `-tint` | Severity chips: blocker = danger, major = warning, minor = info, nit = neutral. |
| Diff | `--add-bg`, `--add-gutter`, `--add-mark`, `--del-bg`, `--del-gutter`, `--del-mark`, `--hunk-bg`; `--add-word`, `--del-word` (with `-line`) | See colour vision below. The `-word` tints mark the changed part within a line, over the line's tint, with an underline in the `-line` colour. |
| Code | `--code-keyword`, `--code-string`, `--code-comment`, `--code-constant`, `--code-type`, `--code-function`, `--code-tag` | Syntax colours: muted orange, sky, grey (italic), gold, cyan, blue and tan. Never green, red, indigo or violet, so they don't read as the diff tints or the AI. |
| Selection | `--sel-bg`, `--sel-gutter`, `--sel-edge`, `--flash` | Indigo, layered *over* the add/delete tint so both remain visible. |
| Focus | `--focus-ring` | 2 px gap in the page colour, then 2 px accent, on `:focus-visible` only. |
| Shape | `--r-1` 4, `--r-2` 6, `--r-3` 10, `--r-pill` | Small radii for controls, 10 px for cards and threads. |
| Spacing | `--s-1` 4 … `--s-8` 32 | 4 px base. |
| Type | `--font-ui` (system UI stack), `--font-mono` (`ui-monospace` stack), `--fs-xs` 11 … `--fs-xl` 18, `--fs-code` 12.5 / `--lh-code` 20 | Hierarchy: 18 semibold PR title, 15 dialog titles, 13 body, 12 meta, 11 labels in caps. |
| Elevation | `--shadow-1` (cards), `--shadow-2` (selection bar, toasts), `--shadow-3` (dialogs, drawer), `--scrim` | Flat by default; elevation means "floating above the diff". |

## Themes
Dark is the default. `prefers-color-scheme: light` swaps the values; nothing else changes.
Measured contrast (WCAG 2.x, against the page and card backgrounds):

- Body text ≥ 12.9:1, muted text ≥ 7.2:1, subtle text ≥ 4.9:1 (dark) and ≥ 5.2:1 (light).
- Accent text ≥ 6.4:1; white on the accent fill 5.7:1 (dark) and 6.3:1 (light).
- Semantic colours ≥ 4.9:1 on cards in both themes; warning text on its tint ≥ 5.4:1.
- Line numbers on add/delete gutters use `--text-muted` (≥ 5.4:1 on the tint).
- Code colours ≥ 6.8:1 (dark) and ≥ 5.7:1 (light) on plain, added and deleted lines;
  `web/colours_test.go` checks ≥ 4.5:1 and the hue rule for every one, and ≥ 4.5:1 for code
  colours and body text on the changed-part tints too (≥ 4.8:1 measured).

## Colour vision
Red/green deficiency is common among developers, so the diff never relies on hue alone:
- Every changed line has a `+` or `−` marker in its own column, coloured *and* shaped.
- Deletions use a rose red that leans toward magenta (it keeps a blue component that
  deuteranopes and protanopes can still separate from green).
- Adds are lighter than deletes in both themes (relative luminance of the line tint,
  dark 0.017 vs 0.011, light 0.83 vs 0.77; gutters dark 0.037 vs 0.022, light 0.73 vs
  0.62), so the two read differently even in greyscale.
- The changed part within a line is underlined as well as tinted, and its added tint stays
  lighter than its deleted one (dark 0.044 vs 0.026, light 0.71 vs 0.64).

## The mark
A rounded speech bubble with a check: a review comment that says "looks good". It is
drawn in `--accent-solid` with an `--accent-on` check (`web/src/bits.tsx`, `favicon.svg`).
The AI is shown with a small neutral robot-head glyph, never a vendor's logo or sparkle,
and the active agent is named in plain text ("Agent: Claude Code"), per PLAN §0.2.

## Motion
Short (120–200 ms) fades and lifts for popovers, dialogs and new findings; a blinking
caret while text streams. `prefers-reduced-motion: reduce` turns all of it off.
