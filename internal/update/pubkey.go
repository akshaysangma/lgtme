package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// publicKeyBase64 verifies checksums.txt.sig on every release. Generate the
// pair with `go run ./tools/keygen <seed-file>` and paste the printed key here.
const publicKeyBase64 = "TPvIPvMWJqQSPLwJChbjssNrcCdn4mE9Bhbd1SCxQFY="

const placeholderKey = "REPLACE_WITH_RELEASE_PUBLIC_KEY"

// ErrNoReleaseKey means signatures can't be verified, so updating is refused.
var ErrNoReleaseKey = errors.New("this build has no release key, so self-update is disabled; download a release manually")

// ReleasePublicKey returns the key compiled into this build.
func ReleasePublicKey() (ed25519.PublicKey, error) {
	return parsePublicKey(publicKeyBase64)
}

func parsePublicKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == placeholderKey {
		return nil, ErrNoReleaseKey
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("release public key: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release public key: want %d bytes, got %d", ed25519.PublicKeySize, len(b))
	}
	return ed25519.PublicKey(b), nil
}
