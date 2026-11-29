package policy

import (
	"fmt"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// askError is why a shell command needs the user's approval.
type askError string

func (e askError) Error() string { return string(e) }

func askf(format string, a ...any) error { return askError(fmt.Sprintf(format, a...)) }

// bash handles the Bash tool. It allows a command only when every part of it
// is understood and read-only; anything else asks.
func (s *scope) bash() Verdict {
	v, present := s.req.Input["command"]
	cmd, ok := v.(string)
	if !present || !ok || strings.TrimSpace(cmd) == "" {
		return verdict(Ask, "the command is missing", "Run a shell command")
	}
	sum := oneLine("Run: " + cmd)
	if err := s.checkShell(cmd); err != nil {
		v := verdict(Ask, err.Error(), sum)
		lax := *s
		lax.anyPath = true
		v.RunsCode = lax.checkShell(cmd) != nil
		return v
	}
	return verdict(Allow, reasonReadOnly, sum)
}

// maxCommand bounds the size of commands that are analysed at all.
const maxCommand = 16 << 10

func (s *scope) checkShell(cmd string) error {
	if len(cmd) > maxCommand {
		return askError("the command is too long to check")
	}
	if strings.ContainsRune(cmd, 0) {
		return askError("the command contains a NUL byte")
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
	if err != nil {
		return askError("couldn't parse the command")
	}
	if len(f.Stmts) == 0 {
		return askError("the command is empty")
	}
	if s.home == "" {
		return askError("no working folder to run commands in")
	}
	a := &analyzer{scope: s}
	_, err = a.list(f.Stmts, dirs{s.home})
	return err
}

// dirs is the set of directories the shell may be in at some point. Every
// relative path is checked against all of them.
type dirs []string

// maxDirs bounds how many directories a command may be in, which keeps long
// chains of cd cheap to check. Real commands need one or two.
const maxDirs = 8

func (d dirs) union(o dirs) (dirs, error) {
	out := slices.Clone(d)
	for _, x := range o {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if len(out) > maxDirs {
		return nil, askError("changes directory in too many ways to follow")
	}
	return out, nil
}

type analyzer struct {
	scope *scope
}

// list walks statements run one after another (`;` or newlines). A failing
// statement doesn't stop the next one, so each starts in any directory the
// previous one could have ended in.
func (a *analyzer) list(stmts []*syntax.Stmt, in dirs) (dirs, error) {
	cur := in
	for _, st := range stmts {
		_, anyEnd, err := a.stmt(st, cur)
		if err != nil {
			return nil, err
		}
		cur = anyEnd
	}
	return cur, nil
}

// stmt walks one statement starting in any of the directories in. It returns
// the directories the shell may be in when the statement succeeded, and when
// it finished at all (succeeded or failed part-way).
func (a *analyzer) stmt(st *syntax.Stmt, in dirs) (ok, anyEnd dirs, err error) {
	switch {
	case st.Background, st.Coprocess, st.Disown:
		return nil, nil, askError("runs a command in the background")
	case st.Negated:
		return nil, nil, askError("uses `!` to negate a command")
	}
	for _, r := range st.Redirs {
		if err := checkRedirect(r); err != nil {
			return nil, nil, err
		}
	}
	switch c := st.Cmd.(type) {
	case *syntax.CallExpr:
		return a.call(c, in)
	case *syntax.BinaryCmd:
		return a.binary(c, in)
	case nil:
		return nil, nil, askError("has a redirection without a command")
	default:
		return nil, nil, askError(describeNode(c))
	}
}

func (a *analyzer) binary(c *syntax.BinaryCmd, in dirs) (ok, anyEnd dirs, err error) {
	switch c.Op {
	case syntax.AndStmt:
		okX, anyX, err := a.stmt(c.X, in)
		if err != nil {
			return nil, nil, err
		}
		okY, anyY, err := a.stmt(c.Y, okX)
		if err != nil {
			return nil, nil, err
		}
		anyEnd, err := anyX.union(anyY)
		return okY, anyEnd, err
	case syntax.OrStmt:
		// Y runs when X failed, which may happen after any `cd` in X.
		okX, anyX, err := a.stmt(c.X, in)
		if err != nil {
			return nil, nil, err
		}
		okY, anyY, err := a.stmt(c.Y, anyX)
		if err != nil {
			return nil, nil, err
		}
		if ok, err = okX.union(okY); err != nil {
			return nil, nil, err
		}
		anyEnd, err = anyX.union(anyY)
		return ok, anyEnd, err
	case syntax.Pipe, syntax.PipeAll:
		// Each side of a pipe runs in a subshell, so a `cd` there doesn't
		// change the directory of what follows.
		if _, _, err := a.stmt(c.X, in); err != nil {
			return nil, nil, err
		}
		if _, _, err := a.stmt(c.Y, in); err != nil {
			return nil, nil, err
		}
		return in, in, nil
	default:
		return nil, nil, askf("uses the shell operator %s", c.Op)
	}
}

// describeNode explains why a command node isn't analysed.
func describeNode(n syntax.Command) string {
	switch n.(type) {
	case *syntax.Subshell:
		return "runs a subshell"
	case *syntax.Block:
		return "uses a { … } command group"
	case *syntax.IfClause, *syntax.WhileClause, *syntax.ForClause, *syntax.CaseClause:
		return "uses shell control flow"
	case *syntax.FuncDecl:
		return "defines a shell function"
	case *syntax.DeclClause:
		return "declares or exports variables"
	case *syntax.ArithmCmd, *syntax.LetClause:
		return "uses shell arithmetic"
	case *syntax.TestClause:
		return "uses a [[ … ]] test"
	case *syntax.TimeClause:
		return "uses `time`"
	case *syntax.CoprocClause:
		return "starts a coprocess"
	default:
		return "uses shell syntax LGTMe doesn't analyse"
	}
}

// checkRedirect allows only `2>&1` and redirections to or from /dev/null, and
// here-documents with no expansions (the command they feed is checked too).
func checkRedirect(r *syntax.Redirect) error {
	if r.N != nil && !isDigits(r.N.Value) {
		return askError("redirects to a file descriptor variable")
	}
	switch r.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		if r.Op == syntax.WordHdoc {
			if _, err := literal(r.Word); err != nil {
				return err
			}
			return nil
		}
		if r.Hdoc != nil {
			for _, p := range r.Hdoc.Parts {
				if _, ok := p.(*syntax.Lit); !ok {
					return askError("the here-document has expansions")
				}
			}
		}
		return nil
	case syntax.DplOut:
		w, err := literal(r.Word)
		if err != nil {
			return err
		}
		if r.N != nil && r.N.Value == "2" && w.val == "1" {
			return nil
		}
		return askError("duplicates file descriptors other than 2>&1")
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll, syntax.RdrIn:
		w, err := literal(r.Word)
		if err != nil {
			return err
		}
		if w.val == "/dev/null" {
			return nil
		}
		if r.Op == syntax.RdrIn {
			return askError("reads input from a file")
		}
		return askError("redirects output to a file")
	default:
		return askf("uses the redirection %s", r.Op)
	}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// word is a fully literal shell word. unq marks the bytes of val that were
// unquoted and unescaped, so the shell may treat them specially (globs, ~,
// brace expansion).
type word struct {
	val string
	unq []bool
}

// literal returns the value of a word with no expansions, or why not.
func literal(w *syntax.Word) (word, error) {
	if w == nil {
		return word{}, askError("has an empty word")
	}
	var b strings.Builder
	var unq []bool
	add := func(s string, special bool) {
		b.WriteString(s)
		for range len(s) {
			unq = append(unq, special)
		}
	}
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			v := p.Value
			for i := 0; i < len(v); i++ {
				if v[i] == '\\' {
					if i+1 < len(v) {
						i++
						if v[i] != '\n' {
							add(v[i:i+1], false)
						}
					}
					continue
				}
				add(v[i:i+1], true)
			}
		case *syntax.SglQuoted:
			if p.Dollar {
				return word{}, askError("uses $'…' quoting")
			}
			add(p.Value, false)
		case *syntax.DblQuoted:
			if p.Dollar {
				return word{}, askError("uses $\"…\" quoting")
			}
			for _, dp := range p.Parts {
				lit, ok := dp.(*syntax.Lit)
				if !ok {
					return word{}, askError(describePart(dp))
				}
				v := lit.Value
				for i := 0; i < len(v); i++ {
					if v[i] == '\\' && i+1 < len(v) && strings.IndexByte("$`\"\\\n", v[i+1]) >= 0 {
						i++
						if v[i] != '\n' {
							add(v[i:i+1], false)
						}
						continue
					}
					add(v[i:i+1], false)
				}
			}
		default:
			return word{}, askError(describePart(p))
		}
	}
	return word{val: b.String(), unq: unq}, nil
}

func describePart(p syntax.WordPart) string {
	switch p.(type) {
	case *syntax.ParamExp:
		return "uses a variable expansion"
	case *syntax.CmdSubst:
		return "uses command substitution"
	case *syntax.ArithmExp:
		return "uses arithmetic expansion"
	case *syntax.ProcSubst:
		return "uses process substitution"
	case *syntax.ExtGlob:
		return "uses an extended glob"
	case *syntax.BraceExp:
		return "uses brace expansion"
	default:
		return "uses a shell expansion LGTMe doesn't analyse"
	}
}

// hasGlob reports whether w has an unquoted glob character.
func (w word) hasGlob() bool {
	for i := range len(w.val) {
		if w.unq[i] && strings.IndexByte("*?[", w.val[i]) >= 0 {
			return true
		}
	}
	return false
}

// checkExpansions rejects words the shell would expand into something other
// than their literal text: ~ (home directory), brace expansion, zsh's =cmd,
// and globs that could match "..".
func (w word) checkExpansions() error {
	v := w.val
	for i := range len(v) {
		if !w.unq[i] {
			continue
		}
		switch v[i] {
		case '~':
			// Tilde expansion happens at the start of a word and after
			// `=` or `:` in assignment-like words.
			if i == 0 || (w.unq[i-1] && (v[i-1] == '=' || v[i-1] == ':')) {
				return askError("uses ~ (home directory expansion)")
			}
		case '=':
			if i == 0 {
				return askError("starts a word with = (zsh command expansion)")
			}
		case '{':
			if w.braceExpands(i) {
				return askError("uses brace expansion")
			}
		}
	}
	if w.hasGlob() {
		// A glob in a path segment starting with "." or "[" might match "..".
		start := 0
		for i := 0; i <= len(v); i++ {
			if i < len(v) && v[i] != '/' {
				continue
			}
			seg := word{val: v[start:i], unq: w.unq[start:i]}
			if seg.hasGlob() && (strings.HasPrefix(seg.val, ".") || strings.HasPrefix(seg.val, "[")) {
				return askError("uses a glob that could match ..")
			}
			start = i + 1
		}
	}
	return nil
}

// braceExpands reports whether the unquoted { at i starts a brace expansion:
// an unquoted , or .. before the matching unquoted }.
func (w word) braceExpands(i int) bool {
	depth := 0
	for j := i; j < len(w.val); j++ {
		if !w.unq[j] {
			continue
		}
		switch w.val[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return false
			}
		case ',':
			return true
		case '.':
			if j+1 < len(w.val) && w.val[j+1] == '.' && w.unq[j+1] {
				return true
			}
		}
	}
	return false
}

// maxBraceWords bounds how many words brace expansion may make of one word.
const maxBraceWords = 64

// expandBraces expands the word's simple brace groups the way the shell
// would, so each resulting path can be checked: `{a,b}` lists of plain words
// (letters, digits and . _ - + / @ % :), unquoted, not nested, with no ".."
// (ranges or parent folders). Anything else that the shell would expand asks.
func (w word) expandBraces() ([]word, error) {
	v := w.val
	for i := range len(v) {
		if !w.unq[i] || v[i] != '{' || !w.braceExpands(i) {
			continue
		}
		var elems []word
		start, end := i+1, -1
		for j := i + 1; j < len(v) && end < 0; j++ {
			switch {
			case !w.unq[j]:
				return nil, askError("uses brace expansion with quoted parts")
			case v[j] == '}', v[j] == ',':
				elems = append(elems, w.slice(start, j))
				start = j + 1
				if v[j] == '}' {
					end = j
				}
			case !braceChar(v[j]):
				return nil, askError("uses brace expansion LGTMe doesn't expand")
			}
		}
		if end < 0 || len(elems) < 2 {
			return nil, askError("uses brace expansion LGTMe doesn't expand")
		}
		for _, e := range elems {
			if strings.Contains(e.val, "..") {
				return nil, askError("uses brace expansion with ..")
			}
		}
		rest, err := w.slice(end+1, len(v)).expandBraces()
		if err != nil {
			return nil, err
		}
		if len(elems)*len(rest) > maxBraceWords {
			return nil, askError("uses brace expansion that makes too many words")
		}
		prefix := w.slice(0, i)
		out := make([]word, 0, len(elems)*len(rest))
		for _, e := range elems {
			for _, r := range rest {
				out = append(out, prefix.join(e).join(r))
			}
		}
		return out, nil
	}
	return []word{w}, nil
}

func braceChar(c byte) bool {
	return isAlnum(c) || strings.IndexByte("._-+/@%:", c) >= 0
}

func (w word) slice(i, j int) word { return word{val: w.val[i:j], unq: w.unq[i:j]} }

func (w word) join(o word) word {
	return word{val: w.val + o.val, unq: append(slices.Clone(w.unq), o.unq...)}
}

// call checks one simple command.
func (a *analyzer) call(c *syntax.CallExpr, in dirs) (ok, anyEnd dirs, err error) {
	if len(c.Assigns) > 0 {
		if len(c.Args) == 0 {
			return nil, nil, askError("sets a shell variable")
		}
		return nil, nil, askError("sets environment variables for the command")
	}
	if len(c.Args) == 0 {
		return nil, nil, askError("has an empty command")
	}
	args := make([]string, 0, len(c.Args))
	for i, w := range c.Args {
		lw, err := literal(w)
		if err != nil {
			if i == 0 {
				return nil, nil, askError("the command name isn't plain text: " + err.Error())
			}
			return nil, nil, err
		}
		if i == 0 && lw.hasGlob() {
			return nil, nil, askError("has a glob in the command name")
		}
		words, err := lw.expandBraces()
		if err != nil {
			return nil, nil, err
		}
		if i == 0 && len(words) != 1 {
			return nil, nil, askError("uses brace expansion in the command name")
		}
		for _, ew := range words {
			if err := ew.checkExpansions(); err != nil {
				return nil, nil, err
			}
			args = append(args, ew.val)
		}
	}
	name := args[0]
	if strings.Contains(name, "/") {
		return nil, nil, askf("runs a program by path (%s)", name)
	}
	if name == "cd" {
		return a.cd(args, in)
	}
	cc := &cmdCheck{scope: a.scope, dirs: in}
	if err := cc.check(name, args[1:]); err != nil {
		return nil, nil, err
	}
	return in, in, nil
}

// cd tracks a directory change. Only `cd DIR` with DIR inside the allowed
// folders is understood. Relative targets must start with . or .. so CDPATH
// can't redirect them.
func (a *analyzer) cd(args []string, in dirs) (ok, anyEnd dirs, err error) {
	if len(args) != 2 {
		return nil, nil, askError("uses cd without exactly one directory")
	}
	target := args[1]
	if strings.HasPrefix(target, "-") {
		return nil, nil, askError("uses cd with options or cd -")
	}
	rel := !strings.HasPrefix(target, "/")
	if rel && target != "." && target != ".." && !strings.HasPrefix(target, "./") && !strings.HasPrefix(target, "../") {
		return nil, nil, askf("cd to a relative folder (%s) may follow CDPATH", target)
	}
	var to dirs
	for _, d := range in {
		p := resolve(d, target)
		if !a.scope.shellInside(p) {
			return nil, nil, askf("cd outside the allowed folders: %s", p)
		}
		if !slices.Contains(to, p) {
			to = append(to, p)
		}
	}
	anyEnd, err = in.union(to)
	return to, anyEnd, err
}
