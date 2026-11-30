package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/akshaysangma/lgtme/internal/app"
	"github.com/akshaysangma/lgtme/internal/paths"
	"github.com/akshaysangma/lgtme/internal/store"
)

const agentUsage = `usage:
  lgtme agent                        show the agent and its permission mode
  lgtme agent <agent> [-mode <mode>] use <agent>; -mode "" uses the CLI's own settings
  lgtme agent -list                  list the installed agents
  lgtme agent <agent> -modes         list the permission modes <agent> takes
`

func runAgent(ctx context.Context, args []string) int {
	l, err := paths.Default()
	if err == nil {
		err = l.Ensure()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lgtme:", err)
		return 1
	}
	st, err := store.Open(l.DB())
	if err != nil {
		fmt.Fprintln(os.Stderr, "lgtme:", err)
		return 1
	}
	defer st.Close()
	return agentCommand(ctx, st, args, os.Stdout, os.Stderr)
}

func agentCommand(ctx context.Context, st *store.Store, args []string, out, errOut io.Writer) int {
	var name, mode string
	var setMode, list, modes bool
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-h" || a == "-help" || a == "--help":
			fmt.Fprint(out, agentUsage)
			return 0
		case a == "-list" || a == "--list":
			list = true
		case a == "-modes" || a == "--modes":
			modes = true
		case a == "-mode" || a == "--mode":
			if i+1 >= len(args) {
				fmt.Fprint(errOut, "lgtme agent: -mode needs a value\n\n"+agentUsage)
				return 2
			}
			i++
			mode, setMode = args[i], true
		case strings.HasPrefix(a, "-mode=") || strings.HasPrefix(a, "--mode="):
			_, mode, _ = strings.Cut(a, "=")
			setMode = true
		case strings.HasPrefix(a, "-") || name != "":
			fmt.Fprintf(errOut, "lgtme agent: unexpected %q\n\n%s", a, agentUsage)
			return 2
		default:
			name = a
		}
	}
	fail := func(err error) int {
		fmt.Fprintln(errOut, "lgtme agent:", err)
		return 1
	}
	switch {
	case list:
		for _, c := range agentCLIs {
			if c.harness != nil && c.path() != "" {
				fmt.Fprintln(out, c.id)
			}
		}
		return 0
	case name == "":
		if setMode || modes {
			fmt.Fprint(errOut, "lgtme agent: name the agent\n\n"+agentUsage)
			return 2
		}
		return showAgent(ctx, st, out, errOut)
	}
	c, err := lookupAgent(name)
	if err != nil {
		return fail(err)
	}
	if c.path() == "" {
		return fail(fmt.Errorf("%s isn't installed", c.name))
	}
	h := c.build(nil)
	available := app.PermissionModes(ctx, h)
	if modes {
		for _, m := range available {
			fmt.Fprintln(out, m)
		}
		return 0
	}
	if mode == "settings" {
		mode = ""
	}
	if mode != "" && !slices.Contains(available, mode) {
		return fail(fmt.Errorf("%s doesn't take the permission mode %q (it takes: %s)", c.name, mode, strings.Join(available, ", ")))
	}
	if err := st.PutSetting(ctx, app.AgentSetting, h.ID()); err != nil {
		return fail(err)
	}
	if setMode {
		if mode == "" {
			err = st.DeleteSetting(ctx, app.ModeSetting(h.ID()))
		} else {
			err = st.PutSetting(ctx, app.ModeSetting(h.ID()), mode)
		}
		if err != nil {
			return fail(err)
		}
	}
	if env := os.Getenv("LGTME_AGENT"); strings.TrimSpace(env) != "" {
		fmt.Fprintf(errOut, "lgtme agent: saved, but LGTME_AGENT=%s overrides the agent while it's set\n", env)
	}
	return showAgent(ctx, st, out, errOut)
}

// showAgent prints the chosen agent (else the default) and its mode.
func showAgent(ctx context.Context, st *store.Store, out, errOut io.Writer) int {
	c, _, err := savedAgent(ctx, st)
	if err != nil {
		fmt.Fprintln(errOut, "lgtme agent:", err)
		return 1
	}
	h := c.build(nil)
	mode, err := st.Setting(ctx, app.ModeSetting(h.ID()))
	if err != nil {
		mode = "your " + c.name + " settings"
	}
	fmt.Fprintf(out, "%s (%s), permission mode: %s\n", c.id, c.name, mode)
	return 0
}

// savedAgent is the agent chosen with `lgtme agent`, the installer or the
// home page, if it is installed (the server ignores it otherwise), else the
// default.
func savedAgent(ctx context.Context, st *store.Store) (c agentCLI, saved bool, err error) {
	c, _ = lookupAgent("")
	id, err := st.Setting(ctx, app.AgentSetting)
	if errors.Is(err, store.ErrNotFound) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	for _, a := range agentCLIs {
		if a.harness != nil && a.path() != "" && a.build(nil).ID() == id {
			return a, true, nil
		}
	}
	return c, false, nil
}

// selectedAgent is the agent the server would use, and why: LGTME_AGENT,
// else the saved choice ("chosen"), else the default.
func selectedAgent(ctx context.Context) (agentCLI, string, error) {
	if env := os.Getenv("LGTME_AGENT"); strings.TrimSpace(env) != "" {
		c, err := lookupAgent(env)
		if err != nil {
			return c, "", fmt.Errorf("LGTME_AGENT=%s: %w", env, err)
		}
		return c, "LGTME_AGENT", nil
	}
	c, _ := lookupAgent("")
	l, err := paths.Default()
	if err != nil {
		return c, "", err
	}
	if _, err := os.Stat(l.DB()); errors.Is(err, fs.ErrNotExist) {
		return c, "default", nil
	}
	st, err := store.Open(l.DB())
	if err != nil {
		return c, "", err
	}
	defer st.Close()
	c, saved, err := savedAgent(ctx, st)
	if saved {
		return c, "chosen", err
	}
	return c, "default", err
}
