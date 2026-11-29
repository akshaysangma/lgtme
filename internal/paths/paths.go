// Package paths defines LGTMe's on-disk layout. Everything lives under one
// root without spaces (agents run shell commands with these paths), default
// ~/.lgtme, overridable with LGTME_HOME.
package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Layout struct {
	Root string
}

// Default returns the layout rooted at $LGTME_HOME or ~/.lgtme.
func Default() (Layout, error) {
	if v := os.Getenv("LGTME_HOME"); v != "" {
		abs, err := filepath.Abs(v)
		if err != nil {
			return Layout{}, err
		}
		return Layout{Root: abs}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Layout{}, err
	}
	return Layout{Root: filepath.Join(home, ".lgtme")}, nil
}

func (l Layout) State() string       { return filepath.Join(l.Root, "state") }
func (l Layout) DB() string          { return filepath.Join(l.State(), "lgtme.db") }
func (l Layout) ServerInfo() string  { return filepath.Join(l.State(), "server.json") }
func (l Layout) CLIToken() string    { return filepath.Join(l.State(), "cli.token") }
func (l Layout) BridgeToken() string { return filepath.Join(l.State(), "bridge.token") }
func (l Layout) BridgeSocket() string {
	return filepath.Join(l.State(), "bridge.sock")
}
func (l Layout) Logs() string { return filepath.Join(l.Root, "logs") }

// RepoCache is the bare clone used to create worktrees for a repository.
func (l Layout) RepoCache(owner, repo string) string {
	return filepath.Join(l.Root, "repos", owner, repo+".git")
}

// Worktree is the fixed per-PR checkout attached to agent sessions.
func (l Layout) Worktree(owner, repo string, number int) string {
	return filepath.Join(l.Root, "wt", owner, repo, strconv.Itoa(number))
}

// CleanHome is the agent working folder used when no clone of the repo is known.
func (l Layout) CleanHome(owner, repo string) string {
	return filepath.Join(l.Root, "home", owner, repo)
}

// Ensure creates the directories LGTMe writes to, private to the user.
func (l Layout) Ensure() error {
	if strings.ContainsAny(l.Root, " \t\n") {
		return fmt.Errorf("LGTMe's data folder %q contains whitespace; set LGTME_HOME to a path without spaces", l.Root)
	}
	for _, d := range []string{l.Root, l.State(), l.Logs(), filepath.Join(l.Root, "repos"), filepath.Join(l.Root, "wt"), filepath.Join(l.Root, "home")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// SafeName rejects owner/repo names that could escape the layout.
func SafeName(s string) error {
	if s == "" || strings.Trim(s, ".") == "" || strings.ContainsAny(s, `/\`) || !filepath.IsLocal(s) {
		return errors.New("invalid repository name")
	}
	return nil
}
