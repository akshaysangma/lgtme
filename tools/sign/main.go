// Command sign writes a detached ed25519 signature for a release file.
//
//	LGTME_SIGNING_KEY=<base64 seed> go run ./tools/sign <file> <sigfile>
//
// The signature file holds base64(signature) followed by a newline. GoReleaser
// runs this for checksums.txt; `lgtme update` verifies it with the public key
// compiled into internal/update.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

const keyEnv = "LGTME_SIGNING_KEY"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: go run ./tools/sign <file> <sigfile>")
	}
	priv, err := loadKey()
	if err != nil {
		return err
	}
	// #nosec G703 -- a release-time CLI: the operator (GoReleaser) names the
	// file to sign; there is no untrusted input.
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, data)
	out := base64.StdEncoding.EncodeToString(sig) + "\n"
	// #nosec G703 -- the operator (GoReleaser) names the output file.
	return os.WriteFile(args[1], []byte(out), 0o600)
}

func loadKey() (ed25519.PrivateKey, error) {
	raw := strings.TrimSpace(os.Getenv(keyEnv))
	if raw == "" {
		return nil, fmt.Errorf("%s is not set: it must hold the base64-encoded 32-byte ed25519 seed (see tools/keygen)", keyEnv)
	}
	seed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid base64: %w", keyEnv, err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s must decode to a %d-byte ed25519 seed, got %d bytes", keyEnv, ed25519.SeedSize, len(seed))
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
