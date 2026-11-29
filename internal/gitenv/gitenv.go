// Package gitenv passes git configuration through the environment
// (GIT_CONFIG_COUNT, GIT_CONFIG_KEY_n, GIT_CONFIG_VALUE_n), which git reads
// with command-line precedence.
package gitenv

import (
	"strconv"
	"strings"
)

// Hardening is the configuration every git LGTMe or an agent runs gets.
// safe.bareRepository=explicit stops git from using a bare repository it
// finds by looking at the current directory: a PR can commit a folder that
// looks like one, whose config (core.fsmonitor, …) runs commands.
var Hardening = []string{"safe.bareRepository", "explicit"}

// With returns env with the key/value pairs in kv added after any
// GIT_CONFIG_COUNT entries already in env. A count git would reject is
// replaced.
func With(env []string, kv ...string) []string {
	if len(kv)%2 != 0 {
		panic("gitenv.With: odd number of key/value arguments")
	}
	n := 0
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "GIT_CONFIG_COUNT="); ok {
			c, err := strconv.Atoi(v)
			if err != nil || c < 0 {
				c = 0
			}
			n = c // the last one wins, as in exec.Cmd
		}
	}
	add := len(kv) / 2
	used := make(map[string]bool, 2*add+1)
	used["GIT_CONFIG_COUNT"] = true
	for i := n; i < n+add; i++ {
		used["GIT_CONFIG_KEY_"+strconv.Itoa(i)] = true
		used["GIT_CONFIG_VALUE_"+strconv.Itoa(i)] = true
	}
	out := make([]string, 0, len(env)+2*add+1)
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if !used[name] {
			out = append(out, e)
		}
	}
	for i := range add {
		idx := strconv.Itoa(n + i)
		out = append(out, "GIT_CONFIG_KEY_"+idx+"="+kv[2*i], "GIT_CONFIG_VALUE_"+idx+"="+kv[2*i+1])
	}
	return append(out, "GIT_CONFIG_COUNT="+strconv.Itoa(n+add))
}
