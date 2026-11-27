// Package update checks GitHub releases and replaces the running binary with a
// verified newer one.
package update

import (
	"fmt"
	"regexp"
	"strconv"
)

// Version is a release version: vMAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH-rc.N.
// RC is 0 for a stable release.
type Version struct {
	Major, Minor, Patch int
	RC                  int
}

var versionRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-rc\.([1-9][0-9]*))?$`)

// ParseVersion parses a release tag. Any other format is rejected.
func ParseVersion(s string) (Version, error) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return Version{}, fmt.Errorf("invalid version %q: want vMAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH-rc.N", s)
	}
	var v Version
	for i, dst := range []*int{&v.Major, &v.Minor, &v.Patch, &v.RC} {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return Version{}, fmt.Errorf("invalid version %q: %w", s, err)
		}
		*dst = n
	}
	return v, nil
}

// IsRC reports whether v is a release candidate.
func (v Version) IsRC() bool { return v.RC > 0 }

func (v Version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.IsRC() {
		s += fmt.Sprintf("-rc.%d", v.RC)
	}
	return s
}

// Compare returns -1, 0 or 1. A release candidate sorts before the release of
// the same version; rc numbers compare numerically.
func (v Version) Compare(o Version) int {
	if c := cmpInt(v.Major, o.Major); c != 0 {
		return c
	}
	if c := cmpInt(v.Minor, o.Minor); c != 0 {
		return c
	}
	if c := cmpInt(v.Patch, o.Patch); c != 0 {
		return c
	}
	switch {
	case v.RC == o.RC:
		return 0
	case v.RC == 0:
		return 1
	case o.RC == 0:
		return -1
	}
	return cmpInt(v.RC, o.RC)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
