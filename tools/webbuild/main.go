// Command webbuild bundles the web UI (web/src) into web/dist with esbuild's Go
// API, so building LGTMe never needs Node.js. It runs from `go generate` in the
// web directory. The output is deterministic: the same sources give the same
// bytes, so CI can check that the committed web/dist is up to date.
package main

import (
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// vendored maps each bare import used by the sources (or by the vendored
// packages themselves) to its file under web/vendor.
var vendored = map[string]string{
	"preact":               "vendor/preact/dist/preact.mjs",
	"preact/hooks":         "vendor/preact/hooks/dist/hooks.mjs",
	"preact/jsx-runtime":   "vendor/preact/jsx-runtime/dist/jsxRuntime.mjs",
	"@preact/signals":      "vendor/@preact/signals/dist/signals.mjs",
	"@preact/signals-core": "vendor/@preact/signals-core/dist/signals-core.mjs",
}

// static files copied from src to dist unchanged.
var static = []string{"index.html", "styles.css", "favicon.svg"}

func main() {
	log.SetFlags(0)
	log.SetPrefix("webbuild: ")
	dir := flag.String("dir", ".", "the web directory (holds src, vendor and dist)")
	flag.Parse()
	if err := build(*dir); err != nil {
		log.Fatal(err)
	}
}

func build(dir string) error {
	root, err := filepath.Abs(dir)
	if err == nil {
		// esbuild reports real paths, which must sit under dist below.
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "src", "main.tsx")); err != nil {
		return fmt.Errorf("%s is not the web directory: %w", root, err)
	}
	dist := filepath.Join(root, "dist")

	res := api.Build(api.BuildOptions{
		AbsWorkingDir:     root,
		EntryPoints:       []string{"src/main.tsx"},
		Outfile:           "dist/app.js",
		Bundle:            true,
		Write:             false,
		Format:            api.FormatESModule,
		Platform:          api.PlatformBrowser,
		Target:            api.ES2022,
		MinifyWhitespace:  true,
		MinifyIdentifiers: true,
		MinifySyntax:      true,
		Sourcemap:         api.SourceMapLinked,
		LegalComments:     api.LegalCommentsEndOfFile,
		Charset:           api.CharsetUTF8,
		JSX:               api.JSXAutomatic,
		JSXImportSource:   "preact",
		Define:            map[string]string{"process.env.NODE_ENV": `"production"`},
		Drop:              api.DropDebugger,
		LogLevel:          api.LogLevelWarning,
		Plugins:           []api.Plugin{vendorPlugin(root)},
	})
	if len(res.Errors) > 0 {
		return fmt.Errorf("esbuild failed with %d error(s)", len(res.Errors))
	}
	written := map[string][]byte{}
	for _, f := range res.OutputFiles {
		rel, err := filepath.Rel(dist, f.Path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("unexpected output path %s", f.Path)
		}
		written[rel] = f.Contents
	}

	if err := os.RemoveAll(dist); err != nil {
		return err
	}
	if err := os.Mkdir(dist, 0o750); err != nil {
		return err
	}
	src, err := os.OpenRoot(filepath.Join(root, "src"))
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenRoot(dist)
	if err != nil {
		return err
	}
	defer out.Close()
	for _, name := range static {
		b, err := src.ReadFile(name)
		if err != nil {
			return err
		}
		written[name] = b
	}
	names := make([]string, 0, len(written))
	for name := range written {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := out.WriteFile(name, written[name], 0o644); err != nil { // #nosec G306 -- public build output
			return err
		}
		if name == "app.js" || name == "styles.css" {
			fmt.Fprintf(os.Stderr, "webbuild: dist/%-10s %7d bytes, %6d gzipped\n", name, len(written[name]), gzipSize(written[name]))
		}
	}
	return nil
}

// vendorPlugin resolves bare imports to the vendored files and refuses any
// other bare import, so nothing is ever fetched from node_modules.
func vendorPlugin(root string) api.Plugin {
	return api.Plugin{
		Name: "vendor",
		Setup: func(b api.PluginBuild) {
			b.OnResolve(api.OnResolveOptions{Filter: `^[^./]`}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
				p, ok := vendored[args.Path]
				if !ok {
					return api.OnResolveResult{}, fmt.Errorf("%q is not vendored (see web/vendor/VENDOR.md)", args.Path)
				}
				return api.OnResolveResult{Path: filepath.Join(root, filepath.FromSlash(p))}, nil
			})
		},
	}
}

func gzipSize(b []byte) int {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Len()
}
