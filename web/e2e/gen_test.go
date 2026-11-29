//go:build e2e

package e2e

import (
	"fmt"
	"os"

	"github.com/akshaysangma/lgtme/web/devserver"
)

// genFiles makes n synthetic Go files of about lines lines each, as one hunk
// per 40 lines. added makes every file entirely new (all "add" lines).
func genFiles(n, lines int, added bool) []devserver.File {
	files := make([]devserver.File, n)
	for f := range files {
		file := devserver.File{Path: fmt.Sprintf("pkg/mod%d/file_%03d.go", f/4, f), Status: "modified"}
		if added {
			file.Status = "added"
		}
		old, nw := 1, 1
		for start := 0; start < lines; start += 40 {
			h := devserver.Hunk{}
			oldStart, newStart := old, nw
			for i := start; i < lines && i < start+40; i++ {
				text := fmt.Sprintf("\tv%d := compute(%d, %q) // line %d", i, i*7, "x", i)
				switch {
				case added:
					h.Lines = append(h.Lines, devserver.Line{K: "add", N: nw, T: text})
					nw++
					file.Additions++
				case i%9 == 4:
					h.Lines = append(h.Lines, devserver.Line{K: "del", O: old, T: text})
					old++
					file.Deletions++
				case i%9 == 5:
					h.Lines = append(h.Lines, devserver.Line{K: "add", N: nw, T: text + " // changed"})
					nw++
					file.Additions++
				default:
					h.Lines = append(h.Lines, devserver.Line{K: "ctx", O: old, N: nw, T: text})
					old++
					nw++
				}
			}
			if added {
				h.Header = fmt.Sprintf("@@ -0,0 +%d,%d @@", newStart, nw-newStart)
			} else {
				h.Header = fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, old-oldStart, newStart, nw-newStart)
			}
			file.Hunks = append(file.Hunks, h)
			if !added {
				old += 20 // a gap between hunks
				nw += 20
			}
		}
		files[f] = file
	}
	return files
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
