package policy

import (
	"regexp"
	"slices"
	"strings"
)

// cmdCheck checks the arguments of one read-only command run in any of dirs.
type cmdCheck struct {
	scope *scope
	dirs  dirs
}

// runsOthers lists commands that run other commands (or a shell), so their
// effect can't be checked.
var runsOthers = map[string]bool{
	"eval": true, "exec": true, "source": true, ".": true, "xargs": true, "env": true,
	"sudo": true, "doas": true, "su": true, "command": true, "builtin": true, "nohup": true,
	"timeout": true, "nice": true, "time": true, "watch": true, "parallel": true,
	"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
	"alias": true, "unalias": true, "trap": true, "ssh": true,
}

func (c *cmdCheck) check(name string, args []string) error {
	switch name {
	case "cat", "head", "tail", "wc", "nl", "ls":
		return c.args(args, -1)
	case "grep":
		return c.args(args, grepSpec.patternIndex(args))
	case "rg":
		if err := rgDangerous(args); err != nil {
			return err
		}
		return c.args(args, rgSpec.patternIndex(args))
	case "find":
		return c.find(args)
	case "sed":
		return c.sed(args)
	case "git":
		return c.git(args)
	}
	if runsOthers[name] {
		return askf("`%s` runs other commands, which LGTMe can't check", name)
	}
	return askf("`%s` isn't on the read-only list", name)
}

// args checks every argument except the one at skip (a search pattern, or -1
// for none): positional words and option values are treated as paths, which
// must stay inside the allowed folders.
func (c *cmdCheck) args(args []string, skip int) error {
	afterDashes := false
	for i, a := range args {
		if i == skip {
			continue
		}
		if !afterDashes && a == "--" {
			afterDashes = true
			continue
		}
		if !afterDashes && strings.HasPrefix(a, "-") && a != "-" {
			if strings.HasPrefix(a, "--files0-from") || a == "-files0-from" {
				return askf("reads its list of files from a file (%s)", a)
			}
			if err := c.optValue(a); err != nil {
				return err
			}
			continue
		}
		if err := c.path(a); err != nil {
			return err
		}
	}
	return nil
}

// optValue checks a value attached to an option (--opt=value or -Xvalue).
func (c *cmdCheck) optValue(opt string) error {
	if strings.HasPrefix(opt, "--") {
		if _, v, ok := strings.Cut(opt, "="); ok {
			return c.path(v)
		}
		return nil
	}
	// In a cluster like -rf/etc/x the value may start after any of the
	// leading flag characters, so check each of those suffixes.
	v := opt[1:]
	if !strings.Contains(v, "/") && !strings.Contains(v, "..") {
		return nil
	}
	if len(v) > maxOptValue {
		return askf("has an option too long to check (%.20s…)", opt)
	}
	for k := 0; k < len(v); k++ {
		if err := c.path(v[k:]); err != nil {
			return err
		}
		if !isAlnum(v[k]) {
			break
		}
	}
	return nil
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

const maxOptValue = 1024

// path checks that p, resolved against every possible directory, is inside
// the allowed folders.
func (c *cmdCheck) path(p string) error {
	if p == "" {
		return nil
	}
	for _, d := range c.dirs {
		abs := resolve(d, p)
		if abs == "" {
			return askf("uses a relative path with no working folder: %s", p)
		}
		if !c.scope.shellInside(abs) {
			return askf("uses a path outside the allowed folders: %s", abs)
		}
	}
	return nil
}

// grepLike describes a grep-style command's options well enough to find the
// search pattern, which is exempt from path checks. Anything not described
// here means "no exemption", so every argument is checked as a path.
type grepLike struct {
	noValue     string          // short flags without a value
	value       string          // short options that take a value
	pattern     string          // short options giving the pattern(s) (then there's no positional pattern)
	longNoValue map[string]bool // long flags without a value
	longValue   map[string]bool // long options that take a separate value
	longPattern map[string]bool // long options giving the pattern(s)
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Options whose value is optional in some grep (BSD grep's -C and --context)
// are left out, so with them every argument is checked as a path.
var grepSpec = grepLike{
	noValue: "rRniIlLcvwxsqHhoabEFGPUzZTyu",
	value:   "ABDdm",
	pattern: "ef",
	longNoValue: set("--recursive", "--dereference-recursive", "--line-number", "--ignore-case",
		"--no-ignore-case", "--files-with-matches", "--files-without-match", "--count",
		"--invert-match", "--word-regexp", "--line-regexp", "--no-messages", "--quiet", "--silent",
		"--with-filename", "--no-filename", "--only-matching", "--text", "--byte-offset",
		"--extended-regexp", "--fixed-strings", "--basic-regexp", "--perl-regexp", "--null",
		"--null-data", "--initial-tab", "--binary", "--color", "--colour", "--line-buffered"),
	longValue: set("--after-context", "--before-context", "--max-count",
		"--devices", "--directories", "--binary-files", "--label", "--group-separator"),
	longPattern: set("--regexp", "--file"),
}

var rgSpec = grepLike{
	noValue: "iISsnNwvxclLoFHUPuapq0b.",
	value:   "ABCEgjMmrtTd",
	pattern: "ef",
	longNoValue: set("--hidden", "--no-ignore", "--ignore-case", "--smart-case", "--case-sensitive",
		"--fixed-strings", "--word-regexp", "--line-regexp", "--line-number", "--no-line-number",
		"--count", "--count-matches", "--files-with-matches", "--files-without-match", "--no-heading",
		"--heading", "--with-filename", "--no-filename", "--only-matching", "--invert-match",
		"--multiline", "--follow", "--text", "--json", "--vimgrep", "--column", "--no-messages",
		"--stats", "--unrestricted", "--null", "--pcre2", "--trim", "--quiet", "--no-config"),
	longValue: set("--glob", "--iglob", "--type", "--type-not", "--max-count", "--max-depth",
		"--after-context", "--before-context", "--max-columns", "--threads", "--sort",
		"--sortr", "--color", "--colors", "--encoding", "--replace", "--max-filesize",
		"--context-separator"),
	longPattern: set("--regexp", "--file"),
}

var gitGrepSpec = grepLike{
	noValue: "nilwvhHcLlaIEFGPWpz",
	value:   "ABCm",
	pattern: "ef",
	longNoValue: set("--cached", "--untracked", "--no-index", "--line-number", "--ignore-case",
		"--word-regexp", "--invert-match", "--count", "--files-with-matches", "--name-only",
		"--full-name", "--extended-regexp", "--fixed-strings", "--perl-regexp", "--basic-regexp",
		"--heading", "--break", "--show-function", "--function-context", "--column", "--null",
		"--quiet", "--text", "--no-color", "--color", "--all-match"),
	longValue:   set("--max-depth", "--threads", "--max-count", "--context", "--after-context", "--before-context"),
	longPattern: set("--regexp", "--file"),
}

// patternIndex returns the index of the positional search pattern, or -1 when
// there is none or the options aren't fully understood. Options may follow
// positional arguments (getopt permutes them), so all of them are checked.
func (g grepLike) patternIndex(args []string) int {
	first := -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if first < 0 && i+1 < len(args) {
				first = i + 1
			}
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			if first < 0 {
				first = i
			}
			continue
		}
		if strings.HasPrefix(a, "--") {
			name, _, hasValue := strings.Cut(a, "=")
			switch {
			case g.longPattern[name]:
				return -1
			case hasValue, g.longNoValue[name]:
			case g.longValue[name]:
				i++
			default:
				return -1
			}
			continue
		}
		for j := 1; j < len(a); j++ {
			ch := a[j]
			if strings.IndexByte(g.pattern, ch) >= 0 {
				return -1
			}
			if strings.IndexByte(g.value, ch) >= 0 {
				if j == len(a)-1 {
					i++
				}
				break
			}
			if strings.IndexByte(g.noValue, ch) < 0 && (ch < '0' || ch > '9') {
				return -1
			}
		}
	}
	return first
}

// shortFlags returns the flag letters of a short-option cluster, up to and
// including the first one that takes a value (the rest is its value).
func shortFlags(a, valueLetters string) string {
	if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") {
		return ""
	}
	for j := 1; j < len(a); j++ {
		if strings.IndexByte(valueLetters, a[j]) >= 0 {
			return a[1 : j+1]
		}
	}
	return a[1:]
}

// rgDangerous rejects ripgrep options that run other programs.
func rgDangerous(args []string) error {
	for _, a := range args {
		if a == "--" {
			return nil
		}
		name, _, _ := strings.Cut(a, "=")
		for _, bad := range []string{"--pre", "--hostname-bin", "--search-zip"} {
			if strings.HasPrefix(name, bad) {
				return askf("rg %s runs other programs", name)
			}
		}
		if strings.ContainsRune(shortFlags(a, rgSpec.value+rgSpec.pattern), 'z') {
			return askError("rg -z runs decompression programs")
		}
	}
	return nil
}

// find refuses primaries that run commands, delete or write files.
func (c *cmdCheck) find(args []string) error {
	for _, a := range args {
		switch {
		case a == "-exec", a == "-execdir", a == "-ok", a == "-okdir":
			return askf("find %s runs commands", a)
		case a == "-delete":
			return askError("find -delete deletes files")
		case strings.HasPrefix(a, "-fprint"), a == "-fls":
			return askf("find %s writes a file", a)
		}
	}
	return c.args(args, -1)
}

// sedPrint matches scripts that only print line ranges: 5p, 1,20p, 10,$p,
// 3,+4p, several joined with ;.
var sedPrint = regexp.MustCompile(`^\s*(?:(?:\d+|\$)(?:\s*,\s*(?:\d+|\$|\+\d+))?\s*)?p\s*(?:;\s*(?:(?:\d+|\$)(?:\s*,\s*(?:\d+|\$|\+\d+))?\s*)?p\s*)*;?\s*$`)

// sed allows only `sed -n` with print-range scripts.
func (c *cmdCheck) sed(args []string) error {
	quiet := false
	var scripts, positional []string
	afterDashes := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case afterDashes || a == "-" || !strings.HasPrefix(a, "-"):
			positional = append(positional, a)
		case a == "--":
			afterDashes = true
		case a == "-n", a == "--quiet", a == "--silent":
			quiet = true
		case a == "-e" || a == "--expression":
			if i+1 >= len(args) {
				return askError("sed -e has no script")
			}
			i++
			scripts = append(scripts, args[i])
		case strings.HasPrefix(a, "--expression="):
			scripts = append(scripts, strings.TrimPrefix(a, "--expression="))
		default:
			return askf("sed %s isn't allowed (only sed -n printing lines is)", a)
		}
	}
	if len(scripts) == 0 {
		if len(positional) == 0 {
			return askError("sed has no script")
		}
		scripts, positional = positional[:1], positional[1:]
	}
	if !quiet {
		return askError("sed without -n isn't allowed (only sed -n printing lines is)")
	}
	for _, s := range scripts {
		if !sedPrint.MatchString(s) {
			return askf("sed script %q isn't a simple print of line ranges", s)
		}
	}
	for _, p := range positional {
		if err := c.path(p); err != nil {
			return err
		}
	}
	return nil
}

var gitReadOnly = set("show", "diff", "log", "blame", "status", "ls-files", "rev-parse",
	"merge-base", "cat-file", "grep")

// gitDangerous are options that can write files or run programs. Git accepts
// unambiguous abbreviations of long options, so prefixes of these count too.
var gitDangerous = []string{"--output", "--ext-diff", "--textconv", "--open-files-in-pager",
	"--filters", "--exec", "--upload-pack", "--config"}

// gitRealOptions are real options that happen to be prefixes of dangerous ones.
var gitRealOptions = set("--text")

// git allows read-only subcommands run in the worktree or working folder
// root, with -C and --no-pager as the only global options.
func (c *cmdCheck) git(args []string) error {
	gitDirs := c.dirs
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		a := args[i]
		switch {
		case a == "--no-pager", a == "-P":
		case a == "-C":
			if i+1 >= len(args) {
				return askError("git -C has no directory")
			}
			i++
			var next dirs
			for _, d := range gitDirs {
				p := resolve(d, args[i])
				if !c.scope.shellInside(p) {
					return askf("git -C outside the allowed folders: %s", p)
				}
				if !slices.Contains(next, p) {
					next = append(next, p)
				}
			}
			gitDirs = next
		case strings.HasPrefix(a, "-c"), strings.HasPrefix(a, "--config-env"):
			return askError("git -c config overrides can run commands")
		default:
			return askf("git option %s isn't allowed", a)
		}
	}
	if i >= len(args) {
		return askError("git has no subcommand")
	}
	// A folder in the PR can look like a repository of its own, whose
	// config runs commands. Git finds the repository from the directory
	// it runs in, so only the two roots are safe.
	for _, d := range gitDirs {
		if !c.scope.isRoot(d) {
			return askf("git runs in %s, not the worktree or working folder itself, and could use a repository inside the PR", d)
		}
	}
	sub := args[i]
	if !gitReadOnly[sub] {
		return askf("`git %s` isn't on the read-only list", sub)
	}
	rest := args[i+1:]
	for _, a := range rest {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "--") {
			name, _, _ := strings.Cut(a, "=")
			if gitRealOptions[name] {
				continue
			}
			for _, bad := range gitDangerous {
				if name == bad || (len(name) > 2 && strings.HasPrefix(bad, name)) {
					return askf("git %s %s can write files or run programs", sub, name)
				}
			}
			continue
		}
		if a == "-o" || strings.HasPrefix(a, "-O") {
			return askf("git %s %s isn't allowed", sub, a)
		}
		if sub == "grep" && strings.ContainsRune(shortFlags(a, gitGrepSpec.value+gitGrepSpec.pattern), 'O') {
			return askError("git grep -O runs a pager program")
		}
	}
	skip := -1
	if sub == "grep" {
		skip = gitGrepSpec.patternIndex(rest)
	}
	gc := &cmdCheck{scope: c.scope, dirs: gitDirs}
	return gc.args(rest, skip)
}
