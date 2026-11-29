// Package highlight colours source code for the diff view. It tokenizes a
// whole file with Chroma, maps the tokens to a few roles and returns, for the
// lines asked for, runs of (role, length): the UI builds the spans itself, so
// no HTML or styles come from here.
package highlight

import (
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// Role is what a run of code is, as far as its colour goes.
type Role int

// The roles; the UI has a colour token for each (web/src/styles.css --code-*).
const (
	Plain    Role = iota
	Keyword       // keywords, operators that are words, preprocessor lines
	String        // strings, characters, regular expressions
	Comment       // comments
	Constant      // numbers and named constants (true, nil, None…)
	Type          // built-in types and class names
	Function      // function and builtin names, decorators
	Tag           // markup tags, attributes, properties and keys
)

// Limits: longer lines stay plain, and so do files with more lines.
const (
	MaxLineLen = 1000
	MaxLines   = 10000
)

// Why a file isn't coloured.
const (
	SkipGenerated = "generated"
	SkipMinified  = "minified"
	SkipLong      = "too_long"
	SkipLanguage  = "language"
)

// Runs of one line, flattened: role, length, role, length… Lengths are in
// UTF-16 code units (JavaScript string indices). A trailing plain run is left
// out.
type Runs []int

var lockFiles = map[string]bool{
	"go.sum": true, "package-lock.json": true, "npm-shrinkwrap.json": true, "yarn.lock": true,
	"pnpm-lock.yaml": true, "bun.lock": true, "Cargo.lock": true, "Gemfile.lock": true,
	"poetry.lock": true, "composer.lock": true, "Pipfile.lock": true, "uv.lock": true,
	"flake.lock": true, "mix.lock": true, "pubspec.lock": true, "Podfile.lock": true,
}

// SkipPath reports why a file isn't coloured, judging by its path alone:
// lock files, generated and minified code, vendored and built files.
func SkipPath(p string) string {
	base := path.Base(p)
	switch {
	case lockFiles[base]:
		return SkipGenerated
	case strings.Contains(base, ".min."), strings.HasSuffix(base, ".map"):
		return SkipMinified
	case strings.HasSuffix(base, ".pb.go"), strings.Contains(base, "_generated."), strings.Contains(base, ".gen."),
		strings.HasPrefix(p, "vendor/"), strings.HasPrefix(p, "node_modules/"), strings.Contains(p, "/node_modules/"):
		return SkipGenerated
	}
	if strings.HasPrefix(p, "dist/") || strings.Contains(p, "/dist/") {
		switch path.Ext(base) {
		case ".js", ".mjs", ".cjs", ".css":
			return SkipGenerated
		}
	}
	return ""
}

// generated reports a "generated, do not edit" marker near the top (Go's
// convention and the @generated tag many tools write).
func generated(text string) bool {
	head := text
	for i, n := 0, 0; i < len(text); i++ {
		if text[i] == '\n' {
			if n++; n == 10 {
				head = text[:i]
				break
			}
		}
	}
	return strings.Contains(head, "DO NOT EDIT") || strings.Contains(head, "@generated")
}

// File colours a whole file and returns the runs of the wanted lines
// (1-based). Lines that are all plain, or longer than MaxLineLen, are left out.
// When the file isn't coloured at all, skip says why.
func File(p, text string, want []int) (lines map[int]Runs, skip string) {
	if s := SkipPath(p); s != "" {
		return nil, s
	}
	if len(want) == 0 {
		return nil, ""
	}
	n := strings.Count(text, "\n") + 1
	switch {
	case n > MaxLines:
		return nil, SkipLong
	case len(text)/n > 300: // minified or data on very long lines
		return nil, SkipMinified
	case generated(text):
		return nil, SkipGenerated
	}
	lexer := lexers.Match(p)
	if lexer == nil || lexer.Config().Name == "plaintext" {
		return nil, SkipLanguage
	}
	// Chroma's default turns every \r into a line break, but git (and the
	// diff) counts lines on \n alone, so line ends are evened out here.
	it, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, gitLines(text))
	if err != nil {
		return nil, SkipLanguage
	}
	wanted := make(map[int]bool, len(want))
	for _, l := range want {
		wanted[l] = true
	}
	tsTags := typeTags(p)
	lines = map[int]Runs{}
	line := 1
	var cur Runs
	var curLen int // UTF-16 units in the line so far
	add := func(r Role, s string) {
		if s == "" || !wanted[line] {
			return
		}
		k := units(s)
		curLen += k
		if m := len(cur); m >= 2 && Role(cur[m-2]) == r {
			cur[m-1] += k
			return
		}
		cur = append(cur, int(r), k)
	}
	end := func() {
		if wanted[line] && curLen <= MaxLineLen {
			if m := len(cur); m >= 2 && Role(cur[m-2]) == Plain {
				cur = cur[:m-2]
			}
			if len(cur) > 0 {
				lines[line] = cur
			}
		}
		cur, curLen = nil, 0
		line++
	}
	for t := it(); t != chroma.EOF; t = it() {
		r := role(t.Type, tsTags)
		v := t.Value
		for {
			i := strings.IndexByte(v, '\n')
			if i < 0 {
				add(r, v)
				break
			}
			add(r, v[:i])
			end()
			v = v[i+1:]
		}
	}
	end()
	return lines, ""
}

// gitLines prepares text for the lexer without moving git's line breaks: a
// CRLF becomes LF (the \r is left uncoloured at the end of its line in the
// diff), and a lone \r, which is inside a line for git, becomes a space of
// the same length.
func gitLines(text string) string {
	if strings.IndexByte(text, '\r') < 0 {
		return text
	}
	b := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '\r' {
			if i+1 < len(text) && text[i+1] == '\n' {
				continue
			}
			c = ' '
		}
		b = append(b, c)
	}
	return string(b)
}

// typeTags: Chroma's TypeScript lexer reads type arguments (Promise<void>) as
// JSX tags; in plain TypeScript files they're types.
func typeTags(p string) bool {
	switch path.Ext(p) {
	case ".ts", ".mts", ".cts":
		return true
	}
	return false
}

func role(t chroma.TokenType, tsTags bool) Role {
	switch {
	case t == chroma.KeywordConstant, t == chroma.NameConstant, t == chroma.LiteralStringBoolean, t.InSubCategory(chroma.LiteralNumber):
		return Constant
	case t == chroma.KeywordType, t == chroma.NameClass, t == chroma.NameException:
		return Type
	case t.InSubCategory(chroma.CommentPreproc), t == chroma.OperatorWord, t == chroma.NameBuiltinPseudo:
		return Keyword
	case t.InCategory(chroma.Keyword):
		return Keyword
	case t.InSubCategory(chroma.LiteralString):
		return String
	case t.InCategory(chroma.Comment):
		return Comment
	case t.InSubCategory(chroma.NameFunction), t == chroma.NameBuiltin, t == chroma.NameDecorator:
		return Function
	case t == chroma.NameTag && tsTags:
		return Type
	case t == chroma.NameTag, t == chroma.NameAttribute, t == chroma.NameEntity, t == chroma.NameProperty:
		return Tag
	}
	return Plain
}

// units is the length of s in UTF-16 code units.
func units(s string) int {
	n := 0
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		n += utf16.RuneLen(r)
	}
	return n
}
