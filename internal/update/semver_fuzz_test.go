package update

import "testing"

var versionSeeds = []string{
	"v0.0.1", "v0.1.0", "v1.2.3", "v10.20.30", "v0.2.0-rc.1", "v0.2.0-rc.12",
	"v1.0.0-rc.10", "", "dev", "1.2.3", "v1.2", "v01.2.3", "v1.2.3-rc.0",
	"v1.2.3-rc.01", "v1.2.3-beta.1", "v1.2.3+meta", " v1.2.3", "v1.2.3\n",
	"v99999999999999999999.0.0", "v0.0.0-rc.99999999999999999999",
}

// FuzzParseVersion checks that ParseVersion never panics and that every
// accepted version round-trips through String exactly.
func FuzzParseVersion(f *testing.F) {
	for _, s := range versionSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, err := ParseVersion(s)
		if err != nil {
			return
		}
		if v.Major < 0 || v.Minor < 0 || v.Patch < 0 || v.RC < 0 {
			t.Fatalf("ParseVersion(%q) = %+v: negative field", s, v)
		}
		if got := v.String(); got != s {
			t.Fatalf("ParseVersion(%q).String() = %q", s, got)
		}
		again, err := ParseVersion(v.String())
		if err != nil || again != v {
			t.Fatalf("re-parse of %q = %+v, %v; want %+v", v.String(), again, err, v)
		}
		if v.Compare(v) != 0 {
			t.Fatalf("%s.Compare(itself) != 0", v)
		}
		if v.IsRC() != (v.RC > 0) {
			t.Fatalf("%s: IsRC inconsistent", v)
		}
	})
}

// FuzzCompareVersions checks that Compare is a consistent total order on
// parsed versions.
func FuzzCompareVersions(f *testing.F) {
	f.Add("v0.1.0-rc.1", "v0.1.0")
	f.Add("v0.1.0-rc.2", "v0.1.0-rc.10")
	f.Add("v0.10.0", "v0.9.9")
	f.Add("v1.0.0", "v1.0.0")
	f.Add("v2.0.0-rc.1", "v1.99.99")
	f.Fuzz(func(t *testing.T, a, b string) {
		va, errA := ParseVersion(a)
		vb, errB := ParseVersion(b)
		if errA != nil || errB != nil {
			return
		}
		ab, ba := va.Compare(vb), vb.Compare(va)
		if ab < -1 || ab > 1 {
			t.Fatalf("Compare(%s, %s) = %d, want -1, 0 or 1", va, vb, ab)
		}
		if ab != -ba {
			t.Fatalf("Compare(%s, %s) = %d but Compare(%s, %s) = %d", va, vb, ab, vb, va, ba)
		}
		if (ab == 0) != (va == vb) {
			t.Fatalf("Compare(%s, %s) = %d but equality is %v", va, vb, ab, va == vb)
		}
		// Same version core: the rc always sorts before the release.
		if va.Major == vb.Major && va.Minor == vb.Minor && va.Patch == vb.Patch && va.IsRC() && !vb.IsRC() && ab != -1 {
			t.Fatalf("Compare(%s, %s) = %d, want -1", va, vb, ab)
		}
	})
}
