package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDistIsEmbedded(t *testing.T) {
	for _, name := range []string{"index.html", "app.js", "app.js.map", "styles.css", "favicon.svg"} {
		b, err := fs.ReadFile(Dist, "dist/"+name)
		if err != nil {
			t.Fatalf("%s: %v (run `go generate ./web/...`)", name, err)
		}
		if len(b) == 0 {
			t.Errorf("%s is empty", name)
		}
	}
}

// The server sends a strict CSP (script-src 'self'; style-src 'self'), so the
// page must not rely on inline scripts, inline styles or event-handler attributes.
func TestIndexHasNothingInline(t *testing.T) {
	b, err := fs.ReadFile(Dist, "dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, m := range regexp.MustCompile(`(?is)<script\b[^>]*>(.*?)</script>`).FindAllStringSubmatch(html, -1) {
		if strings.TrimSpace(m[1]) != "" || !strings.Contains(m[0], "src=") {
			t.Errorf("inline script: %s", m[0])
		}
	}
	for _, re := range []string{`(?i)<style\b`, `(?i)\sstyle\s*=`, `(?i)\son[a-z]+\s*=`, `(?i)javascript:`} {
		if loc := regexp.MustCompile(re).FindStringIndex(html); loc != nil {
			t.Errorf("index.html matches %s at %q", re, html[loc[0]:min(len(html), loc[1]+20)])
		}
	}
}

// The UI never builds HTML from strings: text reaches the DOM only through Preact.
func TestSourcesAvoidRawHTML(t *testing.T) {
	files, err := filepath.Glob("src/*.ts*")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"dangerouslySetInnerHTML", "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval("} {
			if strings.Contains(string(b), s) {
				t.Errorf("%s uses %s", f, s)
			}
		}
	}
}
