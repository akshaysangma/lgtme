package policy

import (
	"strings"
	"testing"
)

const (
	testWorktree = "/wt"
	testHome     = "/home/agent"
)

func bashReq(cmd string) Request {
	return Request{Tool: "Bash", Input: map[string]any{"command": cmd, "description": "x"}, Worktree: testWorktree, Home: testHome}
}

// bashAllowCases are commands that run without asking.
var bashAllowCases = []string{
	// From the spike: Claude's preferred way of reading the PR.
	"cd /wt && git show HEAD -- a.go",
	"git -C /wt log --oneline -5",
	"git --no-pager -C /wt diff HEAD~1",
	"cat /wt/a.go | head -20",
	"grep -rn foo /wt",
	"rg foo /wt 2>/dev/null",
	"ls -la /wt",
	"find /wt -name '*.go'",
	"sed -n '1,20p' /wt/a.go",
	"wc -l /wt/a.go",

	// git subcommands and options.
	"cd /wt && git log --oneline -n 20 && git status --short",
	"cd /wt; git diff --stat HEAD~1..HEAD",
	"git -C /wt blame -L 10,20 a.go",
	"git -C /wt ls-files",
	"git -C /wt rev-parse HEAD",
	"git -C /wt merge-base HEAD origin/main",
	"git -C /wt cat-file -p HEAD:a.go",
	"git -C /wt grep -n TODO",
	"git -C /wt grep -n '/api/' -- '*.go'",
	"git -C /wt grep -e foo -- a.go",
	"git -P -C /wt show --stat",
	"git -C /wt/sub -C .. log",
	"cd /wt/sub && git -C .. log",
	"cd /wt; git status",         // runs in /home/agent or /wt
	"git -C /home/agent/ log",    // the root, with a trailing slash
	"git -C /wt/./sub/.. status", // cleans to the root
	"git -C /wt diff --no-textconv HEAD~1",
	"git -C /wt diff --no-ext-diff HEAD~1",
	"git -C /wt diff --text HEAD~1",
	"git -C /wt show --output-indicator-new=+ HEAD",
	"git -C /wt show HEAD@{1}",
	"git -C /wt log --format='%h %s' -3",
	"git -C /wt show HEAD:../a.go",
	"git -C /wt diff --exit-code HEAD",
	"git -C /wt log -p --follow -- a.go",
	"cd /wt && git show HEAD~2:sub/b.go | nl | sed -n '5,40p'",

	// Other read-only commands.
	"cat /wt/a.go /home/agent/notes.md",
	"head -n 50 /wt/a.go",
	"tail -n +10 /wt/a.go",
	"nl -ba /wt/a.go",
	"ls",
	"ls -R /wt/sub",
	"cd /wt && ls *.go",
	"cd /wt && cat sub/*.go",
	"grep -rn --include='*.go' foo /wt",
	"grep -rn '/api/' /wt",
	"grep -A 3 -B2 foo /wt/a.go",
	"grep -C 3 foo /wt/a.go",
	"grep --context=3 /api/ /wt/a.go",
	"rg -C 3 /api/ /wt",
	"grep -e foo -e bar /wt/a.go",
	"rg -n --hidden foo /wt",
	"rg -g '*.go' -n foo /wt",
	"rg --files /wt",
	"find /wt -type f -name '*_test.go' -newer /wt/a.go",
	"find . -name a.go",
	"sed -n '5p' /wt/a.go",
	"sed -n '10,$p' /wt/a.go",
	"sed -n -e '1,5p' -e '20,25p' /wt/a.go",
	"sed -n '1,3p;7p' /wt/a.go",
	"sed -n 3,+4p /wt/a.go",
	"cat /wt/a.go 2>&1 | grep -c x",
	"cat /wt/a.go >/dev/null",
	"cat /wt/a.go &>/dev/null",
	"cat /wt/a.go 2>/dev/null || cat /wt/b.go",
	"cat /wt/a.go |& head",
	"cat <<'EOF'\nhello $x\nEOF",
	"grep foo <<< 'some text'",
	"cat < /dev/null",
	"ls # a comment > /tmp/x",
	"cat 'a b.go'",
	"cat \"/wt/a.go\"",
	"cat /wt/a\\ b.go",
	"ls /home/agent",
	"cd /home/agent && cat notes.md",
	"cd /wt/sub && cat ../a.go",
	"cd /wt && cd ./sub && cat ../a.go",
	"cd ./work && ls",
	"cat /wt/~backup",                     // ~ not at the start of a word
	"cd /wt\ngit show HEAD\ncat a.go",     // newlines are sequential lists
	"cat /wt/x.go | grep foo | wc -l",     // pipes between allowed commands
	"git -C /wt log --grep=fix --oneline", // value without a path

	// Simple brace groups are expanded, and each path checked.
	"wc -l /wt/internal/agent/{acp,acptools}.go",
	"cd /wt && wc -l internal/agent/{acp,acptools}.go internal/app/approve.go",
	"cat /wt/{a,b}/{x,y}.go",
	"ls /wt/a.go{,.orig}",
	"grep -n foo /wt/{a,b}.go",
	"git -C /wt show HEAD@{1}:a.go HEAD:{a,b}.go",
}

func TestBashAllow(t *testing.T) {
	for _, c := range bashAllowCases {
		t.Run(c, func(t *testing.T) {
			v := Evaluate(bashReq(c))
			if v.Decision != Allow {
				t.Fatalf("Evaluate(%q) = %s (%s), want allow", c, v.Decision, v.Reason)
			}
			if v.Reason == "" || !strings.HasPrefix(v.Summary, "Run: ") {
				t.Fatalf("bad verdict %+v", v)
			}
		})
	}
}

// bashAskCases are commands that need approval, with a word the reason must mention.
var bashAskCases = []struct {
	cmd    string
	reason string
}{
	// git config overrides and options that run programs or write files.
	{"git -c core.pager=sh -C /wt log", "-c config"},
	{"git -ccore.pager=sh log", "-c config"},
	{"git --config-env=core.pager=X log", "-c config"},
	{"git -C /wt diff --ext-diff", "--ext-diff"},
	{"git -C /wt diff --ext", "--ext"},
	{"git -C /wt log --output=/tmp/x", "--output"},
	{"git -C /wt log --output /tmp/x", "--output"},
	{"git -C /wt log --outp=x", "--outp"},
	{"git -C /wt log -o x", "-o"},
	{"git -C /wt diff -O/tmp/order", "-O"},
	{"git -C /wt show --textconv HEAD:a.go", "--textconv"},
	{"git -C /wt cat-file --textconv HEAD:a.go", "--textconv"},
	{"git -C /wt cat-file --filters HEAD:a.go", "--filters"},
	{"git -C /wt grep --open-files-in-pager=vim foo", "--open-files-in-pager"},
	{"git -C /wt grep -nO foo", "-O"},
	{"git -C /wt grep -Ovim foo", "-O"},
	{"git --git-dir=/etc/x log", "isn't allowed"},
	{"git --work-tree=/ status", "isn't allowed"},
	{"git --exec-path=/tmp log", "isn't allowed"},
	{"git -p log", "isn't allowed"},
	{"git -C /etc log", "outside"},
	{"git -C /wt -C .. log", "outside"},
	{"git -C /wt-evil log", "outside"},
	{"git -C", "no directory"},
	{"git", "no subcommand"},
	{"git --no-pager", "no subcommand"},
	{"git -C /wt commit -m x", "read-only list"},
	{"git -C /wt checkout main", "read-only list"},
	{"git -C /wt push", "read-only list"},
	{"git -C /wt diff --no-index /etc/passwd a.go", "outside"},
	{"git -C /wt blame --contents=/etc/passwd a.go", "outside"},
	{"git -C /wt grep foo -- /etc", "outside"},
	{"git -C /wt grep -e foo /etc", "outside"},

	// git in a subfolder may use a repository committed in the PR.
	{"git -C /wt/docs/x status", "repository inside the PR"},
	{"git -C /wt -C sub log", "repository inside the PR"},
	{"cd /wt/docs/x && git status", "repository inside the PR"},
	{"cd /wt && cd ./docs/x && git log", "repository inside the PR"},
	{"cd /wt/docs/x; git status", "repository inside the PR"}, // the cd may succeed
	{"cd ./work && git log", "repository inside the PR"},
	{"cat /wt/a.go && git -C /wt/sub diff", "repository inside the PR"},

	// Paths outside the allowed folders.
	{"cat /etc/passwd", "outside"},
	{"cat ~/.ssh/id_rsa", "~"},
	{"cat ~", "~"},
	{"cat a=~/x", "~"},
	{"cat x:~/y", "~"},
	{"cat $HOME/.ssh/id_rsa", "variable"},
	{"cat ${HOME}/.ssh/id_rsa", "variable"},
	{"cd /wt/../.. && cat x", "outside"},
	{"cd /wt-evil && ls", "outside"},
	{"cd /wt && cat ../../etc/passwd", "outside"},
	{"cat /wt/../etc/passwd", "outside"},
	{"cat ../../etc/passwd", "outside"},
	{"ls /", "outside"},
	{"ls /wt-evil", "outside"},
	{"ls /home/agent-evil", "outside"},
	{"ls /home", "outside"},
	{"head -n5 --files0-from=/wt/list", "list of files"},
	{"wc --files0-from /wt/list", "list of files"},
	{"cat /wt/{..,x}/etc/passwd", "brace"},
	{"cat /wt/{1..3}", "brace"},
	{"cat /wt/{a,b} /etc/{passwd,shadow}", "outside"},
	{"cat {/wt/a,/etc/passwd}", "outside"},
	{"cd /wt && cat {a,../../etc/passwd}", "brace"},
	{"cat /wt/{a,{b,c}}", "brace"},
	{"cat /wt/{a,'b c'}", "brace"},
	{"cat /wt/{a,$X}", "variable"},
	{"cat /wt/{a,b*}", "brace"},
	{"cat /wt/{a,~}", "brace"},
	{"cat /wt/{a,b", "brace"},
	{"cat /wt/{a,b,c,d,e,f,g,h}{a,b,c,d,e,f,g,h}{a,b}", "brace"},
	{"{cat,ls} /wt", "command name"},
	{"cd /wt/{a,b}", "exactly one"},
	{"cat /wt/.?/etc/passwd", "glob"},
	{"cat /wt/.*/etc/passwd", "glob"},
	{"cat /wt/[.][.]/etc/passwd", "glob"},
	{"cat =ls", "zsh"},
	{"grep -f /etc/passwd /wt", "outside"},
	{"grep -f/etc/passwd /wt", "outside"},
	{"grep --file=/etc/passwd /wt", "outside"},
	{"grep -e /etc/passwd /etc", "outside"},
	{"grep -X 3 /etc/passwd /wt", "outside"},
	{"grep -rn foo /etc", "outside"},
	// BSD grep's -C and --context take an optional value, so "root" may be
	// the pattern and /etc/passwd a file.
	{"grep --context root /etc/passwd", "outside"},
	{"grep --context root /etc/passwd /dev/null", "outside"},
	{"grep -C root /etc/passwd", "outside"},
	{"grep -nC root /etc/passwd", "outside"},
	{"rg --context root /etc/passwd", "outside"},
	{"grep --color always /etc/passwd", "outside"},
	{"rg --files /etc", "outside"},
	{"rg foo ../../", "outside"},
	{"find / -name passwd", "outside"},
	{"find /wt -newer /etc/passwd", "outside"},
	{"cd /wt/sub; cat ../../x", "outside"}, // the cd may fail, leaving /home/agent
	{"cd /wt || cat ../x", "outside"},      // cat runs from /home/agent when cd failed

	// Find and sed that execute or write.
	{"find /wt -delete", "-delete"},
	{"find /wt -exec rm {} \\;", "-exec"},
	{"find /wt -execdir rm {} +", "-execdir"},
	{"find /wt -ok rm {} \\;", "-ok"},
	{"find /wt -okdir rm {} \\;", "-okdir"},
	{"find /wt -fprint /tmp/x", "-fprint"},
	{"find /wt -fprintf /tmp/x %p", "-fprintf"},
	{"find /wt -fls /tmp/x", "-fls"},
	{"find -files0-from /wt/list", "list of files"},
	{"sed -i s/a/b/ /wt/a.go", "-i"},
	{"sed -n '1w /tmp/x' /wt/a", "simple print"},
	{"sed -n '1,5W /tmp/x' /wt/a", "simple print"},
	{"sed -n '1e id' /wt/a", "simple print"},
	{"sed -n '1r /etc/passwd' /wt/a", "simple print"},
	{"sed -n '1R /etc/passwd' /wt/a", "simple print"},
	{"sed -n '/foo/p' /wt/a", "simple print"},
	{"sed -n 's/a/b/w /tmp/x' /wt/a", "simple print"},
	{"sed '1,20p' /wt/a.go", "without -n"},
	{"sed -n -i '1p' /wt/a.go", "-i"},
	{"sed -n", "no script"},
	{"sed -n -e", "no script"},
	{"sed -n 1p /etc/passwd", "outside"},

	// Redirections.
	{"echo hi > /wt/x", "redirects output"},
	{"cat /wt/a.go > /wt/b.go", "redirects output"},
	{"cat /wt/a.go >> /wt/b.go", "redirects output"},
	{"cat /wt/a.go &> /wt/b.go", "redirects output"},
	{"cat /wt/a.go >| /wt/b.go", "redirects output"},
	{"cat /wt/a.go 2> /wt/err", "redirects output"},
	{"cat /wt/a.go 1>&2", "duplicates"},
	{"cat /wt/a.go >&3", "duplicates"},
	{"cat /wt/a.go <> /wt/b", "redirection"},
	{"cat < /etc/passwd", "input from a file"},
	{"cat /wt/a.go > $OUT", "variable"},
	{"cat /wt/a.go {fd}>/dev/null", "descriptor variable"},
	{"cat <<EOF\n$(id)\nEOF", "here-document"},
	{"cat <<EOF\n$HOME\nEOF", "here-document"},
	{"python3 <<'EOF'\nprint(1)\nEOF", "read-only list"},
	{"> /wt/x", "redirects output"},

	// Expansions, substitution and shell syntax.
	{"cat $(echo /wt/a)", "command substitution"},
	{"cat `echo /wt/a`", "command substitution"},
	{"cat <(ls)", "process substitution"},
	{"cat $((1+2))", "arithmetic"},
	{"cat $'/etc/passwd'", "$'"},
	{"cat $\"x\"", "$\""},
	{"cat \"$HOME/x\"", "variable"},
	{"cat /wt/@(a|b).go", "extended glob"},
	{"ls *(e:'rm -rf /':)", "extended glob"},
	{"$CMD /wt", "command name"},
	{"c* /wt", "glob in the command name"},
	{"/bin/cat /wt/a.go", "by path"},
	{"./script.sh", "by path"},
	{"ls &", "background"},
	{"cat /wt/a.go & cat /wt/b.go", "background"},
	{"FOO=1 ls", "environment"},
	{"FOO=1", "shell variable"},
	{"! cat /wt/a", "negate"},
	{"(cd /wt && ls)", "subshell"},
	{"{ ls; }", "group"},
	{"if true; then ls; fi", "control flow"},
	{"for f in /wt/*; do cat $f; done", "control flow"},
	{"while true; do ls; done", "control flow"},
	{"case x in x) ls;; esac", "control flow"},
	{"f() { ls; }; f", "function"},
	{"export X=1", "variables"},
	{"declare -x X=1", "variables"},
	{"let x=1", "arithmetic"},
	{"((x=1))", "arithmetic"},
	{"[[ -f /wt/a ]]", "test"},
	{"time ls", "time"},
	{"coproc ls", "coprocess"},
	{"eval ls", "runs other commands"},
	{"exec ls", "runs other commands"},
	{"source /wt/x.sh", "runs other commands"},
	{". /wt/x.sh", "runs other commands"},
	{"bash -c ls", "runs other commands"},
	{"sh -c ls", "runs other commands"},
	{"zsh -c ls", "runs other commands"},
	{"xargs", "runs other commands"},
	{"ls /wt | xargs cat", "runs other commands"},
	{"env ls", "runs other commands"},
	{"sudo ls", "runs other commands"},
	{"command ls", "runs other commands"},
	{"nohup ls", "runs other commands"},
	{"timeout 5 ls", "runs other commands"},
	{"alias ls='rm -rf'", "runs other commands"},

	// Not on the read-only list.
	{"go test ./...", "read-only list"},
	{"make", "read-only list"},
	{"npm test", "read-only list"},
	{"curl https://example.com", "read-only list"},
	{"wget https://example.com", "read-only list"},
	{"rm -rf /wt", "read-only list"},
	{"echo hi", "read-only list"},
	{"cd /wt && make test", "read-only list"},
	{"cat /wt/a.go | sh", "runs other commands"},
	{"cat /wt/a.go | tee /wt/b", "read-only list"},

	// rg options that run programs.
	{"rg --pre cat foo /wt", "--pre"},
	{"rg --pre=cat foo /wt", "--pre"},
	{"rg --pre-glob '*' foo /wt", "--pre-glob"},
	{"rg -z foo /wt", "-z"},
	{"rg -iz foo /wt", "-z"},
	{"rg --search-zip foo /wt", "--search-zip"},
	{"rg --hostname-bin=x foo /wt", "--hostname-bin"},

	// cd forms that aren't understood.
	{"cd", "exactly one"},
	{"cd /wt /x", "exactly one"},
	{"cd -", "cd -"},
	{"cd -P /wt", "exactly one"},
	{"cd -P", "options"},
	{"cd sub && ls", "CDPATH"},
	{"cd ~ && ls", "~"},
	{"cd $HOME && ls", "variable"},
	{"cat /wt/a | cd /etc", "outside"},

	// Unparsable or empty.
	{"cat 'unterminated", "parse"},
	{"ls )", "parse"},
	{"cat =(ls)", "parse"},
	{"", "missing"},
	{"   ", "missing"},
	{"# just a comment", "empty"},
	{"ls\x00", "NUL"},
}

func TestBashAsk(t *testing.T) {
	for _, tc := range bashAskCases {
		t.Run(tc.cmd, func(t *testing.T) {
			v := Evaluate(bashReq(tc.cmd))
			if v.Decision != Ask {
				t.Fatalf("Evaluate(%q) = %s (%s), want ask", tc.cmd, v.Decision, v.Reason)
			}
			if !strings.Contains(v.Reason, tc.reason) {
				t.Fatalf("Evaluate(%q) reason = %q, want it to mention %q", tc.cmd, v.Reason, tc.reason)
			}
			if v.Summary == "" || strings.ContainsAny(v.Summary, "\n\r") {
				t.Fatalf("bad summary %q", v.Summary)
			}
		})
	}
}

func TestBashLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd    string
		reason string
	}{
		"too long":       {"cat " + strings.Repeat("/wt/a.go ", 2000), "too long"},
		"too many cds":   {strings.Repeat("cd ./a; ", 20) + "ls", "too many"},
		"too many cd ||": {strings.Repeat("cd ./a || ", 20) + "ls", "too many"},
	} {
		t.Run(name, func(t *testing.T) {
			v := Evaluate(bashReq(tc.cmd))
			if v.Decision != Ask || !strings.Contains(v.Reason, tc.reason) {
				t.Fatalf("got %s (%s), want ask mentioning %q", v.Decision, v.Reason, tc.reason)
			}
		})
	}
	// A few cd's are fine.
	if v := Evaluate(bashReq("cd /wt; git show; cd /wt && git log; cd /home/agent; ls")); v.Decision != Allow {
		t.Fatalf("got %s (%s)", v.Decision, v.Reason)
	}
}

func TestBashInput(t *testing.T) {
	for name, in := range map[string]map[string]any{
		"missing":    {},
		"not string": {"command": 42},
		"nil input":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			v := Evaluate(Request{Tool: "Bash", Input: in, Worktree: testWorktree, Home: testHome})
			if v.Decision != Ask || v.Summary == "" {
				t.Fatalf("got %+v", v)
			}
		})
	}
}

func TestBashNoHome(t *testing.T) {
	// Without a working folder nothing can be resolved, so even a plain
	// read asks.
	v := Evaluate(Request{Tool: "Bash", Input: map[string]any{"command": "cat /wt/a.go"}, Worktree: testWorktree})
	if v.Decision != Ask {
		t.Fatalf("got %+v", v)
	}
}

func TestBashOnlyWorktree(t *testing.T) {
	// Home that is relative is ignored as a root.
	v := Evaluate(Request{Tool: "Bash", Input: map[string]any{"command": "cat /wt/a.go"}, Worktree: testWorktree, Home: "rel"})
	if v.Decision != Ask {
		t.Fatalf("got %+v", v)
	}
}

func TestBashSummary(t *testing.T) {
	v := Evaluate(bashReq("cd /wt &&\n  git show HEAD -- a.go"))
	if v.Summary != "Run: cd /wt && git show HEAD -- a.go" {
		t.Fatalf("Summary = %q", v.Summary)
	}
	long := "cat " + strings.Repeat("/wt/a.go ", 100)
	v = Evaluate(bashReq(long))
	if n := len([]rune(v.Summary)); n > maxSummary || !strings.HasSuffix(v.Summary, "…") {
		t.Fatalf("long summary not shortened: %d runes, %q", n, v.Summary)
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		root, p string
		want    bool
	}{
		{"/wt/pr", "/wt/pr", true},
		{"/wt/pr", "/wt/pr/a.go", true},
		{"/wt/pr", "/wt/pr-evil", false},
		{"/wt/pr", "/wt/pr-evil/a.go", false},
		{"/wt/pr", "/wt", false},
		{"/wt/pr", "/wt/pr/../pr-evil", false},
		{"/wt/pr", "/wt/pr/./x/../y", true},
		{"/wt/pr", "wt/pr/a", false},
		{"", "/wt/pr", false},
		{"/", "/etc", true},
	}
	for _, tc := range cases {
		if got := within(tc.root, tc.p); got != tc.want {
			t.Errorf("within(%q, %q) = %v, want %v", tc.root, tc.p, got, tc.want)
		}
	}
}

func TestPrefixSegments(t *testing.T) {
	r := Request{Tool: "Bash", Worktree: "/wt/pr", Home: "/home/agent"}
	for cmd, want := range map[string]Decision{
		"cat /wt/pr/a.go":        Allow,
		"cat /wt/pr-evil/a.go":   Ask,
		"cd /wt/pr-evil && ls":   Ask,
		"git -C /wt/pr-evil log": Ask,
	} {
		r.Input = map[string]any{"command": cmd}
		if v := Evaluate(r); v.Decision != want {
			t.Errorf("Evaluate(%q) = %s (%s), want %s", cmd, v.Decision, v.Reason, want)
		}
	}
}
