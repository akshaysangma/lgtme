# Web UI

The review UI: TypeScript + [Preact](https://preactjs.com) with `@preact/signals`,
bundled by esbuild through its Go API. No Node.js or npm is needed.

| Path | What |
|---|---|
| `src/` | Sources. `main.tsx` is the entry point; `styles.css` holds the design tokens (see `docs/design/visual-language.md`). |
| `vendor/` | Preact and signals, copied from the npm tarballs (`vendor/VENDOR.md`). |
| `dist/` | Build output, committed and embedded by `embed.go`. CI checks it is up to date. |
| `devserver/` | A fake API with scripted answers (build tags `devserver`, `e2e`). |
| `e2e/` | Headless Chrome tests against the fake API (build tag `e2e`). |

```sh
make web         # go generate ./web/...  → web/dist (prints the bundle size)
make devserver   # UI + fake API on http://127.0.0.1:8484 (prints one-time links)
make e2e         # browser tests; set LGTME_CHROME (and LGTME_E2E_SHOTS for screenshots)
```

Rules: no inline scripts or styles (the server sends a strict CSP), no raw HTML from
strings (agent Markdown is rendered by `src/markdown.tsx` into Preact nodes), and the
diff follows the performance rules in `docs/design/ux-research.md`.
