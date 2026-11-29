# Vendored JavaScript packages

The web UI is bundled by `tools/webbuild` (esbuild's Go API), so building LGTMe never
needs Node.js or npm. The packages below are copied from the official npm registry
tarballs. Only the ESM `dist` files (with their source maps) and each package's
`LICENSE` are kept; the directory layout mirrors the package so the files can be
compared with the tarball.

| Package | Version | Tarball | SHA-256 of the tarball | Licence |
|---|---|---|---|---|
| `preact` | 11.2.0 | https://registry.npmjs.org/preact/-/preact-11.2.0.tgz | `3c4456766bd32b6b534d52bf4e9c2a29b33e7eedf6e96ed479300ba1a7888ebf` | MIT |
| `@preact/signals` | 2.11.4 | https://registry.npmjs.org/@preact/signals/-/signals-2.11.4.tgz | `66ea8221dd8aaa0da2365d49c3f116b071d56cfb63b2e16c072c6b4e08a928b7` | MIT |
| `@preact/signals-core` | 1.14.5 | https://registry.npmjs.org/@preact/signals-core/-/signals-core-1.14.5.tgz | `94c421ac996214c94f532fb4c43d8ede048a16df0cd9538ffb965174dbe8daba` | MIT |

Files taken from each tarball (`package/` prefix removed):

- `preact`: `LICENSE`, `dist/preact.mjs`, `hooks/dist/hooks.mjs`,
  `jsx-runtime/dist/jsxRuntime.mjs` (and their `.map` files)
- `@preact/signals`: `LICENSE`, `dist/signals.mjs` (and `.map`)
- `@preact/signals-core`: `LICENSE`, `dist/signals-core.mjs` (and `.map`)

The import paths these files resolve to are listed in `tools/webbuild/main.go`.

## Updating

```sh
v=11.2.0   # new version
curl -sSfLO "https://registry.npmjs.org/preact/-/preact-$v.tgz"
sha256sum "preact-$v.tgz"     # record it in the table above
tar -xzf "preact-$v.tgz"      # copy the files listed above into web/vendor/preact/
go generate ./web/...         # rebuild web/dist and commit both
```

`@preact/signals` declares a dependency on `@preact/signals-core`; keep their versions
compatible (see its `package.json`).
