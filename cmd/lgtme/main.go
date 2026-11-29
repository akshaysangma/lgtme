// Command lgtme reviews GitHub pull requests locally with your AI coding agent.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"

	"github.com/akshaysangma/lgtme/internal/buildinfo"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/update"
)

const usage = `LGTMe: review GitHub pull requests locally with your AI coding agent.

Usage:
  lgtme <command> [flags]

Commands:
  open       Open LGTMe's home page, or a pull request (starts LGTMe if needed)
  serve      Run the LGTMe server in the foreground
  version    Print version information
  update     Update lgtme to the latest release
  doctor     Check that the tools lgtme needs are available
  agent      Show or choose the agent and its permission mode
  help       Show this help

Run "lgtme <command> -h" for command flags.
`

type command struct {
	run func(ctx context.Context, args []string) int
	// noNotice suppresses the background update notice.
	noNotice bool
}

var commands = map[string]command{
	"open":       {run: runOpen},
	"serve":      {run: runServe},
	"mcp-bridge": {run: runBridge, noNotice: true},
	"version":    {run: runVersion, noNotice: true},
	"update":     {run: runUpdate, noNotice: true},
	"doctor":     {run: runDoctor},
	"agent":      {run: runAgent, noNotice: true},
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
		return 0
	case "-v", "-version", "--version":
		return runVersion(ctx, nil)
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(os.Stderr, "lgtme: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	notice := func() string { return "" }
	if !cmd.noNotice {
		notice = update.StartBackgroundCheck(ctx, buildinfo.Version, newBackgroundUpdater)
	}
	code := cmd.run(ctx, args[1:])
	if n := notice(); n != "" {
		fmt.Fprintln(os.Stderr, n)
	}
	return code
}

func newUpdater(token string) *update.Updater {
	return &update.Updater{
		Owner:   buildinfo.RepoOwner,
		Repo:    buildinfo.RepoName,
		Token:   token,
		Current: buildinfo.Version,
		GOOS:    runtime.GOOS,
		GOARCH:  runtime.GOARCH,
	}
}

func newBackgroundUpdater(ctx context.Context) *update.Updater {
	token, _, _ := github.ResolveToken(ctx)
	return newUpdater(token)
}

func runVersion(_ context.Context, _ []string) int {
	fmt.Printf("%s %s (%s, %s) %s/%s\n", buildinfo.AppName, buildinfo.Version, buildinfo.Commit, buildinfo.Date, runtime.GOOS, runtime.GOARCH)
	return 0
}

func runUpdate(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	channelFlag := fs.String("channel", string(update.DefaultChannel(buildinfo.Version)), "release channel: stable or rc")
	checkOnly := fs.Bool("check", false, "only report whether an update is available")
	rollback := fs.Bool("rollback", false, "restore the binary that was replaced by the last update")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: lgtme update [--channel stable|rc] [--check] [--rollback] [--yes]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	channel, err := update.ParseChannel(*channelFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "lgtme update:", err)
		return 2
	}

	if *rollback {
		exe, err := update.ResolveExe("")
		if err != nil {
			return fail(err)
		}
		if !*yes && !confirm(fmt.Sprintf("Restore %s.old over %s?", exe, exe)) {
			fmt.Println("Rollback cancelled.")
			return 1
		}
		if err := update.Rollback(exe); err != nil {
			return fail(err)
		}
		fmt.Printf("Rolled back %s. Run `lgtme update --rollback` again to undo.\n", exe)
		return 0
	}

	token, _, _ := github.ResolveToken(ctx)
	u := newUpdater(token)
	rel, newer, err := u.Check(ctx, channel)
	if err != nil {
		return fail(err)
	}
	if !newer {
		fmt.Printf("lgtme %s is up to date (latest %s release: %s).\n", buildinfo.Version, channel, rel.TagName)
		return 0
	}
	if *checkOnly {
		fmt.Printf("Update available: %s (you have %s, channel %s). Run: lgtme update\n", rel.TagName, buildinfo.Version, channel)
		return 0
	}

	key, err := update.ReleasePublicKey()
	if err != nil {
		return fail(err)
	}
	u.PublicKey = key
	exe, err := update.ResolveExe("")
	if err != nil {
		return fail(err)
	}
	u.ExePath = exe

	fmt.Printf("Will update lgtme %s -> %s (%s channel)\n", buildinfo.Version, rel.TagName, channel)
	fmt.Printf("  binary:   %s\n  previous: kept as %s.old (undo with `lgtme update --rollback`)\n", exe, exe)
	if rel.HTMLURL != "" {
		fmt.Printf("  notes:    %s\n", rel.HTMLURL)
	}
	if !*yes && !confirm("Proceed?") {
		fmt.Println("Update cancelled.")
		return 1
	}
	if err := u.Apply(ctx, rel); err != nil {
		return fail(err)
	}
	fmt.Printf("Updated to %s.\n", rel.TagName)
	return 0
}

// confirm asks a y/N question on a terminal; without one the answer is no.
func confirm(question string) bool {
	if !isTerminal(os.Stdin) {
		fmt.Fprintln(os.Stderr, "Not a terminal; re-run with --yes to proceed.")
		return false
	}
	fmt.Printf("%s [y/N] ", question)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "lgtme:", err)
	return 1
}

func runDoctor(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	ok := true
	report := func(name string, err error, detail string) {
		if err != nil {
			ok = false
			fmt.Printf("FAIL  %-7s %v\n", name+":", err)
			return
		}
		fmt.Printf("ok    %-7s %s\n", name+":", detail)
	}

	out, err := exec.CommandContext(ctx, "git", "--version").Output()
	if err != nil {
		err = fmt.Errorf("git not found or not runnable: %w", err)
	}
	report("git", err, strings.TrimSpace(string(out)))

	_, source, err := github.ResolveToken(ctx)
	report("github", err, "token from "+source)

	selected, err := lookupAgent(os.Getenv("LGTME_AGENT"))
	if err != nil {
		report("agent", fmt.Errorf("LGTME_AGENT=%s: %w", os.Getenv("LGTME_AGENT"), err), "")
	}
	installed := 0
	for _, a := range agentCLIs {
		path := a.path()
		status, detail := "--  ", "not installed"
		if path != "" {
			installed++
			status, detail = "ok  ", path
			if v := a.version(ctx, path); v != "" {
				detail += " (" + v + ")"
			}
			if !a.loggedIn(ctx, path) {
				status, detail = "--  ", detail+"; not logged in (run `"+a.login+"`)"
				if a.id == selected.id {
					status, ok = "FAIL", false
				}
			}
		}
		switch {
		case a.harness == nil:
			detail += "; not supported by LGTMe yet"
		case a.id == selected.id:
			detail += "; selected (LGTME_AGENT)"
			if path == "" {
				status, ok = "FAIL", false
			}
		}
		fmt.Printf("%s  %-12s %s\n", status, a.name+":", detail)
	}
	if installed == 0 {
		ok = false
		fmt.Println("FAIL  no agent CLI found: install Claude Code, OpenCode or Codex")
	}
	if !ok {
		return 1
	}
	return 0
}
