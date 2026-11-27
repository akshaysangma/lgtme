package update

import "testing"

func TestParseVersion(t *testing.T) {
	good := map[string]Version{
		"v0.0.1":         {0, 0, 1, 0},
		"v1.2.3":         {1, 2, 3, 0},
		"v10.20.30-rc.4": {10, 20, 30, 4},
		"v0.2.0-rc.12":   {0, 2, 0, 12},
	}
	for s, want := range good {
		got, err := ParseVersion(s)
		if err != nil {
			t.Errorf("ParseVersion(%q): %v", s, err)
			continue
		}
		if got != want {
			t.Errorf("ParseVersion(%q) = %+v, want %+v", s, got, want)
		}
		if got.String() != s {
			t.Errorf("String() = %q, want %q", got.String(), s)
		}
	}
	bad := []string{
		"", "dev", "1.2.3", "v1.2", "v1.2.3.4", "v01.2.3", "v1.2.3-rc", "v1.2.3-rc.0",
		"v1.2.3-beta.1", "v1.2.3-rc.1+meta", "v1.2.3-rc.01", " v1.2.3", "v1.2.3-RC.1",
		"v99999999999999999999.0.0",
	}
	for _, s := range bad {
		if _, err := ParseVersion(s); err == nil {
			t.Errorf("ParseVersion(%q) succeeded, want error", s)
		}
	}
}

func TestCompare(t *testing.T) {
	ordered := []string{
		"v0.0.1", "v0.1.0-rc.1", "v0.1.0-rc.2", "v0.1.0-rc.10", "v0.1.0", "v0.1.1",
		"v0.2.0", "v0.10.0", "v1.0.0-rc.1", "v1.0.0", "v2.0.0",
	}
	for i := range ordered {
		for j := range ordered {
			a, _ := ParseVersion(ordered[i])
			b, _ := ParseVersion(ordered[j])
			want := cmpInt(i, j)
			if got := a.Compare(b); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}
