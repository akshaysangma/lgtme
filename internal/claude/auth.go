package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
)

type AuthStatus struct {
	LoggedIn   bool   `json:"loggedIn"`
	AuthMethod string `json:"authMethod"`
	Email      string `json:"email,omitempty"`
	Version    string `json:"-"`
}

// CheckAuth asks the CLI whether it is logged in. lgtme never reads Claude
// credentials itself.
func CheckAuth(ctx context.Context, binary string) (AuthStatus, error) {
	if binary == "" {
		binary = "claude"
	}
	var st AuthStatus
	out, err := exec.CommandContext(ctx, binary, "auth", "status").Output()
	if err != nil && len(out) == 0 {
		return st, fmt.Errorf("%s auth status: %w", binary, err)
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return st, fmt.Errorf("parse %s auth status: %w", binary, err)
	}
	if v, err := exec.CommandContext(ctx, binary, "--version").Output(); err == nil {
		st.Version = string(trimNL(v))
	}
	return st, nil
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}
