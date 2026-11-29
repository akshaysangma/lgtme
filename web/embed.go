// Package web holds the browser UI. The sources live in src and are bundled
// into dist by tools/webbuild (esbuild's Go API); dist is committed and
// embedded into the lgtme binary.
package web

import "embed"

//go:generate go run ../tools/webbuild

// Dist is the built UI: index.html, app.js (+ source map), styles.css and favicon.svg.
//
//go:embed dist
var Dist embed.FS
