package web

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// themeTokens reads the custom properties of the dark theme (the first :root
// block) and the light one (the :root inside prefers-color-scheme: light,
// over the dark values) from styles.css.
func themeTokens(t *testing.T) map[string]map[string]string {
	t.Helper()
	b, err := os.ReadFile("src/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	block := func(from int) string {
		i := strings.Index(css[from:], ":root {")
		if i < 0 {
			t.Fatal("no :root block")
		}
		i += from
		j := strings.Index(css[i:], "\n}")
		if from > 0 {
			j = strings.Index(css[i:], "\n  }")
		}
		return css[i : i+j]
	}
	decl := regexp.MustCompile(`(--[\w-]+):\s*([^;]+);`)
	read := func(s string, into map[string]string) {
		for _, m := range decl.FindAllStringSubmatch(s, -1) {
			into[m[1]] = strings.TrimSpace(m[2])
		}
	}
	dark := map[string]string{}
	read(block(0), dark)
	light := map[string]string{}
	for k, v := range dark {
		light[k] = v
	}
	at := strings.Index(css, "@media (prefers-color-scheme: light)")
	if at < 0 {
		t.Fatal("no light theme")
	}
	read(block(at), light)
	return map[string]map[string]string{"dark": dark, "light": light}
}

type rgba struct{ r, g, b, a float64 }

func colour(t *testing.T, toks map[string]string, v string) rgba {
	t.Helper()
	for range 5 {
		m := regexp.MustCompile(`^var\((--[\w-]+)\)$`).FindStringSubmatch(v)
		if m == nil {
			break
		}
		v = toks[m[1]]
	}
	if m := regexp.MustCompile(`^#([0-9a-fA-F]{6})$`).FindStringSubmatch(v); m != nil {
		n, _ := strconv.ParseUint(m[1], 16, 32)
		return rgba{float64(n >> 16), float64(n >> 8 & 0xff), float64(n & 0xff), 1}
	}
	if m := regexp.MustCompile(`^rgba\(\s*(\d+),\s*(\d+),\s*(\d+),\s*([\d.]+)\s*\)$`).FindStringSubmatch(v); m != nil {
		f := func(s string) float64 { x, _ := strconv.ParseFloat(s, 64); return x }
		return rgba{f(m[1]), f(m[2]), f(m[3]), f(m[4])}
	}
	t.Fatalf("can't read colour %q", v)
	return rgba{}
}

func (c rgba) over(bg rgba) rgba {
	mix := func(f, b float64) float64 { return math.Round(f*c.a + b*(1-c.a)) }
	return rgba{mix(c.r, bg.r), mix(c.g, bg.g), mix(c.b, bg.b), 1}
}

func (c rgba) luminance() float64 {
	lin := func(v float64) float64 {
		v /= 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

func contrast(a, b rgba) float64 {
	la, lb := a.luminance(), b.luminance()
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// hue in degrees and saturation (HSL) of an opaque colour.
func (c rgba) hueSat() (float64, float64) {
	r, g, b := c.r/255, c.g/255, c.b/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l, d := (mx+mn)/2, mx-mn
	if d == 0 {
		return 0, 0
	}
	s := d / (1 - math.Abs(2*l-1))
	var h float64
	switch mx {
	case r:
		h = math.Mod((g-b)/d, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h, s
}

var codeRoles = []string{"keyword", "string", "comment", "constant", "type", "function", "tag"}

// lineBackgrounds are the backgrounds code sits on: plain, added and deleted
// lines, and the changed parts of added and deleted lines.
func lineBackgrounds(t *testing.T, toks map[string]string) map[string]rgba {
	bg := colour(t, toks, toks["--bg"])
	add := colour(t, toks, toks["--add-bg"]).over(bg)
	del := colour(t, toks, toks["--del-bg"]).over(bg)
	return map[string]rgba{
		"plain":            bg,
		"added":            add,
		"deleted":          del,
		"added, changed":   colour(t, toks, toks["--add-word"]).over(add),
		"deleted, changed": colour(t, toks, toks["--del-word"]).over(del),
	}
}

// Every code colour, and plain text, reads at 4.5:1 or more on every line
// background, in both themes.
func TestCodeColoursContrast(t *testing.T) {
	for theme, toks := range themeTokens(t) {
		for bgName, bg := range lineBackgrounds(t, toks) {
			for _, role := range append([]string{"text"}, codeRoles...) {
				name := "--code-" + role
				if role == "text" {
					name = "--text"
				}
				v, ok := toks[name]
				if !ok {
					t.Fatalf("%s: no %s", theme, name)
				}
				if c := contrast(colour(t, toks, v), bg); c < 4.5 {
					t.Errorf("%s: %s %s on %s lines: %.2f:1, want ≥ 4.5", theme, name, v, bgName, c)
				}
			}
		}
	}
}

// Changed parts keep the diff's rule that added reads lighter than deleted,
// so the two differ in greyscale too.
func TestChangedPartsDifferInLuminance(t *testing.T) {
	for theme, toks := range themeTokens(t) {
		bgs := lineBackgrounds(t, toks)
		if a, d := bgs["added, changed"].luminance(), bgs["deleted, changed"].luminance(); a <= d {
			t.Errorf("%s: changed parts: added %.3f isn't lighter than deleted %.3f", theme, a, d)
		}
	}
}

// Code colours stay clear of the diff's green and red and the AI's indigo and violet.
func TestCodeColoursAvoidReservedHues(t *testing.T) {
	for theme, toks := range themeTokens(t) {
		for _, role := range codeRoles {
			h, s := colour(t, toks, toks["--code-"+role]).hueSat()
			if s < 0.15 {
				continue // a grey
			}
			var clash string
			switch {
			case h >= 80 && h < 170:
				clash = "green"
			case h >= 335 || h < 15:
				clash = "red"
			case h >= 228 && h < 335:
				clash = "indigo, violet or magenta"
			}
			if clash != "" {
				t.Errorf("%s: --code-%s %s is %s (hue %.0f°)", theme, role, toks["--code-"+role], clash, h)
			}
		}
	}
}

// For the pull request description: the measured contrast table.
func TestCodeColoursReport(t *testing.T) {
	if os.Getenv("LGTME_CONTRAST_REPORT") == "" {
		t.Skip("set LGTME_CONTRAST_REPORT=1 to print the table")
	}
	for _, theme := range []string{"dark", "light"} {
		toks := themeTokens(t)[theme]
		bgs := lineBackgrounds(t, toks)
		for _, role := range append(codeRoles, "text") {
			name := "--code-" + role
			if role == "text" {
				name = "--text"
			}
			c := colour(t, toks, toks[name])
			fmt.Printf("| %s | %s | %s | %.1f | %.1f | %.1f | %.1f | %.1f |\n", theme, role, toks[name], contrast(c, bgs["plain"]), contrast(c, bgs["added"]), contrast(c, bgs["deleted"]), contrast(c, bgs["added, changed"]), contrast(c, bgs["deleted, changed"]))
		}
	}
}
